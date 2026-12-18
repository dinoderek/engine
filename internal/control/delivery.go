package control

import (
	"cmp"
	"slices"
	"strings"
	"time"
)

// The delivery modes: a PR per task, or one shared branch and one PR per plan.
const (
	DeliveryTask = "task"
	DeliveryPlan = "plan"
)

// GateContract is the operator's text for a repository's gates in plan
// delivery. The server stores and shows it and never runs it.
type GateContract struct {
	// Focused is the command a task runs on its candidate.
	Focused string `json:"focused"`
	// Full is the command the final candidate runs, unnarrowed.
	Full string `json:"full"`
	// Checks are the PR check names the final merge requires.
	Checks []string `json:"checks,omitempty"`
}

// Integration is a plan's integration branch: its name, allocated when plan
// delivery is first selected, and its base and tip, which only the
// coordinator records (RecordBranch, RecordIntegrated).
type Integration struct {
	Branch string `json:"branch"`
	Base   string `json:"base,omitempty"`
	Tip    string `json:"tip,omitempty"`
	// Missing holds the plan's integrations: the branch was gone from
	// origin, and has not been found again. Moved holds them too: the
	// branch was at this tip, which engine did not put there.
	Missing bool   `json:"missing,omitempty"`
	Moved   string `json:"moved,omitempty"`
	// Call is the coordinator's host call on the branch whose outcome is
	// not yet recorded. FailSince is when the branch's host ops began to
	// fail with no known outcome, zero once one answers.
	Call      *BranchCall `json:"call,omitempty"`
	FailSince time.Time   `json:"fail_since,omitzero"`
}

// Usable reports whether the plan's tasks can start from the branch and
// integrate into it: it has a recorded tip and no hold.
func (i *Integration) Usable() bool {
	return i != nil && i.Tip != "" && !i.Missing && i.Moved == ""
}

// Integrated reports whether the branch holds an integrated commit: a tip
// past its base.
func (i *Integration) Integrated() bool {
	return i != nil && i.Tip != "" && i.Tip != i.Base
}

// integrationPrefix is the namespace of integration branches. No task
// branch uses it (session.TaskBranchName).
const integrationPrefix = "engine-delivery/"

// EffectiveDelivery is a repository's or plan's delivery mode; a record
// without one is task delivery.
func EffectiveDelivery(i Item) string { return cmp.Or(i.Delivery, DeliveryTask) }

// deliveryFields refuses delivery fields on any request but the operator's
// delivery, gates and plan creation: workers, the coordinator and edits never
// set a mode or a command, and nobody sets an integration branch.
func deliveryFields(a Actor, r Request) error {
	i := r.Item
	recorded := i.Integration != nil || i.Integrated != nil || i.Final != nil || i.Delivered != nil
	if i.Delivery == "" && i.Gates == nil && !recorded && r.Op != "delivery" && r.Op != "gates" {
		return nil
	}
	if a.Role != "operator" {
		return problem(403, "only the operator sets a delivery mode or a gate contract")
	}
	if recorded {
		return problem(400, "the server allocates a plan's integration branch and records its base, its tip, each task's integration, the finalisation turn and the delivery")
	}
	switch {
	case r.Op == "delivery" && i.Gates == nil,
		r.Op == "gates" && i.Delivery == "",
		r.Op == "create" && i.Kind == "plan" && i.Gates == nil:
		return nil
	}
	return problem(400, "a delivery mode is set by plan create or delivery, a gate contract by repo gates")
}

func validMode(mode string) error {
	if mode != DeliveryTask && mode != DeliveryPlan {
		return problem(400, "delivery is %s or %s", DeliveryTask, DeliveryPlan)
	}
	return nil
}

// freezeDelivery sets a new plan's delivery: its own mode or else its
// repository's default, and a snapshot of the repository's gate contract.
func freezeDelivery(tx *Tx, plan *Item) error {
	repo := tx.item(plan.Repo)
	mode := cmp.Or(plan.Delivery, EffectiveDelivery(repo))
	if err := validMode(mode); err != nil {
		return err
	}
	plan.Delivery = mode
	plan.Gates = cloneGates(repo.Gates)
	if mode == DeliveryPlan {
		return selectPlanDelivery(tx, plan)
	}
	return nil
}

// selectPlanDelivery checks plan can take plan delivery, and allocates its
// integration branch unless it has one.
func selectPlanDelivery(tx *Tx, plan *Item) error {
	if plan.Gates == nil {
		plan.Gates = cloneGates(tx.item(plan.Repo).Gates)
	}
	if plan.Gates == nil {
		return problem(409, "plan delivery needs a gate contract: set the repository's with engine repo gates")
	}
	if plan.Integration == nil {
		plan.Integration = &Integration{Branch: integrationPrefix + plan.ID + "-" + Secret()[:8]}
	}
	return nil
}

func cloneGates(g *GateContract) *GateContract {
	if g == nil {
		return nil
	}
	c := *g
	c.Checks = slices.Clone(g.Checks)
	return &c
}

// setDelivery is the operator's change of a repository's default delivery
// mode, which no existing plan follows, or of a plan's mode, which keeps its
// approval.
func (s Service) setDelivery(tx *Tx, a Actor, r Request) (Response, error) {
	item, ok := tx.Item(r.ID)
	if !ok || item.Kind != "repo" && item.Kind != "plan" || r.Item.Kind != "" && r.Item.Kind != item.Kind {
		return Response{}, problem(404, "unknown repository or plan %s", r.ID)
	}
	if r.Version != item.Version {
		return Response{}, problem(409, "version is %d", item.Version)
	}
	mode := r.Item.Delivery
	if err := validMode(mode); err != nil {
		return Response{}, err
	}
	if EffectiveDelivery(item) == mode {
		return Response{}, problem(409, "%s is already in %s delivery", item.ID, mode)
	}
	if item.Kind == "plan" {
		if err := changePlanMode(tx, &item, mode); err != nil {
			return Response{}, err
		}
	} else if mode == DeliveryPlan && item.Gates == nil {
		return Response{}, problem(409, "plan delivery needs a gate contract: set the repository's with engine repo gates")
	}
	item.Delivery = mode
	item.Version++
	tx.PutItem(item)
	tx.AppendUpdate(a, r, "delivery", deliveryText(item), s.now())
	return Response{Item: &item}, nil
}

// changePlanMode checks plan can change to mode, and makes the change's
// other effects: a plan entering plan delivery keeps its gate contract
// snapshot, or takes its repository's if it has none.
func changePlanMode(tx *Tx, plan *Item, mode string) error {
	switch {
	case plan.State == "done":
		return problem(409, "%s is done", plan.ID)
	case plan.Integration.Integrated():
		return problem(409, "%s has an integrated commit: its delivery mode is fixed", plan.ID)
	case unsettled(tx, *plan):
		return problem(409, "%s has work in flight: stop it and let its executions end first", plan.ID)
	case mode == DeliveryTask:
		return nil
	}
	if err := selectPlanDelivery(tx, plan); err != nil {
		return err
	}
	planned := *plan
	planned.Delivery = mode
	if err := acceptanceGuard(tx, planned); err != nil {
		return err
	}
	return deliveryCycle(tx, planned)
}

// deliveryCycle refuses plan, as it would be stored, when one of its tasks
// would wait on itself: in plan delivery, a consumer outside the plan waits
// for the whole plan.
func deliveryCycle(tx *Tx, plan Item) error {
	tasks := tx.ItemsOfPlan(plan.ID)
	set := itemSet{plan.ID: plan}
	for _, t := range tasks {
		set[t.ID] = t
	}
	g := overlay{tx, set}
	for _, t := range tasks {
		if len(t.Depends) > 0 && waitsOn(g, t, t.Depends) {
			return problem(409, "%s would wait on itself in plan delivery: a task outside the plan that waits on one of its tasks waits for the whole plan", t.ID)
		}
	}
	return nil
}

// unsettled reports whether plan has an active execution, a call on its
// integration branch whose outcome is unrecorded, or a task running, in
// review, at a hard stop or in the merge queue.
func unsettled(tx *Tx, plan Item) bool {
	if active(tx, plan) || plan.Integration != nil && plan.Integration.Call != nil {
		return true
	}
	for _, t := range tx.ItemsOfPlan(plan.ID) {
		if _, queued := tx.QueueEntry(t.ID); queued || slices.Contains([]string{"running", "in-review", "needs-human"}, t.State) {
			return true
		}
	}
	return false
}

// setGates is the operator's replacement of a repository's gate contract.
// A plan keeps the snapshot it froze.
func (s Service) setGates(tx *Tx, a Actor, r Request) (Response, error) {
	item, ok := tx.Item(r.ID)
	if !ok || item.Kind != "repo" {
		return Response{}, problem(404, "unknown repository %s", r.ID)
	}
	if r.Version != item.Version {
		return Response{}, problem(409, "version is %d", item.Version)
	}
	g, err := validGates(r.Item.Gates)
	if err != nil {
		return Response{}, err
	}
	item.Gates = g
	item.Version++
	tx.PutItem(item)
	tx.AppendUpdate(a, r, "gates", gatesText(g), s.now())
	return Response{Item: &item}, nil
}

// validGates is g trimmed, when it has both commands and distinct check
// names, each one line.
func validGates(g *GateContract) (*GateContract, error) {
	if g == nil {
		return nil, problem(400, "a gate contract needs a focused and a full command")
	}
	out := GateContract{Focused: strings.TrimSpace(g.Focused), Full: strings.TrimSpace(g.Full)}
	if !oneLine(out.Focused, 1000) || !oneLine(out.Full, 1000) {
		return nil, problem(400, "a gate contract needs a focused and a full command, each one line of at most 1000 characters")
	}
	for _, c := range g.Checks {
		c = strings.TrimSpace(c)
		if !oneLine(c, 200) || slices.Contains(out.Checks, c) {
			return nil, problem(400, "check names are distinct, each one line of at most 200 characters")
		}
		out.Checks = append(out.Checks, c)
	}
	return &out, nil
}

func oneLine(s string, max int) bool {
	return s != "" && len(s) <= max && !strings.ContainsAny(s, "\r\n\x00")
}

func deliveryText(i Item) string {
	text := "delivery: " + i.Delivery
	if i.Kind == "plan" && i.Delivery == DeliveryPlan {
		text += ", branch " + i.Integration.Branch
	}
	return text
}

func gatesText(g *GateContract) string {
	return "gates: focused `" + g.Focused + "`, full `" + g.Full + "`, checks: " + cmp.Or(strings.Join(g.Checks, ", "), "none")
}

// acceptanceGuard refuses a plan in plan delivery whose tasks lack one
// acceptance task (AcceptanceTask), once it is planned: from then on no
// graph change may remove it.
func acceptanceGuard(tx *Tx, plan Item) error {
	if plan.State != "planned" {
		return nil
	}
	return requireAcceptance(tx, plan)
}

// requireAcceptance refuses a plan in plan delivery without one acceptance
// task.
func requireAcceptance(tx *Tx, plan Item) error {
	if EffectiveDelivery(plan) != DeliveryPlan {
		return nil
	}
	if _, err := AcceptanceTask(tx.ItemsOfPlan(plan.ID)); err != nil {
		return problem(409, "plan delivery needs one acceptance task: %v", err)
	}
	return nil
}
