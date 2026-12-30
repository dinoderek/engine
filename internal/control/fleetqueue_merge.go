package control

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// QueueWork is a pull request in a merge queue, or a candidate in a plan's
// integration queue. State is one of the Work constants; none says that a
// merge itself runs, which nothing engine sees shows.
type QueueWork struct {
	QueueRef
	PR   string `json:"pr,omitempty"`
	Head string `json:"head,omitempty"`
	// Place is its place in its own queue, from 1; 0 once it has left it.
	Place int    `json:"place"`
	State string `json:"state"`
	// Since is when it was requested, and Checked when its host last answered,
	// or failed to.
	Since   time.Time `json:"since,omitzero"`
	Checked time.Time `json:"checked,omitzero"`
	// Deadline ends a refresh. It is missing while the clock is stopped.
	Deadline time.Time `json:"deadline,omitzero"`
	Why      string    `json:"why,omitempty"`
	// Unsettled is set while an earlier call's outcome is not known. With a
	// Call out, it is set when that call is known to follow such a one.
	Unsettled bool `json:"unsettled,omitempty"`
	// Call is the host call out for it.
	Call *QueueCall `json:"call,omitempty"`
}

// QueueCall is a host call whose answer is not recorded. A merge's covers the
// checks before the merge too, and ends with the server; an integration's is a
// record, which outlives it.
type QueueCall struct {
	Host    string    `json:"host,omitempty"`
	Started time.Time `json:"started"`
}

// The states of a QueueWork.
const (
	WorkQueued = "queued"
	// WorkHeld waits on something other than its place, which Why names.
	WorkHeld = "held"
	// WorkChecking is not merged for its checks, or for what GitHub or its
	// host has not yet said.
	WorkChecking = "checking"
	// WorkRefreshing is its executor bringing it up to date, outside the
	// order, and WorkRefreshWait the same while it has no executor with a slot.
	WorkRefreshing  = "refreshing"
	WorkRefreshWait = "refresh-waiting"
	// WorkCalling has a host call out.
	WorkCalling = "calling"
	// WorkDetached has a host call out that outlived its queue entry, which
	// was withdrawn or replaced meanwhile. The call may still land it.
	WorkDetached = "detached"
)

const calling = "the host is checking it, and merges it if it can"

// merges lists every repository's merge queue, then the calls out for entries
// that are no longer queued as they were called.
func (q *queueRead) merges(calls []mergeCall) {
	turns := map[string]map[string]Finalisation{}
	for _, repo := range q.tx.QueuedRepos() {
		turns[repo] = q.tx.FinalByHost(q.tx.item(repo))
		for i, e := range q.tx.QueueOf(repo) {
			row := q.merge(e, turns[repo])
			row.Place = i + 1
			at := slices.IndexFunc(calls, func(c mergeCall) bool { return c.entry.Task == e.Task && c.entry.Request == e.Request })
			if at >= 0 {
				row.State, row.Why = WorkCalling, calling
				row.Call = &QueueCall{Host: calls[at].host, Started: calls[at].at}
				row.Unsettled = calls[at].readback || e.Failures > 0 || !e.FailSince.IsZero()
				calls = slices.Delete(calls, at, at+1)
			}
			q.out.Merges = append(q.out.Merges, row)
		}
	}
	for _, c := range calls {
		item := q.tx.item(c.entry.Task)
		if item.State == "done" {
			continue // recorded, and the call is about to end
		}
		row := QueueWork{QueueRef: q.ref(item, c.host), PR: c.entry.PR, Head: c.entry.Head, State: WorkDetached, Since: q.tx.update(c.entry.Request).At,
			Why: "it left the queue, or was requested again, during the call: it may still merge", Unsettled: c.readback, Call: &QueueCall{Host: c.host, Started: c.at}}
		if c.entry.Request > q.tx.NewestUpdate() { // requested since these records
			row.State, row.Why, row.Since = WorkCalling, calling, time.Time{}
		}
		q.out.Merges = append(q.out.Merges, row)
	}
}

// merge is e as its queue has it, with no call out.
func (q *queueRead) merge(e QueueEntry, turns map[string]Finalisation) QueueWork {
	row, at := q.work(e)
	row.Unsettled = e.unanswered()
	holder := turns[row.Host].Holder
	switch why := q.withheld(e.Task); {
	case why != "":
		row.State, row.Why = WorkHeld, why
	case e.Phase == QueueRefresh:
		row.State, row.Deadline, row.Why = WorkRefreshing, e.TurnAt.Add(e.TurnWindow()), Summary(e.Reason)
		if holder != nil && holder.Task == e.Task && holder.Request == e.Request {
			// Its turn alone bounds it, and only while the turn's clock runs.
			row.Deadline = holder.Deadline
			if !holder.Paused.IsZero() {
				row.Deadline = time.Time{}
			}
		}
		if at.State == "running" && at.DeferredRefresh == e.Request {
			row.State, row.Deadline, row.Why = WorkRefreshWait, time.Time{}, "its session waits for a slot to refresh it"
		}
		row.sessionless(at)
	case holder != nil && !holder.Kept && holder.Task != e.Task:
		row.State, row.Why = WorkHeld, summaryName(q.tx, holder.Task)+" has the finalisation turn on "+row.Host
	case e.Phase == QueueCheck, !e.CheckedAt.IsZero():
		row.State, row.Why = WorkChecking, checkWait(e)
	}
	return row
}

// sessionless corrects a refresh that nobody works on, as at has ended. Its
// deadline runs on.
func (w *QueueWork) sessionless(at Attempt) {
	if at.State == "ended" {
		w.State, w.Why = WorkRefreshWait, "its session ended, and a new one is to refresh it"
	}
}

// checkWait is what e, which its host has looked at or is about to, waits on.
func checkWait(e QueueEntry) string {
	switch {
	case !e.FailSince.IsZero():
		return "its host has been unreachable since " + e.FailSince.UTC().Format(time.RFC3339)
	case e.Failures > 0:
		return fmt.Sprintf("its last %d host calls failed", e.Failures)
	case !e.WaitSince.IsZero():
		return "GitHub has not said whether it is mergeable"
	case e.Reason != "":
		return Summary(e.Reason)
	case e.CheckedAt.IsZero():
		return "its host check is due, or the last one's answer was lost"
	}
	return "its checks had not finished"
}

// work is e's row, queued, with its task's execution.
func (q *queueRead) work(e QueueEntry) (QueueWork, Attempt) {
	item := q.tx.item(e.Task)
	at := q.tx.attempt(item.Attempt)
	return QueueWork{QueueRef: q.ref(item, at.Host), PR: e.PR, Head: e.Head, State: WorkQueued,
		Since: q.tx.update(e.Request).At, Checked: e.CheckedAt}, at
}

// withheld is why neither queue takes task up, whatever its place, or "".
func (q *queueRead) withheld(task string) string {
	item := q.tx.item(task)
	plan := Root(q.tx, item)
	switch {
	case item.PlanMove != nil:
		return "its move to another plan is pending"
	case item.Dropped != nil || plan.Dropped != nil:
		return "it is to be dropped"
	case q.facts.asked[task] != 0:
		return fmt.Sprintf("question #%d", q.facts.asked[task])
	case item.State != "in-review":
		return "its task is " + StateWord(item.State)
	case item.Held:
		return "its task is held"
	case !plan.Coordinating:
		return "its plan is stopped"
	}
	return ""
}

// integrations lists every plan's integration queue, with the call recorded
// on its branch.
func (q *queueRead) integrations() {
	queued := map[string][]QueueEntry{}
	for _, e := range q.tx.QueueEntries() {
		if e.Plan != "" {
			queued[e.Plan] = append(queued[e.Plan], e)
		}
	}
	for _, plan := range q.tx.unfinishedPlans() {
		var call *BranchCall
		if plan.Integration != nil {
			call = plan.Integration.Call
		}
		for i, e := range queued[plan.ID] {
			row, at := q.work(e)
			row.Place = i + 1
			why := cmp.Or(q.withheld(e.Task), branchWait(plan))
			switch {
			case call != nil && call.Task == e.Task && call.Request == e.Request:
				row.called(*call)
				call = nil
			case why != "":
				row.State, row.Why = WorkHeld, why
			case e.Phase == QueueRefresh:
				row.State, row.Why = WorkRefreshing, Summary(e.Reason)
				row.sessionless(at)
			}
			q.out.Integrations = append(q.out.Integrations, row)
		}
		if call == nil {
			continue
		}
		about := plan
		if !call.Creation() {
			about = q.tx.item(call.Task)
		}
		row := QueueWork{QueueRef: q.ref(about, call.Host), Head: cmp.Or(call.Head, call.Base), Since: cmp.Or(q.tx.update(call.Request).At, call.At)}
		row.called(*call)
		if !call.Creation() {
			row.State, row.Why = WorkDetached, "it left the queue, or was requested again, during the call: it may still land"
		}
		q.out.Integrations = append(q.out.Integrations, row)
	}
}

func (w *QueueWork) called(c BranchCall) {
	w.State, w.Call = WorkCalling, &QueueCall{Host: c.Host, Started: c.At}
	w.Why = "its integration is not confirmed yet"
	if c.Creation() {
		w.Why = "its integration branch is being created"
	}
}

// branchWait is why plan integrates nothing now, or "".
func branchWait(plan Item) string {
	switch in := plan.Integration; {
	case EffectiveDelivery(plan) != DeliveryPlan:
		return ""
	case in == nil || in.Tip == "":
		return "its plan's integration branch is not created yet"
	case in.Missing:
		return "its plan's integration branch is missing"
	case in.Moved != "":
		return "its plan's integration branch was moved outside engine"
	}
	return ""
}

func isAsked(reason string) bool { return strings.HasPrefix(reason, "question #") }
