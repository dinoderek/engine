package controlrun

import (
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

// dispatchRig is a coordinator with one todo task, the dispatch class
// registered, the recovery policy in mode and a fake clock. devbox takes
// the task first; mac has no slot until a test gives it one. Either
// diagnoses, so diagnoses run on mac while devbox cannot be read.
type dispatchRig struct {
	c      *Coordinator
	devbox *host
	mac    *host
	diags  []*diagHost
	task   control.Item
	start  time.Time
	now    time.Time
}

func newDispatchRig(t *testing.T, mode recovery.Mode) *dispatchRig {
	t.Helper()
	return newRig(t, mode, false)
}

// newPlannerRig is newDispatchRig with no task: its plan's first pass
// dispatches the planner.
func newPlannerRig(t *testing.T, mode recovery.Mode) *dispatchRig {
	t.Helper()
	return newRig(t, mode, true)
}

func newRig(t *testing.T, mode recovery.Mode, planner bool) *dispatchRig {
	t.Helper()
	c, devbox, _, plan, task := setup(t)
	if planner {
		mutate(t, c.Service.Store, func(tx *control.Tx) error { tx.DeleteItem(task.ID); return nil })
		task = plan
	}
	mac := &host{status: hostops.Status{TmuxKnown: true, TmuxStart: 1000}, launches: map[string]hostops.ControlRequest{}}
	r := &dispatchRig{c: c, devbox: devbox, mac: mac, task: task, start: c.Service.Now(), now: c.Service.Now(),
		diags: []*diagHost{{host: devbox}, {host: mac}}}
	r.answer(recovery.Wait, 5)
	c.Config.Hosts["mac"] = hosts.Host{Name: "mac", Harnesses: []string{"claude"}, MaxSessions: 2}
	c.Service.Now = func() time.Time { return r.now }
	c.Client = func(h hosts.Host) remote.Client {
		if h.Name == "mac" {
			return r.diags[1]
		}
		return r.diags[0]
	}
	c.Recovery = []RecoveryClass{DispatchRecovery()}
	c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: mode})
	if !planner {
		pass(t, c) // the plan is planned
	}
	return r
}

// pass runs a pass and waits for the diagnoses it dispatched to reply.
func (r *dispatchRig) pass(t *testing.T) {
	t.Helper()
	pass(t, r.c)
	r.c.state().wg.Wait()
}

// passTo runs a pass a minute until d after the rig's start.
func (r *dispatchRig) passTo(t *testing.T, d time.Duration) {
	t.Helper()
	for r.now.Before(r.start.Add(d)) {
		r.now = r.now.Add(time.Minute)
		if r.now.After(r.start.Add(d)) {
			r.now = r.start.Add(d)
		}
		r.pass(t)
	}
}

// answer has every diagnosis decide action, next check in minutes.
func (r *dispatchRig) answer(action recovery.Action, minutes int) {
	for _, d := range r.diags {
		d.answer = decide(action, minutes)
	}
}

// diagnoses counts the diagnoses either host ran.
func (r *dispatchRig) diagnoses() int { return r.diags[0].calls() + r.diags[1].calls() }

// incidents are every dispatch incident, oldest first.
func (r *dispatchRig) incidents(t *testing.T) []control.Incident {
	t.Helper()
	var out []control.Incident
	err := read(r.c.Service.Store, func(tx *control.Tx) error {
		out = append(tx.ClosedIncidents(50), tx.OpenIncidents()...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(out, func(a, b control.Incident) int { return control.Number(a.ID) - control.Number(b.ID) })
	return out
}

// only is the one dispatch incident there is.
func (r *dispatchRig) only(t *testing.T) control.Incident {
	t.Helper()
	all := r.incidents(t)
	if len(all) != 1 {
		t.Fatalf("incidents: %+v", all)
	}
	return all[0]
}

// attempts are item's attempts, oldest first.
func (r *dispatchRig) attempts(t *testing.T, item string) []control.Attempt {
	t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	var out []control.Attempt
	for _, at := range st.Attempts {
		if at.Item == item {
			out = append(out, at)
		}
	}
	slices.SortFunc(out, func(a, b control.Attempt) int { return control.Number(a.ID) - control.Number(b.ID) })
	return out
}

// current is the task's current attempt.
func (r *dispatchRig) current(t *testing.T) control.Attempt {
	t.Helper()
	st, _ := snapshotOf(r.c.Service.Store)
	return st.Attempts[st.Items[r.task.ID].Attempt]
}

// toOperator counts the operator's updates on item, or about no item,
// that hold text.
func (r *dispatchRig) toOperator(t *testing.T, item, text string) int {
	t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, u := range st.Updates {
		if (u.Item == item || u.Item == "") && (u.Recipient == "operator" || u.RequiresReply) && strings.Contains(u.Body, text) {
			n++
		}
	}
	return n
}

// questions counts the refused-launch questions.
func (r *dispatchRig) questions(t *testing.T) int {
	t.Helper()
	return r.toOperator(t, "", "cannot start:")
}

// The texts of the legacy handling recovery holds back.
const (
	thirtyMinuteNotice = "refused to start this execution for 30 minutes"
	nowhereNotice      = "cannot start on any host, even with every slot free"
)
