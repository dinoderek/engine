package controlrun

import (
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// Recovery's hold settles the death: once the operator resumes the task,
// legacy dispatches it, and recovery neither diagnoses nor holds it again.
func TestTheOperatorsResumeOfARecoveryHoldIsLegacys(t *testing.T) {
	r := newDeathRig(t, recovery.Auto, true, answer{action: recovery.Hold, minutes: 20})
	dead := r.die(t, r.task, "panic")
	r.until(t, 4, "recovery holds the task", func() bool { return r.item(t, r.task.ID).Held })
	r.until(t, 3, "the hold is verified", func() bool { return r.only(t).State == control.IncidentClosed })
	held := r.item(t, r.task.ID)
	execute(t, r.c.Service, control.Request{Op: "task-resume", ID: held.ID, Version: held.Version})
	r.until(t, 3, "legacy dispatches the resumed task", func() bool { return r.currentOf(t, r.task.ID).ID != dead.ID })
	if n := len(r.incidents(t)); n != 1 || len(r.s.read()) != 1 {
		t.Errorf("after the resume: %d incidents, %d diagnoses", n, len(r.s.read()))
	}
}

// With every class registered, a later priority group's task nothing can
// take, which no incident watches, is told to the operator as in legacy.
func TestALaterGroupsUnstartableTaskIsStillNoticed(t *testing.T) {
	r := newDispatchRig(t, recovery.Auto)
	r.c.Recovery = []RecoveryClass{MergeRecovery(), DispatchRecovery(), DeathRecovery()}
	plan := control.Item{ID: r.task.Plan, Repo: r.task.Repo}
	first := priorityTask(t, r.c, plan, "P0")
	priorityTask(t, r.c, plan, "", r.task.ID, first.ID)
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		it, _ := tx.Item(r.task.ID)
		it.Requires = []string{"gpu"}
		tx.PutItem(it)
		return nil
	})
	r.pass(t)
	r.pass(t)
	if n := r.toOperator(t, r.task.ID, nowhereNotice); n != 1 {
		t.Errorf("nowhere notices %d, incidents %+v", n, r.incidents(t))
	}
}

// With the host class registered too, a host-wide loss is one host
// incident and one death incident: the host class decides for the host,
// the death class how its tasks go on, and they resume uncounted.
func TestAHostWideLossBesideTheHostClass(t *testing.T) {
	r := newDeathRigOf(t, recovery.Auto, true, 1, answer{action: recovery.Resume, kind: recovery.HostTarget, minutes: 20})
	r.c.Recovery = []RecoveryClass{MergeRecovery(), DispatchRecovery(), HostRecovery(), DeathRecovery()}
	r.s.targets = map[string]answer{string(recovery.Host): {action: recovery.Wait, kind: recovery.HostTarget, minutes: 20}}
	other := r.others[0]
	lost := map[string]string{r.task.ID: r.currentOf(t, r.task.ID).ID, other.ID: r.currentOf(t, other.ID).ID}
	r.h.status.Windows, r.h.status.TmuxStart = nil, 2000
	r.h.status.FreeSlots = 2
	for range 5 {
		r.pass(t)
	}
	classes := map[string]int{}
	for _, inc := range r.incidents(t) {
		if inc.Target == "" {
			classes[inc.Class+"/"+inc.Cause]++
		}
		if inc.Class == string(recovery.Death) && (len(inc.Actions) != 1 || inc.Actions[0].Action != string(recovery.Resume) || !inc.Escalated.IsZero()) {
			t.Errorf("the death incident did not resume the host: %+v", inc)
		}
	}
	if classes["death/"+reconcile.CauseHostLoss] != 1 || classes["host/"+reconcile.CauseLost] != 1 || len(classes) != 2 {
		t.Fatalf("fleet incidents %v", classes)
	}
	for id, at := range lost {
		if cur := r.currentOf(t, id); cur.ID == at || cur.State != "running" || r.attempt(t, at).Crashed {
			t.Errorf("%s was not resumed uncounted: %+v", id, cur)
		}
	}
}
