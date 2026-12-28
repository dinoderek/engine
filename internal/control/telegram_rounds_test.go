package control

import (
	"strings"
	"testing"
	"time"
)

// A prompt that waits while the session prepares, and a round that is late,
// call the operator once each has lasted.
func TestAWaitingPromptAndALateRoundCallTheOperator(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	seen := func(waits string) {
		t.Helper()
		if err := c.s.RoundSeen(c.a.Attempt, "https://apps.example/s1", waits); err != nil {
			t.Fatal(err)
		}
	}
	kinds := func() string {
		t.Helper()
		var out []string
		inTx(t, c.s, func(tx *Tx) {
			for _, call := range tx.RoundCalls(*c.now) {
				out = append(out, call.Kind)
			}
		})
		return strings.Join(out, " ")
	}
	seen("permission") // no round
	c.drop(c.plan().ID)
	seen("permission") // it has not started
	c.pass(RoundPrompt)
	if got := kinds(); got != "" {
		t.Errorf("before it starts: %q", got)
	}
	c.step(RoundBegun)
	seen("permission")
	if got := kinds(); got != "" {
		t.Errorf("at once: %q", got)
	}
	c.pass(RoundPrompt)
	seen("permission")
	if got := kinds(); got != RoundAsks {
		t.Errorf("it waits: %q", got)
	}
	seen("")
	c.pass(RoundLate)
	if got, r := kinds(), c.round(); got != RoundIsLate || r.Address != "https://apps.example/s1" {
		t.Errorf("late: %q, %+v", got, r)
	}
}

// An invitation is over when the operator comes, though the next round is due.
func TestTheOperatorEndsAnInvitationBeforeTheNextRoundStarts(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	first := c.plan()
	c.drop(first.ID)
	c.learn(first.ID)
	c.step(RoundBegun)
	call(t, c.s, c.a, readied(c.in.ID, nil))
	c.pass(time.Minute)
	c.drop(c.plan().ID)
	c.say("What now?", *c.now)
	inTx(t, c.s, func(tx *Tx) {
		if r := tx.RoundOf(c.in.ID, 1); r.Cleared.IsZero() {
			t.Errorf("it still stands: %+v", r)
		}
		if r := tx.round(c.in.ID); r.Number != 2 || r.Started() || !r.Open() {
			t.Errorf("the next: %+v", r)
		}
	})
}

// What the operator typed while the session prepared does not end the
// invitation, though it is submitted only once the round is ready.
func TestWordsEnteredBeforeARoundIsReadyLeaveItsInvitation(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	p := c.plan()
	c.drop(p.ID)
	c.learn(p.ID)
	c.step(RoundBegun)
	typed := *c.now
	c.pass(time.Minute)
	call(t, c.s, c.a, readied(c.in.ID, nil))
	c.pass(time.Minute)
	call(t, c.s, c.a, entered(c.key, c.a.Attempt, "Look at the cache too", *c.now, typed))
	if r := c.round(); !r.Cleared.IsZero() {
		t.Errorf("it is over: %+v", r)
	}
	c.say("I am here", *c.now)
	if r := c.round(); r.Cleared.IsZero() {
		t.Errorf("it still stands: %+v", r)
	}
}
