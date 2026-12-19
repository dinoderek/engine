package control

import "testing"

// A death whose body says the session ran out of memory counts exactly as a
// plain one does: the first is an early death that returns the task to todo,
// the second fails it, and the tails are kept.
func TestAnOOMDeathCountsAsAPlainEarlyDeath(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

// EndOOM records the kill and its peak on the attempt, which otherwise
// ends, and counts, exactly as EndDead ends it; Crashes counts the crashes
// in a row it ends.
func TestEndOOMRecordsTheKillAndCountsAsAPlainDeath(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	var crashes []int
	for range DeathCap {
		current := call(t, s, op, Request{Op: "get", ID: task.ID}).Item
		_, out := dispatch(t, s, *current)
		launched(t, s, out.Attempt.ID)
		longLived(t, s, out.Attempt.ID)
		at, err := s.EndOOM(out.Attempt.ID, "killed for running out of memory", "Killed", 2<<30)
		if err != nil {
			t.Fatal(err)
		}
		if !at.OOM || at.MemoryPeak != 2<<30 || !at.Crashed || at.Tail != "Killed" {
			t.Fatalf("the OOM death: %+v", at)
		}
		st, _ := s.Store.snapshot()
		crashes = append(crashes, Crashes(st.tx(), at))
	}
	if crashes[0] != 1 || crashes[1] != 2 || crashes[2] != DeathCap {
		t.Errorf("crashes in a row: %v", crashes)
	}
	if current := call(t, s, op, Request{Op: "get", ID: task.ID}).Item; current.State != "failed" {
		t.Errorf("the cap's OOM crash left the task %s", current.State)
	}
	st, _ := s.Store.snapshot()
	if n := Crashes(st.tx(), Attempt{ID: "a99", Item: task.ID}); n != 0 {
		t.Errorf("an attempt that did not crash counts %d", n)
	}
}
