package controlrun

import (
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// contended is a host that counts the diagnoses it is asked for.
type contended struct {
	*gitHost
	diagnoses atomic.Int32
}

func (h *contended) Diagnose(hostops.DiagnoseRequest) (hostops.Diagnosis, error) {
	h.diagnoses.Add(1)
	return hostops.Diagnosis{}, nil
}

// contention is a delivery whose acceptance task holds its repository's
// finalisation turn on a host with three slots, one of them heavy, while the
// acceptance tasks first, a heavy one, and second of two other plans wait for
// it. Every recovery class is registered.
type contention struct {
	*delivery
	host                  *contended
	now                   time.Time
	first, second         control.Item
	holder, firstW, nextW control.Actor
	// woke are the sessions typed into, by window name.
	woke map[string]int
}

func newContention(t *testing.T, mode recovery.Mode) *contention {
	t.Helper()
	d, _, _ := integratedDelivery(t, false)
	r := &contention{delivery: d, host: &contended{gitHost: d.g}, now: d.c.now(), woke: map[string]int{}}
	d.c.Service.Now = func() time.Time { return r.now }
	d.c.Client = func(hosts.Host) remote.Client { return r.host }
	d.c.Service.Hosts = readHosts(d.c, "devbox")
	d.c.Wake = func(s reconcile.Session, _ string) error { r.woke[s.Name]++; return nil }
	d.c.Board = &HostBoard{}
	claude := d.c.Config.Harnesses["claude"]
	claude.MaxSessions = 3
	d.c.Config.Harnesses["claude"] = claude
	d.h.status.Slots, d.h.status.HeavySlots = 3, 1
	everyClass(d.c, mode)
	r.first, r.second = r.plan1(control.DeliveryPlan), r.plan1(control.DeliveryPlan)
	r.pass(time.Minute)
	r.pass(time.Minute)
	r.pass(time.Minute)
	r.run(r.first).Record.Heavy = true
	r.holder, r.firstW, r.nextW = d.worker(d.acc), d.worker(r.first), d.worker(r.second)
	d.takeTurn(r.holder)
	d.execute(r.firstW, control.Request{Op: "final-turn", ID: r.first.ID})
	d.execute(r.nextW, control.Request{Op: "final-turn", ID: r.second.ID})
	// One waiter is in review already: both states wait alike.
	d.execute(r.nextW, control.Request{Op: "state", ID: r.second.ID, Version: d.item(r.second.ID).Version, State: "in-review"})
	r.idle(r.first)
	r.idle(r.second)
	return r
}

// plan1 is the one task of a new running plan in delivery.
func (r *contention) plan1(delivery string) control.Item {
	r.t.Helper()
	s, repo := r.c.Service, r.plan.Repo
	plan := execute(r.t, s, control.Request{Op: "create", Item: control.Item{Kind: "plan", Title: "Other", Repo: repo, Body: "Requirements", Delivery: delivery}})
	task := execute(r.t, s, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "Other task", Repo: repo, Plan: plan.ID, Body: "## Outcome\nWorks\n## Tests\nProve it"}})
	plan = execute(r.t, s, control.Request{Op: "approve", ID: plan.ID, Version: plan.Version})
	execute(r.t, s, control.Request{Op: "run", ID: plan.ID, Version: plan.Version})
	return task
}

func (r *contention) pass(d time.Duration) {
	r.t.Helper()
	r.now = r.now.Add(d)
	pass(r.t, r.c)
	r.c.state().wg.Wait()
}

func (r *contention) run(task control.Item) *hostops.Run {
	i := slices.IndexFunc(r.h.status.Runs, func(run hostops.Run) bool { return run.Name == windowOf(task) })
	return &r.h.status.Runs[i]
}

func (r *contention) idle(task control.Item) { sessionWindow(r.h, task).State = session.StateWaiting }
func (r *contention) busy(task control.Item) { sessionWindow(r.h, task).State = session.StateWorking }

// closes ends task's window, as its release does, freeing its slot.
func (r *contention) closes(task control.Item) {
	r.h.status.Windows = slices.DeleteFunc(r.h.status.Windows, func(w hostops.Window) bool { return w.Name == windowOf(task) })
}

func (r *contention) attempt(task control.Item) control.Attempt {
	r.t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		r.t.Fatal(err)
	}
	return st.Attempts[st.Items[task.ID].Attempt]
}

// wantUse fails unless every count of the host agrees that busy sessions,
// heavy of them heavy, hold its three slots and its one heavy one.
func (r *contention) wantUse(when string, busy, heavy int) {
	r.t.Helper()
	f := capacity(r.t, r.c)
	h, row := f.Hosts[0], r.c.Board.Status().Hosts[0]
	freeHeavy := min(1-heavy, 3-busy)
	if h.FreeSlots != 3-busy || h.FreeHeavySlots != freeHeavy || h.Heavy != heavy || f.Running()["claude"] != busy ||
		h.Status.FreeSlots != h.FreeSlots || h.Status.FreeHeavySlots != h.FreeHeavySlots {
		r.t.Fatalf("%s: free %d and %d heavy, %d heavy held, running %v; want %d busy, %d heavy", when, h.FreeSlots, h.FreeHeavySlots, h.Heavy, f.Running(), busy, heavy)
	}
	if row.FreeSlots != 3-busy || row.FreeHeavySlots != freeHeavy {
		r.t.Fatalf("%s: the board shows %d free, %d heavy", when, row.FreeSlots, row.FreeHeavySlots)
	}
}

// wantCalm fails if waiting on engine cost any of tasks a stall, an incident,
// a diagnosis or a message to the operator.
func (r *contention) wantCalm(when string, tasks ...control.Item) {
	r.t.Helper()
	for _, inc := range slices.Concat(incidentsOf(r.t, r.c, recovery.Session), incidentsOf(r.t, r.c, recovery.Merge)) {
		if slices.ContainsFunc(tasks, func(task control.Item) bool { return task.ID == inc.Target }) {
			r.t.Fatalf("%s: incident %+v", when, inc)
		}
	}
	for _, s := range stuckNow(r.t, r.c) {
		if slices.ContainsFunc(tasks, func(task control.Item) bool { return task.ID == s.Item }) {
			r.t.Fatalf("%s: stuck %+v", when, s)
		}
	}
	for _, task := range tasks {
		if n := operatorNotices(r.t, r.c, task.ID); len(n) != 0 {
			r.t.Fatalf("%s: told the operator of %s: %+v", when, task.ID, n)
		}
	}
}
