package reconcile

import (
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// What the session loop does next to start a round of one initiative
// (DecideRound), once the window of its session is alive.
const (
	// RoundWait: nothing to do, or not yet.
	RoundWait = "wait"
	// RoundAskSave asks the session to save what matters to the brief.
	RoundAskSave = "save"
	// RoundClear clears its conversation for a new one in the same window,
	// RoundCompact compacts it, where the harness cannot clear, and
	// RoundRestart closes its window, which is resumed on the engine and
	// settings of now.
	RoundClear   = "clear"
	RoundCompact = "compact"
	RoundRestart = "restart"
	// RoundRehost ends the conversation for a new one, on the host set since.
	RoundRehost = "rehost"
	// RoundMove moves the session's worktree to the default branch, and
	// RoundPoint types the pointer to the round.
	RoundMove  = "move"
	RoundPoint = "point"
	// RoundGiveUp ends a restart whose session never saved.
	RoundGiveUp = "give-up"
)

const (
	// RoundQuiet is how long the operator has typed nothing for the session
	// to be cleared or compacted: before that they are talking to it.
	RoundQuiet = time.Hour
	// RoundSaves is how long the session has to save. After it nothing is
	// cleared or compacted, so that nothing is lost, and the round goes on.
	RoundSaves = 30 * time.Minute
	// RoundCompacts is how long a clear or a compaction may take, and
	// RoundMoves how long a worktree that cannot be moved holds up the round.
	RoundCompacts = 15 * time.Minute
	RoundMoves    = 15 * time.Minute
)

// Round is what the session loop knows of a round to start.
type Round struct {
	Now   time.Time
	Round control.Round
	// Attempt is the session's, and Began when its conversation started.
	Attempt string
	Began   time.Time
	// Spoke is when the operator last typed in it.
	Spoke time.Time
	// Opened is when its window last opened, Upgraded whether engine was
	// upgraded since, and Rehosts whether its host was changed since.
	Opened            time.Time
	Upgraded, Rehosts bool
	// Idle is whether its turn is over and nothing is asked in its window.
	Idle bool
	// Conversation is the harness's ID of its conversation, and Clears whether
	// the harness has a command that starts another one in its place.
	Conversation string
	Clears       bool
	// Compacts is whether its harness has a command to compact, and
	// Compaction when its last compaction began: idle, it is over.
	Compacts   bool
	Compaction time.Time
}

// DecideRound says what to do for r's round, and why it goes on without a
// step that it could not take. Everything but a wait needs an idle session.
func DecideRound(r Round) (do, note string) {
	round := r.Round
	begun := round.Step == control.RoundBegun && round.Attempt == r.Attempt
	// A window that was opened again since holds a session that has stopped
	// preparing, and nothing else tells it to go on.
	resumed := begun && r.Opened.After(round.StepAt)
	switch {
	case !r.Idle || begun && !round.Again && !resumed:
		return RoundWait, ""
	case begun || !r.restarts() && r.Now.Sub(r.Spoke) < RoundQuiet:
		// The operator is talking to it, or it knows of the round already.
		return RoundPoint, ""
	case round.Started() && round.Attempt != r.Attempt, !r.Began.Before(round.Due):
		// A conversation no older than the round has nothing to save.
		if round.Step == control.RoundPointing && round.Attempt == r.Attempt {
			return RoundPoint, ""
		}
		return r.move(round.Attempt == r.Attempt)
	}
	switch round.Step {
	case "":
		return RoundAskSave, ""
	case control.RoundSaving:
		return r.saved()
	case control.RoundClearing:
		switch {
		case r.cleared():
			return RoundMove, ""
		case r.since() < RoundCompacts:
			return RoundWait, ""
		}
		return RoundMove, "the conversation could not be cleared"
	case control.RoundCompacting:
		if !r.Compaction.After(round.Compaction) && r.since() < RoundCompacts {
			return RoundWait, ""
		}
		return RoundMove, ""
	case control.RoundRestarting:
		if r.Opened.Before(round.StepAt) {
			return RoundRestart, ""
		}
		return r.lighten()
	case control.RoundMoving:
		return r.move(true)
	}
	return RoundPoint, ""
}

func (r Round) since() time.Duration { return r.Now.Sub(r.Round.StepAt) }

// restarts reports whether r is the operator's ask for a new conversation.
// They may be there, since they wait for it.
func (r Round) restarts() bool { return r.Round.Kind == control.RoundOfRestart }

// unsaved reports whether the operator, who may be there while a conversation
// restarts, said something since it was saved.
func (r Round) unsaved() bool {
	return r.restarts() && !r.Round.Saved.IsZero() && r.Spoke.After(r.Round.Saved)
}

// cleared reports whether another conversation has taken the place of the one
// that was asked to save, whoever cleared it.
func (r Round) cleared() bool {
	return r.Round.Conversation != "" && r.Conversation != "" && r.Conversation != r.Round.Conversation
}

// saved is DecideRound once the session was asked to save.
func (r Round) saved() (do, note string) {
	late := r.since() >= RoundSaves
	switch {
	case r.cleared():
		return RoundMove, "" // nothing it held is left to save
	case r.Round.Saved.IsZero() && !late:
		return RoundWait, ""
	case r.Round.Saved.IsZero() && r.restarts():
		return RoundGiveUp, ""
	case r.unsaved():
		return RoundAskSave, ""
	case !r.Round.Saved.IsZero() && r.Rehosts:
		return RoundRehost, ""
	case r.Upgraded:
		return RoundRestart, "" // the conversation is resumed as it was
	}
	return r.lighten()
}

// lighten is DecideRound once nothing keeps the session from a new
// conversation, or a compacted one, but a save that never came. One whose
// window was restarted for an upgrade is only ever cleared.
func (r Round) lighten() (do, note string) {
	switch {
	case r.cleared():
	case r.Round.Saved.IsZero():
		return RoundMove, "nothing was cleared: it did not say that it had saved"
	case r.unsaved():
		return RoundAskSave, ""
	case r.Clears:
		return RoundClear, ""
	case r.Compacts && r.Round.Step == control.RoundSaving:
		return RoundCompact, ""
	}
	return RoundMove, ""
}

// move is DecideRound at the worktree's move, which was tried before when
// moving is set, and is given up after RoundMoves.
func (r Round) move(moving bool) (do, note string) {
	if moving && r.Round.Step == control.RoundMoving && r.since() >= RoundMoves {
		return RoundPoint, "the worktree could not be moved to the default branch"
	}
	return RoundMove, ""
}
