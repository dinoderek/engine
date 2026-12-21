package controlrun

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/session"
)

func TestEditedCardInvalidatesStalePlacement(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	pass(t, c)
	// The pass decided on the records as they were before the edit.
	inTx(t, c.Service.Store, func(tx *control.Tx) {
		execute(t, c.Service, control.Request{Op: "edit", ID: task.ID, Version: task.Version,
			Item: control.Item{Title: task.Title, Body: task.Body, Requires: []string{"linux"}, Tier: "deep"}})
		if err := c.dispatch(tx, reconcile.Action{Item: task.ID, Host: "devbox", Harness: "claude"}, c.Config); err == nil {
			t.Fatal("stale placement reserved an execution")
		}
	})
	after, err := snapshotOf(c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Attempts) != 0 || h.calls != 0 {
		t.Fatal("stale placement launched work")
	}
	pass(t, c)
	after, err = snapshotOf(c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	if len(after.Attempts) != 0 || h.calls != 0 {
		t.Fatal("recomputed placement ignored new capabilities")
	}
}

// limitedAskedOn starts a task whose session hit a limit that has reset, then
// asks a question on the item, and runs a pass.
func limitedAskedOn(t *testing.T, onPlan bool) (c *Coordinator, task control.Item, question control.Response, resumes *int) {
	c, h, _, plan, task := setup(t)
	pass(t, c)
	pass(t, c)
	now := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	c.Service.Now = func() time.Time { return now }
	h.status.Windows[0].State = session.StateLimited
	h.status.Windows[0].ResetsAt = now.Add(-3 * time.Minute).Unix()
	resumes = new(int)
	c.Resume = func(reconcile.Session, func(string) error) error { *resumes++; return nil }
	target := task.ID
	if onPlan {
		target = plan.ID
	}
	question, err := c.Service.Execute(control.Actor{Name: "operator", Role: "operator"},
		control.Request{Op: "ask", ID: target, Body: "Pause to decide scope", Key: "stop"})
	if err != nil {
		t.Fatal(err)
	}
	pass(t, c)
	return c, task, question, resumes
}

func TestATaskQuestionPreventsAutomaticResumeUntilResolved(t *testing.T) {
	t.Parallel()
	c, task, question, resumes := limitedAskedOn(t, false)
	st, err := snapshotOf(c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	if *resumes != 0 || st.Attempts[st.Items[task.ID].Attempt].ResumedFor != 0 {
		t.Fatal("unresolved task question allowed quota recovery")
	}
	_, err = c.Service.Execute(control.Actor{Name: "operator", Role: "operator"},
		control.Request{Op: "resolve", ReplyTo: question.Updates[0].ID, Body: "Continue with the agreed scope", Key: "resolve"})
	if err != nil {
		t.Fatal(err)
	}
	pass(t, c)
	if *resumes != 1 {
		t.Fatal("resolved task question prevented recovery")
	}
}

func TestAPlanQuestionDoesNotPreventAutomaticResume(t *testing.T) {
	t.Parallel()
	_, _, _, resumes := limitedAskedOn(t, true)
	if *resumes != 1 {
		t.Fatal("a plan question held back a running task's quota recovery")
	}
}

func TestAPlanQuestionKeepsANewTaskOutOfPlacement(t *testing.T) {
	t.Parallel()
	c, h, _, plan, task := setup(t)
	execute(t, c.Service, control.Request{Op: "ask", ID: plan.ID, Body: "Pause to decide scope"})
	pass(t, c)
	st, err := snapshotOf(c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Attempts) != 0 || h.calls != 0 || st.Items[task.ID].State != "todo" {
		t.Fatalf("a held task was placed: %d attempts, %d launches, %s", len(st.Attempts), h.calls, st.Items[task.ID].State)
	}
}

func TestARepositoryRequirementPlacesEveryTaskAndMakesItHeavy(t *testing.T) {
	t.Parallel()
	c, h, repo, _, task := setup(t)
	execute(t, c.Service, control.Request{Op: "edit", ID: repo.ID, Version: repo.Version, Item: control.Item{Requires: []string{"ios"}}})
	devbox := c.Config.Hosts["devbox"]
	devbox.Capabilities = []string{"linux"}
	c.Config.Hosts["devbox"] = devbox
	c.Config.HeavyCapabilities = []string{"ios"}
	pass(t, c)
	pass(t, c)
	if st, err := snapshotOf(c.Service.Store); err != nil || st.Items[task.ID].Attempt != "" {
		t.Fatalf("a host without the repository's capability took its task: %v", err)
	}
	devbox.Capabilities = []string{"linux", "ios"}
	c.Config.Hosts["devbox"] = devbox
	pass(t, c)
	st, err := snapshotOf(c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	at := st.Attempts[st.Items[task.ID].Attempt]
	if at.Host != "devbox" || !h.launches[at.RunID].Spawn.Heavy {
		t.Fatalf("task with the repository's heavy capability: attempt %+v, launch %+v", at, h.launches[at.RunID].Spawn)
	}
}

func TestConversionInvalidatesPlacementAcrossRestart(t *testing.T) {
	t.Parallel()
	c, h, repo, plan, task := setup(t)
	s := c.Service
	execute(t, s, control.Request{Op: "gates", ID: repo.ID, Version: repo.Version, Item: control.Item{Gates: &control.GateContract{Focused: "fast", Full: "all"}}})
	pass(t, c)
	for _, mode := range []string{control.DeliveryPlan, control.DeliveryTask} {
		inTx(t, s.Store, func(tx *control.Tx) {
			prior, _ := tx.Item(plan.ID)
			if control.EffectiveDelivery(prior) == mode || !prior.Coordinating {
				t.Fatal(prior)
			}
			stopped := execute(t, s, control.Request{Op: "stop", ID: plan.ID})
			preview, err := s.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: "conversion-preview", ID: plan.ID})
			if err != nil {
				t.Fatal(err)
			}
			changed := execute(t, s, control.Request{Op: "delivery", ID: plan.ID, Version: stopped.Version, Snapshot: preview.Conversion.Snapshot, Item: control.Item{Delivery: mode}})
			execute(t, s, control.Request{Op: "run", ID: plan.ID, Version: changed.Version})
			if err := c.dispatch(tx, reconcile.Action{Item: task.ID, Host: "devbox", Harness: "claude"}, c.Config); err == nil {
				t.Fatal("stale placement reserved an execution")
			}
		})
		after, err := snapshotOf(s.Store)
		if err != nil || len(after.Attempts) != 0 || h.calls != 0 {
			t.Fatal("stale placement launched", err)
		}
	}
}

func TestLaunchReadsInstructionsEditedAfterPlacement(t *testing.T) {
	t.Parallel()
	c, h, repo, _, task := setup(t)
	pass(t, c)
	inTx(t, c.Service.Store, func(tx *control.Tx) {
		// Pin the placement snapshot before the operator changes the rules.
		tx.Item(repo.ID)
		text := "Use the local test service."
		execute(t, c.Service, control.Request{Op: "edit", ID: repo.ID, Version: repo.Version, Item: control.Item{Instructions: &text}})
		if err := c.dispatch(tx, reconcile.Action{Item: task.ID, Host: "devbox", Harness: "claude"}, c.Config); err != nil {
			t.Fatal(err)
		}
		if len(h.launches) != 1 {
			t.Fatalf("got %d launches", len(h.launches))
		}
		for _, req := range h.launches {
			if !strings.Contains(req.Spawn.Kickoff, text) {
				t.Fatalf("kickoff missed the edit: %s", req.Spawn.Kickoff)
			}
		}
	})
}
