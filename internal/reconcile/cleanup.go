package reconcile

import (
	"cmp"
	"fmt"

	"github.com/dinoderek/engine/internal/control"
)

// reaps releases each done task's session: a merged or integrated task's by
// the cleanup rule (afterMerge), any other once it has been idle StallWait.
func reaps(v View) []Action {
	var acts []Action
	for _, t := range v.Tasks {
		s := t.Session
		if s == nil || t.open() || s.Unknown || t.Current.State == "ended" {
			continue
		}
		if !t.MergedAt.IsZero() {
			step, _ := afterMerge(v, t)
			acts = append(acts, step...)
			continue
		}
		if s.IdleFor(v.Now, StallWait) {
			acts = append(acts, release(t, "its task is done"))
		}
	}
	return acts
}

// afterMerge is a merged task's session's step, and whether it releases the
// session. The merged update gives the session a turn to tear down what it
// provisioned and report it with engine task cleaned. It is released once
// idle after that report, or at CleanupCap after the merge if still in a
// turn; or, without one, once idle CleanupWait after the merge with no limit
// reset pending, or at once when its window is gone, telling the operator.
// One without a report still in a turn CleanupCap after the merge is noticed
// once and released when it goes idle; if it shows no activity either, it
// never will, so it is stuck as an open task's quiet session is.
//
// A turn stopped on a usage limit is resumed, or alerted, as an open task's
// is, and waits for its reset meanwhile.
func afterMerge(v View, t Item) ([]Action, bool) {
	if _, pending := v.Fleet.Parked[t.Current.ID]; pending {
		return nil, false
	}
	lim := limit(v, t)
	if len(lim) > 0 && lim[0].Kind == Resume {
		return lim, false
	}
	step, released := releaseAfterMerge(v, t)
	return append(lim, step...), released
}

// releaseAfterMerge is afterMerge's release or cap notice.
func releaseAfterMerge(v View, t Item) ([]Action, bool) {
	s := *t.Session
	since := v.Now.Sub(t.MergedAt)
	if t.Current.CleanupWake.After(t.MergedAt) {
		since = v.Now.Sub(t.Current.CleanupWake)
	}
	busy := s.Live && !s.Idle()
	switch {
	case t.Cleaned != nil && (!busy || since >= CleanupCap):
		return releaseCleaned(t, busy), true
	case t.Cleaned == nil && (!s.Live || s.Idle() && s.ResetsAt <= 0 && since >= CleanupWait):
		return []Action{uncleaned(t, release(t, "its task is "+t.landed()))}, true
	case busy && since >= CleanupCap:
		return append(quiet(v, t), notice(t, "cleanup-busy/"+t.Current.ID, control.NoticeOf(control.NoticeSession,
			fmt.Sprintf("%s on host %s is still in a turn %s after %s %s, without confirming cleanup.", s.Name, s.Host, CleanupCap, t.ID, t.landed()),
			"It is released once it goes idle.", ""))), false
	}
	return nil, false
}

// uncleaned is release a of landed task t's session, telling the operator
// once that it never confirmed its cleanup, and where it ran.
func uncleaned(t Item, a Action) Action {
	s := *t.Session
	return told(a, "uncleaned/"+t.Current.ID, control.NoticeOf(control.NoticeSession,
		fmt.Sprintf("%s was released without confirming cleanup after %s %s.", s.Name, t.ID, t.landed()), where(s), ""))
}

// releaseCleaned releases a merged task's session that reported its cleanup.
// One still in a turn is released too, at CleanupCap, telling the operator:
// its report says the protocol is done, and a session whose hooks can no
// longer run, as when its folder is gone, never reads idle. What the report
// says it left on the host is a note on the task's thread, before the
// release and addressed to no one.
func releaseCleaned(t Item, busy bool) []Action {
	s := *t.Session
	a := release(t, "its task is "+t.landed()+" and cleaned up")
	var acts []Action
	if t.Cleaned.Left != "" {
		left := notice(t, "cleaned/"+t.Current.ID, control.NoticeOf(control.NoticeCleanup,
			fmt.Sprintf("%s cleaned up after %s %s, but left something on host %s.", s.Name, t.ID, t.landed(), s.Host), t.Cleaned.Left, ""))
		left.Thread = true
		acts = append(acts, left)
	}
	if busy {
		a = told(a, "cleaned-busy/"+t.Current.ID, control.NoticeOf(control.NoticeSession,
			fmt.Sprintf("%s was released still in a turn %s after %s %s, after reporting its cleanup.", s.Name, CleanupCap, t.ID, t.landed()), "", ""))
	}
	return append(acts, a)
}

// where names a session's host, worktree and branch for the operator.
func where(s Session) string {
	return fmt.Sprintf("host %s, worktree %s, branch %s", s.Host, cmp.Or(s.Worktree, "unknown"), cmp.Or(s.Branch, "unknown"))
}

// landed is how a done task's change landed: integrated into its plan's
// branch, or merged.
func (t Item) landed() string {
	if t.Integrated != nil {
		return "integrated"
	}
	return "merged"
}

// release closes t's session. One that only a background job keeps busy
// is closed with that job still running, so the operator is told. A done
// task's release also runs the repo's own worktree release, except an
// integrated task's, which keeps its worktree and branch until its plan is
// delivered.
func release(t Item, why string) Action {
	s := *t.Session
	integrated := t.Kind == "task" && t.Integrated != nil
	a := Action{Kind: Release, Item: t.ID, Attempt: t.Current.ID, Session: s, Text: why,
		Done: t.Kind == "task" && t.State == "done" && !integrated, Keep: integrated, Head: t.MergedHead}
	if s.Background {
		a.Key = "released/" + t.Current.ID
		a.Parts = control.NoticeOf(control.NoticeSession, fmt.Sprintf("%s was released, with a background job still running.", s.Name),
			"It was released because "+why+".", "")
		a.Text = control.JoinParts(a.Parts)
	}
	return a
}

// told is release a telling the operator p under key, once, and that a
// background job still ran, if one did.
func told(a Action, key string, p control.Parts) Action {
	if a.Key != "" {
		p.Detail = control.Paragraphs(p.Detail, "A background job was still running.")
	}
	a.Key, a.Parts, a.Text = key, p, control.JoinParts(p)
	return a
}

// StopCleanedUp keys the done plan's stop once its cleanup is done: the
// cleanup class holds it back while it handles a session's stall.
const StopCleanedUp = "cleaned-up"

// cleanup, once the root is done, releases every session that is idle or
// gone, a merged task's by the cleanup rule, and every window a move left,
// and stops coordinating when none is left busy in a turn, limited,
// unknown, or not yet released after its merge or move, and a delivered
// plan's cleanup (control.CleanupPending) is done.
func cleanup(v View) []Action {
	acts := releaseMoved(v)
	pending := len(acts) > 0
	tasks := make([]control.Item, 0, len(v.Tasks))
	for _, t := range v.Tasks {
		pending = pending || t.StrayUnknown
		tasks = append(tasks, t.Item)
	}
	pending = pending || control.CleanupPending(v.Root.Item, tasks)
	for _, t := range v.Sessions() {
		s := *t.Session
		switch {
		case t.Current.State == "ended":
		case s.Unknown:
			pending = true
		case t.Kind == "task" && !t.MergedAt.IsZero():
			step, released := afterMerge(v, t)
			acts = append(acts, step...)
			pending = pending || !released
		case s.Live && !s.Idle():
			pending = true
		default:
			acts = append(acts, release(t, "the work is done"))
		}
	}
	if !pending {
		acts = append(acts, Action{Kind: Stop, Item: v.Root.ID, Key: StopCleanedUp, Text: v.Root.ID + " is done"})
	}
	return acts
}
