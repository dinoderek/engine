package controlrun

import (
	"slices"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// sawLimits settles, once a pass, the fleet questions about the task
// sessions of coordinated plans that wait on a usage limit: it asks about
// those that could move, runs the operator's answers and resolves questions
// whose sessions are no longer limited, on each host read in full
// (control.Service.SawLimits). It runs before the plans decide, so a session
// a question covers sends no far-reset notice.
func (c *Coordinator) sawLimits(fleet reconcile.Fleet) {
	f := fleet
	var tasks []reconcile.Item
	asked := map[string]bool{}
	var reads []control.LimitRead
	err := read(c.Service.Store, func(tx *control.Tx) error {
		f.Now, f.Limits, f.Hosts = c.now(), control.HarnessLimits(tx), pausedHosts(tx, fleet.Hosts, c.now())
		f = applyBackendBalance(tx, f)
		for _, root := range tx.CoordinatedItems() {
			if root.Kind == "task" {
				tasks = append(tasks, c.limitQuestionItem(tx, root, f))
			}
			for _, t := range Tasks(tx, root.ID) {
				tasks = append(tasks, c.limitQuestionItem(tx, t, f))
			}
		}
		for _, h := range f.Hosts {
			asked[h.Name] = len(tx.Host(h.Name).Limits) > 0
		}
		reads = c.limitReads(tx, f, tasks)
		return nil
	})
	if err != nil {
		c.log("limits: %v", err)
		return
	}
	for _, h := range f.Hosts {
		var mine []control.LimitRead
		for _, r := range reads {
			if r.Host == h.Name {
				mine = append(mine, r)
			}
		}
		if h.Unreachable != "" || h.Status.RunsError != "" || len(mine) == 0 && !asked[h.Name] {
			continue
		}
		if err := c.Service.SawLimits(h.Name, mine); err != nil {
			c.log("limits of %s: %v", h.Name, err)
		}
	}
}

// limitQuestionItem excludes an auto spell from new questions. The old
// question, if recorded, continues through its normal answer or resolution.
func (c *Coordinator) limitQuestionItem(tx *control.Tx, item control.Item, f reconcile.Fleet) reconcile.Item {
	t := withSession(tx, item, f)
	if c.autoLimit(tx, t) {
		t.Session = nil
	}
	return t
}

func (c *Coordinator) limitReads(tx *control.Tx, f reconcile.Fleet, tasks []reconcile.Item) []control.LimitRead {
	reads := reconcile.LimitChoices(f, tasks)
	if c.RecoveryPolicy().Class(recovery.Limit).Mode == recovery.Advise {
		for i := range reads {
			c.addLimitAdvice(tx, f, tasks, &reads[i])
		}
	}
	return reads
}

// addLimitAdvice lets the initial single-task question carry the first
// diagnosis. Group questions and already asked choices need no delay.
func (c *Coordinator) addLimitAdvice(tx *control.Tx, f reconcile.Fleet, tasks []reconcile.Item, r *control.LimitRead) {
	if !r.Room || len(r.Tasks) != 1 || tx.Host(r.Host).Limits[r.Harness].Question != 0 {
		return
	}
	id := r.Tasks[0]
	i := slices.IndexFunc(tasks, func(t reconcile.Item) bool { return t.ID == id })
	key := reconcile.LimitKey(id, tasks[i].Current.ID)
	if !c.recovers(tx, key) {
		return
	}
	inc, _ := tx.OpenIncident(key)
	if n := len(inc.Rounds); n == 0 || n == 1 && inc.Rounds[0].Ended.IsZero() {
		r.Room = false
		return
	}
	applyLimitAdvice(reconcile.View{Now: f.Now, Fleet: f, Tasks: tasks[i : i+1]}, inc, r)
}

func applyLimitAdvice(v reconcile.View, inc control.Incident, r *control.LimitRead) {
	if len(inc.Actions) == 0 {
		return
	}
	a := inc.Actions[len(inc.Actions)-1]
	if a.Status != control.ActionProposed {
		return
	}
	switch recovery.Action(a.Action) {
	case recovery.Wait, recovery.Resume:
		r.Wait = true
	case recovery.Move:
		h, name, ok := v.LimitDestination(r.Tasks[0])
		if !ok {
			return
		}
		r.Wait, r.MoveHost, r.MoveHarness = false, h, name
	default:
		return
	}
	r.Advice = recovery.Clip(a.Reason, 400)
}
