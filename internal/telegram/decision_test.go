package telegram

import (
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestDecisionSettlesAlert(t *testing.T) {
	t.Parallel()
	l, _, plan := testLoop(t)
	q := ask(t, l, plan)
	command(t, l.Service, control.Request{Op: "decide", ReplyTo: q.ID, Body: "yes", DecisionWhy: "simple", Undo: "edit"})
	if got, err := l.answer(q); err != nil || got != "Answered: yes" {
		t.Fatal(got, err)
	}
}
