package control

import (
	"cmp"
	"fmt"
	"strings"
	"time"
)

// A plan's final request and its delivery. The acceptance task, holding its
// repository's finalisation turn, requests the merge of the plan's one PR
// at the plan's recorded tip; the coordinator records how the merge ended,
// in process: no API operation reaches those records.

// KindDelivered is the plan's update recording its verified delivery.
const KindDelivered = "delivered"

// PlanDelivery is a delivered plan's record: the final request, the PR and
// the head it merged at, the commit the merge made on the default branch,
// the method, the base the request expected, and how to undo it. Only the
// server writes it.
type PlanDelivery struct {
	Task     string    `json:"task"`
	Request  int       `json:"request"`
	PR       string    `json:"pr"`
	Head     string    `json:"head"`
	Base     string    `json:"base"`
	Commit   string    `json:"commit"`
	Method   string    `json:"method"`
	Rollback string    `json:"rollback"`
	At       time.Time `json:"at"`
	// Behind is how it merged while behind the default branch: the base
	// judged, the commits behind and what allowed it.
	Behind *MergedBehind `json:"behind,omitempty"`
	// FullGates counts the full gates its tasks attested (FullGates).
	FullGates int `json:"full_gates"`
	// The cleanup after the delivery (delivery_cleanup.go): the integrated
	// tasks whose kept worktree and branch were released, and the plan's
	// integration branch on origin, deleted, or kept at a tip engine did
	// not put it at.
	ReleasedTasks []string `json:"released_tasks,omitempty"`
	BranchDeleted bool     `json:"branch_deleted,omitempty"`
	BranchKept    string   `json:"branch_kept,omitempty"`
}

// finalRequest records a plan's final request: the merge-ready of its
// acceptance task, which holds its repository's turn, for the plan's PR at
// the plan's recorded tip, with passing gate evidence on that head and
// the expected base as the evidence's base. An unchanged repeat returns the
// request it repeats.
func (s Service) finalRequest(tx *Tx, a Actor, r Request, item, plan Item) (Response, error) {
	m, result := *r.Merge, strings.TrimSpace(r.Result)
	tx.HandTurn(item.ID, a.Attempt, true, s.now())
	if err := finalReady(tx, a, item, plan, m); err != nil {
		return Response{}, err
	}
	ev, err := finalEvidence(tx, r.Evidence, m, acceptanceChain(plan, item.ID))
	if err != nil {
		return Response{}, err
	}
	repo := tx.item(item.Repo)
	f := tx.turnOf(repo, item.ID)
	h := *f.Holder
	e, queued := tx.QueueEntry(item.ID)
	if prior := tx.update(h.Request); queued && e.Phase != QueueRefresh && h.Request != 0 && prior.Merge != nil && prior.Evidence != nil &&
		*prior.Merge == m && fingerprint(*prior.Evidence) == fingerprint(ev) && prior.Result == result {
		return Response{Updates: []Update{prior}, Item: &repo, Queue: []QueueEntry{e}}, nil
	}
	u := tx.AppendUpdate(a, Request{ID: item.ID, ReplyTo: h.Asked}, "merge-request", fmt.Sprintf(
		"Ready to deliver %s at %s onto %s (%s, %s gate); review %s.", m.PR, m.Head, ev.Base, m.Method, ev.Scope, m.Verdict), s.now())
	u.Merge, u.Evidence, u.Result = &m, &ev, result
	tx.PutUpdate(u)
	h.Request = u.ID
	f.Holder = &h
	repo = putFinal(tx, repo, f)
	// The request joins the repository's merge queue, where only the
	// turn's holder on that host merges while it holds the turn.
	if !queued || e.Phase == QueueRefresh {
		e = QueueEntry{Task: item.ID, Repo: item.Repo, Seq: u.ID, Phase: QueueWaiting, PR: m.PR, Head: m.Head}
		tx.takeUnread(plan, &e)
	}
	if e.PR != m.PR || e.Head != m.Head {
		e.PendingRule, e.PendingApproval = 0, 0
	}
	e.Request, e.PR, e.Head, e.CheckedAt, e.WaitSince, e.Reason, e.Overdue = u.ID, m.PR, m.Head, time.Time{}, time.Time{}, "", ""
	tx.PutQueueEntry(e)
	return Response{Updates: []Update{u}, Item: &repo, Queue: []QueueEntry{e}}, nil
}

// finalReady refuses a final request for m unless item is its plan's
// acceptance task, every other task is integrated, item's execution holds
// its repository's turn, and m's head is the plan's recorded tip, reached
// through every integrated commit.
func finalReady(tx *Tx, a Actor, item, plan Item, m MergeRequest) error {
	acceptance, err := planAcceptance(tx, plan)
	if err != nil || acceptance != item.ID {
		return problem(409, "%s is in plan delivery: request integration with engine task integrate; only its acceptance task requests the plan's merge", plan.ID)
	}
	if err := unfinished(tx, item, plan); err != nil {
		return err
	}
	repo := tx.item(item.Repo)
	if h := tx.turnOf(repo, item.ID).Holder; h == nil || h.Task != item.ID || h.Attempt != a.Attempt {
		return problem(409, "%s does not hold %s's finalisation turn: request it with engine task final-turn", item.ID, repo.ID)
	}
	in := plan.Integration
	switch {
	case in == nil || in.Tip == "" || in.Missing:
		return problem(409, "%s's integration branch has no recorded tip, or is missing", plan.ID)
	case m.Head != in.Tip:
		return problem(409, "the head %s is not %s's recorded tip %s: integrate it first", m.Head, plan.ID, in.Tip)
	}
	if gap := missingAncestry(tx, plan); gap != "" {
		return problem(409, "%s's recorded tip %s lacks %s", plan.ID, in.Tip, gap)
	}
	return nil
}

// finalEvidence is a final request's evidence, as the server stores it: a
// passing gate and the APPROVED review of the request's own head, on the
// expected base. One narrower than the full gate must repeat the integrated
// step that made the head, whose chain reads back to a full pass.
func finalEvidence(tx *Tx, in *Evidence, m MergeRequest, acceptance gateChain) (Evidence, error) {
	if in == nil {
		return Evidence{}, problem(400, "a plan's final request needs gate evidence: --base, --tree, --scope, --ran, --started, --ended and --evidence")
	}
	if in.Head != m.Head {
		return Evidence{}, problem(409, "the gate and review are of %s, not the head %s: an outdated review is never admitted", in.Head, m.Head)
	}
	if in.RefreshBase != "" {
		return Evidence{}, problem(400, "refresh-base is only for an integration request")
	}
	ev, err := validEvidence(in)
	if err != nil {
		return Evidence{}, err
	}
	if ev.Scope != ScopeFull {
		if m.Method == "rebase" {
			return Evidence{}, problem(409, "rebase delivery needs the full gate because its landed base cannot be verified from the merge commit")
		}
		step, err := acceptance.matchStep(tx, ev)
		if err != nil {
			return Evidence{}, err
		}
		ev.Started, ev.Ended = step.Started, step.Ended
	}
	ev.Form, ev.PriorTree = "", ""
	return ev, nil
}

// missingAncestry is what plan's recorded tip lacks: an integrated task
// whose commit is not on the history recorded from its base to its tip,
// or that history itself. It is empty when nothing is missing.
func missingAncestry(tx *Tx, plan Item) string {
	next := map[string]string{}
	tasks := tx.ItemsOfPlan(plan.ID)
	for u := range tx.UpdatesAfter(0, plan.ID) {
		if u.Kind == "retained-integration" {
			if ev := tx.update(u.ReplyTo).Evidence; ev != nil && ev.Source == EvidenceMachine {
				next[ev.Base] = ev.Head
			}
		}
	}
	for _, t := range tasks {
		moved, _ := tx.LatestUpdate(t.ID, planMoved)
		for u := range tx.UpdatesAfter(moved.ID, t.ID) {
			if u.Kind == KindIntegrated && u.Evidence != nil && u.Evidence.Source == EvidenceMachine {
				next[u.Evidence.Base] = u.Evidence.Head
			}
		}
	}
	in := plan.Integration
	on := map[string]bool{}
	for c := in.Base; c != in.Tip; {
		n, ok := next[c]
		if !ok || on[n] {
			return "a recorded history from its base " + in.Base
		}
		on[n], c = true, n
	}
	for _, t := range tasks {
		if t.Integrated != nil && !on[t.Integrated.Commit] {
			return t.ID + "'s integrated commit " + t.Integrated.Commit
		}
	}
	return ""
}

// finalHeld is task's repository, and whether task holds its turn with the
// final request request, or, for request 0, with any or none.
func finalHeld(tx *Tx, task string, request int) (Item, bool) {
	repo := tx.item(tx.item(task).Repo)
	h := tx.turnOf(repo, task).Holder
	return repo, h != nil && h.Task == task && (request == 0 || h.Request == request)
}

// finalRequestOf is task's final request request.
func finalRequestOf(tx *Tx, task string, request int) (Item, Update, error) {
	item, ok := tx.Item(task)
	if !ok || item.Kind != "task" {
		return Item{}, Update{}, problem(404, "unknown task %s", task)
	}
	req, ok := tx.Update(request)
	if !ok || req.Item != task || req.Kind != "merge-request" || req.Merge == nil || req.Evidence == nil {
		return Item{}, Update{}, problem(404, "%s has no final request %d", task, request)
	}
	if moved, _ := tx.LatestUpdate(task, planMoved); moved.ID > request || Root(tx, item).Integration == nil {
		return item, req, problem(409, "task no longer belongs to the delivering plan")
	}
	return item, req, nil
}

// RecordDelivered records that task's final request merged: its PR merged
// at head, making commit on the default branch. Only then is the plan done,
// delivering its integrated tasks, and the task done; its turn is released.
// The same record again is a no-op. A merge at a head other than the
// request's, or than the plan's recorded tip, as of a request an
// integration voided, is recorded for the operator and never as a delivery.
// behind is how it landed when its head was behind its base.
func (s Service) RecordDelivered(task string, request int, head, commit string, behind *MergedBehind) error {
	return s.write(func(tx *Tx) error {
		item, req, err := finalRequestOf(tx, task, request)
		if err != nil {
			return err
		}
		if !headRe.MatchString(head) || !headRe.MatchString(commit) {
			return problem(400, "head and commit must be full 40-character commits")
		}
		plan := Root(tx, item)
		if d := plan.Delivered; d != nil {
			if d.Request == request && d.Commit == commit && d.Head == head {
				return nil
			}
			return problem(409, "%s was already delivered by request %d as %s", plan.ID, d.Request, d.Commit)
		}
		now := s.now()
		switch tip := plan.Integration.Tip; {
		case head != req.Merge.Head:
			mergedOutside(tx, item, req, fmt.Sprintf("%s merged at %s, not the requested %s", req.Merge.PR, head, req.Merge.Head), now)
			return nil
		case head != tip:
			mergedOutside(tx, item, req, fmt.Sprintf("%s merged at %s, but %s's recorded tip is now %s", req.Merge.PR, head, plan.ID, tip), now)
			return nil
		}
		m := *req.Merge
		d := PlanDelivery{Task: task, Request: request, PR: m.PR, Head: head, Base: req.Evidence.Base, Commit: commit, Method: m.Method,
			Rollback: Rollback(m.Method, req.Evidence.Base, commit), At: now, Behind: behind, FullGates: FullGates(PlanEvidence(tx, plan.ID))}
		how := ""
		if behind != nil {
			how = " " + behind.text()
		}
		if plan.State == StateCancelled {
			plan.Coordinating = true // dropped during the merge: its cleanup is still to run
		}
		plan, item = undropped(plan), undropped(item)
		plan.Delivered, plan.State, plan.Version = &d, "done", plan.Version+1
		tx.PutItem(plan)
		item.State, item.PR, item.Version = "done", m.PR, item.Version+1
		item.Result = cmp.Or(req.Result, item.Result)
		tx.PutItem(item)
		tx.DeleteQueueEntry(task)
		tx.landedBehind(tx.AppendUpdate(coordinatorActor, Request{ID: task, ReplyTo: request}, MergeMerged,
			fmt.Sprintf("Merged %s (%s) at %s as %s: %s is delivered.%s", m.PR, m.Method, head, commit, plan.ID, how), now), behind)
		tx.AppendUpdate(coordinatorActor, Request{ID: plan.ID}, KindDelivered, fmt.Sprintf(
			"Delivered by %s, merged as %s, tested on %s, after %d full gates.%s To roll back: %s", m.PR, commit, d.Base, d.FullGates, how, d.Rollback), now)
		s.planEnded(tx, plan)
		tx.scheduleReviewAudit(ReviewAudit{Task: task, Request: request, At: now, Outcome: AuditDelivered,
			PR: m.PR, Base: d.Base, ValidatedHead: m.Head, DeliveredHead: head, LandedCommit: commit})
		_, standing := finalHeld(tx, task, request)
		if repo, held := finalHeld(tx, task, 0); held {
			tx.turnOf(repo, item.ID).releaseTurn(tx, coordinatorActor, repo, "its plan "+plan.ID+" is delivered", now)
		}
		if !standing {
			tx.AppendMessage(coordinatorActor, Request{ID: task, ReplyTo: request, Recipient: "operator"}, "say", NoticeOf(NoticeGeneric,
				fmt.Sprintf("%s merged when its final request no longer stood on a finalisation turn; %s is delivered.", m.PR, plan.ID),
				"Check that the merged commit "+commit+" is the one you expect.", ""), now)
		}
		return nil
	})
}

// mergedOutside records that req's PR merged where no delivery may (why):
// never a delivery. The operator is told once, and the task's turn is
// released.
func mergedOutside(tx *Tx, item Item, req Update, why string, now time.Time) {
	for u := range tx.UpdatesAfter(req.ID, item.ID) {
		if u.ReplyTo == req.ID && u.Recipient == "operator" {
			return
		}
	}
	dropFinalEntry(tx, item.ID, req.ID)
	tx.AppendUpdate(coordinatorActor, Request{ID: item.ID, ReplyTo: req.ID}, MergeRefused,
		"Not delivered: "+why+". The operator decides what follows.", now)
	tellBlocked(tx, item.ID, req.ID, NoticeOf(NoticeStuck,
		fmt.Sprintf("%s merged outside engine's final request; %s is not delivered.", req.Merge.PR, item.Plan), why, ""), now)
	if repo, held := finalHeld(tx, item.ID, 0); held {
		tx.turnOf(repo, item.ID).releaseTurn(tx, coordinatorActor, repo, why, now)
	}
}

// RecordFinalRefused ends task's final request with the reason its merge
// was refused: a red check, a moved base or head, a closed PR. The evidence
// stays on the request, and notice, when it has a lead, tells the operator.
// fix is the executor's advice, when there is nothing to repair; else it is
// told to repair and validate afresh. While the request stands on the task's turn, the turn is released and the
// task returns to running, to repair and validate afresh. The same refusal
// again is a no-op.
func (s Service) RecordFinalRefused(task string, request int, reason, fix string, notice Parts) error {
	return s.write(func(tx *Tx) error {
		item, _, err := finalRequestOf(tx, task, request)
		if err != nil {
			return err
		}
		for u := range tx.UpdatesAfter(request, task) {
			if u.ReplyTo == request && u.Kind == MergeRefused {
				return nil
			}
		}
		now := s.now()
		dropFinalEntry(tx, task, request)
		if fix == "" {
			fix = "Repair it, validate it under the acceptance gate contract and obtain a fresh review, then request the finalisation turn again."
		}
		tx.AppendUpdate(coordinatorActor, Request{ID: task, ReplyTo: request}, MergeRefused, "Not delivered: "+reason+". "+fix, now)
		if notice.Lead != "" {
			tellBlocked(tx, task, request, notice, now)
		}
		if repo, held := finalHeld(tx, task, request); held {
			tx.turnOf(repo, item.ID).releaseTurn(tx, coordinatorActor, repo, "the final merge was refused: "+reason, now)
			repair(tx, coordinatorActor, &item, now)
		}
		return nil
	})
}

// RecordMergedOutside records that task's final request's PR merged at a
// head other than the request's (why): never a delivery. The operator is
// told once, and the task's turn is released.
func (s Service) RecordMergedOutside(task string, request int, why string) error {
	return s.write(func(tx *Tx) error {
		item, req, err := finalRequestOf(tx, task, request)
		if err != nil {
			return err
		}
		if Root(tx, item).Delivered == nil {
			mergedOutside(tx, item, req, why, s.now())
		}
		return nil
	})
}

// Rollback is how to undo a delivery merged by method as commit, on base.
func Rollback(method, base, commit string) string {
	switch method {
	case "merge":
		return "git revert -m 1 " + commit
	case "rebase":
		return fmt.Sprintf("git revert --no-edit %s..%s", base, commit)
	}
	return "git revert " + commit
}

// PlanEvidence is every evidence record on plan's tasks, oldest first per
// task.
func PlanEvidence(tx *Tx, plan string) []Evidence {
	var out []Evidence
	for _, t := range tx.ItemsOfPlan(plan) {
		for u := range tx.UpdatesAfter(0, t.ID) {
			if u.Evidence != nil {
				out = append(out, *u.Evidence)
			}
		}
	}
	return out
}

// FullGates counts the full gates among evs that a worker attested, passed
// or failed. A gate attested again, such as the acceptance task's last
// integration's in its final request, counts once; what the coordinator
// verified never counts.
func FullGates(evs []Evidence) int { return Tally(evs).Full.Count }
