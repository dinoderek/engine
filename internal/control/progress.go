package control

import (
	"slices"
	"time"
)

// A plan in plan delivery's derived facts, which the CLI and the dashboard
// both read: its branch, how far its tasks have landed, where it waits, and
// how much validation it ran. Reads fill them in (withDelivery); nothing
// stores them.

// How far a plan-delivery task has landed: on its plan's branch, or on the
// default branch.
const (
	LandedIntegrated = "integrated"
	LandedDelivered  = "delivered"
	// LandedNoChange is a task finished without a change: nothing to land.
	LandedNoChange = "no-change"
)

// Where a plan in plan delivery waits (DeliveryWait.Reason).
const (
	// WaitUncreatedBranch, WaitMissingBranch and WaitMovedBranch hold the
	// whole plan: its branch is not created yet, gone from origin, or at a
	// tip engine did not put it at.
	WaitUncreatedBranch = "uncreated-branch"
	WaitMissingBranch   = "missing-branch"
	WaitMovedBranch     = "moved-branch"
	// WaitIntegration is a task's request waiting in the plan's integration
	// queue; WaitRefresh a task, or the final request, rebuilding on a new
	// tip or base.
	WaitIntegration = "integration-queue"
	WaitRefresh     = "refresh"
	// WaitFinalTurn is the acceptance task waiting for its repository's
	// finalisation turn: another plan (Item) holds or is offered it, or,
	// without an Item, engine has yet to give it to the task.
	WaitFinalTurn = "final-turn"
	// WaitFullGate is the acceptance task holding the turn with no final
	// request standing; WaitMerge its final request in the merge queue.
	WaitFullGate = "full-gate"
	WaitMerge    = "merge"
	// WaitConsumers is a plan or task outside the plan (Item) waiting for
	// its delivery.
	WaitConsumers = "consumers"
)

// DeliveryProgress is a plan in plan delivery's derived facts.
type DeliveryProgress struct {
	Turn string `json:"turn,omitempty"`
	// Branch, Base and Tip are its integration branch's.
	Branch string `json:"branch"`
	Base   string `json:"base,omitempty"`
	Tip    string `json:"tip,omitempty"`
	// Tasks counts its tasks; Integrated those on its branch and not yet
	// delivered, Delivered those on the default branch.
	Tasks      int `json:"tasks"`
	Integrated int `json:"integrated"`
	Delivered  int `json:"delivered"`
	// NoChange is how many finished without a change to land.
	NoChange int `json:"no_change,omitempty"`
	// Waiting is where it waits, in the order of DeliveryWait's reasons.
	Waiting    []DeliveryWait `json:"waiting,omitempty"`
	Validation Validation     `json:"validation"`
}

// DeliveryWait is one place a plan waits: Reason, the plan's own task it
// concerns, if any, and the item outside the plan it concerns, if any.
type DeliveryWait struct {
	ItemName string `json:"item_name,omitempty"`
	TaskName string `json:"task_name,omitempty"`
	Reason   string `json:"reason"`
	Task     string `json:"task,omitempty"`
	Item     string `json:"item,omitempty"`
}

// Validation tallies the gates a plan's executions attested, focused and
// full kept apart.
type Validation struct {
	Focused GateTally `json:"focused"`
	Full    GateTally `json:"full"`
}

// GateTally is how many gates of one scope ran, passed or failed, and the
// seconds they took together.
type GateTally struct {
	Count   int   `json:"count"`
	Seconds int64 `json:"seconds"`
}

// Tally is the validation in evs: each gate a worker attested, once however
// often it was attested again (fingerprinted as FullGates does), by scope.
func Tally(evs []Evidence) Validation {
	var out Validation
	seen := map[string]bool{}
	for _, ev := range evs {
		key := fingerprint([]any{ev.Scope, ev.Head, ev.Tree, ev.Runs, ev.Started, ev.Ended})
		if ev.Source != EvidenceWorker || len(ev.Runs) == 0 || seen[key] {
			continue
		}
		seen[key] = true
		t := &out.Focused
		if ev.Scope == ScopeFull {
			t = &out.Full
		} else if ev.Scope != ScopeFocused {
			continue
		}
		t.Count++
		t.Seconds += int64(ev.Ended.Sub(ev.Started) / time.Second)
	}
	return out
}

// Landed is how far task, of plan in plan delivery, has landed: delivered
// once on the default branch (its plan delivered, or overridden to done, or
// merged before the plan changed mode), integrated while only on the plan's
// branch, no change when it finished without one, else nothing.
func Landed(plan, task Item) string {
	switch {
	case EffectiveDelivery(plan) != DeliveryPlan || task.State != "done":
		return ""
	case task.NoChange != nil:
		return LandedNoChange
	case task.Integrated != nil && plan.Delivered == nil && plan.State != "done":
		return LandedIntegrated
	}
	return LandedDelivered
}

// planProgress is plan's derived facts, without its validation, which
// costs a scan of its tasks' updates and only a plan's own read needs.
func planProgress(tx *Tx, plan Item, tasks []Item) DeliveryProgress {
	out := DeliveryProgress{Tasks: counted(tasks)}
	if in := plan.Integration; in != nil {
		out.Branch, out.Base, out.Tip = in.Branch, in.Base, in.Tip
	}
	for _, t := range tasks {
		switch Landed(plan, t) {
		case LandedIntegrated:
			out.Integrated++
		case LandedDelivered:
			out.Delivered++
		case LandedNoChange:
			out.NoChange++
		}
	}
	if plan.Delivered == nil && plan.State == "planned" {
		out.Waiting = planWaits(tx, plan, tasks)
		for _, f := range tx.FinalByHost(tx.item(plan.Repo)) {
			if f.Holder != nil && (f.Holder.Plan == plan.ID || slices.ContainsFunc(f.Waiting, func(w FinalTurn) bool { return w.Plan == plan.ID })) {
				out.Turn = f.turnSummary()
			}
		}
	}
	return out
}

// planWaits is where plan, planned and not delivered, waits: on its branch,
// its integration queue, its acceptance task's finalisation, and the
// consumers outside it that wait for its delivery.
func planWaits(tx *Tx, plan Item, tasks []Item) []DeliveryWait {
	var out []DeliveryWait
	switch in := plan.Integration; {
	case in == nil || in.Tip == "":
		out = append(out, DeliveryWait{Reason: WaitUncreatedBranch})
	case in.Missing:
		out = append(out, DeliveryWait{Reason: WaitMissingBranch})
	case in.Moved != "":
		out = append(out, DeliveryWait{Reason: WaitMovedBranch})
	}
	for _, e := range tx.QueueOf(plan.ID) {
		reason := WaitIntegration
		if e.Phase == QueueRefresh {
			reason = WaitRefresh
		}
		out = append(out, DeliveryWait{Reason: reason, Task: e.Task})
	}
	if acc, err := finalTask(plan, tasks); err == nil {
		out = append(out, finalWaits(tx, plan, acc)...)
	}
	return append(out, consumers(tx, plan, tasks)...)
}

// finalWaits is where acc, plan's acceptance task, waits in its
// repository's finalisation: for the turn, which another plan may hold, for
// acceptance validation, or for its final request's merge or refresh.
func finalWaits(tx *Tx, plan Item, acc string) []DeliveryWait {
	f := tx.turnOf(tx.item(plan.Repo), acc)
	switch waits := slices.ContainsFunc(f.Waiting, func(w FinalTurn) bool { return w.Task == acc }); {
	case waits && f.Holder != nil:
		return []DeliveryWait{{Reason: WaitFinalTurn, Task: acc, Item: f.Holder.Plan}}
	case waits, f.Holder != nil && f.Holder.Pending():
		return []DeliveryWait{{Reason: WaitFinalTurn, Task: acc}}
	case f.Holder == nil:
		return nil
	}
	e, queued := tx.QueueEntry(acc)
	switch {
	case !queued || e.Plan != "" || f.Holder.Request == 0 || e.Request != f.Holder.Request:
		return []DeliveryWait{{Reason: WaitFullGate, Task: acc}}
	case e.Phase == QueueRefresh:
		return []DeliveryWait{{Reason: WaitRefresh, Task: acc}}
	}
	return []DeliveryWait{{Reason: WaitMerge, Task: acc}}
}

// consumers are the plans and tasks outside plan that wait for its
// delivery: a plan waiting on it or on one of its tasks, and an unfinished
// task depending on one of its integrated tasks.
func consumers(tx *Tx, plan Item, tasks []Item) []DeliveryWait {
	own := map[string]bool{plan.ID: true}
	var integrated []string
	for _, t := range tasks {
		own[t.ID] = true
		if t.Integrated != nil {
			integrated = append(integrated, t.ID)
		}
	}
	var out []DeliveryWait
	for _, p := range tx.WaitingPlans() {
		if p.ID != plan.ID && slices.ContainsFunc(p.After, func(id string) bool { return own[id] }) {
			out = append(out, DeliveryWait{Reason: WaitConsumers, Item: p.ID})
		}
	}
	for _, t := range tx.DependantsOf(integrated) {
		if t.Plan != plan.ID && !Closed(t.State) {
			out = append(out, DeliveryWait{Reason: WaitConsumers, Item: t.ID})
		}
	}
	return out
}

// TaskWait is the reason in waits that concerns task, or empty.
func TaskWait(waits []DeliveryWait, task string) string {
	for _, w := range waits {
		if w.Task == task {
			return w.Reason
		}
	}
	return ""
}

// withDelivery is items as a read returns them, with the derived delivery
// facts of each plan in plan delivery (its Progress, validation included)
// and of each of their tasks (Landed and DeliveryWait). Each plan's facts
// are derived once for all of its tasks.
func withDelivery(tx *Tx, items []Item) []Item {
	type facts struct {
		plan     Item
		progress DeliveryProgress
	}
	byPlan := map[string]*facts{}
	of := func(id string) *facts {
		if f, ok := byPlan[id]; ok {
			return f
		}
		var f *facts
		if plan, ok := tx.Item(id); ok && plan.Kind == "plan" && EffectiveDelivery(plan) == DeliveryPlan {
			f = &facts{plan, planProgress(tx, plan, tx.ItemsOfPlan(id))}
		}
		byPlan[id] = f
		return f
	}
	out := slices.Clone(items)
	for i, it := range out {
		switch {
		case it.Kind == "plan" && EffectiveDelivery(it) == DeliveryPlan:
			p := of(it.ID).progress
			p.Validation = Tally(PlanEvidence(tx, it.ID))
			out[i].Progress = &p
		case it.Kind == "task" && it.Plan != "":
			if f := of(it.Plan); f != nil {
				out[i].Landed = Landed(f.plan, it)
				out[i].DeliveryWait = TaskWait(f.progress.Waiting, it.ID)
			}
		}
	}
	return out
}
