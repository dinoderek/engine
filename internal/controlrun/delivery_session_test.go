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
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// sessionWindow is the status window of task's session on h.
func sessionWindow(h *host, task control.Item) *hostops.Window {
	for i, w := range h.status.Windows {
		if w.Name == windowOf(task) {
			return &h.status.Windows[i]
		}
	}
	return nil
}

func windowOf(task control.Item) string { return "demo-" + strings.TrimPrefix(task.ID, "t") }

// A task the operator moved to another host integrates there: the call goes
// to its current host, whose clone fetches the candidate from origin.
func TestAMovedExecutorsIntegrationRunsOnItsNewHost(t *testing.T) {
	t.Parallel()
	d := startedDelivery(t, false)
	mac := &host{status: hostops.Status{FreeSlots: 1, FreeHeavySlots: 1}, launches: map[string]hostops.ControlRequest{}}
	gmac := newGitHost(t, mac, true)
	d.others = append(d.others, mac)
	d.c.Config.Hosts["mac"] = hosts.Host{Name: "mac", Harnesses: []string{"claude"}, MaxSessions: 2}
	d.c.Client = func(h hosts.Host) remote.Client {
		if h.Name == "mac" {
			return gmac
		}
		return d.g
	}
	claim(t, d.c, d.one)
	d.c.Service.Hosts = readHosts(d.c, "devbox", "mac")
	execute(t, d.c.Service, control.Request{Op: "task-move", ID: d.one.ID, Move: &control.MoveRequest{Host: "mac"}})
	pass(t, d.c)
	pass(t, d.c)
	st, _ := snapshotOf(d.c.Service.Store)
	at := st.Attempts[st.Items[d.one.ID].Attempt]
	if r, ok := mac.launches[at.RunID]; at.Host != "mac" || !ok || r.BaseTip != d.o.main {
		t.Fatalf("the moved task: %+v, launched from %q", at, r.BaseTip)
	}
	head := d.request(d.worker(d.one), d.one, "one.txt", "one\n")
	pass(t, d.c)
	if got := d.item(d.one.ID); got.Integrated == nil || got.Integrated.Commit != head || len(gmac.integrates) != 1 || len(d.g.integrates) != 0 {
		t.Fatalf("one %+v; integrate calls on mac %d, on devbox %d", got, len(gmac.integrates), len(d.g.integrates))
	}
}

// An integrated task's session gets its cleanup turn, then is released
// pushing nothing: its worktree and branch stay for the plan's delivery.
func TestAnIntegratedSessionIsReleasedKeepingItsBranch(t *testing.T) {
	t.Parallel()
	d := startedDelivery(t, false)
	d.c.Wake = func(reconcile.Session, string) error { return nil }
	worker := d.worker(d.one)
	d.request(worker, d.one, "one.txt", "one\n")
	sessionWindow(d.h, d.one).State = session.StateWaiting
	pass(t, d.c)
	if d.item(d.one.ID).State != "done" || len(d.h.released) != 0 {
		t.Fatalf("one %s, released %v: want integrated and kept for its cleanup turn", d.item(d.one.ID).State, d.h.released)
	}
	reportCleaned(t, d.c, worker, d.one.ID, "")
	pass(t, d.c)
	if !slices.Equal(d.h.released, []string{windowOf(d.one)}) || !slices.Equal(d.h.outcomes, []hostops.Outcome{hostops.RunStopped}) {
		t.Fatalf("released %v with %v, want %s, its worktree and branch kept", d.h.released, d.h.outcomes, windowOf(d.one))
	}
	if d.o.tip(session.TaskBranchName(control.Number(d.plan.ID), control.Number(d.one.ID))) == "" {
		t.Error("the task's branch is gone from origin")
	}
}

// A task that is not the acceptance task merges main into the plan's branch:
// its waiting session is woken and kept, with no cleanup turn, and its own
// commit on the new tip then finishes it.
func TestATasksLandedSyncWakesItsSessionAndKeepsIt(t *testing.T) {
	t.Parallel()
	d := startedDelivery(t, false)
	var wakes []string
	d.c.Wake = func(s reconcile.Session, text string) error { wakes = append(wakes, s.Name+": "+text); return nil }
	worker, attempt := d.worker(d.one), d.item(d.one.ID).Attempt
	fix := d.o.change(d.o.main, "fix.txt", "fix\n", "main")
	sync := d.requestSync(worker, d.one, fix)
	sessionWindow(d.h, d.one).State = session.StateWaiting
	pass(t, d.c)
	if got := d.item(d.one.ID); got.State != "in-review" || got.Integrated != nil || d.integration().Tip != sync || d.o.tip(d.integration().Branch) != sync {
		t.Fatalf("one %+v, tip %s; want it open and the tip at its sync %s", got, d.integration().Tip, sync)
	}
	for range 3 {
		later(d.c, 2*reconcile.CleanupCap)
		pass(t, d.c)
	}
	if len(wakes) != 1 || !strings.HasPrefix(wakes[0], windowOf(d.one)+": Read the new task") {
		t.Fatalf("wakes %q, want one pointing one at its update", wakes)
	}
	if got := d.item(d.one.ID); len(d.h.released) != 0 || got.Attempt != attempt || got.State != "in-review" || len(releaseTexts(t, d.c, d.one.ID)) != 0 {
		t.Fatalf("one %+v, released %v, notices %q; want its session kept", got, d.h.released, releaseTexts(t, d.c, d.one.ID))
	}
	d.execute(worker, control.Request{Op: "state", ID: d.one.ID, Version: d.item(d.one.ID).Version, State: "running"})
	head := d.request(worker, d.one, "one.txt", "one\n")
	pass(t, d.c)
	if got := d.item(d.one.ID); got.State != "done" || got.Integrated == nil || got.Integrated.Commit != head || got.Integrated.Base != sync {
		t.Fatalf("one %+v, want its own commit %s integrated on its sync", got, head)
	}
}

// An executor told to refresh by an integrate turn, waiting idle, is woken
// only when a slot is free, and its turn's clock starts then, as a merge
// turn's does.
func TestAnIntegrateTurnWakeWaitsForCapacity(t *testing.T) {
	t.Parallel()
	d := startedDelivery(t, false)
	wakes := map[string]int{}
	d.c.Wake = func(s reconcile.Session, _ string) error { wakes[s.Name]++; return nil }
	d.request(d.worker(d.one), d.one, "one.txt", "one\n")
	d.request(d.worker(d.two), d.two, "two.txt", "two\n")
	sessionWindow(d.h, d.one).State, sessionWindow(d.h, d.two).State = session.StateWaiting, session.StateWaiting
	d.h.status.Slots, d.h.status.HeavySlots = 2, 2
	d.h.status.Windows = append(d.h.status.Windows, hostops.Window{Name: "other", Alive: true, State: session.StateWorking})
	d.h.status.Runs = append(d.h.status.Runs, hostops.Run{Name: "other", Record: session.Record{Harness: "claude"}})
	pass(t, d.c)
	if e := d.pendingRequest(d.two); e.Phase != control.QueueRefresh || wakes[windowOf(d.two)] != 0 {
		t.Fatalf("two %+v woken %d times on a full host", e, wakes[windowOf(d.two)])
	}
	later(d.c, 10*time.Minute)
	d.h.status.Slots, d.h.status.HeavySlots = 3, 3
	d.h.status.Windows = d.h.status.Windows[:len(d.h.status.Windows)-1]
	pass(t, d.c)
	if e := d.pendingRequest(d.two); wakes[windowOf(d.two)] != 1 || !e.TurnAt.Equal(d.c.now()) {
		t.Fatalf("two woken %d times, turn at %v; want once, its clock started at %v", wakes[windowOf(d.two)], e.TurnAt, d.c.now())
	}
}

// A session that cannot be woken keeps none of its plan's others waiting.
func TestAFailedWakeKeepsNoOtherSessionWaiting(t *testing.T) {
	t.Parallel()
	d := startedDelivery(t, false)
	wakes := map[string]int{}
	d.c.Wake = func(s reconcile.Session, _ string) error {
		wakes[s.Name]++
		if s.Name == windowOf(d.one) {
			return errors.New("tmux refused")
		}
		return nil
	}
	for _, task := range []control.Item{d.one, d.two} {
		sessionWindow(d.h, task).State = session.StateWaiting
		execute(t, d.c.Service, control.Request{Op: "say", ID: task.ID, Body: "news"})
	}
	pass(t, d.c)
	pass(t, d.c)
	if one, two := wakes[windowOf(d.one)], wakes[windowOf(d.two)]; one != 2 || two != 1 {
		t.Fatalf("typed %d times into the one that refuses and %d into the other, want 2 and 1", one, two)
	}
}

// outdated is a host whose engine predates task bases: it refuses a spawn
// that names one, as remote.ControlSpawn reports an older host's refusal.
type outdated struct{ *gitHost }

func (o outdated) ControlSpawn(r hostops.ControlRequest) (hostops.Spawned, error) {
	if r.BaseBranch != "" {
		o.calls++
		return hostops.Spawned{}, &remote.OutdatedError{Host: "devbox", Op: "control-spawn", Feature: "plan task base"}
	}
	return o.gitHost.ControlSpawn(r)
}

// A host too old for a plan task's base refuses it for its own setup: the
// dispatch ends refused and its task waits for another host, never an
// unknown launch held reserved.
func TestAnOlderHostsRefusalOfATaskBaseIsItsSetups(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.c.Client = func(hosts.Host) remote.Client { return outdated{d.g} }
	pass(t, d.c)
	pass(t, d.c)
	st, _ := snapshotOf(d.c.Service.Store)
	at := st.Attempts[st.Items[d.one.ID].Attempt]
	if at.State != "ended" || at.Reason != control.EndRefused || st.Items[d.one.ID].State != "todo" || len(d.h.launches) != 0 {
		t.Fatalf("the refused dispatch left %+v, task %s", at, st.Items[d.one.ID].State)
	}
	if !strings.Contains(at.Refusal, "engine setup --host devbox") {
		t.Errorf("the refusal %q does not say how to fix it", at.Refusal)
	}
}
