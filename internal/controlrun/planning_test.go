package controlrun

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func TestPlanningAlongsideTheInitiative(t *testing.T) {
	t.Parallel()
	k := newKeptLoop(t)
	main := k.open()
	s := k.c.Service
	open := func(title string) control.Item {
		p := execute(t, s, control.Request{Op: "create", Item: control.Item{Kind: "plan", Title: title, Repo: k.in.Repo, Body: "Find out", Initiative: &control.InitiativeLink{ID: k.in.ID, Idea: true}}})
		execute(t, s, control.Request{Op: control.OpPlanningOpen, ID: p.ID})
		k.pass()
		return p
	}
	p := open("First")
	second := open("Second")
	k.pass()
	if len(k.dev.opened) != 3 {
		t.Fatal(k.dev.opened)
	}
	one, two := k.dev.opened[1], k.dev.opened[2]
	if !strings.Contains(one.Kickoff, "planning "+p.ID+" mode") || !strings.Contains(two.Kickoff, second.ID) {
		t.Fatal(one, two)
	}
	k.wantTold("links", "https://apps.example/"+one.Attempt, "https://apps.example/"+two.Attempt)
	k.dev.kept[one.Name].Alive = false
	k.now = k.now.Add(time.Hour)
	k.restart()
	k.pass()
	if len(k.dev.opened) != 4 || !k.dev.opened[3].Resume || k.dev.opened[3].Attempt != one.Attempt {
		t.Fatal(k.dev.opened)
	}
	k.do(control.Request{Op: "say", Body: "Read this"})
	k.pass()
	if len(k.dev.typed) != 1 || k.dev.typed[0].Name != k.shown().Name {
		t.Fatal(k.dev.typed)
	}
	planInWindow(t, k, one.Attempt, k.dev.opened[3].Credential, p)
	k.pass()
	if len(k.dev.closed) != 1 || k.dev.closed[0].Name != one.Name || !k.dev.closed[0].RemoveWorktree || !k.dev.kept[two.Name].Alive || k.shown().Attempt != main || !k.shown().Opened() {
		t.Fatal(k.dev.closed, k.shown())
	}
}

// planInWindow is the planning session of p, from its one card to its close:
// the operator approves the plan there.
func planInWindow(t *testing.T, k *keptLoop, id, token string, p control.Item) {
	t.Helper()
	s := k.c.Service
	a, err := s.Authenticate(token, "operator")
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SessionOpened(id, "@"+id, hex.EncodeToString(pub)); err != nil {
		t.Fatal(err)
	}
	run := func(r control.Request) control.Response {
		t.Helper()
		if r.Key == "" {
			r.Key = control.Secret()
		}
		out, err := s.Execute(a, r)
		if err != nil {
			t.Fatal(r.Op, err)
		}
		return out
	}
	run(control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "First", Plan: p.ID, Repo: p.Repo, Body: "## Outcome\nThe first step\n## Tests\nProve it"}})
	k.now = k.now.Add(time.Minute)
	r := control.Request{Op: "pane-input", Key: control.Secret(), Body: "Yes, go ahead", Pane: &control.PaneInput{At: k.now, Entered: k.now, Transcript: true}}
	r.Pane.Signature = hex.EncodeToString(ed25519.Sign(priv, control.PaneMessage(id, r.Key, *r.Pane, r.Body)))
	run(r)
	if out := run(control.Request{Op: "approve", ID: p.ID, Quote: r.Body}); !out.Item.Coordinating {
		t.Fatal(out)
	}
	run(control.Request{Op: control.OpFinding, ID: k.in.ID, Body: "Keep the result"})
	run(control.Request{Op: control.OpPlanningClose})
}
