package controlrun

import (
	"testing"

	"github.com/dinoderek/engine/internal/control"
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
