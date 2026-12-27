package controlrun

import (
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
)

// stopItself has task's own session stop id, its task or its plan, with op.
func stopItself(t *testing.T, c *Coordinator, task control.Item, op, id string) {
	t.Helper()
	st, _ := snapshotOf(c.Service.Store)
	at := st.Items[task.ID].Attempt
	if _, err := c.Service.Execute(control.Actor{Name: at, Role: "worker", Attempt: at},
		control.Request{Op: op, ID: id, Body: "the operator asked", Key: control.Secret()}); err != nil {
		t.Fatal(err)
	}
}

// Its plan no longer coordinated, a stopped task's window is still released,
// pushing its branch, until one release succeeds, whoever stopped the two and
// in whichever order. A task left running in a stopped plan keeps its window,
// and a stopped plan places nothing, not even the task once resumed.
func TestAStoppedPlansStoppedTaskIsReleased(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]func(*testing.T, *Coordinator, control.Item){
		"by its session": func(t *testing.T, c *Coordinator, task control.Item) { stopItself(t, c, task, "stop", task.Plan) },
		"by the operator, the task first": func(t *testing.T, c *Coordinator, task control.Item) {
			execute(t, c.Service, control.Request{Op: "task-stop", ID: task.ID})
			execute(t, c.Service, control.Request{Op: "stop", ID: task.Plan})
		},
		"by its session, then the operator": func(t *testing.T, c *Coordinator, task control.Item) {
			stopItself(t, c, task, "task-stop", task.ID)
			execute(t, c.Service, control.Request{Op: "stop", ID: task.Plan})
		},
		"by the operator, then its session": func(t *testing.T, c *Coordinator, task control.Item) {
			execute(t, c.Service, control.Request{Op: "stop", ID: task.Plan})
			pass(t, c)
			stopItself(t, c, task, "task-stop", task.ID)
		},
		"by the operator, the plan first": func(t *testing.T, c *Coordinator, task control.Item) {
			execute(t, c.Service, control.Request{Op: "stop", ID: task.Plan})
			pass(t, c)
			execute(t, c.Service, control.Request{Op: "task-stop", ID: task.ID})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, h, _, _, task := setup(t)
			pass(t, c)
			pass(t, c)
			claim(t, c, task)
			stop(t, c, task)
			if len(h.released) != 0 {
				t.Fatalf("a running task of a stopped plan was released: %v", h.released)
			}
			h.outage = true
			pass(t, c)
			if len(h.released) != 0 || triesOf(t, c, task.ID)[0].MoveReleased {
				t.Fatalf("released during an outage: %v", h.released)
			}
			h.outage = false
			for range 3 {
				pass(t, c)
			}
			if at := triesOf(t, c, task.ID); !slices.Equal(h.outcomes, []hostops.Outcome{hostops.RunMoved}) || len(at) != 1 || !at[0].MoveReleased {
				t.Fatalf("released %v with %v, attempts %+v; want its window once", h.released, h.outcomes, at)
			}
			execute(t, c.Service, control.Request{Op: "task-resume", ID: task.ID})
			pass(t, c)
			if at := triesOf(t, c, task.ID); len(at) != 1 {
				t.Fatalf("a stopped plan placed its task: %+v", at)
			}
			execute(t, c.Service, control.Request{Op: "run", ID: task.Plan})
			pass(t, c)
			if at := triesOf(t, c, task.ID); len(at) != 2 || at[1].State != "running" || !h.launches[at[1].RunID].Spawn.Resume {
				t.Fatalf("attempts after the resume: %+v", at)
			}
		})
	}
}

// A task that left todo, or whose stop was turned into a move, before its
// window was released in a stopped plan is released all the same: nothing
// else would, as a cancelled task never runs again.
func TestAStoppedPlansWindowIsReleasedWhateverItsTaskBecame(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		then     func(*testing.T, *Coordinator, control.Item)
		outcomes []hostops.Outcome
	}{
		"its plan cancelled": {func(t *testing.T, c *Coordinator, task control.Item) {
			st, _ := snapshotOf(c.Service.Store)
			execute(t, c.Service, control.Request{Op: "cancel", ID: task.Plan, Version: st.Items[task.Plan].Version})
		}, []hostops.Outcome{hostops.RunMoved, hostops.RunDropped}},
		"completed outside engine": {func(t *testing.T, c *Coordinator, task control.Item) { moveTo(t, c, task.ID, "done") }, []hostops.Outcome{hostops.RunStopped}},
		"resumed, then moved": {func(t *testing.T, c *Coordinator, task control.Item) {
			execute(t, c.Service, control.Request{Op: "task-resume", ID: task.ID})
			execute(t, c.Service, control.Request{Op: "task-move", ID: task.ID, Move: &control.MoveRequest{Confirm: true}})
		}, []hostops.Outcome{hostops.RunMoved}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, h, _, _, task := setup(t)
			pass(t, c)
			pass(t, c)
			claim(t, c, task)
			stopItself(t, c, task, "stop", task.Plan)
			tt.then(t, c, task)
			for range 3 {
				pass(t, c)
			}
			if at := triesOf(t, c, task.ID); !slices.Equal(h.outcomes, tt.outcomes) || len(at) != 1 || !at[0].MoveReleased {
				t.Fatalf("released %v with %v, attempts %+v; want %s", h.released, h.outcomes, at, tt.outcomes)
			}
		})
	}
}

// A window whose host is gone from hosts.toml can never be released: a pass
// reads no other host for it.
func TestAWindowOnARemovedHostReadsNoOther(t *testing.T) {
	t.Parallel()
	c, _, _, _, task := setup(t)
	pass(t, c)
	pass(t, c)
	claim(t, c, task)
	stopItself(t, c, task, "stop", task.Plan)
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		at := tx.AttemptsFor(task.ID)[0]
		at.Host = "gone"
		tx.PutAttempt(at)
		return nil
	})
	c.Client = func(h hosts.Host) remote.Client {
		t.Errorf("host %s was read", h.Name)
		return &host{}
	}
	pass(t, c)
}

// Recovery sees no death and no stall in a session that stopped itself: it
// opens no incident, and the operator hears only of the stop.
func TestRecoveryLeavesASessionThatStoppedItselfAlone(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"task-stop", "stop"} {
		r := newRecoveryRig(t, recovery.Auto)
		r.c.Recovery = []RecoveryClass{MergeRecovery(), DispatchRecovery(), HostRecovery(), LimitRecovery(), DeathRecovery(), CleanupRecovery()}
		target := r.task.ID
		if op == "stop" {
			target = r.plan.ID
		}
		stopItself(t, r.c, r.task, op, target)
		for range 4 {
			r.pass(t)
			r.advance(pastClaim)
		}
		if got := r.incidents(t); len(got) != 0 {
			t.Errorf("%s: incidents %+v", op, got)
		}
		at := triesOf(t, r.c, r.task.ID)
		if len(at) != 1 || at[0].Reason != control.EndStopped || at[0].Crashed || at[0].Early {
			t.Errorf("%s: attempts %+v", op, at)
		}
		n := operatorNotices(t, r.c, target)
		if len(n) != 1 || !strings.Contains(n[0].Body, "stopped") {
			t.Errorf("%s: notices %+v", op, n)
		}
	}
}

// pastClaim is well past the time a session has to claim its task.
const pastClaim = 2 * control.ClaimWait

// A dropped task may be reopened, so a push that fails as its window closes
// is tried on every pass until origin has the commits; the operator hears of
// it once.
func TestADroppedTasksFailedPushIsToldOnceAndRetried(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	pass(t, c)
	pass(t, c)
	claim(t, c, task)
	stopItself(t, c, task, "stop", task.Plan)
	st, _ := snapshotOf(c.Service.Store)
	execute(t, c.Service, control.Request{Op: "cancel", ID: task.Plan, Version: st.Items[task.Plan].Version})
	h.unpushed = "2 commits on its branch"
	for range 3 {
		pass(t, c)
	}
	if at := triesOf(t, c, task.ID); len(h.released) != 3 || at[0].MoveReleased {
		t.Fatalf("released %v, attempts %+v; want a push on each pass", h.released, at)
	}
	h.unpushed = ""
	pass(t, c)
	if at := triesOf(t, c, task.ID); !at[0].MoveReleased {
		t.Fatalf("attempts %+v; want the release recorded once origin has the work", at)
	}
	n := operatorNotices(t, c, task.ID)
	if len(n) != 1 || !strings.Contains(n[0].Body, "is dropped") || !strings.Contains(n[0].Body, "2 commits on its branch") || strings.Contains(n[0].Body, "resume") {
		t.Errorf("notices %+v", n)
	}
}
