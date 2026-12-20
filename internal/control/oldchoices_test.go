package control

import (
	"context"
	"strings"
	"testing"
	"time"
)

// asOldQuestion rewrites stored question q's choices to choices, as a
// question asked before the choices shortened stored them.
func asOldQuestion(t *testing.T, s Service, q int, choices ...string) {
	t.Helper()
	err := s.Store.Write(context.Background(), func(tx *Tx) error {
		u, _ := tx.Update(q)
		u.Choices = choices
		tx.PutUpdate(u)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// An unreachable host's question asked with the old texts, answered after
// the change, runs what each answer ran before.
func TestAnOldUnreachableQuestionAnsweredNowActsAsBefore(t *testing.T) {
	t.Parallel()
	old := []string{"Wait, and resume when it returns", "Move its tasks to other hosts", "Stop its tasks"}
	for answer, check := range map[string]func(*testing.T, records, []Item){old[0]: waited, old[1]: moved, old[2]: stopped} {
		t.Run(answer, func(t *testing.T) {
			s, tasks := onHosts(t)
			unreachableFor(t, &s, stretch, UnreachableAsk)
			q := fleetQuestions(mustSnapshot(t, s))[0]
			asOldQuestion(t, s, q.ID, old...)
			call(t, s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: answer})
			unreachableFor(t, &s, stretch.Add(UnreachableAsk+time.Minute), time.Minute)
			check(t, mustSnapshot(t, s), tasks)
		})
	}
}

// A limit question asked with the old built move, answered after the
// change, still moves; its old wait still waits.
func TestAnOldLimitQuestionAnsweredNowActsAsBefore(t *testing.T) {
	t.Parallel()
	old := []string{"Wait for the reset", "Move to claude on spare"}
	for answer, check := range map[string]func(*testing.T, records, []Item){old[0]: waited, old[1]: movedOne} {
		t.Run(answer, func(t *testing.T) {
			s, tasks := onClaude(t)
			read := one(tasks[0].ID, true)
			sawLimits(t, s, read)
			q := fleetQuestions(mustSnapshot(t, s))[0]
			asOldQuestion(t, s, q.ID, old...)
			call(t, s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: answer})
			sawLimits(t, s, read)
			check(t, mustSnapshot(t, s), tasks)
		})
	}
}

// A refused-launch question asked with the old wait, answered after the
// change, runs nothing; its stop still stops.
func TestAnOldRefusedQuestionAnsweredNowActsAsBefore(t *testing.T) {
	t.Parallel()
	for _, stop := range []bool{false, true} {
		s, tasks, now := refusing(t)
		t1 := tasks[0].ID
		sawRefusals(t, s, refusedOn(t1))
		readTo(t, s, now, RefusedAskAfter, refusedOn(t1))
		q := fleetQuestions(mustSnapshot(t, *s))[0]
		old := []string{"Wait for the host to be fixed", "Stop " + t1}
		asOldQuestion(t, *s, q.ID, old...)
		answer := old[0]
		if stop {
			answer = old[1]
		}
		call(t, *s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: answer})
		sawRefusals(t, s, refusedOn(t1))
		if held := mustSnapshot(t, *s).Items[t1].Held; held != stop {
			t.Errorf("answered %q: held %v", answer, held)
		}
	}
}

// Every choice the coordinator asks fits ChoiceRunes, built ones too, for
// any host or harness name.
func TestEveryCoordinatorChoiceFits(t *testing.T) {
	t.Parallel()
	s := service(t)
	long := strings.Repeat("h", 40)
	var choices [][]string
	err := s.Store.Write(context.Background(), func(tx *Tx) error {
		one := s.askLimit(tx, LimitRead{Host: long, Harness: long, Tasks: []string{"t123456"}, Room: true, MoveHost: long, MoveHarness: long})
		several := s.askLimit(tx, LimitRead{Host: long, Harness: long, Tasks: []string{"t123456", "t123457"}, Room: true})
		refusedOne := s.askAboutRefused(tx, long, long, missingBinary, []string{"t123456"})
		refusedMany := s.askAboutRefused(tx, long, long, missingBinary, []string{"t123456", "t123457"})
		for _, q := range []int{one.Question, several.Question, refusedOne, refusedMany} {
			choices = append(choices, tx.update(q).Choices)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	choices = append(choices, []string{ChoiceWait, ChoiceMove, ChoiceStop})
	for _, set := range choices {
		if len(set) < 2 {
			t.Fatalf("a question without its choices: %q", set)
		}
		for _, c := range set {
			if err := validChoice(c); err != nil {
				t.Errorf("choice %q %v", c, err)
			}
		}
	}
}

func TestChoiceRunesIsAPhoneButton(t *testing.T) {
	t.Parallel()
	if err := validChoice(strings.Repeat("é", 28)); err != nil {
		t.Errorf("28 characters refused: %v", err)
	}
	if err := validChoice(strings.Repeat("é", 29)); err == nil || !strings.Contains(err.Error(), "has 29 characters; the limit is 28") {
		t.Errorf("29 characters: %v", err)
	}
}
