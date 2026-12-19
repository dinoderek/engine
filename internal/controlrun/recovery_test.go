package controlrun

import (
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/session"
)

func TestDeathDuringUnresolvedQuestionParksTheTaskUntilAnswered(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	pass(t, c)
	pass(t, c)
	pass(t, c) // the coordinator sees the session live
	claim(t, c, task)
	execute(t, c.Service, control.Request{Op: "ask", ID: task.ID, Body: "Need an operator decision"})
	st, _ := snapshotOf(c.Service.Store)
	first := st.Items[task.ID].Attempt
	h.status.Windows[0].Alive = false
	pass(t, c)
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	if at := st.Attempts[first]; at.State != "ended" || at.Reason != control.EndVanished || st.Items[task.ID].State != "needs-human" {
		t.Fatalf("a session that died during a question failed its task: %+v %s", at, st.Items[task.ID].State)
	}
	if h.calls != 1 || st.Items[task.ID].Attempt != first {
		t.Fatal("a task parked on an operator question was dispatched again")
	}
	var question int
	inTx(t, c.Service.Store, func(tx *control.Tx) { question = control.OwnQuestion(tx, task.ID) })
	execute(t, c.Service, control.Request{Op: "resolve", ReplyTo: question, Body: "Take the first option."})
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	resumed := st.Attempts[st.Items[task.ID].Attempt]
	if resumed.ID == first || st.Items[task.ID].State != "running" || !h.launches[resumed.RunID].Spawn.Resume {
		t.Fatalf("the answered task was not dispatched again as a resume: %+v", resumed)
	}
}

func TestPlaceholderRunCannotEndOrCompleteDispatch(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	pass(t, c)
	out, err := c.Service.Dispatch(task, "devbox", "claude", "", "reserved")
	if err != nil {
		t.Fatal(err)
	}
	h.status.Runs = []hostops.Run{{Record: session.Record{RunID: out.Attempt.RunID, Tmux: "engine:"}}}
	if err = c.ConfirmEnded(out.Attempt.ID); err == nil {
		t.Fatal("incomplete dispatch treated as ended")
	}
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if st.Attempts[out.Attempt.ID].Window == "" || st.Items[task.ID].State != "running" {
		t.Fatal("placeholder was adopted")
	}
}

func TestWaitingMessagesAndCompletedSessionCleanup(t *testing.T) {
	t.Parallel()
	c, h, _, plan, task := setup(t)
	pass(t, c)
	pass(t, c)
	h.status.Windows[0].State = session.StateWaiting
	wakes := 0
	c.Wake = func(reconcile.Session, string) error { wakes++; return nil }
	execute(t, c.Service, control.Request{Op: "say", ID: task.ID, Body: "Use the second approach"})
	pass(t, c)
	pass(t, c)
	if wakes != 1 {
		t.Fatalf("woke %d times", wakes)
	}
	st, _ := snapshotOf(c.Service.Store)
	execute(t, c.Service, control.Request{Op: "state", ID: task.ID, Version: st.Items[task.ID].Version, State: "done"})
	pass(t, c)
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	if st.Items[plan.ID].Coordinating || st.Attempts[st.Items[task.ID].Attempt].State != "ended" || len(h.status.Windows) != 0 {
		t.Fatal("completed sessions not cleaned up")
	}
}

func TestQuotaMarkersAreIndependentForEachReset(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	pass(t, c)
	pass(t, c)
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	c.Service.Now = func() time.Time { return now }
	h.status.Windows[0].State = session.StateLimited
	h.status.Windows[0].ResetsAt = now.Add(-3 * time.Minute).Unix()
	resumed := 0
	c.Resume = func(reconcile.Session, func(string) error) error { resumed++; return nil }
	pass(t, c)
	pass(t, c)
	if resumed != 1 {
		t.Fatalf("resumed %d times", resumed)
	}
	now = now.Add(11 * time.Minute)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	at := st.Attempts[st.Items[task.ID].Attempt]
	if at.StuckFor != h.status.Windows[0].ResetsAt {
		t.Fatal("stuck alert suppressed")
	}
	h.status.Windows[0].ResetsAt = now.Add(-3 * time.Minute).Unix()
	pass(t, c)
	if resumed != 2 {
		t.Fatal("later reset did not allow resume")
	}
}

func TestRetriedTaskDispatchesAsAResume(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	first := endFirstAttempt(t, c, h, task, false)
	if h.launches[first.RunID].Spawn.Resume {
		t.Fatal("a first attempt dispatched as a resume")
	}
	pass(t, c)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	retry := st.Attempts[st.Items[task.ID].Attempt]
	if retry.ID == first.ID {
		t.Fatal("the retried task was not dispatched again")
	}
	if !h.launches[retry.RunID].Spawn.Resume {
		t.Error("a retry did not dispatch as a resume, so its branch on origin would be refused")
	}
}

func TestOnlyAnEarlierAttemptThatRanMakesAResume(t *testing.T) {
	t.Parallel()
	store := seeded(t, nil, []control.Attempt{
		{ID: "a1", Item: "t1", State: "ended"},
		{ID: "a2", Item: "t1", State: "dispatching"},
		{ID: "a3", Item: "t2", State: "ended", Window: "@3"},
	})
	inTx(t, store, func(tx *control.Tx) {
		if hadEarlierAttempt(tx, "t1", "a2") {
			t.Error("an attempt that never opened a window, such as a refused one, made a resume")
		}
	})
	mutate(t, store, func(tx *control.Tx) error {
		tx.PutAttempt(control.Attempt{ID: "a1", Item: "t1", State: "ended", Window: "@1"})
		return nil
	})
	inTx(t, store, func(tx *control.Tx) {
		if !hadEarlierAttempt(tx, "t1", "a2") || hadEarlierAttempt(tx, "t1", "a1") {
			t.Error("only another attempt of the same task that ran makes a resume")
		}
	})
}

func TestRebootWhileThePlanIsStoppedLeavesTheTaskResumable(t *testing.T) {
	t.Parallel()
	c, h, _, plan, task := setup(t)
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	c.Service.Now = func() time.Time { return now }
	pass(t, c)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	first := st.Attempts[st.Items[task.ID].Attempt]
	now = now.Add(time.Minute)
	execute(t, c.Service, control.Request{Op: "stop", ID: plan.ID})
	h.status.Windows = nil // the host rebooted: its tmux server, and the window, are gone
	now = now.Add(time.Hour)
	execute(t, c.Service, control.Request{Op: "run", ID: plan.ID})
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	if at := st.Attempts[first.ID]; at.Reason != control.EndVanished || st.Items[task.ID].State != "running" {
		t.Fatalf("a window lost while the plan was stopped failed its task: %+v %s", at, st.Items[task.ID].State)
	}
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	resumed := st.Attempts[st.Items[task.ID].Attempt]
	if resumed.ID == first.ID || !h.launches[resumed.RunID].Spawn.Resume {
		t.Fatalf("the resumable task was not dispatched again as a resume: %+v", resumed)
	}
}

func TestDeathAfterCoordinationRestartedCounts(t *testing.T) {
	t.Parallel()
	c, h, _, plan, task := setup(t)
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	c.Service.Now = func() time.Time { return now }
	pass(t, c)
	execute(t, c.Service, control.Request{Op: "stop", ID: plan.ID})
	now = now.Add(time.Minute)
	execute(t, c.Service, control.Request{Op: "run", ID: plan.ID})
	pass(t, c)
	claim(t, c, task)
	h.status.Windows[0].Alive = false
	now = now.Add(time.Minute)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	at := st.Attempts[st.Items[task.ID].Attempt]
	if at.Reason != control.EndVanished || !at.Crashed || st.Items[task.ID].State != "running" || h.calls != 1 {
		t.Fatalf("a session that died after coordination restarted was not a counted death: %+v %s", at, st.Items[task.ID].State)
	}
}

func TestAPlanQuestionDoesNotStopTheRecoveryOfAVanishedTask(t *testing.T) {
	t.Parallel()
	c, m, task, _ := requested(t, nil)
	pass(t, c) // the coordinator sees the session live
	st, _ := snapshotOf(c.Service.Store)
	first := st.Items[task.ID].Attempt
	execute(t, c.Service, control.Request{Op: "ask", ID: st.Items[task.ID].Plan, Body: "Is the plan still right?"})
	m.status.Windows = nil
	pass(t, c)
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	resumed := st.Attempts[st.Items[task.ID].Attempt]
	if st.Attempts[first].Reason != control.EndVanished || resumed.ID == first || !m.launches[resumed.RunID].Spawn.Resume {
		t.Fatalf("the vanished task was not resumed under an open plan question: %+v", resumed)
	}
}

func TestAPassRecordsASightingOnlyWhileCoordinating(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	if at := kept(control.Attempt{}, reconcile.Session{Live: true}, now, false); !at.LiveAt.IsZero() {
		t.Error("a pass overlapping a stop recorded a sighting")
	}
	if at := kept(control.Attempt{}, reconcile.Session{Live: true}, now, true); !at.LiveAt.Equal(now) {
		t.Error("a live window was not recorded")
	}
	if at := kept(control.Attempt{LiveAt: now}, reconcile.Session{}, now.Add(time.Minute), true); !at.LiveAt.Equal(now) {
		t.Error("a dead window moved the last sighting")
	}
}
