package control

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
	"time"
)

// shuttle is a task whose sessions move it between devbox and mac, on a
// clock that each step advances.
type shuttle struct {
	t    *testing.T
	s    Service
	task Item
	now  time.Time
}

func newShuttle(t *testing.T) (*shuttle, Actor) {
	t.Helper()
	s, _, task, worker := selfMovable(t)
	h := &shuttle{t: t, s: s, task: task, now: s.now()}
	h.s.Now = func() time.Time { h.now = h.now.Add(time.Second); return h.now }
	return h, worker
}

func (h *shuttle) start(host string) Actor {
	h.t.Helper()
	out := call(h.t, h.s, op, Request{Op: "claim", ID: h.task.ID, Body: host, State: "claude"})
	launched(h.t, h.s, out.Attempt.ID)
	editAttempt(h.t, h.s.Store, out.Attempt.ID, func(at *Attempt) { at.Branch, at.RunID = "engine/"+h.task.ID, "run-"+at.ID })
	return Actor{Name: out.Attempt.ID, Role: "worker", Attempt: out.Attempt.ID}
}

func (h *shuttle) says(text string) {
	h.t.Helper()
	call(h.t, h.s, op, Request{Op: "say", ID: h.task.ID, Body: text})
}

func (h *shuttle) refused(a Actor, host, want string) {
	h.t.Helper()
	_, err := h.s.Execute(a, withKey(moveSelf(h.task.ID, host)))
	if text := problemText(h.t, err, 409); !strings.Contains(text, want) || !strings.Contains(text, "ask the operator") || !strings.Contains(text, "try again shortly") {
		h.t.Fatalf("the move to %s: %q, want %q", host, text, want)
	}
}

// Two hosts never pass a task back and forth: a move back to one it
// ran on needs the operator's word, given after it left and lately. The word that asked for the first move does not count.
func TestASessionMovesBackOnlyAfterTheOperatorsLaterWord(t *testing.T) {
	t.Parallel()
	h, first := newShuttle(t)
	h.says("Move to the Mac")
	call(t, h.s, first, moveSelf(h.task.ID, "mac"))
	second := h.start("mac")
	const back = "ran on host devbox before"
	h.refused(second, "devbox", back)
	h.says("Go back to devbox")
	h.now = h.now.Add(askedWithin)
	h.refused(second, "devbox", back)
	h.says("Go back to devbox")
	call(t, h.s, second, moveSelf(h.task.ID, "devbox"))
	h.refused(h.start("devbox"), "mac", "ran on host mac before")
}

// A move back is barred however the task came back: moved by recovery, or
// placed again after a death or a loss that no move records.
func TestASessionMovesBackOnNoOtherReturnLeg(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(h *shuttle, on Attempt){
		"recovery's move": func(h *shuttle, on Attempt) {
			call(h.t, h.s, coordinator, Request{Op: "recovery-move", ID: h.task.ID, Key: Secret(), Transition: &Transition{Attempt: on.ID, Run: on.RunID}})
		},
		"a death": func(h *shuttle, on Attempt) {
			editAttempt(h.t, h.s.Store, on.ID, func(at *Attempt) { at.State, at.Reason, at.Ended = "ended", EndVanished, h.s.now() })
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, first := newShuttle(t)
			call(t, h.s, first, moveSelf(h.task.ID, "mac"))
			h.says("Good, the Mac it is") // before it started there: no word on going back
			second := h.start("mac")
			h.refused(second, "devbox", "ran on host devbox before")
			on := second.Attempt
			h.says("Do try the Mac") // before it left: likewise
			end(h, mustSnapshot(t, h.s).Attempts[on])
			third := h.start("devbox")
			h.refused(third, "mac", "ran on host mac before")
			h.says("Try the Mac again")
			call(t, h.s, third, moveSelf(h.task.ID, "mac"))
		})
	}
}

// A dispatch that opened no window on a host is no run there.
func TestASessionMovesWhereItsTaskNeverStarted(t *testing.T) {
	t.Parallel()
	h, first := newShuttle(t)
	call(t, h.s, first, moveSelf(h.task.ID, "mac"))
	on := h.start("mac").Attempt
	editAttempt(t, h.s.Store, on, func(at *Attempt) {
		at.State, at.Reason, at.Ended, at.Window = "ended", EndVanished, h.s.now(), ""
	})
	call(t, h.s, h.start("devbox"), moveSelf(h.task.ID, "mac"))
}

// The operator's move off a host, naming another or none, still counts once a
// session, on their word, moved the task on to a third: that word does not
// also send it back. So does one recorded before its time was.
func TestASessionDoesNotReturnWhereTheOperatorMovedTheTaskFrom(t *testing.T) {
	t.Parallel()
	for name, r := range map[string]Request{
		"to a host":     {Op: "task-move", Move: &MoveRequest{Host: "mac"}},
		"to any other":  {Op: "task-move", Move: &MoveRequest{}},
		"with its host": {Op: "host-move", ID: "devbox", Move: &MoveRequest{}},
		"before times":  {Op: "task-move", Body: "old", Move: &MoveRequest{Host: "mac"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, first := newShuttle(t)
			fleet := h.s.Hosts()
			fleet.Hosts = append(slices.Clone(fleet.Hosts), HostRow{Name: "third", Harnesses: []string{"claude"}})
			h.s.Hosts = func() HostStatus { return fleet }
			if r.ID == "" {
				r.ID = h.task.ID
			}
			call(t, h.s, op, r)
			if r.Body == "old" {
				editAttempt(t, h.s.Store, first.Attempt, func(at *Attempt) { at.OperatorMove = time.Time{} })
			}
			edit(t, h.s.Store, func(tx *Tx) { tx.PutHost("devbox", HostRecord{}) }) // moving a host's tasks pauses it
			second := h.start("mac")
			h.refused(second, "devbox", "the operator moved "+h.task.ID)
			h.refused(second, "third", "the operator moved "+h.task.ID)
			h.says("The third host will do")
			call(t, h.s, second, moveSelf(h.task.ID, "third"))
			h.refused(h.start("third"), "devbox", "ran on host devbox before")
		})
	}
}

// An answer to another task's question on the plan is no word on this task's
// move; one on the plan itself, or to its own question, is.
func TestAnAnswerToAnotherTaskDoesNotLetASessionMoveBack(t *testing.T) {
	t.Parallel()
	h, first := newShuttle(t)
	_, sibling := working(t, h.s, newTask(t, h.s, h.task.Repo, h.task.Plan))
	call(t, h.s, first, moveSelf(h.task.ID, "mac"))
	second := h.start("mac")
	ask := func(a Actor) {
		q := call(t, h.s, a, Request{Op: "ask", ID: h.task.Plan, Body: "Blue or red?"}).Updates[0]
		call(t, h.s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: "Red"})
	}
	ask(sibling)
	h.refused(second, "devbox", "ran on host devbox before")
	ask(second)
	call(t, h.s, second, moveSelf(h.task.ID, "devbox"))
}

// Text typed in the session's pane is the operator's word only when its
// prompt hook vouched for it: the session's credential can post any other.
func TestOnlyVouchedPaneTextLetsASessionMoveBack(t *testing.T) {
	t.Parallel()
	h, first := newShuttle(t)
	call(t, h.s, first, moveSelf(h.task.ID, "mac"))
	second := h.start("mac")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	editAttempt(t, h.s.Store, second.Attempt, func(at *Attempt) { at.PaneKey = hex.EncodeToString(pub) })
	call(t, h.s, second, Request{Op: "pane-input", Key: Secret(), Body: "Go back to devbox"})
	call(t, h.s, second, vouched(priv, second.Attempt, "/compact", time.Time{}))
	h.refused(second, "devbox", "ran on host devbox before")
	call(t, h.s, second, vouched(priv, second.Attempt, "Go back to devbox", time.Time{}))
	call(t, h.s, second, moveSelf(h.task.ID, "devbox"))
}

// The operator's word is as old as when they typed it: neither a prompt
// recorded late nor an answer the session records from old words renews it.
func TestOldWordsRecordedNowDoNotLetASessionMoveBack(t *testing.T) {
	t.Parallel()
	h, first := newShuttle(t)
	call(t, h.s, first, moveSelf(h.task.ID, "mac"))
	second := h.start("mac")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	editAttempt(t, h.s.Store, second.Attempt, func(at *Attempt) { at.PaneKey = hex.EncodeToString(pub) })
	q := call(t, h.s, second, Request{Op: "ask", ID: h.task.ID, Body: "Which colour?"}).Updates[0]
	typed := h.s.now()
	call(t, h.s, second, vouched(priv, second.Attempt, "Blue is fine by me", typed))
	h.now = h.now.Add(2 * askedWithin)
	call(t, h.s, second, Request{Op: "answered", ReplyTo: q.ID, Body: "Blue", Quote: "Blue is fine"})
	h.refused(second, "devbox", "ran on host devbox before")
	call(t, h.s, second, vouched(priv, second.Attempt, "Go back to devbox", typed))
	h.refused(second, "devbox", "ran on host devbox before")
	call(t, h.s, second, vouched(priv, second.Attempt, "Go back to devbox now", h.s.now()))
	call(t, h.s, second, moveSelf(h.task.ID, "devbox"))
}

// A word given after the operator's move sends the task on to a new host,
// though the task had not started where they moved it.
func TestASessionMovesOnFromTheOperatorsMoveOnTheirWord(t *testing.T) {
	t.Parallel()
	h, _ := newShuttle(t)
	fleet := h.s.Hosts()
	fleet.Hosts = append(slices.Clone(fleet.Hosts), HostRow{Name: "third", Harnesses: []string{"claude"}})
	h.s.Hosts = func() HostStatus { return fleet }
	call(t, h.s, op, Request{Op: "task-move", ID: h.task.ID, Move: &MoveRequest{Host: "mac"}})
	h.says("If the Mac lacks it, go on to the third")
	second := h.start("mac")
	h.refused(second, "devbox", "the operator moved "+h.task.ID)
	call(t, h.s, second, moveSelf(h.task.ID, "third"))
}

// A session never undoes the operator's own move unasked, whether it came
// before the session's move was dispatched or after.
func TestASessionDoesNotUndoTheOperatorsMove(t *testing.T) {
	t.Parallel()
	for name, dispatched := range map[string]bool{"before its dispatch": false, "after it": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, worker := newShuttle(t)
			h.says("Move to the Mac")
			call(t, h.s, worker, moveSelf(h.task.ID, "mac"))
			if dispatched {
				h.start("mac")
			}
			over := call(t, h.s, op, Request{Op: "task-move", ID: h.task.ID, Body: "Stay on devbox", Move: &MoveRequest{Host: "devbox"}})
			if over.Attempt.SelfMoved() || over.Attempt.MoveHost != "devbox" {
				t.Fatalf("the operator's move over the session's: %+v", over.Attempt)
			}
			if u := over.Updates[0]; !strings.Contains(u.Body, "the operator moved the task") || !strings.HasSuffix(u.Body, ". Why: Stay on devbox") {
				t.Errorf("its update: %q", u.Body)
			}
			again := h.start("devbox")
			h.refused(again, "mac", "the operator moved "+h.task.ID)
			h.says("The Mac is fine after all")
			call(t, h.s, again, moveSelf(h.task.ID, "mac"))
		})
	}
}
