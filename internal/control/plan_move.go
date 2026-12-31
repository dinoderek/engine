package control

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// PlanMove keeps only the card edits of By, the operator or a session, while a
// host call is outstanding.
// Execution fields are always read afresh when the move applies.
type PlanMove struct {
	By        string   `json:"by"`
	Set       []string `json:"set"`
	Card      Item     `json:"card"`
	PinReason string   `json:"pin_reason,omitempty"`
}

func (s Service) movePlan(tx *Tx, a Actor, r Request, task Item) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	if err := editVersion(a, r, task); err != nil {
		return Response{}, err
	}
	alone := slices.Contains(r.Set, "alone")
	if task.Kind != "task" || alone == slices.Contains(r.Set, "plan") || alone != (r.Item.Plan == "") || r.Item.Instructions != nil {
		return Response{}, problem(400, "a task move needs either --plan or --alone")
	}
	if task.PlanMove != nil {
		return Response{}, problem(409, "a plan move is pending")
	}
	if err := transferable(tx, a, r, task); err != nil {
		return Response{}, err
	}
	from := Root(tx, task)
	c := s.changing(tx, a)
	if waits := c.moveWait(task); waits != "" {
		// Check even the induced acceptance edges now, without changing a launch's pinned version.
		tx.exec("SAVEPOINT preview_move")
		_, err := c.transfer(task, r)
		tx.exec("ROLLBACK TO preview_move")
		tx.exec("RELEASE preview_move")
		if err != nil {
			return Response{}, err
		}
		i := r.Item
		task.PlanMove = &PlanMove{By: a.Name, Set: r.Set, PinReason: r.PinReason,
			Card: Item{Plan: i.Plan, Title: i.Title, Body: i.Body, Depends: i.Depends, Requires: i.Requires,
				Harness: i.Harness, Tier: i.Tier, APIKeyName: i.APIKeyName, Priority: i.Priority}}
		tx.PutItem(task)
		note := "Will move when " + waits + " ends."
		tx.AppendUpdate(a, Request{ID: task.ID}, "moving", note, c.now)
		to := cmp.Or(r.Item.Plan, "a plan of its own")
		s.tellDirected(tx, a, from, Parts{Lead: "is moving " + task.ID + " from " + from.ID + " to " + to, Detail: note, Next: "engine task show " + task.ID})
		return Response{Item: &task, Next: note}, nil
	}
	out, err := c.transfer(task, r)
	if err == nil {
		to := Root(tx, *out.Item)
		did := Parts{Lead: "moved " + task.ID + " from " + from.ID + " to " + to.ID, Next: "engine task show " + task.ID}
		if begun(to) {
			did.Detail = "It takes effect without another approval."
			from = to
		}
		s.tellDirected(tx, a, from, did)
	}
	return out, err
}

func (c *changing) transfer(task Item, r Request) (Response, error) {
	tx := c.tx
	from := Root(tx, task)
	if Closed(task.State) || task.Integrated != nil || task.Dropped != nil || Closed(from.State) || from.Dropped != nil {
		return Response{}, problem(409, "%s is closed, integrated or being dropped", task.ID)
	}
	c.remember(task)
	patched, err := c.s.patchCard(tx, c.a, &r, task)
	if err != nil {
		return Response{}, err
	}
	if err = c.destination(&patched, from, r); err != nil {
		return Response{}, err
	}
	c.remember(patched)
	c.stopForMove(&patched, task, from)
	c.retainIntegrations(&patched, from)
	tx.PutItem(patched)
	if err = validateGraph(tx, patched, task.Depends); err != nil {
		return Response{}, err
	}
	if from.OneShot {
		c.removeSingle(from, task.ID)
	}
	joined, err := c.s.joinAcceptance(tx, c.a, patched)
	if err != nil {
		return Response{}, err
	}
	to := Root(tx, patched)
	for _, p := range []Item{from, to} {
		if p.OneShot && p.ID == from.ID {
			continue
		}
		if err := deliveryCycle(tx, p, map[string]int{}); err != nil {
			return Response{}, err
		}
	}
	note := fmt.Sprintf("Moved %s from %s to %s.", task.ID, from.ID, to.ID)
	if patched.PR != "" {
		note += " " + keptPR(patched.PR)
	}
	for _, p := range []Item{from, to} {
		if p.OneShot {
			continue
		}
		if gap := planGap(p, tx.ItemsOfPlan(p.ID)); gap != "" {
			note += " " + p.ID + " " + gap + "."
		} else if change := c.newFinal(p); change != "" {
			note += " " + change
		}
	}
	c.tx.AppendUpdate(c.a, Request{ID: task.ID}, planMoved, note, c.now)
	if !from.OneShot && from.ApprovedVersion == 0 {
		// The card is no longer of from, whose approval has to follow this.
		c.tx.AppendUpdate(c.a, Request{ID: from.ID}, planLeft, fmt.Sprintf("%s moved to %s", task.ID, to.ID), c.now)
	}
	tx.AppendUpdate(c.a, Request{ID: task.ID, PinReason: r.PinReason}, "edited", patched.Body, c.now)
	return Response{Item: &patched, Updates: joined, Next: note}, nil
}

func (c *changing) destination(task *Item, from Item, r Request) error {
	tx := c.tx
	if r.Item.Plan == "" {
		if from.OneShot {
			return problem(409, "already a one-shot")
		}
		if issues := CardProblems(task.Body); len(issues) > 0 {
			return problem(400, "%s", strings.Join(issues, " and "))
		}
		out, err := c.s.create(tx, c.a, Request{Item: Item{Kind: "plan", Repo: task.Repo, Delivery: DeliveryTask, Title: task.Title, Word: task.Word, Body: oneShotBody}})
		if err != nil {
			return err
		}
		out.Item.OneShot = true
		task.Plan = out.Item.ID
		// The old plan may itself unblock a new prerequisite. Walk waits
		// with this task already outside it, including for setAfter.
		tx.PutItem(*task)
		if err := validateGraph(tx, *task, nil); err != nil {
			return err
		}
		after := task.Depends
		task.Depends = nil
		return c.s.startSingle(tx, c.a, out.Item, task.ID, after)
	}
	if r.Item.Plan == from.ID {
		return problem(409, "already in %s", from.ID)
	}
	task.Plan = r.Item.Plan
	if err := validateWork(tx, *task); err != nil {
		return err
	}
	c.s.carded(tx, c.a, task.Plan)
	if from.OneShot && !slices.Contains(r.Set, "depends") {
		for _, id := range from.After {
			if tx.item(id).Kind == "task" && !slices.Contains(task.Depends, id) {
				task.Depends = append(task.Depends, id)
			}
		}
	}
	return plannedCard(tx, *task)
}

// A wait on the managed plan follows its only task.
func (c *changing) removeSingle(from Item, id string) {
	for _, p := range append(c.tx.WaitingPlans(), c.tx.stoppedWaiting()...) {
		lists := [][]string{p.After, p.SessionAfter}
		if p.SessionStop != nil {
			lists = append(lists, p.SessionStop.After, p.SessionStop.SessionAfter)
		}
		found := false
		for _, list := range lists {
			if i := slices.Index(list, from.ID); i >= 0 {
				list[i], found = id, true
			}
		}
		if found {
			p.Version++
			c.tx.PutItem(p)
		}
	}
	// Keep the records. Restoring the empty plan must allow ordinary tasks.
	from.OneShot = false
	c.tx.PutItem(from)
	c.dropPlan(from, Drop{By: c.a.Name, At: c.now, Why: "Its only task moved to another plan", Delete: true})
}

func (c *changing) stopForMove(task *Item, old, from Item) {
	tx := c.tx
	director := tx.director(c.a.Name)
	why := directorText(director) + " moved the task to " + task.Plan
	if at, ok := tx.Attempt(task.Attempt); ok && at.State != "ended" && at.Ending != EndStopped {
		c.s.halt(tx, c.a, old, at, cause{who: why, director: director, dropped: true})
	} else {
		withdraw(tx, c.a, old, why, c.now)
		leaveFinal(tx, c.a, old, why, c.now)
		c.s.withdrawQuestions(tx, old, why)
	}
	if task.Attempt != "" && slices.ContainsFunc(tx.AttemptsFor(task.ID), func(at Attempt) bool { return at.Branch != "" || at.Window != "" }) {
		if base := TaskBase(from); !slices.Contains(task.PreviousBases, base) {
			task.PreviousBases = append(task.PreviousBases, base)
		}
	}
	if EffectiveDelivery(from) == DeliveryPlan {
		task.PR = ""
	}
	task.State = "todo"
	task.Version++
}

// A reviewed candidate on the new base ends the replay instructions.
// A window opening or a sync alone says nothing about the task edits.
func finishReplay(tx *Tx, task *Item) {
	if task.PreviousBases != nil {
		task.PreviousBases, task.ReplayCommits = nil, nil
		tx.PutItem(*task)
	}
}

// TaskBase identifies the upstream whose commits must stay out of a moved task.
func TaskBase(plan Item) string {
	if EffectiveDelivery(plan) == DeliveryPlan && plan.Integration != nil {
		return "origin/" + plan.Integration.Branch + " (" + plan.Integration.Tip + ")"
	}
	return "origin/HEAD"
}

const planMoved = "plan-moved"

// keptPR is what a move says of a pull request that came with the task: it is
// of the task's own branch, never the pull request of a plan in plan delivery.
func keptPR(pr string) string { return "Its pull request " + pr + " came with it." }

// An open task can have advanced its old branch by a sync or a final
// candidate. Keep those links on that plan. Its gate approvals cannot
// authorize delivery in the new plan.
func (c *changing) retainIntegrations(task *Item, from Item) {
	if EffectiveDelivery(from) != DeliveryPlan {
		return
	}
	moved, _ := c.tx.LatestUpdate(task.ID, planMoved)
	for u := range c.tx.UpdatesAfter(moved.ID, task.ID) {
		if u.Kind != KindIntegrated || u.Evidence == nil || u.Evidence.Source != EvidenceMachine {
			continue
		}
		c.tx.AppendUpdate(c.a, Request{ID: from.ID, ReplyTo: u.ID}, "retained-integration", "Retained "+u.Evidence.Head+" on the plan branch.", c.now)
		if !u.Evidence.sync() {
			task.ReplayCommits = append(task.ReplayCommits, u.Evidence.Head)
		}
	}
}
