package control

import (
	"cmp"
	"fmt"
	"time"
)

// The coordinator's records of a plan's integration branch and queue. Each
// mirrors a host op's outcome (internal/hostops): only the coordinator, in
// process, calls them, and no API operation reaches them.

// The plan updates of its integration branch.
const (
	KindIntegrationBranch  = "integration-branch"
	KindIntegrationMissing = "integration-missing"
)

// BranchCall is the coordinator's host call on a plan's integration branch:
// a creation at Base, or Task's integration Request of Head from
// ExpectedTip on Host. It is recorded before the call and cleared with its
// outcome, so a reply lost to a failure or a restart is reconciled, by
// reading the branch, before anything else is admitted.
type BranchCall struct {
	Base        string    `json:"base,omitempty"`
	Task        string    `json:"task,omitempty"`
	Request     int       `json:"request,omitempty"`
	ExpectedTip string    `json:"expected_tip,omitempty"`
	Head        string    `json:"head,omitempty"`
	Form        string    `json:"form,omitempty"`
	Host        string    `json:"host,omitempty"`
	At          time.Time `json:"at"`
}

// Creation reports whether the call creates the branch.
func (c BranchCall) Creation() bool { return c.Request == 0 }

// same reports whether c and o are one call, whenever each was recorded.
func (c BranchCall) same(o BranchCall) bool {
	c.At, o.At = time.Time{}, time.Time{}
	return c == o
}

// RecordBranchCall records the coordinator's call on plan's integration
// branch before it is made. The same call again is a no-op; another while
// one is recorded is a 409.
func (s Service) RecordBranchCall(plan string, call BranchCall) error {
	return s.write(func(tx *Tx) error {
		p, err := integrationPlan(tx, plan)
		if err != nil {
			return err
		}
		in := *p.Integration
		switch {
		case in.Call != nil && in.Call.same(call):
			return nil
		case in.Call != nil:
			return problem(409, "%s's integration branch already has a call outstanding", plan)
		case call.Creation() && (in.Base != "" || !headRe.MatchString(call.Base)):
			return problem(409, "%s's integration branch is created once, from a full commit", plan)
		case !call.Creation() && (call.Task == "" || !headRe.MatchString(call.ExpectedTip) || !headRe.MatchString(call.Head)):
			return problem(400, "an integration call names its task, request, expected tip and head")
		}
		if !call.Creation() {
			if err := checkIntegrationCall(tx, p, call); err != nil {
				return err
			}
		}
		call.At = s.now()
		in.Call = &call
		p.Integration = &in
		tx.PutItem(p)
		return nil
	})
}

// Placement may have changed since the coordinator read the queue.
func checkIntegrationCall(tx *Tx, p Item, call BranchCall) error {
	task := tx.item(call.Task)
	e, err := integrationEntry(tx, task.ID, call.Request)
	if err != nil {
		return err
	}
	req := tx.update(call.Request)
	if task.Plan != p.ID || task.PlanMove != nil || e.Plan != p.ID || req.Item != task.ID || req.Kind != KindIntegrateRequest || req.Evidence == nil ||
		req.Evidence.Head != call.Head || req.Evidence.Base != call.ExpectedTip || p.Integration.Tip != call.ExpectedTip {
		return problem(409, "integration request changed before launch")
	}
	return nil
}

// ClearBranchCall clears plan's recorded call when it is call: its outcome
// left nothing to record, or was recorded already.
func (s Service) ClearBranchCall(plan string, call BranchCall) error {
	return s.write(func(tx *Tx) error { return clearCall(tx, plan, call, false) })
}

// AnswerBranchCall clears call, which the host answered: an integrate
// call's entry starts counting failures afresh.
func (s Service) AnswerBranchCall(plan string, call BranchCall) error {
	return s.write(func(tx *Tx) error { return clearCall(tx, plan, call, true) })
}

func clearCall(tx *Tx, plan string, call BranchCall, answered bool) error {
	p, err := integrationPlan(tx, plan)
	if err != nil {
		return err
	}
	if e, ok := tx.QueueEntry(call.Task); answered && !call.Creation() && ok && e.Request == call.Request {
		e.Failures, e.FailSince = 0, time.Time{}
		tx.PutQueueEntry(e)
	}
	if p.Integration.Call == nil || !p.Integration.Call.same(call) {
		return nil
	}
	in := *p.Integration
	in.Call = nil
	p.Integration = &in
	tx.PutItem(p)
	return nil
}

// RecordBranchFailure records that a host op on plan's branch failed with
// no known outcome, and returns when such failures began.
func (s Service) RecordBranchFailure(plan string) (time.Time, error) {
	var since time.Time
	err := s.write(func(tx *Tx) error {
		p, err := integrationPlan(tx, plan)
		if err != nil {
			return err
		}
		if since = p.Integration.FailSince; !since.IsZero() {
			return nil
		}
		in := *p.Integration
		in.FailSince, since = s.now(), s.now()
		p.Integration = &in
		tx.PutItem(p)
		return nil
	})
	return since, err
}

// ClearBranchFailure ends plan's spell of failed host ops: one answered.
func (s Service) ClearBranchFailure(plan string) error {
	return s.write(func(tx *Tx) error {
		p, err := integrationPlan(tx, plan)
		if err != nil || p.Integration.FailSince.IsZero() {
			return err
		}
		in := *p.Integration
		in.FailSince = time.Time{}
		p.Integration = &in
		tx.PutItem(p)
		return nil
	})
}

// RecordIntegrateFailure counts a failed integrate call of task's request
// whose outcome was unknown, keeping why, and returns the count: a later
// call that finds the branch where it was refuses the request past a bound.
func (s Service) RecordIntegrateFailure(task string, request int, why string) (int, error) {
	var n int
	err := s.write(func(tx *Tx) error {
		e, err := integrationEntry(tx, task, request)
		if err != nil {
			return err
		}
		e.Failures++
		if e.FailSince.IsZero() {
			e.FailSince = s.now()
		}
		e.Reason, n = why, e.Failures
		tx.PutQueueEntry(e)
		return nil
	})
	return n, err
}

// integrationPlan is plan, when it is a plan in plan delivery with its
// integration branch; else a 404.
func integrationPlan(tx *Tx, plan string) (Item, error) {
	p, ok := tx.Item(plan)
	if !ok || p.Kind != "plan" || EffectiveDelivery(p) != DeliveryPlan || p.Integration == nil {
		return Item{}, problem(404, "%s is not a plan in plan delivery", plan)
	}
	return p, nil
}

// RecordBranch records plan's integration branch on origin at tip, created
// from base, and clears a recorded creation call. A first record needs tip
// to be base. A record of the base and tip already recorded is the branch
// found again: it ends the hold of a missing or moved branch, and is
// otherwise a no-op. Anything else is a 409.
func (s Service) RecordBranch(plan, base, tip string) error {
	return s.write(func(tx *Tx) error {
		p, err := integrationPlan(tx, plan)
		if err != nil {
			return err
		}
		if !headRe.MatchString(base) || !headRe.MatchString(tip) {
			return problem(400, "base and tip must be full 40-character commits")
		}
		in := *p.Integration
		text := ""
		switch {
		case in.Base == "" && tip != base:
			return problem(409, "a new integration branch starts at its base")
		case in.Base == "":
			in.Base, in.Tip, in.Call = base, tip, nil
			text = fmt.Sprintf("Integration branch %s created at %s.", in.Branch, base)
		case in.Base != base || in.Tip != tip:
			return problem(409, "%s's integration branch is recorded from %s at %s", plan, in.Base, in.Tip)
		case !in.Missing && in.Moved == "":
			return nil
		default:
			in.Missing, in.Moved = false, ""
			text = fmt.Sprintf("Integration branch %s found again at %s: its integrations resume.", in.Branch, tip)
		}
		p.Integration = &in
		tx.PutItem(p)
		tx.AppendUpdate(coordinatorActor, Request{ID: plan}, KindIntegrationBranch, text, s.now())
		return nil
	})
}

// RecordBranchMissing holds plan's integrations: its branch is gone from
// origin. The operator is told once, until the branch is found again
// (RecordBranch).
func (s Service) RecordBranchMissing(plan, reason string) error {
	return s.write(func(tx *Tx) error {
		p, ok := tx.Item(plan)
		if !ok || p.Integration == nil || p.Integration.Base == "" {
			return problem(404, "%s has no recorded integration branch", plan)
		}
		if p.Integration.Missing {
			return nil
		}
		in := *p.Integration
		in.Missing = true
		p.Integration = &in
		tx.PutItem(p)
		lead := fmt.Sprintf("%s's integration branch %s is missing: its integrations are held.", plan, in.Branch)
		detail := fmt.Sprintf("%s\n\nIts recorded tip is %s. Push that commit back to %s; nothing integrates until the branch is found again.", reason, in.Tip, in.Branch)
		tx.AppendUpdate(coordinatorActor, Request{ID: plan}, KindIntegrationMissing, lead, s.now())
		tx.AppendMessage(coordinatorActor, Request{ID: plan, Recipient: "operator"}, "say", NoticeOf(NoticeStuck, lead, detail, ""), s.now())
		return nil
	})
}

// RecordBranchMoved holds plan's integrations: its branch is at tip, which
// engine did not put there. The operator is told once per such tip, until
// the branch is found at its recorded tip again (RecordBranch).
func (s Service) RecordBranchMoved(plan, tip, reason string) error {
	return s.write(func(tx *Tx) error {
		p, ok := tx.Item(plan)
		if !ok || p.Integration == nil || p.Integration.Base == "" {
			return problem(404, "%s has no recorded integration branch", plan)
		}
		if p.Integration.Moved == tip {
			return nil
		}
		in := *p.Integration
		in.Moved = tip
		p.Integration = &in
		tx.PutItem(p)
		lead := fmt.Sprintf("%s's integration branch %s is at %s, which engine did not put there: its integrations are held.", plan, in.Branch, tip)
		detail := fmt.Sprintf("%s\n\nIts recorded tip is %s. Put the branch back at that commit; nothing integrates until it is.", reason, in.Tip)
		tx.AppendUpdate(coordinatorActor, Request{ID: plan}, KindIntegrationMissing, lead, s.now())
		tx.AppendMessage(coordinatorActor, Request{ID: plan, Recipient: "operator"}, "say", NoticeOf(NoticeStuck, lead, detail, ""), s.now())
		return nil
	})
}

// RecordIntegrated records that task's request is on its plan's integration
// branch, pushed from expectedTip, which must still be the plan's recorded
// tip and the request's base. The tip moves to the request's head, the task
// is done with its integration record, and every other entry of the plan's
// queue, now built on an old tip, gets an integrate turn. note is what the
// host verified. The same request again is a no-op. A request that left the
// queue meanwhile is still recorded, and the operator told: the commit is on
// the branch. A sync does not finish its task, which carries on from the new
// tip, and nor does any integration of the plan's acceptance task, which goes
// on to deliver the plan.
func (s Service) RecordIntegrated(task string, request int, expectedTip, note string) error {
	return s.write(func(tx *Tx) error {
		item, req, recorded, err := integrationOf(tx, task, request)
		if err != nil || recorded {
			return err
		}
		plan := Root(tx, item)
		if err := advanceable(plan, *req.Evidence, expectedTip, request); err != nil {
			return err
		}
		in := *plan.Integration
		in.Tip = req.Evidence.Head
		if in.Call != nil && in.Call.Request == request {
			// The branch was found at the call's head: any hold is over.
			in.Call, in.Missing, in.Moved = nil, false, ""
		}
		plan.Integration = &in
		tx.PutItem(plan)
		e, queued := tx.QueueEntry(task)
		current := queued && e.Plan == plan.ID && e.Request == request
		if queued && e.Plan == plan.ID {
			tx.DeleteQueueEntry(task)
		}
		text := fmt.Sprintf("Integrated %s into %s; its tip is now %s.", req.Evidence.Head, in.Branch, in.Tip)
		acceptance := landingAcceptance(tx, plan)
		item.Deleted = nil // its commit is on the branch, so it is shown again
		switch {
		case task == acceptance:
			// Its final request may give no line of its own.
			item.Result = cmp.Or(req.Result, item.Result)
		case req.Evidence.sync():
			text += " This sync does not finish the task: set it running and carry on from the new tip."
		default:
			item = undropped(item)
			item.State, item.Version, item.Result = "done", item.Version+1, req.Result
			item.Integrated = &TaskIntegration{Commit: req.Evidence.Head, Base: expectedTip, Request: request}
		}
		tx.PutItem(item)
		now := s.now()
		u := tx.AppendUpdate(coordinatorActor, Request{ID: task, ReplyTo: request}, KindIntegrated, text, now)
		u.Evidence = &Evidence{Source: EvidenceMachine, Base: expectedTip, Head: req.Evidence.Head, Form: req.Evidence.Form,
			RefreshBase: req.Evidence.RefreshBase, Text: note}
		tx.PutUpdate(u)
		tx.scheduleReviewAudit(ReviewAudit{Task: task, Request: request, At: now, Outcome: AuditIntegrated,
			Base: expectedTip, Sync: req.Evidence.sync(), ValidatedHead: req.Evidence.Head, DeliveredHead: req.Evidence.Head, LandedCommit: req.Evidence.Head})
		if p := racedIntegration(item, req.Evidence.Head, current); p.Lead != "" {
			tx.AppendMessage(coordinatorActor, Request{ID: task, ReplyTo: request, Recipient: "operator"}, "say", p, now)
		}
		for _, other := range tx.QueueOf(plan.ID) {
			if other.Phase != QueueRefresh {
				turn(tx, other, plan, now)
			}
		}
		return nil
	})
}

// racedIntegration is what the operator is told of an integration of item's
// head, as it left item, that something raced: its entry changed, so it is not
// current, or a drop was recorded that it does not void. A delete says so
// itself once it applies (finishDelete), as a void drop does (void).
func racedIntegration(item Item, head string, current bool) Parts {
	outcome := map[string]string{"done": "is done", StateCancelled: "stays dropped"}[item.State]
	switch {
	case !current:
		return NoticeOf(NoticeGeneric, fmt.Sprintf("%s integrated %s while its queue entry was changing; the task %s.", item.ID, head, cmp.Or(outcome, "stays open")),
			"Check that the integrated commit is the one you expect.", "")
	case item.State != "done" && item.Dropped != nil && !item.Dropped.Delete:
		return NoticeOf(NoticeGeneric, fmt.Sprintf("%s integrated %s while its drop waited; it is still dropped.", item.ID, head),
			"The commit stays on the plan's branch, and the plan's delivery carries it.", "")
	}
	return Parts{}
}

// integrationOf is task and its integration request request, and whether
// that request is already recorded.
func integrationOf(tx *Tx, task string, request int) (Item, Update, bool, error) {
	item, ok := tx.Item(task)
	if !ok || item.Kind != "task" {
		return item, Update{}, false, problem(404, "unknown task %s", task)
	}
	if item.Integrated != nil && item.Integrated.Request == request {
		return item, Update{}, true, nil
	}
	req, ok := tx.Update(request)
	if !ok || req.Item != task || req.Kind != KindIntegrateRequest || req.Evidence == nil {
		return item, req, false, problem(404, "%s has no integration request %d", task, request)
	}
	if moved, _ := tx.LatestUpdate(task, planMoved); moved.ID > request {
		return item, req, false, problem(409, "task moved after its integration request")
	}
	for u := range tx.UpdatesAfter(request, task) {
		if u.Kind == KindIntegrated && u.ReplyTo == request {
			return item, req, true, nil
		}
	}
	return item, req, false, nil
}

// advanceable refuses to advance plan's tip from expectedTip with ev's head,
// the head of request. A hold refuses it, unless the recorded call is
// request's: its head is where the branch was found.
func advanceable(plan Item, ev Evidence, expectedTip string, request int) error {
	in := plan.Integration
	switch {
	case in == nil || in.Tip == "":
		return problem(409, "%s's integration branch has no recorded tip", plan.ID)
	case (in.Missing || in.Moved != "") && (in.Call == nil || in.Call.Request != request):
		return problem(409, "%s's integration branch is missing or moved: its integrations are held", plan.ID)
	case in.Tip != expectedTip:
		return problem(409, "%s's integration tip is %s, not the expected %s", plan.ID, in.Tip, expectedTip)
	case ev.Base != expectedTip:
		return problem(409, "the request was built on %s, not the expected tip %s", ev.Base, expectedTip)
	}
	return nil
}

// RecordIntegrateTurn gives task's request an integrate turn: the host found
// the plan's integration branch past the request's base. The entry waits,
// outside the queue's order, for a request built on the recorded tip.
func (s Service) RecordIntegrateTurn(task string, request int) error {
	return s.write(func(tx *Tx) error {
		e, err := integrationEntry(tx, task, request)
		if err != nil || e.Phase == QueueRefresh {
			return err
		}
		turn(tx, e, endCall(tx, e.Plan, request), s.now())
		return nil
	})
}

// turn moves e to a refresh and tells its executor to rebuild on plan's
// tip, and the gate its task needs.
func turn(tx *Tx, e QueueEntry, plan Item, now time.Time) {
	e.Phase, e.TurnAt, e.Reason = QueueRefresh, now, "built on an old tip"
	tx.PutQueueEntry(e)
	acceptance, _ := planAcceptance(tx, plan)
	in, own := plan.Integration, e.Task == acceptance
	gate, instead := "the "+RequiredScope(plan, own)+" gate", ""
	rebuild := fmt.Sprintf("Rebuild your change as one commit whose sole parent is %s and check it with engine revalidate <reviewed-sha> %s", in.Tip, in.Tip)
	chain, narrower := acceptanceChain(plan, e.Task), "the focused gate, the static checks alone if only Markdown changed (--scope docs), or the full gate if neither covers the change"
	req := tx.update(e.Request)
	sync := req.Evidence != nil && req.Evidence.sync()
	if sync {
		rebuild = fmt.Sprintf("Make your sync again as a merge whose first parent is %s and whose second is on the default branch, and review it afresh", in.Tip)
		gate, narrower = "the full gate", "the focused gate for a clean sync, the static checks alone if it brings in only Markdown (--scope docs), or the full gate if neither covers it"
		if !own {
			chain = planChain(tx, plan)
			instead = " If that tip already holds the default-branch commit you need, set the task running instead and carry on from it."
		}
	}
	if (own || sync) && chain.narrows() {
		if proof, _ := chain.proof(tx, in.Tip); proof != nil {
			gate = narrower
		}
	}
	tx.AppendUpdate(coordinatorActor, Request{ID: e.Task, ReplyTo: e.Request}, KindIntegrateTurn, fmt.Sprintf(
		"%s moved to %s. %s, then request integration again with --base %s and evidence from %s.%s",
		in.Branch, in.Tip, rebuild, in.Tip, gate, instead), now)
}

// RecordIntegrateRefused ends task's request with the host's reason, which
// its executor acts on before requesting again.
func (s Service) RecordIntegrateRefused(task string, request int, reason string, notice Parts) error {
	return s.write(func(tx *Tx) error {
		e, err := integrationEntry(tx, task, request)
		if err != nil {
			return err
		}
		tx.DeleteQueueEntry(task)
		endCall(tx, e.Plan, request)
		now, fix := s.now(), "Fix it and request integration again."
		if notice.Lead != "" {
			fix = "The operator is told to fix it; wait until they have, then request integration again."
		}
		tx.AppendUpdate(coordinatorActor, Request{ID: task, ReplyTo: e.Request}, KindIntegrateRefused,
			"Not integrated: "+reason+". "+fix, now)
		if notice.Lead != "" {
			tellBlocked(tx, task, e.Request, notice, now)
		}
		return nil
	})
}

// endCall clears plan's recorded call when it is request's, and returns the
// plan as stored.
func endCall(tx *Tx, plan string, request int) Item {
	p := tx.item(plan)
	if p.Integration == nil || p.Integration.Call == nil || p.Integration.Call.Request != request {
		return p
	}
	in := *p.Integration
	in.Call = nil
	p.Integration = &in
	tx.PutItem(p)
	return p
}

// integrationEntry is task's entry in its plan's integration queue, when it
// still holds request; else a 409.
func integrationEntry(tx *Tx, task string, request int) (QueueEntry, error) {
	e, ok := tx.QueueEntry(task)
	if !ok || e.Plan == "" || e.Request != request {
		return QueueEntry{}, problem(409, "%s's integration queue entry no longer holds request %d", task, request)
	}
	return e, nil
}
