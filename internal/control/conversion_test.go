package control

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func previewMode(t *testing.T, s Service, p Item) *Conversion {
	t.Helper()
	return call(t, s, op, Request{Op: "conversion-preview", ID: p.ID}).Conversion
}

func applyMode(p Item, c *Conversion) Request {
	return Request{Op: "delivery", Key: Secret(), ID: p.ID, Version: c.Version, Snapshot: c.Snapshot, Item: Item{Delivery: c.Delivery}}
}

func TestConvertRemainingWork(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, "")
	p, done := repoPlanIn(t, s, repo.ID)
	done = *call(t, s, op, Request{Op: "complete-external", ID: done.ID, Version: done.Version, Item: Item{PR: externalPR(repo.Slug)}}).Item
	wait, _ := repoPlanIn(t, s, repo.ID)
	a := taskAfter(t, s, repo.ID, p.ID)
	b := taskAfter(t, s, repo.ID, p.ID, a.ID)
	p = approve(t, s, p)
	p = *call(t, s, op, Request{Op: "state", ID: p.ID, Version: p.Version, State: "planned"}).Item
	p = runPlan(t, s, p.ID, wait.ID)
	before := mustSnapshot(t, s)
	c := previewMode(t, s, p)
	if c.Acceptance != b.ID || !reflect.DeepEqual(c.Delivered, []string{done.ID}) || !reflect.DeepEqual(c.Remaining, []string{a.ID, b.ID}) || len(c.Blockers) > 0 || c.ApprovalRequired || !reflect.DeepEqual(c.Gates, &testGates) {
		t.Fatalf("%+v", c)
	}
	if !reflect.DeepEqual(before, mustSnapshot(t, s)) {
		t.Fatal("preview wrote records")
	}
	r := applyMode(p, c)
	reject(t, s, op, Request{Op: r.Op, ID: p.ID, Version: r.Version, Item: r.Item}, 409)
	call(t, s, op, Request{Op: "priority", ID: a.ID, Version: a.Version, Item: Item{Priority: "P0"}})
	reject(t, s, op, r, 409)
	c = previewMode(t, s, p)
	r = applyMode(p, c)
	prior := mustSnapshot(t, s)
	got := call(t, s, op, r)
	if !reflect.DeepEqual(got, call(t, s, op, r)) {
		t.Fatal("retry")
	}
	after := mustSnapshot(t, s)
	if len(after.Updates) != len(prior.Updates)+1 || !reflect.DeepEqual(prior.Updates, after.Updates[:len(prior.Updates)]) {
		t.Fatal("lost history")
	}
	for _, id := range []string{done.ID, a.ID, b.ID, repo.ID} {
		if !reflect.DeepEqual(after.Items[id], prior.Items[id]) {
			t.Fatal(id)
		}
	}
	if got.Item.Integration.Branch != c.Branch || got.Item.ApprovedVersion != p.ApprovedVersion || !reflect.DeepEqual(got.Item.After, p.After) || !Satisfies(after.Items[done.ID], *got.Item, "") {
		t.Fatalf("%+v", got.Item)
	}
	back := call(t, s, op, applyMode(p, previewMode(t, s, p)))
	if back.Item.Delivery != DeliveryTask {
		t.Fatal(back)
	}
}

func TestConversionBlockers(t *testing.T) {
	t.Parallel()
	for _, what := range []string{"stop dispatch", "running", "in-review", "queued", "unverified PR", "open question", "branch or worktree unread", "dirty", "unpublished", "instructions", "acceptance task", "integrated"} {
		t.Run(what, func(t *testing.T) {
			s := service(t)
			repo := gatedRepo(t, s, "")
			p, a := repoPlanIn(t, s, repo.ID)
			switch what {
			case "open question":
				call(t, s, op, Request{Op: "ask", ID: p.ID, Body: "Ready?"})
			case "acceptance task":
				taskAfter(t, s, repo.ID, p.ID)
			}
			err := s.Store.Write(context.Background(), func(tx *Tx) error {
				switch what {
				case "stop dispatch":
					p.Coordinating = true
					tx.PutItem(p)
				case "running", "in-review":
					a.State = what
				case "queued":
					tx.PutQueueEntry(QueueEntry{Task: a.ID, Repo: repo.ID, Request: 1})
				case "unverified PR":
					a.PR = externalPR(repo.Slug)
				case "instructions":
					a.Body = "Open a PR and request a merge"
				case "integrated":
					a.Integrated = &TaskIntegration{Commit: "abc"}
				case "dirty", "unpublished", "branch or worktree unread":
					tx.PutAttempt(Attempt{ID: "a100", Item: a.ID, State: "ended", Host: "mac"})
					if what != "branch or worktree unread" {
						s.CheckWork = func(Attempt) BranchStatus { return BranchStatus{Problem: what} }
					}
				}
				tx.PutItem(a)
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			c := previewMode(t, s, p)
			if !strings.Contains(strings.Join(c.Blockers, " "), what) {
				t.Fatalf("%+v", c)
			}
			reject(t, s, op, applyMode(p, c), 409)
		})
	}
}

func TestConversionMixedPreviewAndWorker(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, "")
	p, a := repoPlanIn(t, s, repo.ID)
	done := taskAfter(t, s, repo.ID, p.ID)
	call(t, s, op, Request{Op: "complete-external", ID: done.ID, Version: done.Version, Item: Item{PR: externalPR(repo.Slug)}})
	taskAfter(t, s, repo.ID, p.ID, a.ID)
	p = approve(t, s, p)
	worker, out := dispatch(t, s, a)
	call(t, s, op, Request{Op: "state", ID: a.ID, Version: out.Item.Version, State: "in-review", Item: Item{PR: externalPR(repo.Slug)}})
	call(t, s, worker, ready(a.ID, good()))
	call(t, s, op, Request{Op: "ask", ID: p.ID, Body: "Proceed?"})
	c := previewMode(t, s, p)
	if len(c.Queue) != 1 || c.Queue[0].Task != a.ID || len(c.Delivered) != 1 || len(c.Remaining) != 2 {
		t.Fatal(c)
	}
	for _, part := range []string{out.Attempt.ID, "in-review", externalPR(repo.Slug), "open question"} {
		if !strings.Contains(strings.Join(c.Blockers, " "), part) {
			t.Fatalf("%+v", c)
		}
	}
	if got := call(t, s, worker, Request{Op: "conversion-preview", ID: p.ID}).Conversion; !reflect.DeepEqual(got, c) {
		t.Fatalf("a session previews %+v, want %+v", got, c)
	}
	reject(t, s, worker, applyMode(p, c), 409)
}

func TestUnapprovedPlanNeedsApprovalAfterConversion(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, "")
	p, _ := repoPlanIn(t, s, repo.ID)
	p = *call(t, s, op, Request{Op: "edit", ID: p.ID, Version: p.Version, Item: Item{Title: "Edited", Body: "Changed"}}).Item
	c := previewMode(t, s, p)
	if !c.ApprovalRequired {
		t.Fatal(c)
	}
	got := call(t, s, op, applyMode(p, c))
	if got.Item.ApprovedVersion != 0 || !strings.Contains(lastUpdate(t, s, p.ID).Body, "approval required") {
		t.Fatal(got)
	}
	reject(t, s, op, Request{Op: "run", ID: p.ID}, 409)
}

func TestConversionRechecksPublishedHeadAndWaitVersion(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, "")
	p, a := repoPlanIn(t, s, repo.ID)
	wait, _ := repoPlanIn(t, s, repo.ID)
	p = runPlan(t, s, approve(t, s, p).ID, wait.ID)
	if err := s.Store.Write(context.Background(), func(tx *Tx) error {
		tx.PutAttempt(Attempt{ID: "a101", Item: a.ID, State: "ended", Branch: "task"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	tip := "first"
	s.CheckWork = func(Attempt) BranchStatus { return BranchStatus{Head: tip} }
	r := applyMode(p, previewMode(t, s, p))
	tip = "second"
	reject(t, s, op, r, 409)
	r = applyMode(p, previewMode(t, s, p))
	approve(t, s, wait)
	reject(t, s, op, r, 409)
	fresh := applyMode(p, previewMode(t, s, p))
	first := call(t, s, op, fresh)
	s.CheckWork = func(Attempt) BranchStatus { t.Fatal("replay contacted host"); return BranchStatus{} }
	if !reflect.DeepEqual(first, call(t, s, op, fresh)) {
		t.Fatal("receipt changed")
	}
}

func TestRevertChecksForLostIntegrationAcknowledgement(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, DeliveryPlan)
	p := newPlan(t, s, repo.ID, "")
	taskAfter(t, s, repo.ID, p.ID)
	if err := s.RecordBranch(p.ID, head, head); err != nil {
		t.Fatal(err)
	}
	remote := head
	s.BranchTip = func(r Item, branch string) string {
		if r.ID != repo.ID || branch != p.Integration.Branch {
			t.Fatal(r, branch)
		}
		return remote
	}
	r := applyMode(p, previewMode(t, s, p))
	for _, remote = range []string{"", strings.Repeat("a", 40)} {
		if c := previewMode(t, s, p); len(c.Blockers) == 0 {
			t.Fatal(c)
		}
		reject(t, s, op, r, 409)
	}
	remote = head
	call(t, s, op, r)
}

func TestStoppedBeforeReportingPR(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, "")
	p, a := repoPlanIn(t, s, repo.ID)
	p = approve(t, s, p)
	_, out := dispatch(t, s, a)
	if err := s.SetAttempt(out.Attempt.ID, "running", "@1"); err != nil {
		t.Fatal(err)
	}
	stopped := call(t, s, op, Request{Op: "task-stop", ID: a.ID})
	if stopped.Item.PR != "" {
		t.Fatal(stopped)
	}
	s.CheckWork = func(Attempt) BranchStatus { return BranchStatus{Head: head, Problem: "open PR " + good().PR} }
	c := previewMode(t, s, p)
	if !strings.Contains(strings.Join(c.Blockers, " "), good().PR) {
		t.Fatal(c)
	}
	reject(t, s, op, applyMode(p, c), 409)
}

func TestRefusedRetryCannotClearUncertainLaunchForConversion(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo := gatedRepo(t, s, "")
	p, a := repoPlanIn(t, s, repo.ID)
	runPlan(t, s, approve(t, s, p).ID)
	_, out := dispatch(t, s, a)
	for range 2 {
		if _, err := s.CheckDispatch(a.ID, out.Attempt.ID); err != nil {
			t.Fatal(err)
		}
	}
	at := refuse(t, s, Refusal{Attempt: out.Attempt.ID, Version: out.Item.Version, Cause: "config", Reason: "missing binary", End: true})
	if !at.Unresolved || at.Reason != EndRefused {
		t.Fatal(at)
	}
	p = *call(t, s, op, Request{Op: "stop", ID: p.ID}).Item
	c := previewMode(t, s, p)
	if !strings.Contains(strings.Join(c.Blockers, " "), "unresolved launch") {
		t.Fatal(c)
	}
	reject(t, s, op, applyMode(p, c), 409)
}
