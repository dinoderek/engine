package control

import (
	"strings"
	"testing"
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
