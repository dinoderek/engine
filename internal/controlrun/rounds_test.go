package controlrun

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
)

// roundLoop is a session loop whose session, open since yesterday, has a
// round due.
type roundLoop struct {
	*keptLoop
	attempt string
}

func newRoundLoop(t *testing.T) *roundLoop {
	t.Helper()
	k := &roundLoop{keptLoop: newKeptLoop(t)}
	k.attempt = k.open()
	k.now = k.now.Add(24 * time.Hour)
	k.end()
	return k
}

// end drops an approved plan of the initiative.
func (k *roundLoop) end() string {
	k.t.Helper()
	p := execute(k.t, k.c.Service, control.Request{Op: "create", Item: control.Item{Kind: "plan", Repo: k.in.Repo, Title: "Step", Body: "Do it", Initiative: &control.InitiativeLink{ID: k.in.ID}}})
	execute(k.t, k.c.Service, control.Request{Op: "approve", ID: p.ID})
	execute(k.t, k.c.Service, control.Request{Op: "drop", ID: p.ID, Body: "done with it"})
	return p.ID
}

func (k *roundLoop) round() control.Round {
	k.t.Helper()
	var r control.Round
	if err := read(k.c.Service.Store, func(tx *control.Tx) error {
		all := tx.Rounds(k.in.ID)
		r = all[len(all)-1]
		return nil
	}); err != nil {
		k.t.Fatal(err)
	}
	return r
}

func (k *roundLoop) report(change func(*hostops.SessionReport)) {
	k.dev.set(func() { change(k.dev.kept[k.shown().Name]) })
}

func (k *roundLoop) as(r control.Request) {
	k.t.Helper()
	r.ID, r.Key = k.in.ID, control.Secret()
	if _, err := k.c.Service.Execute(control.Actor{Name: k.attempt, Role: "worker", Attempt: k.attempt}, r); err != nil {
		k.t.Fatal(r.Op, err)
	}
}

func (k *roundLoop) saved() {
	k.t.Helper()
	k.as(control.Request{Op: control.OpRoundSaved, Round: &control.RoundRequest{Unchanged: true}})
}

// typed are the lines typed since the last call.
func (k *roundLoop) typedNow() []string {
	var out []string
	k.dev.set(func() {
		for _, r := range k.dev.typed {
			if len(r.Text) > 500 || strings.ContainsAny(r.Text, "\n\x1b") {
				k.t.Errorf("no window takes %q", r.Text)
			}
			out = append(out, r.Text)
		}
		k.dev.typed = nil
	})
	return out
}

func (k *roundLoop) wantTyped(what string, want ...string) {
	k.t.Helper()
	k.pass()
	got := k.typedNow()
	if len(got) != len(want) {
		k.t.Fatalf("%s: typed %q, want %q", what, got, want)
	}
	for i := range want {
		if !strings.Contains(got[i], want[i]) {
			k.t.Errorf("%s: typed %q, want %q", what, got[i], want[i])
		}
	}
}

func TestAQuietSessionSavesIsClearedMovesAndIsPointed(t *testing.T) {
	t.Parallel()
	k := newRoundLoop(t)
	k.report(func(r *hostops.SessionReport) { r.State = session.StateWorking })
	k.wantTyped("busy")
	k.report(func(r *hostops.SessionReport) { r.State = session.StateWaiting })
	k.dev.set(func() { k.dev.unsent = true })
	k.wantTyped("unsent text")
	if r := k.round(); r.Started() {
		t.Fatalf("nothing was typed, yet %+v", r)
	}
	k.dev.set(func() { k.dev.unsent = false })
	k.wantTyped("due", "engine initiative saved "+k.in.ID)
	k.do(control.Request{Op: "say", Body: "How is it going?"})
	k.wantTyped("a comment waits, and nothing is asked twice")
	k.report(func(r *hostops.SessionReport) { r.State = session.StateWorking })
	k.saved()
	k.wantTyped("saved, but not idle")
	k.report(func(r *hostops.SessionReport) { r.State = session.StateWaiting })
	k.wantTyped("saved", "/clear")
	k.wantTyped("before the new conversation")
	if len(k.dev.moved) != 0 {
		t.Fatal("moved before the conversation was cleared")
	}
	k.report(func(r *hostops.SessionReport) { r.Conversation = "c-new" })
	k.wantTyped("cleared", "round 1 of "+k.in.ID+" is due, the next step (--kind next). Ended: ")
	if v := k.shown(); v.Attempt != k.attempt || len(k.dev.opened) != 1 || len(k.dev.closed) != 0 {
		t.Errorf("another window or attempt: %+v", v)
	}
	if len(k.dev.moved) != 1 || k.dev.moved[0] != (hostops.MoveSessionRequest{Name: k.shown().Name}) {
		t.Fatalf("moved %+v", k.dev.moved)
	}
	k.wantTyped("pointed", "left a comment") // the comment it held
	if r := k.round(); r.Step != control.RoundBegun || r.Points != 1 || r.Note != "" {
		t.Errorf("the round: %+v", r)
	}

	k.end()
	k.wantTyped("another plan ended", "Ended: ")
	k.wantTyped("once")
}

// A harness that cannot clear compacts.
func TestAHarnessThatCannotClearCompacts(t *testing.T) {
	t.Parallel()
	k := newRoundLoop(t)
	k.Clear = func(string) string { return "" }
	k.wantTyped("due", "is about to be compacted")
	k.saved()
	k.wantTyped("saved", "/compact")
	k.wantTyped("before the compaction begins")
	began := k.now
	k.report(func(r *hostops.SessionReport) { r.Compaction = &hostops.Compaction{Began: began, Running: true} })
	k.wantTyped("compacting")
	if len(k.dev.moved) != 0 {
		t.Fatal("moved before the compaction ended")
	}
	k.report(func(r *hostops.SessionReport) {
		r.Compaction = &hostops.Compaction{Began: began, Completed: true, Ended: began}
	})
	k.wantTyped("compacted", "round 1 of "+k.in.ID+" is due")
}

func TestAnOperatorWhoTalksIsOnlyTold(t *testing.T) {
	t.Parallel()
	k := newRoundLoop(t)
	k.as(control.Request{Op: "pane-input", Body: "What about the cache?"})
	k.wantTyped("talking", "The operator is here")
	k.wantTyped("told")
	if r := k.round(); r.Step != control.RoundBegun || len(k.dev.moved) != 0 || len(k.dev.closed) != 0 {
		t.Errorf("more was done: %+v, moved %v, closed %v", r, k.dev.moved, k.dev.closed)
	}
}

func TestAnUpgradedEngineRestartsTheWindowOnItsConversation(t *testing.T) {
	t.Parallel()
	k := newRoundLoop(t)
	for _, stage := range []string{control.UpgradeStart, control.UpgradeEnd} {
		if _, err := k.c.Service.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: "upgrade", State: stage, Key: control.Secret()}); err != nil {
			t.Fatal(err)
		}
	}
	k.now = k.now.Add(time.Minute)
	k.wantTyped("due", "engine initiative saved")
	k.saved()
	k.now = k.now.Add(time.Minute)
	k.dev.set(func() { k.dev.stuck = errors.New("no network") })
	k.pass()
	if len(k.dev.closed) != 1 || k.dev.closed[0].RemoveWorktree {
		t.Fatalf("closed %+v", k.dev.closed)
	}
	k.now = k.now.Add(time.Minute)
	k.wantTyped("restarted", "/clear")
	k.report(func(r *hostops.SessionReport) { r.Conversation = "c-new" })
	k.wantTyped("cleared, but the worktree cannot move")
	if len(k.dev.opened) != 2 || !k.dev.opened[1].Resume || k.dev.opened[1].Attempt != k.attempt || k.shown().Attempt != k.attempt {
		t.Fatalf("opened %+v", k.dev.opened)
	}
	k.now = k.now.Add(20 * time.Minute)
	k.wantTyped("it goes on without", "Note: the worktree could not be moved")
	k.wantTold("a restart")
}

// A window that ends while the session prepares is opened again, and the
// session, which has stopped, is pointed to the round once more.
func TestAResumedSessionIsPointedToItsRoundAgain(t *testing.T) {
	t.Parallel()
	k := newRoundLoop(t)
	k.as(control.Request{Op: "pane-input", Body: "What about the cache?"})
	k.wantTyped("talking", "round 1 of")
	k.kill(k.dev, time.Hour)
	k.pass()
	k.wantTyped("opened again", "round 1 of")
	k.wantTyped("once")
	if r := k.round(); r.Points != 2 || k.shown().Attempt != k.attempt {
		t.Errorf("the round: %+v", r)
	}
}

// Nothing is done to a window that holds what the operator is writing.
func TestADraftHoldsUpTheRound(t *testing.T) {
	t.Parallel()
	k := newRoundLoop(t)
	for _, stage := range []string{control.UpgradeStart, control.UpgradeEnd} {
		if _, err := k.c.Service.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: "upgrade", State: stage, Key: control.Secret()}); err != nil {
			t.Fatal(err)
		}
	}
	k.now = k.now.Add(time.Minute)
	k.wantTyped("due", "engine initiative saved")
	k.saved()
	k.report(func(r *hostops.SessionReport) { r.Unsent = true })
	k.wantTyped("a draft")
	if len(k.dev.closed) != 0 {
		t.Fatalf("closed over a draft: %+v", k.dev.closed)
	}
	k.report(func(r *hostops.SessionReport) { r.Unsent = false })
	k.pass()
	if len(k.dev.closed) != 1 {
		t.Errorf("closed %+v", k.dev.closed)
	}
}

func TestAWorktreeWithChangesStaysAndIsNamed(t *testing.T) {
	t.Parallel()
	k := newRoundLoop(t)
	k.dev.set(func() { k.dev.stuck = &hostops.RefusedError{Reason: "the worktree holds changes: a.go"} })
	k.wantTyped("due", "engine initiative saved")
	k.now = k.now.Add(31 * time.Minute) // it never says that it saved
	k.wantTyped("pointed, not cleared", "Note: nothing was cleared")
	if r := k.round(); !strings.Contains(r.Note, "nothing was cleared") || !strings.Contains(r.Note, "holds changes") {
		t.Errorf("the note: %q", r.Note)
	}
}

func TestAChangedHostAppliesAtTheNextRound(t *testing.T) {
	t.Parallel()
	k := newRoundLoop(t)
	in := k.in
	execute(t, k.c.Service, control.Request{Op: "edit", ID: in.ID, Set: []string{"host"}, Version: in.Version, Item: control.Item{Host: "mac"}})
	k.wantTyped("due", "engine initiative saved")
	k.saved()
	k.pass()
	v := k.shown()
	if v.Attempt == k.attempt || v.Host != "mac" || len(k.mac.opened) != 1 || k.mac.opened[0].Resume {
		t.Fatalf("on %s, opened %+v", v.Host, k.mac.opened)
	}
	k.pass()
	k.mac.set(func() {
		if n := len(k.mac.typed); n != 1 || !strings.Contains(k.mac.typed[0].Text, "is due") {
			t.Errorf("typed there: %+v", k.mac.typed)
		}
	})
}

func TestAPromptWhileItPreparesIsRecorded(t *testing.T) {
	t.Parallel()
	k := newRoundLoop(t)
	k.wantTyped("due", "engine initiative saved")
	k.report(func(r *hostops.SessionReport) { r.WaitingFor = "permission to run a command" })
	k.pass()
	if r := k.round(); r.Prompt != "permission to run a command" || r.Address != "https://apps.example/"+k.attempt {
		t.Errorf("the prompt: %+v", r)
	}
	k.report(func(r *hostops.SessionReport) { r.WaitingFor, r.Dialog = "", true })
	k.pass()
	k.report(func(r *hostops.SessionReport) { r.Dialog = false })
	k.pass()
	if r := k.round(); r.Prompt != "" {
		t.Errorf("answered: %+v", r)
	}
}

// The longest line a round gives still fits what a host types.
func TestTheLongestPointerFits(t *testing.T) {
	t.Parallel()
	w := control.SessionWork{Item: control.Item{ID: "n12345"}, Round: control.Round{Number: 100, Kind: control.RoundReview, Note: "nothing was cleared: it did not say that it had saved"}}
	for range 30 {
		w.Round.Plans = append(w.Round.Plans, "p12345")
	}
	restart := w
	restart.Round = control.Round{Kind: control.RoundOfRestart, Note: "the conversation could not be cleared; the worktree could not be moved to the default branch"}
	restart.Kept.Restart = &restart.Round
	for _, line := range []string{roundLine(w, "the worktree could not be moved to the default branch", true), saveLine(w, true), saveLine(w, false), saveLine(restart, false), restartLine(restart, "")} {
		if len(line) > 500 {
			t.Errorf("%d bytes: %q", len(line), line)
		}
	}
}
