package controlrun

import (
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// Recovery's hold settles the death: once the operator resumes the task,
// legacy dispatches it, and recovery neither diagnoses nor holds it again.
func TestTheOperatorsResumeOfARecoveryHoldIsLegacys(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
