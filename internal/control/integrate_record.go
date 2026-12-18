package control

import (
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

// RecordBranch records plan's integration branch on origin at tip, created
// from base. A first record needs tip to be base. A record of the base and
// tip already recorded is the branch found again: it ends the hold of a
// missing branch, and is otherwise a no-op. Anything else is a 409.
func (s Service) RecordBranch(plan, base, tip string) error {
	return s.write(func(tx *Tx) error {
		p, ok := tx.Item(plan)
		if !ok || p.Kind != "plan" || EffectiveDelivery(p) != DeliveryPlan || p.Integration == nil {
			return problem(404, "%s is not a plan in plan delivery", plan)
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
			in.Base, in.Tip = base, tip
			text = fmt.Sprintf("Integration branch %s created at %s.", in.Branch, base)
		case in.Base != base || in.Tip != tip:
			return problem(409, "%s's integration branch is recorded from %s at %s", plan, in.Base, in.Tip)
		case !in.Missing:
			return nil
		default:
			in.Missing = false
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
		tx.AppendMessage(coordinatorActor, Request{ID: plan, Recipient: "operator"}, "say", NoticeOf(NoticeGeneric, lead, detail, ""), s.now())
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
// the branch. The plan's acceptance task is not done by its integration: it
// goes on to deliver the plan, and a final request it made on the old tip
// is void.
func (s Service) RecordIntegrated(task string, request int, expectedTip, note string) error {
	return s.write(func(tx *Tx) error {
		item, req, recorded, err := integrationOf(tx, task, request)
		if err != nil || recorded {
			return err
		}
		plan := Root(tx, item)
		if err := advanceable(plan, *req.Evidence, expectedTip); err != nil {
			return err
		}
		in := *plan.Integration
		in.Tip = req.Evidence.Head
		plan.Integration = &in
		tx.PutItem(plan)
		e, queued := tx.QueueEntry(task)
		current := queued && e.Plan == plan.ID && e.Request == request
		if queued && e.Plan == plan.ID {
			tx.DeleteQueueEntry(task)
		}
		text := fmt.Sprintf("Integrated %s into %s; its tip is now %s.", req.Evidence.Head, in.Branch, in.Tip) +
			settleIntegrated(tx, item, plan, TaskIntegration{Commit: req.Evidence.Head, Base: expectedTip, Request: request})
		now := s.now()
		u := tx.AppendUpdate(coordinatorActor, Request{ID: task, ReplyTo: request}, KindIntegrated, text, now)
		u.Evidence = &Evidence{Source: EvidenceMachine, Base: expectedTip, Head: req.Evidence.Head, Form: req.Evidence.Form, Text: note}
		tx.PutUpdate(u)
		if !current {
			tx.AppendMessage(coordinatorActor, Request{ID: task, ReplyTo: request, Recipient: "operator"}, "say", NoticeOf(NoticeGeneric,
				fmt.Sprintf("%s integrated %s while its queue entry was changing; the task is done.", task, req.Evidence.Head),
				"Check that the integrated commit is the one you expect.", ""), now)
		}
		for _, other := range tx.QueueOf(plan.ID) {
			if other.Phase != QueueRefresh {
				turn(tx, other, plan, now)
			}
		}
		return nil
	})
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
	for u := range tx.UpdatesAfter(request, task) {
		if u.Kind == KindIntegrated && u.ReplyTo == request {
			return item, req, true, nil
		}
	}
	return item, req, false, nil
}

// settleIntegrated records in on item, now on plan's branch: any task but
// the acceptance task is done. The acceptance task's final request, made on
// the old tip, is void; the text it returns tells it so.
func settleIntegrated(tx *Tx, item, plan Item, in TaskIntegration) string {
	if acceptance, _ := AcceptanceTask(tx.ItemsOfPlan(plan.ID)); acceptance != item.ID {
		item.State, item.Version, item.Integrated = "done", item.Version+1, &in
		tx.PutItem(item)
	} else if voidFinal(tx, item) {
		return " Your final request named the old tip: request delivery again for this one."
	}
	return ""
}

// advanceable refuses to advance plan's tip from expectedTip with ev's head.
func advanceable(plan Item, ev Evidence, expectedTip string) error {
	in := plan.Integration
	switch {
	case in == nil || in.Tip == "":
		return problem(409, "%s's integration branch has no recorded tip", plan.ID)
	case in.Missing:
		return problem(409, "%s's integration branch is missing: its integrations are held", plan.ID)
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
		turn(tx, e, tx.item(e.Plan), s.now())
		return nil
	})
}

// turn moves e to a refresh and tells its executor to rebuild on plan's
// tip, and the gate its task needs.
func turn(tx *Tx, e QueueEntry, plan Item, now time.Time) {
	e.Phase, e.TurnAt, e.Reason = QueueRefresh, now, "built on an old tip"
	tx.PutQueueEntry(e)
	acceptance, _ := AcceptanceTask(tx.ItemsOfPlan(plan.ID))
	in := plan.Integration
	rebuild := fmt.Sprintf("Rebuild your change as one commit whose sole parent is %s and check it with engine revalidate <reviewed-sha> %s", in.Tip, in.Tip)
	if req := tx.update(e.Request); req.Evidence != nil && req.Evidence.Form == FormSync {
		rebuild = fmt.Sprintf("Make your sync again as a merge whose first parent is %s and whose second is on the default branch, and review it afresh", in.Tip)
	}
	tx.AppendUpdate(coordinatorActor, Request{ID: e.Task, ReplyTo: e.Request}, KindIntegrateTurn, fmt.Sprintf(
		"%s moved to %s. %s, then request integration again with --base %s, on at least the %s gate.",
		in.Branch, in.Tip, rebuild, in.Tip, RequiredScope(plan, e.Task == acceptance)), now)
}

// RecordIntegrateRefused ends task's request with the host's reason, which
// its executor acts on before requesting again.
func (s Service) RecordIntegrateRefused(task string, request int, reason string) error {
	return s.write(func(tx *Tx) error {
		e, err := integrationEntry(tx, task, request)
		if err != nil {
			return err
		}
		tx.DeleteQueueEntry(task)
		tx.AppendUpdate(coordinatorActor, Request{ID: task, ReplyTo: e.Request}, KindIntegrateRefused,
			"Not integrated: "+reason+". Fix it and request integration again.", s.now())
		return nil
	})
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
