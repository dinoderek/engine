package controlrun

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

// A held finalisation turn holds its repository's merge queue: a task's
// merge waits until the turn ends, then merges.
func TestAHeldFinalisationTurnHoldsTheRepositorysMerges(t *testing.T) {
	t.Parallel()
	c, m, task, _ := requested(t, reply(hostops.CodeMerged, "merged at "+reviewedHead))
	relaxRepo(t, c, task.Repo)
	st, _ := snapshotOf(c.Service.Store)
	item := st.Items[task.ID]
	deadline := c.now().Add(control.FinalTurnWait)
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		// Another task of the plan, on the same live execution, holds the turn.
		tx.PutItem(control.Item{ID: "t900", Kind: "task", Repo: item.Repo, Plan: item.Plan, State: "running", Attempt: item.Attempt})
		repo, _ := tx.Item(item.Repo)
		repo.Final = &control.Finalisation{Holder: &control.FinalTurn{Task: "t900", Plan: item.Plan, Attempt: item.Attempt,
			Granted: c.now(), Deadline: deadline}}
		tx.PutItem(repo)
		return nil
	})
	v, err := c.queueView(item.Repo)
	if err != nil || v.Final["devbox"] != "t900" {
		t.Fatalf("the queue view's holder %q: %v", v.Final, err)
	}
	pass(t, c)
	pass(t, c)
	if len(m.merges()) != 0 {
		t.Fatalf("merged while the turn was held: %+v", m.merges())
	}
	later(c, control.FinalTurnWait)
	pass(t, c)
	if len(m.merges()) != 1 {
		t.Fatalf("merges after the turn's deadline: %+v", m.merges())
	}
	if u, ok := lastUpdate(t, c, "t900", control.KindFinalReleased); !ok || !strings.Contains(u.Body, "deadline") {
		t.Fatalf("the expired turn's release: %+v", u)
	}
}

// A grant or release of the turn wakes the task's executor.
func TestFinalisationTurnUpdatesWakeTheExecutor(t *testing.T) {
	t.Parallel()
	c, _, _, _, task := setup(t)
	coordinator := control.Actor{Name: "coordinator", Role: "coordinator"}
	for _, kind := range []string{control.KindFinalTurn, control.KindFinalReleased} {
		mutate(t, c.Service.Store, func(tx *control.Tx) error {
			u := tx.AppendUpdate(coordinator, control.Request{ID: task.ID}, kind, kind, c.now())
			if _, last := pendingRange(tx, task, control.Attempt{ID: "worker", Seen: u.ID - 1}); last != u.ID {
				t.Errorf("%s does not wake the executor: last %d, want %d", kind, last, u.ID)
			}
			return nil
		})
	}
}

// A pass with no plan coordinated still releases a lapsed turn.
func TestAPassWithNothingCoordinatedSweepsTheTurns(t *testing.T) {
	t.Parallel()
	c, _, _, plan, task := setup(t)
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		repo, _ := tx.Item(task.Repo)
		repo.Final = &control.Finalisation{Holder: &control.FinalTurn{Task: task.ID, Plan: plan.ID, Attempt: "a404",
			Granted: c.now(), Deadline: c.now().Add(control.FinalTurnWait)}}
		tx.PutItem(repo)
		p, _ := tx.Item(plan.ID)
		p.Coordinating = false
		tx.PutItem(p)
		return nil
	})
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if f := st.Items[task.Repo].Final; f != nil {
		t.Fatalf("the lapsed turn stayed: %+v", f)
	}
}
