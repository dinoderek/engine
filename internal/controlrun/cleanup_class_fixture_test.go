package controlrun

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
)

// cleanHost is a diagnosing host whose next fails releases fail and whose
// check of a run's work answers work, or workErr.
type cleanHost struct {
	*diagHost
	fails     int
	work      hostops.Work
	workErr   error
	workCalls int
}

func (h *cleanHost) Release(name string, outcome hostops.Outcome, head string) (hostops.Released, error) {
	if h.fails > 0 {
		h.fails--
		return hostops.Released{}, errors.New("tmux is busy")
	}
	return h.host.Release(name, outcome, head)
}

func (h *cleanHost) CheckWork(string, string) (hostops.Work, error) {
	h.workCalls++
	return h.work, h.workErr
}

// cleanupRig is a coordinator whose task has just merged, its session
// waiting in its window on devbox with its branch recorded, the cleanup
// class registered, the recovery policy in mode and a fake clock.
type cleanupRig struct {
	c      *Coordinator
	h      *cleanHost
	task   control.Item
	worker control.Actor
	start  time.Time
	now    time.Time
}

func newCleanupRig(t *testing.T, mode recovery.Mode) *cleanupRig {
	t.Helper()
	c, m, task, worker := merged(t)
	h := &cleanHost{diagHost: &diagHost{host: m.host}, work: hostops.Work{Head: reviewedHead}}
	r := &cleanupRig{c: c, h: h, task: task, worker: worker, start: c.Service.Now(), now: c.Service.Now()}
	r.answer(recovery.Wait, 5)
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(task.ID)
		at, _ := tx.Attempt(item.Attempt)
		at.Branch = "task/demo-3"
		tx.PutAttempt(at)
		return nil
	})
	c.Service.Now = func() time.Time { return r.now }
	c.Client = func(hosts.Host) remote.Client { return h }
	c.Recovery = []RecoveryClass{CleanupRecovery()}
	c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: mode})
	return r
}

// pass runs a pass and waits for the diagnoses it dispatched to reply.
func (r *cleanupRig) pass(t *testing.T) {
	t.Helper()
	pass(t, r.c)
	r.c.state().wg.Wait()
}

// passTo runs a pass a minute until d after the rig's start.
func (r *cleanupRig) passTo(t *testing.T, d time.Duration) {
	t.Helper()
	for r.now.Before(r.start.Add(d)) {
		r.now = r.now.Add(time.Minute)
		r.pass(t)
	}
}

// answer has every diagnosis decide action, next check in minutes.
func (r *cleanupRig) answer(action recovery.Action, minutes int) {
	r.h.answer = decide(action, minutes)
}

// incidents are every cleanup incident, oldest first.
func (r *cleanupRig) incidents(t *testing.T) []control.Incident {
	t.Helper()
	var out []control.Incident
	if err := read(r.c.Service.Store, func(tx *control.Tx) error {
		out = append(tx.ClosedIncidents(50), tx.OpenIncidents()...)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(out, func(a, b control.Incident) int { return control.Number(a.ID) - control.Number(b.ID) })
	return out
}

// only is the one incident there is.
func (r *cleanupRig) only(t *testing.T) control.Incident {
	t.Helper()
	all := r.incidents(t)
	if len(all) != 1 {
		t.Fatalf("incidents: %+v", all)
	}
	return all[0]
}

// attempt is the task's current attempt.
func (r *cleanupRig) attempt(t *testing.T) control.Attempt {
	t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	return st.Attempts[st.Items[r.task.ID].Attempt]
}

// coordinating reports whether the task's plan is still coordinated.
func (r *cleanupRig) coordinating(t *testing.T) bool {
	t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	return st.Items[r.task.Plan].Coordinating
}

// told counts the operator's notices on the task that hold text.
func (r *cleanupRig) told(t *testing.T, text string) int {
	t.Helper()
	n := 0
	for _, u := range operatorNotices(t, r.c, r.task.ID) {
		if strings.Contains(u.Body, text) {
			n++
		}
	}
	return n
}

// background has the session's window run only a background job.
func (r *cleanupRig) background(on bool) {
	w := &r.h.status.Windows[0]
	w.Background = on
	if on {
		w.State = "working"
	} else {
		w.State = "waiting"
	}
}
