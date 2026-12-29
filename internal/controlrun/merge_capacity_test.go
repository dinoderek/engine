package controlrun

import (
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/session"
)

func capacity(t *testing.T, c *Coordinator) reconcile.Fleet {
	t.Helper()
	f := c.fleet(c.Config, c.Host)
	inTx(t, c.Service.Store, func(tx *control.Tx) { mergeCapacity(tx, &f) })
	return f
}

func TestOnlyConfirmedIdleMergeWaitersYieldCapacity(t *testing.T) {
	t.Parallel()
	c, m, _, _ := requested(t, reply(hostops.CodePendingChecks, "pending"))
	m.status.Slots, m.status.HeavySlots = 1, 1
	m.status.FreeSlots, m.status.FreeHeavySlots = 0, 0
	m.status.Runs[0].Record.Heavy = true
	w := &m.status.Windows[0]
	w.State = session.StateWaiting
	pass(t, c)
	f := capacity(t, c)
	h := f.Hosts[0]
	if h.FreeSlots != 1 || h.FreeHeavySlots != 1 || f.Running()["claude"] != 0 || !f.LiveAnywhere(w.Name) || len(m.released) != 0 {
		t.Fatalf("waiting session %+v, released %v", h, m.released)
	}
	for name, edit := range map[string]func(){
		"working":      func() { w.State = session.StateWorking },
		"unknown":      func() { w.State = "" },
		"dialog":       func() { w.Dialog = true },
		"limit":        func() { w.ResetsAt = 8 },
		"background":   func() { w.Background = true },
		"other window": func() { w.ID = "@other" },
		"other run":    func() { m.status.Runs[0].Record.RunID = "other" },
		"unreadable":   func() { m.status.RunsError = "failed" },
	} {
		t.Run(name, func(t *testing.T) {
			window, run := *w, m.status.Runs[0]
			defer func() { *w, m.status.Runs[0], m.status.RunsError = window, run, "" }()
			edit()
			if f := capacity(t, c); f.Hosts[0].FreeSlots != 0 || f.Running()["claude"] != 1 {
				t.Fatalf("gave away an occupied slot: %+v", f)
			}
		})
	}
}

func TestMergeWakeWaitsForReplacementToFreeCapacity(t *testing.T) {
	t.Parallel()
	for _, code := range []string{hostops.CodeBehind, hostops.CodeRed, hostops.CodeMerged} {
		t.Run(code, func(t *testing.T) {
			c, m, task, _ := requested(t, reply(hostops.CodePendingChecks, "pending"))
			m.status.Slots, m.status.HeavySlots = 1, 1
			m.status.Windows[0].State = session.StateWaiting
			m.status.Runs[0].Record.Heavy = true
			c.Board = &HostBoard{}
			wakes := 0
			c.Wake = func(reconcile.Session, string) error { wakes++; return nil }
			pass(t, c)
			if row := c.Board.Status().Hosts[0]; row.FreeSlots != 1 || row.FreeHeavySlots != 1 {
				t.Fatalf("board %+v", row)
			}
			m.status.Windows = append(m.status.Windows, hostops.Window{Name: "other", Alive: true, State: session.StateWorking})
			m.status.Runs = append(m.status.Runs, hostops.Run{Name: "other", Record: session.Record{Heavy: true, Harness: "claude"}})
			m.reply = reply(code, "answer")
			later(c, reconcile.CheckEvery)
			pass(t, c)
			if wakes != 0 || c.Board.Status().Hosts[0].FreeSlots != 0 {
				t.Fatal("oversubscribed a full host")
			}
			later(c, reconcile.TurnWait+time.Minute)
			m.status.Windows = m.status.Windows[:1]
			pass(t, c)
			if code == hostops.CodeBehind {
				checkRefreshDelivery(t, c, task.ID)
			}
			if wakes != 1 || len(m.released) != 0 || c.Board.Status().Hosts[0].FreeSlots != 0 {
				t.Fatalf("wake not reserved for %s: %d", task.ID, wakes)
			}
			pass(t, c)
			if len(m.released) != 0 || wakes != 1 {
				t.Fatal("delayed wake was reaped or delivered twice")
			}
			if f := capacity(t, c); f.Hosts[0].FreeSlots != 0 {
				t.Fatal("wake reservation lost before next observation")
			}
		})
	}
}

func TestWaitingMergeMakesRoomForAnotherPlan(t *testing.T) {
	t.Parallel()
	c, m, task, _ := requested(t, reply(hostops.CodePendingChecks, "pending"))
	m.status.Slots, m.status.HeavySlots = 1, 1
	m.status.FreeSlots, m.status.FreeHeavySlots = 0, 0
	m.status.Windows[0].State = session.StateWaiting
	h := c.Config.Harnesses["claude"]
	h.MaxSessions = 1
	c.Config.Harnesses["claude"] = h
	plan := execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "plan", Title: "Another", Repo: task.Repo, Body: "Requirements"}})
	next := execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "Other task", Repo: task.Repo, Plan: plan.ID, Body: task.Body}})
	plan = execute(t, c.Service, control.Request{Op: "approve", ID: plan.ID, Version: plan.Version})
	execute(t, c.Service, control.Request{Op: "run", ID: plan.ID, Version: plan.Version})
	pass(t, c)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if st.Items[next.ID].Attempt == "" || len(m.status.Windows) != 2 || len(m.released) != 0 || capacity(t, c).Hosts[0].FreeSlots != 0 {
		t.Fatalf("waiting task lost or replacement not dispatched: %+v %+v", st.Items[next.ID], m.status.Windows)
	}
}

func checkRefreshDelivery(t *testing.T, c *Coordinator, id string) {
	t.Helper()
	if e, ok := entry(t, c, id); !ok || e.Phase != control.QueueRefresh || !e.TurnAt.Equal(c.now()) {
		t.Fatalf("refresh deadline did not start at delivery: %+v", e)
	}
}

// A merge waiter with an answer it cannot be woken for waits on engine, unless
// only the operator can move it on.
func TestABlockedMergeWaiterHasNoEngineWait(t *testing.T) {
	t.Parallel()
	c, m, task, _ := requested(t, reply(hostops.CodePendingChecks, "pending"))
	m.status.Slots, m.status.HeavySlots = 1, 1
	w := &m.status.Windows[0]
	w.State = session.StateWaiting
	pass(t, c)
	m.status.Windows = append(m.status.Windows, hostops.Window{Name: "other", Alive: true, State: session.StateWorking})
	m.status.Runs = append(m.status.Runs, hostops.Run{Name: "other", Record: session.Record{Harness: "claude"}})
	w = &m.status.Windows[0]
	m.reply = reply(hostops.CodeRed, "red")
	later(c, reconcile.CheckEvery)
	pass(t, c)
	request, _ := lastUpdate(t, c, task.ID, "merge-request")
	for name, tc := range map[string]struct {
		edit func()
		want string
	}{
		"nothing":    {edit: func() {}, want: control.WaitCapacity},
		"signed out": {edit: func() { m.status.SignedOut = []string{"claude"} }},
		"denied":     {edit: func() { w.Denial = &hostops.Denial{At: request.At} }},
	} {
		tc.edit()
		f := capacity(t, c)
		if len(f.Parked) != 1 {
			t.Fatalf("%s: parked %v", name, f.Parked)
		}
		for id := range f.Parked {
			if got := f.Waits[id].Reason; got != tc.want {
				t.Errorf("%s: waits on %q, want %q", name, got, tc.want)
			}
		}
		m.status.SignedOut, w.Denial = nil, nil
	}
}

func TestMergeWaitKeepsSlotAcrossMissingLimitReset(t *testing.T) {
	t.Parallel()
	c, m, _, _ := requested(t, reply(hostops.CodePendingChecks, "pending"))
	m.status.Slots, m.status.HeavySlots = 1, 1
	m.status.Windows[0].State = session.StateWaiting
	m.status.Windows[0].ResetsAt = c.now().Add(time.Minute).Unix()
	pass(t, c)
	m.status.Windows[0].ResetsAt = 0
	later(c, 2*time.Minute)
	if f := capacity(t, c); f.Hosts[0].FreeSlots != 0 || f.Running()["claude"] != 1 {
		t.Fatal("stored limit reset may resume on an occupied slot")
	}
}

func TestWakePriorityUsesOldestUnreadAcrossPlanAndTask(t *testing.T) {
	t.Parallel()
	c, _, _, plan, task := setup(t)
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		op := control.Actor{Name: "operator"}
		first := tx.AppendUpdate(op, control.Request{ID: plan.ID}, "say", "first", c.now())
		tx.AppendUpdate(op, control.Request{ID: task.ID}, "say", "middle", c.now())
		last := tx.AppendUpdate(op, control.Request{ID: task.ID}, "say", "last", c.now())
		got, end := pendingRange(tx, task, control.Attempt{ID: "worker", Seen: first.ID - 1})
		if got != first.ID || end != last.ID {
			t.Errorf("wake range %d..%d, want %d..%d", got, end, first.ID, last.ID)
		}
		return nil
	})
}
