package control

import "testing"

// A death whose body says the session ran out of memory counts exactly as a
// plain one does: the first is an early death that returns the task to todo,
// the second fails it, and the tails are kept.
func TestAnOOMDeathCountsAsAPlainEarlyDeath(t *testing.T) {
	const oom = "its session demo-1 was killed for running out of memory (memory peak 2.0 GiB)"
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	_, first := dispatch(t, s, task)
	launched(t, s, first.Attempt.ID)
	at, err := s.EndDead(first.Attempt.ID, oom, "Killed")
	if err != nil {
		t.Fatal(err)
	}
	current := call(t, s, op, Request{Op: "get", ID: task.ID}).Item
	if at.Reason != EndEarlyDeath || !at.Early || at.Tail != "Killed" || current.State != "todo" {
		t.Fatalf("the first early death: %+v, task %s", at, current.State)
	}
	_, second := dispatch(t, s, *current)
	launched(t, s, second.Attempt.ID)
	at, err = s.EndDead(second.Attempt.ID, oom, "Killed again")
	if err != nil {
		t.Fatal(err)
	}
	current = call(t, s, op, Request{Op: "get", ID: task.ID}).Item
	if at.Reason != EndFailed || !at.Early || current.State != "failed" {
		t.Fatalf("the second early death: %+v, task %s", at, current.State)
	}
}

// A claimed session killed for memory is a counted crash that resumes, until
// the cap, as any other claimed death.
func TestAnOOMDeathAfterClaimingCountsAsACrash(t *testing.T) {
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	_, out := dispatch(t, s, task)
	launched(t, s, out.Attempt.ID)
	longLived(t, s, out.Attempt.ID)
	at, err := s.EndDead(out.Attempt.ID, "its session demo-1 was killed for running out of memory", "Killed")
	if err != nil {
		t.Fatal(err)
	}
	if at.Reason != EndVanished || !at.Crashed || at.Early || at.Tail != "Killed" {
		t.Fatalf("claimed OOM death: %+v", at)
	}
}
