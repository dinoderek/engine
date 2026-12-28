package reconcile

import (
	"fmt"
	"time"
)

// What the session loop does next for the session of one initiative
// (DecideKept).
const (
	// KeptNothing: its window is alive.
	KeptNothing = "nothing"
	// KeptWait: nothing is known, or nothing can be done yet.
	KeptWait = "wait"
	// KeptOpen opens the attempt's conversation for the first time, and
	// KeptResume opens it again. An opening that was asked for and never
	// answered is asked for again.
	KeptOpen   = "open"
	KeptResume = "resume"
	// KeptMove ends the conversation for a new one on another host, and
	// KeptReplace for a new one because it cannot be resumed.
	KeptMove    = "move"
	KeptReplace = "replace"
	// KeptHalt opens nothing more until the operator asks.
	KeptHalt = "halt"
)

const (
	// KeptShort is how soon a resumed window ends for the resume to have
	// failed, and KeptShortRuns how many such resumes in a row lose the
	// conversation.
	KeptShort     = 5 * time.Minute
	KeptShortRuns = 2
)

// Kept is what the session loop knows of an attempt of an initiative's
// session: its record, and what its host answered.
type Kept struct {
	Now time.Time
	// Host is the attempt's, and Want where a new conversation would start.
	// Moves is set when the operator asked to apply a changed host. A copy
	// never moves: its conversation is on that host.
	Host, Want    string
	Moves, Copied bool
	// Unread says why the host did not answer, or answered nothing usable;
	// Outdated is set when it has no operation for sessions. Held is set
	// while the host takes no window.
	Unread         string
	Outdated, Held bool
	// Known is whether the host knows the attempt, Alive whether its window
	// is, and DirGone whether the directory it runs in is gone.
	Known, Alive, DirGone bool
	// ResetsAt is the end of the usage limit the window ended at, or zero.
	ResetsAt time.Time
	// Opened is when its last window opened, zero for none yet, Pending
	// whether an opening went unanswered, Resuming whether that opening is a
	// resume, and Resumed whether the last window was one that Short does not
	// count yet.
	Opened                     time.Time
	Pending, Resuming, Resumed bool
	// Short is how many resumes in a row ended early.
	Short int
	// Replaced is set for a conversation that took a lost one's place and has
	// not lasted, and Halted once nothing more opens.
	Replaced, Halted bool
}

// KeptStep is the decision, with the reason a person reads.
type KeptStep struct {
	Do, Why string
	// Notify has the operator told, once for each reason.
	Notify bool
	// Short is Kept's count with the window that just ended, and Lasted
	// whether that window held.
	Short  int
	Lasted bool
}

// DecideKept says what to do for k. A state that it cannot read means wait:
// a second window on one conversation is worse than none for a while.
func DecideKept(k Kept) KeptStep {
	wait := func(why string) KeptStep { return KeptStep{Do: KeptWait, Why: why} }
	switch {
	case k.Moves && !k.Copied && k.Want != k.Host:
		return KeptStep{Do: KeptMove, Why: fmt.Sprintf("moved from %s to %s", k.Host, k.Want)}
	case k.Outdated:
		return KeptStep{Do: KeptWait, Notify: true, Why: fmt.Sprintf("the engine on %s is too old to keep sessions", k.Host)}
	case k.Unread != "":
		return wait(k.Unread)
	case k.Known && k.Alive:
		return KeptStep{Do: KeptNothing}
	case k.Halted:
		return wait("its conversations keep ending")
	case k.Held:
		return wait(k.Host + " is paused, held or being upgraded")
	case k.ResetsAt.After(k.Now):
		return wait("a usage limit resets at " + k.ResetsAt.UTC().Format("02 Jan 15:04 UTC"))
	}
	return decideGone(k)
}

// decideGone is DecideKept once no window of the session is alive, and one
// may open.
func decideGone(k Kept) KeptStep {
	switch {
	case !k.Known && k.Opened.IsZero():
		return KeptStep{Do: KeptOpen}
	case !k.Known:
		return lose(k, k.Host+" no longer knows the conversation")
	case k.DirGone && k.Copied: // a session's own worktree is made again
		return lose(k, "the conversation's directory is gone")
	case k.Pending:
		// The host settles what became of it, under the same request.
		if k.Resuming {
			return KeptStep{Do: KeptResume, Short: k.Short}
		}
		return KeptStep{Do: KeptOpen}
	}
	step := KeptStep{Do: KeptResume, Lasted: k.lasted()}
	if !step.Lasted {
		step.Short = k.Short
		if k.Resumed {
			step.Short++
		}
	}
	if step.Short >= KeptShortRuns {
		return lose(k, fmt.Sprintf("the conversation ended within %d minutes of being resumed, %d times in a row", int(KeptShort.Minutes()), step.Short))
	}
	return step
}

// lasted reports whether the last window held long enough to count.
func (k Kept) lasted() bool { return !k.Opened.IsZero() && k.Now.Sub(k.Opened) >= KeptShort }

// lose gives up a conversation: for a new one, or, when it was itself the new
// one and never held, for nothing, since the next would hardly do better.
func lose(k Kept, why string) KeptStep {
	if k.Replaced && !k.lasted() {
		return KeptStep{Do: KeptHalt, Notify: true, Why: why}
	}
	return KeptStep{Do: KeptReplace, Notify: true, Why: why}
}
