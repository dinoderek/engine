package control

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// KindOverride is the update of a status the operator set by hand.
const KindOverride = "override"

// sessionStates are the task states that say what a session is doing: only a
// task with one can be in them.
var sessionStates = []string{"running", "in-review", "needs-human"}

// overrideStates are the states the operator can set by hand, by kind. A drop
// ends more than a state does, so dropped is engine drop's.
var overrideStates = map[string][]string{
	"plan": {"prepare", "approved", "planned", "done"},
	"task": append([]string{"todo", "failed", "done"}, sessionStates...),
}

// override sets a plan's or task's state to r.State by the operator's word
// (r.Body says why), whatever state it is in and however it delivers: the way
// out when what happened outside engine left a record no other operation can
// correct. What the old state held ends with it, as a stop or a move of state
// ends it: the session, queue place, finalisation turn and open questions. It
// records no integration or delivery, which only the coordinator verifies.
func (s Service) override(tx *Tx, a Actor, r Request) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	item, ok := tx.Item(r.ID)
	if !ok {
		return Response{}, problem(404, "unknown item")
	}
	if err := given(r, item); err != nil {
		return Response{}, err
	}
	why, err := stopWhy(r)
	if err != nil {
		return Response{}, err
	}
	if why == "" {
		return Response{}, problem(400, "an override says why")
	}
	if err := overridable(tx, item, r); err != nil {
		return Response{}, err
	}
	c := s.changing(tx, a)
	c.remember(item)
	if item.Kind == "plan" {
		c.overridePlan(item, r, why)
	} else {
		c.overrideTask(item, r, why)
	}
	c.incomplete()
	return c.response(r), nil
}

// overridable refuses an override that names no state of item's kind, would
// leave a record that contradicts itself, or races a change under way. Each
// refusal names what makes it possible.
func overridable(tx *Tx, item Item, r Request) error {
	states := overrideStates[item.Kind]
	if len(states) == 0 {
		return problem(400, "only a plan or a task has a status to override")
	}
	if err := noIdea(tx, item, "override"); err != nil {
		return err
	}
	if r.State == StateCancelled || r.State == "dropped" {
		return dropInstead(tx, item)
	}
	switch {
	case !slices.Contains(states, r.State):
		return problem(400, "a %s's status is one of %s", item.Kind, strings.Join(states, ", "))
	case item.Deleted != nil:
		return problem(409, "%s is deleted: bring it back with engine restore %s", item.ID, item.ID)
	case item.Dropped != nil && item.Dropped.Pending:
		return problem(409, "%s is about to be dropped: call that off with engine reopen %s", item.ID, item.ID)
	case item.PlanMove != nil && !r.Force:
		return problem(409, "%s is moving to another plan once its merge or integration ends, which engine run %s settles; --force calls the move off", item.ID, item.Plan)
	case item.State == r.State:
		return problem(409, "%s is already %s", item.ID, item.State)
	case item.State == StateCancelled && r.State != "done":
		return problem(409, "%s is dropped: bring it back with engine reopen %s", item.ID, item.ID)
	case r.Item.PR != "" && r.State != "done":
		return problem(400, "only done takes a PR")
	case r.Item.PR != "" && !completionPR(r.Item.PR, tx.item(item.Repo).Slug):
		return problem(400, "a GitHub PR URL for this repository is required")
	}
	if item.Kind == "plan" {
		return overridablePlan(tx, item, r)
	}
	return overridableTask(tx, item, r)
}

// dropInstead refuses to override item to dropped, naming what drops it.
func dropInstead(tx *Tx, item Item) error {
	switch {
	case item.State == StateCancelled:
		return problem(409, "%s is already dropped", item.ID)
	case item.Dropped != nil && item.Dropped.Pending:
		return problem(409, "%s is already to be dropped, once its merge or launch ends", item.ID)
	case item.State != "done":
		return problem(400, "engine drop %s drops it", item.ID)
	case Root(tx, item).Delivered != nil:
		return problem(409, "%s is delivered: its work is on the default branch, so it stays done", item.ID)
	}
	return problem(400, "%s is done: override it to an open status, then engine drop %s", item.ID, item.ID)
}

// overrideField refuses a force on any operation but an override, which it
// lets end a launch of unknown outcome, or a plan move that never settles.
func overrideField(r Request) error {
	if r.Force && r.Op != KindOverride {
		return problem(400, "only override takes a force")
	}
	return nil
}

func overridablePlan(tx *Tx, plan Item, r Request) error {
	if r.State != "done" {
		if plan.Delivered != nil {
			return problem(409, "%s is delivered: its work is on the default branch, so add more to another plan", plan.ID)
		}
		if err := workable(tx, plan); err != nil {
			return err
		}
		return launching(tx, plan, r)
	}
	var open []string
	for _, t := range tx.ItemsOfPlan(plan.ID) {
		if !Closed(t.State) {
			open = append(open, t.ID)
		}
	}
	if len(open) > 0 {
		return problem(409, "%s has open tasks: override or drop %s first", plan.ID, strings.Join(open, ", "))
	}
	return launching(tx, plan, r)
}

func overridableTask(tx *Tx, task Item, r Request) error {
	if slices.Contains(sessionStates, r.State) && !active(tx, task) {
		return problem(409, "%s has no session to be %s: override it to todo, and engine starts one", task.ID, r.State)
	}
	if at, ok := unlaunched(tx, task); ok && slices.Contains(sessionStates, r.State) {
		return problem(409, "%s's session has not started on %s, so it cannot be %s: override it to todo with --force to end the launch", task.ID, at.Host, r.State)
	}
	if r.State != "done" {
		if plan := tx.item(task.Plan); plan.State == "done" && plan.Delivered == nil {
			return problem(409, "%s's plan %s is done: override the plan to planned first", task.ID, plan.ID)
		}
		if err := (&changing{tx: tx}).hosted(task); err != nil {
			return err
		}
	}
	return launching(tx, task, r)
}

// launching refuses to override item while its launch is in flight: the host
// may still open a window no record would name, which a force accepts.
func launching(tx *Tx, item Item, r Request) error {
	if at, ok := unlaunched(tx, item); ok && !r.Force {
		return problem(409, "%s's launch on %s is in flight, or its outcome is unresolved: override it once its session has started. "+
			"If it never does, --force ends the launch, and a window that host may still open is yours to close", item.ID, at.Host)
	}
	return nil
}

// unlaunched is item's launch still in flight, or of unknown outcome.
func unlaunched(tx *Tx, item Item) (Attempt, bool) {
	at, _ := tx.Attempt(item.Attempt)
	return at, at.State == "dispatching" && !RefusedDispatch(at)
}

func (c *changing) overrideTask(task Item, r Request, why string) {
	was := task.State
	var notes []string
	if r.State != "done" {
		if on := c.landing(task); on != "" {
			notes = append(notes, "Its "+on+" is under way: if it lands, the task is done after all.")
		}
	}
	if task.PlanMove != nil {
		task.PlanMove = nil
		c.tx.PutItem(task)
		notes = append(notes, "Its move to another plan is called off.")
	}
	if slices.Contains(sessionStates, r.State) {
		c.keepSession(task, r.State)
	} else {
		var ended []string
		task, ended = c.endWork(task, r.State, why)
		notes = append(notes, ended...)
	}
	task = undropped(task)
	if r.State == "done" {
		task.Held, task.HeldBy = false, ""
		if r.Item.PR != "" {
			task.PR = r.Item.PR
		}
	} else if in := task.Integrated; in != nil {
		// The record stays with the commit: done again, the task still waits
		// for the plan's delivery, and a new integration replaces it.
		notes = append(notes, fmt.Sprintf("Its commit %s stays on the plan's branch.", in.Commit))
	}
	if r.State != "done" {
		task.NoChange = nil
	}
	c.setState(task, was, r.State, why)
	if r.State == "todo" && task.Held {
		notes = append(notes, fmt.Sprintf("It is held: engine task resume %s.", task.ID))
	}
	c.set(task.ID, r.State, notes...)
}

// landing is the call under way that could still land task, or "".
func (c *changing) landing(task Item) string {
	if in := Root(c.tx, task).Integration; in != nil && in.Call != nil && in.Call.Task == task.ID {
		return "integration"
	}
	if e, ok := c.tx.QueueEntry(task.ID); ok && e.Phase == QueueCheck {
		return "merge"
	}
	return ""
}

// keepSession ends what task's old state held and want does not, leaving its
// session running, as the session's own change of state does.
func (c *changing) keepSession(task Item, want string) {
	why := "the operator set the task to " + want
	if want == "running" {
		withdraw(c.tx, c.a, task, why, c.now)
	}
	finalState(c.tx, c.a, task, want, c.now)
	if want != "needs-human" {
		c.s.withdrawQuestions(c.tx, task, why)
	}
}

// endWork ends item's session, if it has one, and takes it out of its queues
// and turn, withdrawing its questions. The coordinator closes the window, and
// keeps the worktree and branch, as after a stop.
func (c *changing) endWork(item Item, want, why string) (Item, []string) {
	who := fmt.Sprintf("the operator set the %s to %s", item.Kind, want)
	if at, ok := unlaunched(c.tx, item); ok {
		// Ended as a launch that never happened, not as a stop: no window is
		// recorded, so no release would ever let the next dispatch go.
		at.Launching = false
		c.s.endUnlaunched(c.tx, c.a, at, because(who, why))
		item = c.tx.item(item.ID)
		withdraw(c.tx, c.a, item, who, c.now)
		leaveFinal(c.tx, c.a, item, who, c.now)
		c.s.withdrawQuestions(c.tx, item, who)
		return c.tx.item(item.ID), []string{fmt.Sprintf("Ended its launch on %s, whose outcome is unknown: close the window if that host opened one.", at.Host)}
	}
	at, ok := c.tx.Attempt(item.Attempt)
	if ok && at.State != "ended" && at.Ending != EndStopped {
		out := c.s.halt(c.tx, c.a, item, at, cause{who: who, why: why, dropped: true})
		return *out.Item, []string{fmt.Sprintf("Stopped its session on %s: its worktree and branch are kept.", at.Host)}
	}
	withdraw(c.tx, c.a, item, who, c.now)
	leaveFinal(c.tx, c.a, item, who, c.now)
	c.s.withdrawQuestions(c.tx, item, who)
	return item, nil
}

func (c *changing) overridePlan(plan Item, r Request, why string) {
	was := plan.State
	var notes []string
	if r.State == "done" {
		plan, notes = c.endWork(plan, r.State, why)
		plan = undropped(plan)
		if r.Item.PR != "" {
			plan.PR = r.Item.PR
		}
		plan.After, plan.SessionAfter, plan.AfterNotice, plan.AfterSince, plan.SessionStop = nil, nil, "", time.Time{}, nil
		if in := plan.Integration; in != nil && plan.Delivered == nil {
			notes = append(notes, fmt.Sprintf("No delivery is recorded, so engine keeps its branch %s and its tasks' worktrees: remove them yourself.", in.Branch))
		}
	} else {
		if _, ok := unlaunched(c.tx, plan); ok {
			plan, notes = c.endWork(plan, r.State, why)
		}
		var opened []string
		plan, opened = c.openPlan(plan, r.State, was)
		notes = append(notes, opened...)
	}
	c.setState(plan, was, r.State, why)
	if plan = c.tx.item(plan.ID); r.State == "done" && was != StateCancelled {
		c.s.planEnded(c.tx, plan)
	} else if link := plan.Initiative; was == "done" && link != nil {
		c.s.planBack(c.tx, link.ID, plan.ID)
	}
	if gap := planGap(plan, c.tx.ItemsOfPlan(plan.ID)); gap != "" {
		notes = append(notes, plan.ID+" "+gap+".")
	}
	c.set(plan.ID, r.State, notes...)
}

// openPlan is plan, which was at was, open at want. One set to prepare, or
// brought back from done, starts nothing until it is run, so that no pass acts
// on it before the operator has corrected its tasks.
func (c *changing) openPlan(plan Item, want, was string) (Item, []string) {
	plan.NoChange, plan.SessionStop = nil, nil // it stands as the operator says now
	if was == "done" {
		plan.Initiative = plan.Initiative.reopened()
	}
	if (was == "done" || want == "prepare") && plan.Coordinating {
		plan.Coordinating, plan.StoppedAt = false, c.now
		c.tx.dropCauses(plan.ID)
	}
	if want == "prepare" {
		plan.After, plan.SessionAfter, plan.AfterNotice, plan.AfterSince = nil, nil, "", time.Time{}
		return plan, []string{"It awaits approval. Sessions already running go on: engine task stop ends one."}
	}
	if plan.ApprovedVersion == 0 {
		plan.ApprovedVersion = plan.Version
	}
	plan.Initiative = plan.Initiative.plan()
	if !plan.Coordinating {
		return plan, []string{fmt.Sprintf("It starts when you run it: engine run %s.", plan.ID)}
	}
	return plan, nil
}

// setState stores item at want, told as an override of was.
func (c *changing) setState(item Item, was, want, why string) {
	item.State = want
	c.put(item, KindOverride, fmt.Sprintf("the operator overrode %s to %s, because: %s", StateWord(was), want, why))
}
