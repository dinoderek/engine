package controlrun

import (
	"fmt"
	"path/filepath"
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

// hostRig is a coordinator with n tasks claimed and running on devbox, the
// host class registered, the recovery policy in mode and a fake clock.
// mac, with room for every task, takes none until devbox is paused; both
// diagnose. The control server's latest read of the hosts follows the fake
// hosts' outages.
type hostRig struct {
	c      *Coordinator
	devbox *host
	mac    *host
	diags  []*diagHost
	tasks  []control.Item
	start  time.Time
	now    time.Time
}

func newHostRig(t *testing.T, mode recovery.Mode, n int) *hostRig {
	t.Helper()
	store, err := control.Open(filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	c, devbox := coordinatorOn(t, store)
	repo := execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "repo", Title: "Demo", Slug: "owner/demo", Remote: "ssh://example.test/demo"}})
	plan := execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "plan", Title: "Feature", Repo: repo.ID, Body: "Requirements"}})
	r := &hostRig{c: c, devbox: devbox, start: time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)}
	for i := range n {
		r.tasks = append(r.tasks, execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: fmt.Sprintf("Task %d", i+1),
			Repo: repo.ID, Plan: plan.ID, Body: "## Outcome\nWorks\n## Tests\nProve it"}}))
	}
	if n > 1 {
		// Lint wants several tasks to end in one that accepts them all.
		var deps []string
		for _, task := range r.tasks {
			deps = append(deps, task.ID)
		}
		execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "Acceptance", Repo: repo.ID, Plan: plan.ID,
			Body: "## Outcome\nWorks\n## Tests\nProve it", Depends: deps}})
	}
	plan = execute(t, c.Service, control.Request{Op: "approve", ID: plan.ID, Version: plan.Version})
	execute(t, c.Service, control.Request{Op: "run", ID: plan.ID, Version: plan.Version})
	r.now = r.start
	c.Service.Now = func() time.Time { return r.now }
	devbox.status.FreeSlots, devbox.status.FreeHeavySlots, devbox.head = 2*n, 2*n, "head1"
	r.mac = &host{status: hostops.Status{TmuxKnown: true, TmuxStart: 1000}, launches: map[string]hostops.ControlRequest{}}
	r.diags = []*diagHost{{host: devbox}, {host: r.mac}}
	r.answer(recovery.Wait, 30)
	c.Config.Hosts["mac"] = hosts.Host{Name: "mac", Harnesses: []string{"claude"}, MaxSessions: 2 * n}
	c.Config.Harnesses["claude"] = hosts.Harness{MaxSessions: 4 * n, Tiers: c.Config.Harnesses["claude"].Tiers}
	c.Client = func(h hosts.Host) remote.Client {
		if h.Name == "mac" {
			return r.diags[1]
		}
		return r.diags[0]
	}
	c.Service.Hosts = r.read
	for range 3 {
		pass(t, c)
	}
	for _, task := range r.tasks {
		claim(t, c, task)
	}
	pass(t, c)
	r.mac.status.FreeSlots, r.mac.status.FreeHeavySlots = 2*n, 2*n
	c.Recovery = []RecoveryClass{HostRecovery()}
	c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: mode})
	return r
}

// read is the control server's latest read of the hosts.
func (r *hostRig) read() control.HostStatus {
	out := control.HostStatus{At: r.now}
	for name, h := range map[string]*host{"devbox": r.devbox, "mac": r.mac} {
		row := control.HostRow{Name: name}
		if h.outage {
			row.Unreachable = "host unavailable"
		}
		out.Hosts = append(out.Hosts, row)
	}
	slices.SortFunc(out.Hosts, func(a, b control.HostRow) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// answer has every diagnosis decide action, next check in minutes.
func (r *hostRig) answer(action recovery.Action, minutes int) {
	for _, d := range r.diags {
		d.answer = decide(action, minutes)
	}
}

// passTo runs a pass a minute until d after the rig's start, each waiting
// for the diagnoses it dispatched.
func (r *hostRig) passTo(t *testing.T, d time.Duration) {
	t.Helper()
	for r.now.Before(r.start.Add(d)) {
		r.now = r.now.Add(time.Minute)
		if r.now.After(r.start.Add(d)) {
			r.now = r.start.Add(d)
		}
		pass(t, r.c)
		r.c.state().wg.Wait()
	}
}

// diagnoses counts the diagnoses either host ran.
func (r *hostRig) diagnoses() int { return r.diags[0].calls() + r.diags[1].calls() }

// incidents are every incident, oldest first.
func (r *hostRig) incidents(t *testing.T) []control.Incident {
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

// fleet is the one fleet incident there is.
func (r *hostRig) fleet(t *testing.T) control.Incident {
	t.Helper()
	var out []control.Incident
	for _, inc := range r.incidents(t) {
		if inc.Target == "" {
			out = append(out, inc)
		}
	}
	if len(out) != 1 {
		t.Fatalf("fleet incidents: %+v", out)
	}
	return out[0]
}

// record is devbox's host record.
func (r *hostRig) record(t *testing.T) control.HostRecord {
	t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	return st.Hosts["devbox"]
}

// current is task i's current attempt.
func (r *hostRig) current(t *testing.T, i int) control.Attempt {
	t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	return st.Attempts[st.Items[r.tasks[i].ID].Attempt]
}

// notes counts the operator's updates about devbox, or about no item,
// that hold text; questions the questions about devbox.
func (r *hostRig) notes(t *testing.T, text string) int {
	t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, u := range st.Updates {
		if (u.Recipient == "operator" || u.RequiresReply) && strings.Contains(u.Body, text) {
			n++
		}
	}
	return n
}

func (r *hostRig) questions() int { return len(hostQuestions(r.c)) }
