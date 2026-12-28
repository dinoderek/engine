package control

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// MergeRequest is an executor's signal that its PR is ready for the
// coordinator to merge: the PR, the head commit that was reviewed and gated,
// the repository's merge method and the reviewer's verdict.
type MergeRequest struct {
	PR      string `json:"pr"`
	Head    string `json:"head"`
	Method  string `json:"method"`
	Verdict string `json:"verdict"`
}

// The updates the merge queue writes on a task. Each one wakes its
// executor; merged and merge-refused answer the request and end its entry.
const (
	MergeMerged    = "merged"
	MergeRefused   = "merge-refused"
	MergeTurn      = "merge-turn"
	MergeWithdrawn = "merge-withdrawn"
)

var headRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// PRNumber is the number in a GitHub PR URL; 0 when there is none.
func PRNumber(url string) int {
	i := strings.LastIndex(url, "/pull/")
	if i < 0 {
		return 0
	}
	n, err := strconv.Atoi(url[i+len("/pull/"):])
	if err != nil || n < 1 {
		return 0
	}
	return n
}

// mergeRequest records a worker's merge request for its own task and puts
// the task in its repository's merge queue. A refreshed task rejoins at the back.
// Other requests keep their place and are due immediately.
func (s Service) mergeRequest(tx *Tx, a Actor, r Request) (Response, error) {
	if a.Role != "worker" {
		return Response{}, problem(403, "only the task's execution can request its merge")
	}
	item, ok := tx.Item(r.ID)
	if !ok || item.Kind != "task" || item.Attempt != a.Attempt {
		return Response{}, problem(403, "only the task's execution can request its merge")
	}
	if err := validMerge(r.Merge, tx.item(item.Repo).Slug); err != nil {
		return Response{}, err
	}
	if item.State != "in-review" {
		return Response{}, problem(409, "a merge request needs the task in-review, not %s", item.State)
	}
	if item.PR != r.Merge.PR {
		return Response{}, problem(409, "the merge request's PR is not the task's; record it with the in-review state")
	}
	if OwnQuestion(tx, item.ID) > 0 {
		return Response{}, problem(409, "operator question is unresolved")
	}
	e, queued := tx.QueueEntry(item.ID)
	if queued && e.Plan != "" {
		return Response{}, problem(409, "%s is in its plan's integration queue", item.ID)
	}
	finishReplay(tx, &item)
	tx.dropCauses(deliveryPrefix + item.ID)
	if plan := Root(tx, item); EffectiveDelivery(plan) == DeliveryPlan {
		return s.finalRequest(tx, a, r, item, plan)
	}
	if r.Evidence != nil {
		return Response{}, problem(400, "only a plan's final request takes evidence")
	}
	m := *r.Merge
	u := tx.AppendUpdate(a, Request{ID: item.ID}, "merge-request",
		fmt.Sprintf("Ready to merge %s at %s (%s); review %s.", m.PR, m.Head, m.Method, m.Verdict), s.now())
	u.Merge, u.Result = &m, strings.TrimSpace(r.Result)
	tx.PutUpdate(u)
	if !queued || e.Phase == QueueRefresh {
		e = QueueEntry{Task: item.ID, Repo: item.Repo, Seq: u.ID, Phase: QueueWaiting}
	}
	if e.PR != m.PR || e.Head != m.Head {
		e.PendingRule, e.PendingApproval = 0, 0
	}
	e.Request, e.PR, e.Head, e.CheckedAt, e.WaitSince, e.Reason, e.Overdue = u.ID, m.PR, m.Head, time.Time{}, time.Time{}, "", ""
	tx.PutQueueEntry(e)
	return Response{Updates: []Update{u}, Queue: []QueueEntry{e}}, nil
}

// TurnWait is the minimum refresh window and the length of each extension.
const TurnWait = 45 * time.Minute
const MaxTurnExtensions = 2

// TurnWindow counts from the original turn, even when extended early.
func (e QueueEntry) TurnWindow() time.Duration {
	return max(TurnWait, time.Duration(e.TurnSeconds)*time.Second) + TurnWait*time.Duration(e.Extensions)
}

func (s Service) extendMerge(tx *Tx, a Actor, r Request) (Response, error) {
	item, ok := tx.Item(r.ID)
	if a.Role != "worker" || !ok || item.Kind != "task" || item.Attempt != a.Attempt {
		return Response{}, problem(403, "only the task's execution can extend its merge turn")
	}
	why := strings.TrimSpace(r.Body)
	if why == "" {
		return Response{}, problem(400, "give the reason for extending the merge turn with --body")
	}
	e, ok := tx.QueueEntry(r.ID)
	now := s.now()
	switch {
	case !ok || e.Plan != "" || e.Phase != QueueRefresh || item.State != "in-review" || !Root(tx, item).Coordinating || OwnQuestion(tx, item.ID) > 0:
		return Response{}, problem(409, "no active merge refresh turn")
	case EffectiveDelivery(Root(tx, item)) == DeliveryPlan:
		return Response{}, problem(409, "a plan's final request is bounded by its finalisation turn: extend that with final-extend")
	case now.Sub(e.TurnAt) >= e.TurnWindow():
		return Response{}, problem(409, "the merge turn has expired")
	case e.Extensions >= MaxTurnExtensions:
		return Response{}, problem(409, "merge turn extension limit reached")
	}
	e.Extensions++
	tx.PutQueueEntry(e)
	deadline := e.TurnAt.Add(e.TurnWindow()).UTC().Format(time.RFC3339)
	u := tx.AppendUpdate(a, Request{ID: item.ID, ReplyTo: e.Request}, "merge-extended",
		fmt.Sprintf("Merge turn extended until %s (%d/%d). %s", deadline, e.Extensions, MaxTurnExtensions, why), now)
	return Response{Updates: []Update{u}, Queue: []QueueEntry{e}}, nil
}

func validMerge(m *MergeRequest, slug string) error {
	switch {
	case m == nil:
		return problem(400, "a merge request needs --pr, --head, --method and --verdict")
	case !completionPR(m.PR, slug):
		return problem(400, "a GitHub PR URL for this repository is required")
	case !headRe.MatchString(m.Head):
		return problem(400, "--head must be the full 40-character commit that was reviewed and gated")
	case !slices.Contains([]string{"squash", "merge", "rebase"}, m.Method):
		return problem(400, "--method must be squash, merge or rebase")
	case m.Verdict != "APPROVED":
		return problem(409, "the merge needs the fresh reviewer's APPROVED verdict")
	}
	return nil
}

// PendingMerge is the newest merge request of a task in the merge queue.
func PendingMerge(tx *Tx, id string) (Update, bool) {
	e, ok := tx.QueueEntry(id)
	if !ok {
		return Update{}, false
	}
	return tx.Update(e.Request)
}

// withdraw takes item out of its merge or integration queue, answering its
// request, when its task leaves in-review for anything but a hard stop.
func withdraw(tx *Tx, a Actor, item Item, why string, now time.Time) {
	e, ok := tx.QueueEntry(item.ID)
	if !ok {
		return
	}
	tx.DeleteQueueEntry(item.ID)
	kind, text := MergeWithdrawn, "Left the merge queue: "+why+". Request the merge again once the PR is in-review, reviewed and pushed."
	if e.Plan != "" {
		kind, text = KindIntegrateWithdrawn, "Left the integration queue: "+why+". Request integration again once the task is in-review, reviewed and pushed."
	}
	tx.AppendUpdate(a, Request{ID: item.ID, ReplyTo: e.Request}, kind, text, now)
}

// QueueStep is one change the coordinator makes to a merge queue entry. It
// applies only while the entry is still From, so a request, withdrawal or
// question that arrived since the pass read it wins.
type QueueStep struct {
	From QueueEntry
	// RepoVersion guards a policy-dependent host call reservation.
	RepoVersion int
	// To replaces the entry; nil ends it.
	To *QueueEntry
	// Kind and Text, when Kind is set, are the update on the task that
	// wakes its executor, as a reply to the request.
	Kind, Text string
	// Notice, when it has a lead, tells the operator.
	Notice Parts
	// Done records the task done with the entry's PR.
	Done bool
	// Behind is how a merge landed when its head was behind its base.
	Behind *MergedBehind
	// Refresh is what a merge turn's refresh must test, when the
	// operator's map says.
	Refresh *MergeRefresh
}

// MergeRefresh is what the refresh a merge turn asks for must test: Scope
// is ScopeFocused, the affected tests, or ScopeFull, and Reason says why.
// Base is the base commit a focused refresh takes in: the one judged.
type MergeRefresh struct {
	Scope  string `json:"scope"`
	Reason string `json:"reason"`
	Base   string `json:"base,omitempty"`
}

// QueueStep applies q in one transaction, and reports whether the entry was
// still q.From.
func (s Service) QueueStep(q QueueStep) (bool, error) {
	applied := false
	err := s.write(func(tx *Tx) error {
		cur, ok := tx.QueueEntry(q.From.Task)
		if !ok || fingerprint(cur) != fingerprint(q.From) || q.RepoVersion != 0 && tx.item(cur.Repo).Version != q.RepoVersion {
			return nil
		}
		applied = true
		a, now := Actor{Name: "coordinator", Role: "coordinator"}, s.now()
		var next *QueueEntry
		if q.To != nil {
			copied := *q.To
			next = &copied
		}
		if q.Done {
			item := tx.item(cur.Task)
			item.State, item.PR, item.Result = "done", cur.PR, tx.update(cur.Request).Result
			item.Version++
			tx.PutItem(item)
		}
		if q.Kind != "" {
			u := tx.AppendUpdate(a, Request{ID: cur.Task, ReplyTo: cur.Request}, q.Kind, q.Text, now)
			if q.Refresh != nil {
				u.Refresh = q.Refresh
				tx.PutUpdate(u)
			}
			tx.landedBehind(u, q.Behind)
		}
		if q.Done && q.Kind == MergeMerged {
			tx.scheduleMergeAudit(cur.Task, cur.Request, now)
		}
		if q.Notice.Lead != "" {
			tellBlocked(tx, cur.Task, cur.Request, q.Notice, now)
		}
		if next == nil {
			tx.DeleteQueueEntry(cur.Task)
		} else {
			tx.PutQueueEntry(*next)
		}
		return nil
	})
	return applied, err
}

// landedBehind adds to u, the queue's answer to a merge request, how the
// merge landed when its head was behind.
func (t *Tx) landedBehind(u Update, behind *MergedBehind) {
	if behind != nil {
		u.Behind = behind
		t.PutUpdate(u)
	}
}

// RecordMerged completes task id, whose PR merged while its queue entry
// changed during the merge call: a request, rework or withdrawal raced the
// merge. The task is done with the PR, its entry ends, and the operator is
// told so the race is seen. request is the merge request the merge acted on,
// which the merged update answers: the entry may hold a newer one by now.
// behind is how it landed when its head was behind its base.
func (s Service) RecordMerged(id, pr, body string, request int, behind *MergedBehind) error {
	return s.write(func(tx *Tx) error {
		item, ok := tx.Item(id)
		if !ok || item.State == "done" {
			return nil
		}
		a, now := Actor{Name: "coordinator", Role: "coordinator"}, s.now()
		// A drop, or a delete, that the merge outran is void.
		item.State, item.PR, item.Result, item.Dropped, item.Deleted = "done", pr, tx.update(request).Result, nil, nil
		item.Version++
		tx.PutItem(item)
		detail := body
		if note := planLanded(tx, tx.item(item.Plan), now); note != "" {
			detail += "\n\n" + note
			if plan := tx.item(item.Plan); Closed(plan.State) {
				s.planEnded(tx, plan)
			} else if plan.Initiative != nil {
				s.planBack(tx, plan.Initiative.ID, plan.ID)
			}
		}
		tx.DeleteQueueEntry(id)
		tx.landedBehind(tx.AppendUpdate(a, Request{ID: id, ReplyTo: request}, MergeMerged, body, now), behind)
		tx.scheduleMergeAudit(id, request, now)
		tx.AppendMessage(a, Request{ID: id, ReplyTo: request, Recipient: "operator"}, "say", NoticeOf(NoticeGeneric,
			fmt.Sprintf("%s merged while its merge queue entry was changing; the task is done. Check that the merged commit is the one you expect.", pr), detail, ""), now)
		return nil
	})
}

// planLanded corrects plan, dropped before a merge of one of its tasks was
// known to have landed: it is not deleted, as it holds merged work, and a
// one-shot, which is that task, is not dropped either, and completes. It says
// so on the plan, and returns that for the operator, or "".
func planLanded(tx *Tx, plan Item, now time.Time) string {
	if plan.State != StateCancelled || plan.Deleted == nil && !plan.OneShot {
		return ""
	}
	note := plan.ID + " is dropped, not deleted: it holds merged work."
	tx.unhide(plan.ID)
	plan.Deleted = nil
	if plan.OneShot {
		plan.State, plan.Dropped, plan.Coordinating = stateBefore(tx, plan), nil, true
		note = plan.ID + " is not dropped: its work merged first."
	}
	plan.Version++
	tx.PutItem(plan)
	tx.AppendUpdate(coordinatorActor, Request{ID: plan.ID}, "reopened", note, now)
	return note
}

// mergeQueue is a repository's merge queue, with its finalisation turn
// while one is held or awaited, or a plan's integration queue.
func (s Service) mergeQueue(tx *Tx, a Actor, repo string) (Response, error) {
	if kind := tx.item(repo).Kind; kind != "repo" && kind != "plan" {
		return Response{}, problem(404, "unknown repository or plan %s", repo)
	}
	if !readable(tx, a, repo) {
		return Response{}, problem(403, "repository is outside this execution's read scope")
	}
	out := Response{Queue: tx.QueueOf(repo)}
	turns := tx.FinalByHost(tx.item(repo))
	for i, e := range out.Queue {
		item := tx.item(e.Task)
		out.Queue[i].Approval = StandingApproval(tx, item, e.PR, e.Head, s.now())
		if e.Plan == "" && len(turns) > 0 {
			host := tx.attempt(item.Attempt).Host
			out.Queue[i].Host = host
			if h := turns[host].Holder; h != nil && !h.Kept && h.Task != item.ID {
				out.Queue[i].HeldBy = h.Task
			}
		}
	}
	out.Final = combinedTurns(turns)
	return out, nil
}

// MergedAt is when the coordinator recorded the task's merge; zero when it
// has not.
func MergedAt(tx *Tx, id string) time.Time {
	u, _ := tx.LatestUpdate(id, MergeMerged)
	return u.At
}

// MergedHead is the head commit the task's PR merged at: the head of the
// merge request its newest merged update answers. It is empty when the task
// has no merged update or the request is gone.
func MergedHead(tx *Tx, id string) string {
	u, ok := tx.LatestUpdate(id, MergeMerged)
	if !ok {
		return ""
	}
	if req, ok := tx.Update(u.ReplyTo); ok && req.Merge != nil {
		return req.Merge.Head
	}
	return ""
}
