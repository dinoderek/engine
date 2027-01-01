package telegram

import (
	"strings"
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

// A question its task's stop withdrew settles its alert as withdrawn, by
// itself or on a late tap, never as answered.
func TestAWithdrawnQuestionSettlesItsAlertAsWithdrawn(t *testing.T) {
	for _, byTap := range []bool{false, true} {
		l, f, plan := testLoop(t)
		q := ask(t, l, plan)
		pass(t, l, instant)
		if err := l.Service.Store.Write(t.Context(), func(tx *control.Tx) error {
			tx.AppendUpdate(control.Actor{Name: "coordinator", Role: "coordinator"}, control.Request{ID: q.Item, ReplyTo: q.ID}, "resolved",
				control.ResolutionWithdrawn+"\nits own session stopped the task", instant)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if byTap {
			tap(t, l, callback(q, 11, 99, "late"))
		} else {
			pass(t, l, instant)
		}
		if text := f.calls["editMessageText"][0]["text"].(string); !strings.Contains(text, "Withdrawn: its own session stopped the task") || strings.Contains(text, "nswered") {
			t.Errorf("by tap %v: %q", byTap, text)
		}
	}
}

// An assignment's updates end their pages by size too, and an answer after such
// a page is still found.
func TestAnAnswerIsFoundPastAPageThatEndsEarly(t *testing.T) {
	t.Parallel()
	l, _, plan := testLoop(t)
	l.Service.Delegation = true
	repo := command(t, l.Service, control.Request{Op: "get", ID: plan}).Item.Repo
	as := *command(t, l.Service, control.Request{Op: control.OpAssignmentSpawn, Assignment: &control.AssignmentRequest{Role: control.RoleResearch, Objective: "Look", Repo: repo}}).Assignment
	q := ask(t, l, as.ID)
	if err := l.Service.Store.Write(t.Context(), func(tx *control.Tx) error {
		for range 40 {
			tx.AppendUpdate(operator, control.Request{ID: as.ID}, control.OpAssignmentCheckpoint, strings.Repeat("x", control.MaxRepairBody), instant)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	command(t, l.Service, control.Request{Op: "resolve", ReplyTo: q.ID, Body: "yes"})
	if got, err := l.answer(q); err != nil || got != "Answered: yes" {
		t.Fatal(got, err)
	}
}
