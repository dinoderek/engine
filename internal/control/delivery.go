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
	// Full is the unnarrowed acceptance command.
	Full string `json:"full"`
	// FullRefresh requires the full command even for a clean sync or an
	// acceptance edit after a full pass.
	FullRefresh bool `json:"full_refresh,omitempty"`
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
	// Unread is a final merge call whose outcome was never read.
	Unread *UnreadMerge `json:"unread,omitempty"`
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

// deliveryFields refuses delivery fields on any request but a delivery, a plan
// creation and gates, which only the operator sets: the coordinator sets
// neither, an edit no mode and no command, and nobody an integration branch.
func deliveryFields(a Actor, r Request) error {
	i := r.Item
	recorded := i.Integration != nil || i.Integrated != nil || i.Final != nil || i.Delivered != nil || i.NoChange != nil
	if i.Delivery == "" && i.Gates == nil && !recorded && r.Op != "delivery" && r.Op != "gates" {
		return nil
	}
	if manages(a) != nil || a.Role == "worker" && (recorded || i.Gates != nil || r.Op == "gates") {
		return problem(403, "only the operator sets a gate contract, and only it or a session a delivery mode")
	}
	if recorded {
		return problem(400, "the server allocates a plan's integration branch and records its base, its tip, each task's integration, the finalisation turn, the delivery and a finish without a change")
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

// takesDelivery is the repository or plan that r gives another delivery mode,
// as far as its own record tells.
func takesDelivery(tx *Tx, r Request) (Item, error) {
	item, ok := tx.Item(r.ID)
	if !ok || item.Kind != "repo" && item.Kind != "plan" || r.Item.Kind != "" && r.Item.Kind != item.Kind {
		return Item{}, problem(404, "unknown repository or plan %s", r.ID)
	}
	if r.Version != item.Version {
		return Item{}, problem(409, "version is %d", item.Version)
	}
	mode := r.Item.Delivery
	if err := validMode(mode); err != nil {
		return Item{}, err
	}
	if item.OneShot {
		return Item{}, problem(409, "one-shots use task delivery")
	}
	if EffectiveDelivery(item) == mode {
		return Item{}, problem(409, "%s is already in %s delivery", item.ID, mode)
	}
	return item, nil
}

// setDelivery changes a repository's default delivery mode, which is the
// operator's and which no existing plan follows, or a plan's mode, which keeps
// its approval.
func (s Service) setDelivery(tx *Tx, a Actor, r Request) (Response, error) {
	item, err := takesDelivery(tx, r)
	if err != nil {
		return Response{}, err
	}
	was, mode := item, r.Item.Delivery
	if item.Kind == "plan" {
		if err := s.changePlanMode(tx, &item, r); err != nil {
			return Response{}, err
		}
	} else if mode == DeliveryPlan && item.Gates == nil {
		return Response{}, problem(409, "plan delivery needs a gate contract: set the repository's with engine repo gates")
	}
	item.Delivery = mode
	item.Version++
	tx.PutItem(item)
	text := deliveryText(item)
	if item.Kind == "plan" && item.ApprovedVersion == 0 {
		text += ", approval required before dispatch"
	}
	u := tx.AppendUpdate(a, r, "delivery", text, s.now())
	if item.Kind == "plan" {
		s.tellEdited(tx, a, item, was, item)
	}
	return Response{Item: &item, Updates: []Update{u}}, nil
}

// deliveryCycle refuses plan, as it would be stored, when one of its tasks
// would wait on itself: in plan delivery, a consumer outside the plan waits
// for the whole plan.
func deliveryCycle(tx *Tx, plan Item, versions map[string]int) error {
	tasks := tx.ItemsOfPlan(plan.ID)
	set := itemSet{plan.ID: plan}
	for _, t := range tasks {
		set[t.ID] = t
	}
	g := conversionGraph{overlay{tx, set}, versions}
	if waitsOn(g, plan, plan.After) {
		return problem(409, "%s would wait on itself in plan delivery", plan.ID)
	}
	for _, t := range tasks {
		if !Closed(t.State) && len(t.Depends) > 0 && waitsOn(g, t, t.Depends) {
			return problem(409, "%s would wait on itself in plan delivery: a task outside the plan that waits on one of its tasks waits for the whole plan", t.ID)
		}
	}
	return nil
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
	text := gatesText(g)
	if item.BehindRule != nil && len(g.Checks) == 0 {
		item.BehindRule = nil
		item.BehindMode = "strict"
		text += ". Returned to strict mode because no checks are named."
	}
	item.Version++
	tx.PutItem(item)
	tx.AppendUpdate(a, r, "gates", text, s.now())
	return Response{Item: &item}, nil
}

// validGates is g trimmed, when it has both commands and distinct check
// names, each one line.
func validGates(g *GateContract) (*GateContract, error) {
	if g == nil {
		return nil, problem(400, "a gate contract needs a focused and a full command")
	}
	out := GateContract{Focused: strings.TrimSpace(g.Focused), Full: strings.TrimSpace(g.Full), FullRefresh: g.FullRefresh}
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
	text := "gates: focused `" + g.Focused + "`, full `" + g.Full + "`, checks: " + cmp.Or(strings.Join(g.Checks, ", "), "none")
	if g.FullRefresh {
		text += ", acceptance refresh: full"
	}
	return text
}

// acceptanceGuard refuses a session's graph change that leaves a planned plan
// in plan delivery without one acceptance task (AcceptanceTask). The
// operator's is taken: the plan's delivery waits, and planGap says so.
func acceptanceGuard(tx *Tx, a Actor, plan Item) error {
	if plan.State != "planned" || a.Role == "operator" {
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
	if _, err := planAcceptance(tx, plan); err != nil {
		return problem(409, "plan delivery needs one acceptance task: %v", err)
	}
	return nil
}
