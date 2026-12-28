package controlrun

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
)

// starting reports whether engine is between a round's first step and the
// pointer to it: a comment waits then, so that it wakes no session that is
// about to be cleared.
func starting(r control.Round) bool {
	return r.Number > 0 && r.Open() && r.Started() && r.Step != control.RoundBegun
}

// seeRound records what the window of w's session shows that concerns its
// round.
func (l *Sessions) seeRound(w control.SessionWork, report hostops.SessionReport) {
	r := w.Round
	if r.Number == 0 || !r.CalledOff.IsZero() || !r.Cleared.IsZero() {
		return
	}
	waits := report.WaitingFor
	if waits == "" && report.Dialog {
		waits = "an answer in its window"
	}
	prepares := r.Open() && r.Started()
	if report.Address != "" && report.Address != r.Address || prepares && (waits == "") != (r.Prompt == "") {
		l.logged(l.Service.RoundSeen(w.Attempt.ID, report.Address, waits))
	}
}

// round goes on with the restart of w's session, or else with the round of
// its initiative that is due or starting, as DecideRound says. It reports what
// keep does.
func (l *Sessions) round(keeper remote.SessionKeeper, w control.SessionWork, report hostops.SessionReport) bool {
	number := fmt.Sprint(w.Round.Number)
	if w.Kept.Restart != nil {
		w.Round = *w.Kept.Restart
		number = fmt.Sprintf("restart-%d", w.Round.Due.UnixNano())
	}
	r := w.Round
	if number == "0" || !r.Open() {
		return false
	}
	known := reconcile.Round{Now: l.now(), Round: r, Attempt: w.Attempt.ID, Began: lastOf(w.Attempt.Started, w.Kept.Fresh), Spoke: w.Attempt.OperatorSpoke,
		Opened: w.Kept.OpenedAt, Upgraded: w.Upgraded, Rehosts: w.Kept.Source == nil && w.Host != w.Attempt.Host, Idle: idle(report) && !report.Unsent}
	clears, compact := l.Clear(w.Attempt.Harness), l.Compact(w.Attempt.Harness)
	known.Conversation, known.Clears, known.Compacts = report.Conversation, clears != "", compact != ""
	if report.Compaction != nil {
		known.Compaction = report.Compaction.Began
	}
	do, note := reconcile.DecideRound(known)
	key := func(what string) string {
		return fmt.Sprintf("round/%s/%s/%s/%s", r.Initiative, number, what, w.Attempt.ID)
	}
	switch do {
	case reconcile.RoundClear, reconcile.RoundCompact, reconcile.RoundRestart, reconcile.RoundRehost:
		if l.moved(w) {
			return false // the next pass decides again
		}
	}
	switch do {
	case reconcile.RoundAskSave:
		// It is asked again when the operator spoke since it saved.
		if l.typed(keeper, w, key(fmt.Sprintf("save-%d", r.StepAt.Unix())), saveLine(w, known.Clears)) {
			l.step(w, control.RoundSaving, func(r *control.Round) { r.Conversation = known.Conversation })
		}
	case reconcile.RoundClear:
		if l.typed(keeper, w, key("clear"), clears) {
			l.step(w, control.RoundClearing, func(r *control.Round) { r.Conversation = known.Conversation })
		}
	case reconcile.RoundGiveUp:
		l.logged(l.Service.RestartUnsaved(w.Attempt.ID))
	case reconcile.RoundCompact:
		if l.typed(keeper, w, key("compact"), compact) {
			l.step(w, control.RoundCompacting, func(r *control.Round) { r.Compaction = known.Compaction })
		}
	case reconcile.RoundRestart:
		return l.restart(keeper, w)
	case reconcile.RoundRehost:
		l.logged(l.Service.ReplaceSession(w.Attempt.ID, fmt.Sprintf("moved from %s to %s", w.Attempt.Host, w.Host), false, nil))
		return true
	case reconcile.RoundMove:
		return l.move(keeper, w, note)
	case reconcile.RoundPoint:
		// Each pointer is another line: what it says has changed.
		line := roundLine(w, note, known.Now.Sub(known.Spoke) < reconcile.RoundQuiet)
		if w.Kept.Restart != nil {
			line = restartLine(w, note)
		}
		if l.typed(keeper, w, key(fmt.Sprintf("point-%d", r.Points)), line) {
			l.step(w, control.RoundBegun, noting(note))
		}
	}
	return false
}

// moved reports whether the operator spoke in w's session, or its round went
// on, since w was read: the hosts' other sessions, handled before it, take
// their time. What costs the conversation is done only on what holds now.
func (l *Sessions) moved(w control.SessionWork) bool {
	work, err := l.work()
	if err != nil {
		l.logged(err)
		return true
	}
	i := slices.IndexFunc(work, func(now control.SessionWork) bool { return now.Attempt.ID == w.Attempt.ID })
	if i < 0 {
		return true
	}
	now, r := work[i], work[i].Round
	if (now.Kept.Restart != nil) != (w.Kept.Restart != nil) {
		return true
	}
	if now.Kept.Restart != nil {
		r = *now.Kept.Restart
	}
	return !now.Attempt.OperatorSpoke.Equal(w.Attempt.OperatorSpoke) || r.Number != w.Round.Number || r.Step != w.Round.Step ||
		!r.Saved.Equal(w.Round.Saved) || r.Again != w.Round.Again || r.Spoken != w.Round.Spoken || r.Open() != w.Round.Open()
}

// step records that step of w's round was done.
func (l *Sessions) step(w control.SessionWork, step string, change func(*control.Round)) bool {
	err := l.Service.RoundStep(w.Attempt.ID, w.Round, step, change)
	l.logged(err)
	return err == nil
}

// noting keeps note, if any, on the round.
func noting(note string) func(*control.Round) {
	return func(r *control.Round) { r.Note = joined(r.Note, note) }
}

// joined is note after kept, once, either of which may be empty.
func joined(kept, note string) string {
	switch {
	case kept == "" || kept == note:
		return note
	case note == "":
		return kept
	}
	return kept + "; " + note
}

// restart closes the window of w's session, which the next pass opens again
// on the same conversation. A close that failed is asked for again.
func (l *Sessions) restart(keeper remote.SessionKeeper, w control.SessionWork) bool {
	if w.Round.Step != control.RoundRestarting && !l.step(w, control.RoundRestarting, nil) {
		return false
	}
	if _, err := keeper.CloseSession(hostops.CloseSessionRequest{Name: w.Kept.Name, Request: w.Kept.Request}); err != nil {
		l.log("sessions: close the window of %s to open it again: %v", w.Item.ID, err)
		return false
	}
	return true
}

// move brings the worktree of w's session to the default branch. One that
// holds changes stays as it is, which the pointer tells; another failure is
// tried again, until DecideRound goes on without it. It reports whether the
// pointer is next.
func (l *Sessions) move(keeper remote.SessionKeeper, w control.SessionWork, note string) bool {
	if (w.Round.Step != control.RoundMoving || w.Round.Attempt != w.Attempt.ID) && !l.step(w, control.RoundMoving, noting(note)) {
		return false
	}
	_, err := keeper.MoveSession(hostops.MoveSessionRequest{Name: w.Kept.Name})
	var refused *hostops.RefusedError
	switch {
	case errors.As(err, &refused):
		l.log("sessions: the worktree of %s stays: %v", w.Item.ID, err)
		return l.step(w, control.RoundPointing, noting("the worktree holds changes, and stays where it was"))
	case err != nil:
		l.log("sessions: move the worktree of %s: %v", w.Item.ID, err)
		return false
	}
	return l.step(w, control.RoundPointing, nil)
}

func lastOf(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// saveLine asks w's session to save before its conversation is cleared, or
// compacted where the harness cannot clear.
func saveLine(w control.SessionWork, clears bool) string {
	id, why, end := w.Item.ID, "a round of "+w.Item.ID+" is due", "the round follows"
	if w.Kept.Restart != nil {
		why, end = "the operator wants a new conversation for "+id, "the new one starts from the brief"
	}
	what := "cleared"
	if !clears {
		what = "compacted"
	}
	return fmt.Sprintf("Engine: %s, and this conversation is about to be %s. Save what only it holds: to the brief (engine initiative brief %s --file <path> --version <n>) and your documents. "+
		"Then run engine initiative saved %s, with --unchanged if the brief needed nothing, and end your turn: %s.", why, what, id, id, end)
}

// restartLine tells the new conversation of w's session what it is. note is
// what engine could not do for it.
func restartLine(w control.SessionWork, note string) string {
	id := w.Item.ID
	line := fmt.Sprintf("Engine: the operator wants the session of %s to start again from the brief, in a new conversation. Use the engine skill's initiative %s mode, starting with engine initiative load %s.", id, id, id)
	if note = joined(w.Round.Note, note); note != "" {
		line += " Note: " + note + "."
	}
	return line
}

// maxPlansNamed bounds the ended plans the pointer to a round names.
const maxPlansNamed = 5

// roundLine points w's session to its round. note is what engine could not do
// for it, and here is set while the operator is talking to the session.
func roundLine(w control.SessionWork, note string, here bool) string {
	r := w.Round
	what := "the next step"
	if r.Kind == control.RoundReview {
		what = "a re-evaluation"
	}
	text := []string{fmt.Sprintf("Engine: round %d of %s is due, %s (--kind %s).", r.Number, w.Item.ID, what, r.Kind)}
	if n := len(r.Plans); n > maxPlansNamed {
		text = append(text, fmt.Sprintf("Ended: %s and %d more.", strings.Join(r.Plans[:maxPlansNamed], ", "), n-maxPlansNamed))
	} else if n > 0 {
		text = append(text, fmt.Sprintf("Ended: %s.", strings.Join(r.Plans, ", ")))
	}
	if note = joined(r.Note, note); note != "" {
		text = append(text, "Note: "+note+".")
	}
	if here {
		text = append(text, "The operator is here: tell them, and let them say when.")
	}
	return strings.Join(append(text, fmt.Sprintf("Use the engine skill's initiative %s mode: load it with engine initiative load %s, then prepare the round as the rounds reference says.", w.Item.ID, w.Item.ID)), " ")
}
