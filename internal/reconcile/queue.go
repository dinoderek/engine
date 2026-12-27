package reconcile

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

// A head that outstays a bound is refused and its executor requests again.
const (
	// TurnWait is how long a head told to refresh has to request again.
	TurnWait = control.TurnWait
	// ChecksWait is how long a head's checks may stay pending, from when it
	// became head or requested its head commit, whichever is later.
	ChecksWait = 60 * time.Minute
	// MergeableWait is how long GitHub may not know if the head mergeable.
	MergeableWait = 10 * time.Minute
	// HostWait is how long the head's host may stay unreachable.
	HostWait = 15 * time.Minute
	// GhFailures is how many failed merge calls in a row refuse the head.
	GhFailures = 3
	// CheckEvery is how often the head's host call runs. A new head, or a
	// head with a new request, is called at once.
	CheckEvery = 2 * time.Minute
)

// QueueView is one repository's merge queue as a pass decides on it.
type QueueView struct {
	Repository control.Item
	Now        time.Time
	// Entries are in queue order.
	Entries []QueueItem
	// Final maps each reserved host to its holder.
	Final map[string]string
}

// QueueItem is one entry with the records it is decided on.
type QueueItem struct {
	control.QueueEntry
	// Request is the entry's newest merge request.
	Request control.Update
	// State and Question are the task's state and unresolved question.
	State    string
	Question int
	// Stopped is true when the task's coordination, or its plan's, is stopped.
	Stopped bool
	// Dropping is true while the operator's drop of the task, or its plan,
	// waits to apply: the entry is left as it is, for the drop to end.
	Dropping bool
	// Deferred is true while an idle executor awaits capacity for its refresh.
	Deferred bool
	// Host is where the task's latest attempt ran: its PR merges there.
	Host string
	// Bind, for a plan's final request standing on its finalisation turn,
	// binds the merge to the plan's branch, tip and required checks.
	// Unbound is a final request whose turn has ended: it never merges.
	Bind    *hostops.PlanMerge
	Unbound bool
	// Approval is the update of the operator's standing approval to merge
	// this PR at this head while behind its base, or 0.
	Approval      int
	RefreshWindow time.Duration
	// Gates is the contract whose commands a refresh runs, the plan's in
	// plan delivery, while the repository is relaxed under a map that says
	// what a refresh must test; else nil.
	Gates *control.GateContract
	// Recovers are the causes (QueueCauses) whose give-up recovery handles
	// now: the entry is held, keeping its place, instead of refused. Empty
	// in legacy, where every bound refuses as it always has.
	Recovers []string
}

// eligible reports whether the entry may be the head.
func (q QueueItem) eligible() bool {
	return q.State == "in-review" && q.Question == 0 && !q.Stopped && !q.Unbound
}

// Probe is what the head's host call said of its PR.
type Probe struct {
	Reply hostops.Merged
	// Unreachable is true when the host could not be reached: nothing about
	// the PR is known.
	Unreachable bool
	// Err is the failed call's error.
	Err string
	// Missing is true when the task's host is not in the host config: no
	// call was made.
	Missing bool
	// Refused is true when Err is a refusal: the host changed nothing.
	Refused bool
}

// DecideQueue reserves one host call at a time. Refresh deadlines and retry
// timers belong to individual entries and never reserve the repository. A
// held finalisation turn reserves its host for the holder's final request: any
// other head there returns to the queue, and nothing else becomes head, until the
// turn ends. A final request's refresh has no deadline of its own: its
// turn's bounds it.
func DecideQueue(v QueueView) []Action {
	var candidate *QueueItem
	for i := range v.Entries {
		q := &v.Entries[i]
		if q.Dropping {
			continue
		}
		if !q.eligible() || v.held(*q) {
			if q.Phase != control.QueueWaiting || !q.CheckedAt.IsZero() {
				to := unheaded(q.QueueEntry)
				return []Action{step(*q, control.QueueStep{To: &to})}
			}
			continue
		}
		switch q.Phase {
		case control.QueueRefresh:
			if acts := v.refreshOverdue(*q); len(acts) > 0 {
				return acts
			}
		case control.QueueCheck:
			if q.due(v.Now) {
				return []Action{{Kind: Merge, Item: q.Task, Host: q.Host, Entry: q.QueueEntry, Request: q.Request, Bind: q.Bind, Approval: q.Approval}}
			}
			// A persisted check may still be waiting for its retry.
			to := q.QueueEntry
			to.Phase = control.QueueWaiting
			return []Action{step(*q, control.QueueStep{To: &to})}
		case control.QueueWaiting:
			if v.mayHead(*q) && (candidate == nil || q.readyAt().Before(candidate.readyAt())) {
				candidate = q
			}
		}
	}
	if candidate == nil {
		return nil
	}
	to := candidate.QueueEntry
	to.Phase = control.QueueCheck
	if to.HeadAt.IsZero() {
		to.HeadAt = v.Now
	}
	return []Action{step(*candidate, control.QueueStep{To: &to})}
}

// refreshOverdue is the step for refreshing q once its turn, extensions
// included, has passed, if any. Held, it stays out of the merge order as
// it refreshes.
func (v QueueView) refreshOverdue(q QueueItem) []Action {
	if q.Bind != nil || q.Deferred || v.Now.Sub(q.TurnAt) < q.TurnWindow() {
		return nil
	}
	return hold(q, q.QueueEntry, CauseRefresh, "it was not refreshed within "+q.TurnWindow().String()+" of its turn")
}

// mayHead reports whether waiting q may become the head now: it is due, and
// no turn is held but its own.
func (v QueueView) mayHead(q QueueItem) bool {
	return q.due(v.Now) && (v.Final[q.Host] == "" || q.Task == v.Final[q.Host])
}

// held reports whether a held finalisation turn keeps q from being the head:
// q is not the holder's.
func (v QueueView) held(q QueueItem) bool {
	return v.Final[q.Host] != "" && q.Phase == control.QueueCheck && q.Task != v.Final[q.Host]
}

// readyAt orders retries alongside new arrivals so neither can starve.
// Equal times retain the queue's request order.
func (q QueueItem) readyAt() time.Time {
	if q.CheckedAt.IsZero() {
		return q.Request.At
	}
	return q.CheckedAt.Add(CheckEvery)
}

func (q QueueItem) due(now time.Time) bool {
	return q.CheckedAt.IsZero() || now.Sub(q.CheckedAt) >= CheckEvery
}

func step(q QueueItem, s control.QueueStep) Action {
	s.From = q.QueueEntry
	return Action{Kind: QueueStep, Item: q.Task, Step: &s}
}

// unheaded is e back in the queue, no longer the head.
func unheaded(e control.QueueEntry) control.QueueEntry {
	e.Phase, e.Extensions, e.TurnSeconds = control.QueueWaiting, 0, 0
	if e.Overdue != "" {
		e.Overdue, e.Reason = "", ""
	}
	e.HeadAt, e.TurnAt, e.CheckedAt, e.WaitSince, e.FailSince, e.Failures = time.Time{}, time.Time{}, time.Time{}, time.Time{}, time.Time{}, 0
	return e
}

// recovers reports whether recovery handles q's give-up for cause.
func (q QueueItem) recovers(cause string) bool { return slices.Contains(q.Recovers, cause) }

// hold is the step for q, whose entry is to, outstaying the bound of
// cause, why: while recovery handles cause, to is kept, marked overdue,
// keeping its place and yielding to other entries as a pending head does;
// it is stepped only when that changes it, as an answered call always
// does. Else q gives up.
func hold(q QueueItem, to control.QueueEntry, cause, why string) []Action {
	if !q.recovers(cause) {
		p := leftQueue(q, why)
		if cause == CauseGh {
			p = operatorsFix(q, fmt.Sprintf("merging it failed %d times on host %s", GhFailures, q.Host), why, "engine setup --host "+q.Host)
		}
		return []Action{giveUp(q, why, mergeFix(cause), p)}
	}
	// A refresh has no new reading: GitHub's merge-turn reason, behind or
	// in conflict, stays its evidence.
	switch {
	case cause != CauseRefresh || to.Reason == "":
	case strings.HasSuffix(to.Reason, why):
		why = to.Reason
	default:
		why = to.Reason + "; " + why
	}
	to.Overdue, to.Reason = cause, why
	if to == q.QueueEntry {
		return nil
	}
	return []Action{step(q, control.QueueStep{To: &to})}
}

// giveUp ends q's entry with a merge-refused answer: the executor is told
// why and what to do, then requests the merge again; the operator is told
// p.
func giveUp(q QueueItem, why, fix string, p control.Parts) Action {
	if q.Bind != nil {
		a := finalRefused(q, why, p)
		a.Fix = fix + ", then request the finalisation turn and delivery again. Nothing needs repair, and a merge that landed meanwhile is read back, never made again."
		return a
	}
	return step(q, control.QueueStep{Kind: control.MergeRefused,
		Text:   "Not merged: " + why + ". " + fix + ", then request the merge again.",
		Notice: p})
}

// operatorsFix is leftQueue where only the operator can fix what made q
// leave, as why says in full: its task is stuck until it requests the merge
// again.
func operatorsFix(q QueueItem, short, why, next string) control.Parts {
	return control.NoticeOf(control.NoticeStuck, q.PR+" left the merge queue: "+short+".",
		why+". Once it is fixed, the task requests the merge again; tell its session if it does not.", next)
}

// leftQueue is the operator's notice that q's PR left the merge queue, for a
// reason its executor deals with.
func leftQueue(q QueueItem, why string) control.Parts {
	return control.NoticeOf(control.NoticeGeneric, q.PR+" left the merge queue.", why, "")
}

// Answer is the step that what the head's host call said of its PR calls
// for, if any.
func Answer(now time.Time, q QueueItem, p Probe) []Action {
	to := q.QueueEntry
	to.Phase = control.QueueWaiting
	to.CheckedAt, to.FailSince, to.Failures = now, time.Time{}, 0
	switch {
	case p.Missing:
		why := fmt.Sprintf("its task's host %q is not in hosts.toml", q.Host)
		return []Action{giveUp(q, why, "The operator is told to fix the host config; wait until they have", operatorsFix(q, why, why, "engine setup"))}
	case p.Unreachable:
		to.FailSince, to.Failures = q.FailSince, q.Failures
		if q.FailSince.IsZero() {
			to.FailSince = now
		} else if now.Sub(q.FailSince) >= HostWait {
			return hold(q, to, CauseHost, fmt.Sprintf("host %s was unreachable for %s", q.Host, HostWait))
		}
		return []Action{step(q, control.QueueStep{To: &to})}
	case p.Err != "":
		to.FailSince, to.Failures = q.FailSince, q.Failures+1
		if to.Failures >= GhFailures {
			return hold(q, to, CauseGh, fmt.Sprintf("merging at %s failed %d times on host %s: %s", q.Head, GhFailures, q.Host, p.Err))
		}
		return []Action{step(q, control.QueueStep{To: &to})}
	}
	return answerHead(now, q, to, p.Reply)
}

// answerHead is the step for what the head's merge call reported. to is the
// head with its failure counts cleared. Only such a reply clears a bound
// the entry is held for: a failed call says nothing of the PR.
func answerHead(now time.Time, q QueueItem, to control.QueueEntry, r hostops.Merged) []Action {
	if to.Overdue != "" {
		to.Overdue, to.Reason = "", ""
	}
	if r.Code != "" {
		to.PendingRule, to.PendingApproval = 0, 0
	}
	healthy := func() []Action { return []Action{step(q, control.QueueStep{To: &to})} }
	switch r.Code {
	case hostops.CodeMerged, hostops.CodeMergedElsewhere:
		return []Action{merged(q, r)}
	case hostops.CodeStillOpen:
		// This was a readback, not another merge attempt. A persistent
		// failure in the merge itself must still reach the retry limit.
		to.Failures = q.Failures
		to.CheckedAt = time.Time{}
		return healthy()
	case hostops.CodePendingChecks, "":
		// An empty code is a reply the queue cannot read: it waits no longer
		// than pending checks do.
		since := q.HeadAt
		if q.Request.At.After(since) {
			since = q.Request.At
		}
		if now.Sub(since) >= ChecksWait {
			return hold(q, to, CauseChecks, fmt.Sprintf("its checks were pending for %s (%s)", ChecksWait, r.Reason))
		}
		return healthy()
	case hostops.CodePendingMergeable:
		if q.WaitSince.IsZero() {
			to.WaitSince = now
		} else if now.Sub(q.WaitSince) >= MergeableWait {
			return hold(q, to, CauseMergeable, "GitHub did not work out whether it is mergeable within "+MergeableWait.String())
		}
		return healthy()
	case hostops.CodeBehind, hostops.CodeConflict, hostops.CodeHeadMoved:
		to.Phase, to.TurnAt, to.WaitSince, to.Reason = control.QueueRefresh, now, time.Time{}, r.Reason
		f := q.refresh(r)
		text := ""
		if q.Bind != nil {
			text = finalTurnText(q, r, f)
		} else {
			to.TurnSeconds = int(q.RefreshWindow.Seconds())
			text = taskTurnText(now, q, to, r, f)
		}
		return []Action{step(q, control.QueueStep{To: &to, Kind: control.MergeTurn, Text: text, Refresh: f})}
	}
	return []Action{refused(q, r)}
}

// merged completes q's task. A PR merged at a head other than the reviewed
// one is done too, and the operator is told.
func merged(q QueueItem, r hostops.Merged) Action {
	if q.Bind != nil && r.Code != hostops.CodeMerged {
		return Action{Kind: MergedOutside, Item: q.Task, Entry: q.QueueEntry, Request: q.Request, Text: r.Reason}
	}
	if q.Bind != nil {
		return Action{Kind: Deliver, Item: q.Task, Entry: q.QueueEntry, Request: q.Request, Head: r.Head, Commit: r.Commit, Landed: r, Text: r.Reason}
	}
	method := ""
	if q.Request.Merge != nil {
		method = " (" + q.Request.Merge.Method + ")"
	}
	s := control.QueueStep{Done: true, Kind: control.MergeMerged, Text: fmt.Sprintf("Merged %s%s: %s.", q.PR, method, r.Reason), Behind: Behind(q.Head, r)}
	if r.Code == hostops.CodeMergedElsewhere {
		s.Notice = control.NoticeOf(control.NoticeGeneric, q.PR+" merged outside engine. The task is done; check the merged commit.", r.Reason, "")
	}
	return step(q, s)
}

// Behind is the record of a merge r made of head while it was behind its
// base, or nil.
func Behind(head string, r hostops.Merged) *control.MergedBehind {
	if r.Behind == nil {
		return nil
	}
	return &control.MergedBehind{Head: head, Base: r.Behind.Base, Commits: r.Behind.Commits, Parent: r.Behind.Parent, Approval: r.Behind.Approval, Rule: r.Behind.Rule}
}

// refused ends q's entry: the executor fixes the PR and requests again. A
// closed or blocked PR is the operator's to know of too.
func refused(q QueueItem, r hostops.Merged) Action {
	if q.Bind != nil {
		return finalRefusal(q, r)
	}
	s := control.QueueStep{Kind: control.MergeRefused, Text: "Not merged: " + r.Reason + ". Fix it and request the merge again."}
	switch r.Code {
	case hostops.CodeBlocked:
		s.Text = "Not merged: " + r.Reason + ". Ask the operator with engine ask, then request the merge again."
		s.Notice = leftQueue(q, r.Reason)
	case hostops.CodeClosed:
		s.Notice = leftQueue(q, r.Reason)
	case hostops.CodeMergedOutside:
		// A plan's final PR merged at another head is never delivered.
		s.Text = "Not delivered: " + r.Reason + ". The operator decides what follows."
		s.Notice = control.NoticeOf(control.NoticeStuck, q.PR+" merged outside engine at another head; the plan is not delivered.", r.Reason, "")
	}
	return step(q, s)
}
