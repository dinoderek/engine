package control

import (
	"errors"
	"strings"
	"testing"
)

// coordinatedTask is movable, with its plan coordinated.
func coordinatedTask(t *testing.T) (Service, Item, Actor, Attempt) {
	t.Helper()
	s, task, worker, at := movable(t)
	call(t, s, op, Request{Op: "run", ID: task.Plan})
	return s, task, worker, at
}

// restartOf is the recovery restart of at under key.
func restartOf(at Attempt, key string) Request {
	return Request{Op: "recovery-restart", ID: at.Item, Key: key, Transition: &Transition{Attempt: at.ID, Run: at.RunID, Reason: "its session hung"}}
}

// A restart in place ends the attempt moved back onto its own host and
// harness, under the action's key: the credential is revoked, the task
// keeps its state and merge queue place, and applying it again replays.
func TestARecoveryRestartEndsTheAttemptMovedInPlace(t *testing.T) {
	t.Parallel()
	s, task, worker, at := coordinatedTask(t)
	task = mustSnapshot(t, s).Items[task.ID]
	call(t, s, worker, Request{Op: "state", ID: task.ID, Version: task.Version, State: "in-review", Item: Item{PR: good().PR}})
	call(t, s, worker, ready(task.ID, good()))
	before := len(mustSnapshot(t, s).Updates)
	out := call(t, s, coordinator, restartOf(at, "recovery/i1/r1/a"))
	got := out.Attempt
	if got.State != "ended" || got.Reason != EndMoved || got.Recovery != "recovery/i1/r1/a" || got.MoveHost != "devbox" || got.MoveHarness != at.Harness || got.MovedBlind {
		t.Fatalf("restarted attempt %+v", got)
	}
	if out.Item.State != "in-review" || out.Item.Held || out.Item.Version != 4 {
		t.Fatalf("restarted task %+v", out.Item)
	}
	if again := call(t, s, coordinator, restartOf(at, "recovery/i1/r1/a")); again.Item.Version != out.Item.Version {
		t.Fatalf("applying again restarted again: %+v", again.Item)
	}
	st := mustSnapshot(t, s)
	last := st.Updates[len(st.Updates)-1]
	if n := len(st.Updates) - before; n != 1 || !strings.Contains(last.Body, "recovery restarts the session in place (its session hung)") || last.Author != "coordinator" {
		t.Fatalf("%d updates, last %+v", n, last)
	}
	if q := call(t, s, op, Request{Op: "merge-queue", ID: task.Repo}).Queue; len(q) != 1 || q[0].Task != task.ID {
		t.Fatalf("the restart lost the queue place: %+v", q)
	}
	reject(t, s, worker, Request{Op: "say", ID: task.ID, Body: "still here"}, 403)
	reject(t, s, op, Request{Op: "claim", ID: task.ID, Version: out.Item.Version, Body: "spare", State: "claude"}, 409)
	if next := call(t, s, op, Request{Op: "claim", ID: task.ID, Version: out.Item.Version, Body: "devbox", State: "claude"}); next.Item.State != "in-review" {
		t.Fatalf("the restarted task's dispatch: %+v", next.Item)
	}
}

// A recovery move sends the task anywhere but its old host, never blind,
// and an operator's move afterwards takes it over.
func TestARecoveryMoveAvoidsTheOldHostAndYieldsToTheOperator(t *testing.T) {
	t.Parallel()
	s, task, _, at := coordinatedTask(t)
	out := call(t, s, coordinator, Request{Op: "recovery-move", ID: task.ID, Key: "k", Transition: &Transition{Attempt: at.ID, Run: at.RunID}})
	if out.Attempt.MoveHost != "" || out.Attempt.Recovery != "k" || out.Attempt.MovedBlind || !strings.Contains(out.Updates[0].Body, "recovery moves the task (no reason given)") {
		t.Fatalf("moved attempt %+v, %+v", out.Attempt, out.Updates)
	}
	reject(t, s, op, Request{Op: "claim", ID: task.ID, Version: out.Item.Version, Body: "devbox", State: "claude"}, 409)
	over := call(t, s, op, Request{Op: "task-move", ID: task.ID, Move: &MoveRequest{Host: "devbox"}})
	if over.Attempt.Recovery != "" || over.Attempt.MoveHost != "devbox" {
		t.Fatalf("the operator's move after recovery's: %+v", over.Attempt)
	}
}

// Every refusal leaves the execution running: recovery never replaces a
// session the operator holds or answers for, one it cannot see, or one
// that changed since its decision.
func TestARecoveryRestartOrMoveRefusesWhatItMayNotReplace(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		prep   func(s *Service, task Item, worker Actor, at *Attempt)
		req    func(at Attempt) Request
		status int
		reason string
	}{
		"unread host": {prep: func(s *Service, _ Item, _ Actor, _ *Attempt) {
			s.Hosts = func() HostStatus { f := readFleet(); f.Hosts[0].Unreachable = "ssh: exit 255"; return f }
		}, status: 409, reason: ReasonUnread},
		"no pass yet": {prep: func(s *Service, _ Item, _ Actor, _ *Attempt) { s.Hosts = nil }, status: 409, reason: ReasonUnread},
		"question": {prep: func(s *Service, task Item, worker Actor, _ *Attempt) {
			call(t, *s, worker, Request{Op: "ask", ID: task.ID, Body: "which?", Class: "product"})
		}, status: 409},
		"needs-human": {prep: func(s *Service, task Item, worker Actor, _ *Attempt) {
			call(t, *s, worker, Request{Op: "state", ID: task.ID, Version: 2, State: "needs-human"})
		}, status: 409},
		"stopped": {prep: func(s *Service, task Item, _ Actor, _ *Attempt) {
			call(t, *s, op, Request{Op: "task-stop", ID: task.ID})
		}, status: 409},
		"plan stopped": {prep: func(s *Service, task Item, _ Actor, _ *Attempt) {
			plan, _ := mustSnapshot(t, *s).Items[task.Plan]
			call(t, *s, op, Request{Op: "stop", ID: plan.ID, Version: plan.Version})
		}, status: 409},
		"another run": {prep: func(_ *Service, _ Item, _ Actor, at *Attempt) { at.RunID = "other" }, status: 409},
		"paused host": {prep: func(s *Service, _ Item, _ Actor, _ *Attempt) {
			call(t, *s, op, Request{Op: "host-pause", ID: "devbox"})
		}, status: 409},
		"unready host": {prep: func(s *Service, _ Item, _ Actor, _ *Attempt) {
			s.Hosts = func() HostStatus { f := readFleet(); f.Hosts[0].Unready = "tmux directory gone"; return f }
		}, status: 409},
		"signed out": {prep: func(s *Service, _ Item, _ Actor, _ *Attempt) {
			s.Hosts = func() HostStatus { f := readFleet(); f.Hosts[0].SignedOut = []string{"claude"}; return f }
		}, status: 409},
		"nowhere to move": {prep: func(s *Service, _ Item, _ Actor, _ *Attempt) {
			s.Hosts = func() HostStatus { f := readFleet(); f.Hosts[2].Unready = "tmux directory gone"; return f }
		}, req: func(at Attempt) Request {
			return Request{Op: "recovery-move", ID: at.Item, Key: "k", Transition: &Transition{Attempt: at.ID, Run: at.RunID}}
		}, status: 409},
		"move home": {req: func(at Attempt) Request {
			return Request{Op: "recovery-move", ID: at.Item, Key: "k", Transition: &Transition{Attempt: at.ID, Run: at.RunID, Host: "devbox"}}
		}, status: 400},
		"operator": {req: func(at Attempt) Request { r := restartOf(at, "k"); r.Op = "say"; return r }, status: 400},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s, task, worker, at := coordinatedTask(t)
			seen := at
			if c.prep != nil {
				c.prep(&s, task, worker, &seen)
			}
			req := restartOf(seen, "k")
			if c.req != nil {
				req = c.req(seen)
			}
			_, err := s.Execute(coordinator, req)
			var p *Problem
			if !errors.As(err, &p) || p.Status != c.status || p.Reason != c.reason {
				t.Fatalf("err = %v", err)
			}
			if got := mustSnapshot(t, s).Attempts[at.ID]; got.Reason == EndMoved {
				t.Fatalf("a refused transition ended the attempt: %+v", got)
			}
		})
	}
	s, _, _, at := coordinatedTask(t)
	reject(t, s, op, restartOf(at, "k"), 403)
}

// A dispatch still in flight has no session to replace.
func TestARecoveryRestartRefusesADispatchInFlight(t *testing.T) {
	t.Parallel()
	s := service(t)
	s.Hosts = readFleet
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	_, out := dispatch(t, s, task)
	reject(t, s, coordinator, restartOf(*out.Attempt, "k"), 409)
}

// A planner restarts in place while its plan is approved, and never moves.
func TestAPlannerRestartsInPlaceOnly(t *testing.T) {
	t.Parallel()
	s := service(t)
	s.Hosts = readFleet
	repo, plan := repoPlan(t, s)
	plan = approve(t, s, plan)
	call(t, s, op, Request{Op: "run", ID: plan.ID})
	_, out := dispatch(t, s, plan)
	launched(t, s, out.Attempt.ID)
	at := mustSnapshot(t, s).Attempts[out.Attempt.ID]
	newTask(t, s, repo.ID, plan.ID)
	reject(t, s, coordinator, Request{Op: "recovery-move", ID: plan.ID, Key: "m", Transition: &Transition{Attempt: at.ID, Run: at.RunID}}, 409)
	got := call(t, s, coordinator, restartOf(at, "r")).Attempt
	if got.Reason != EndMoved || got.MoveHost != "devbox" || got.Recovery != "r" {
		t.Fatalf("restarted planner %+v", got)
	}
}

// A recovery restart neither counts toward DeathCap nor resets the count:
// a crash loop keeps its strikes across it.
func TestARecoveryRestartKeepsTheStrikeCount(t *testing.T) {
	t.Parallel()
	s, task, _, first := coordinatedTask(t)
	editAttempt(t, s.Store, first.ID, func(at *Attempt) { at.State, at.Reason, at.Crashed = "ended", EndVanished, true })
	_, second := dispatch(t, s, mustSnapshot(t, s).Items[task.ID])
	launched(t, s, second.Attempt.ID)
	call(t, s, coordinator, restartOf(mustSnapshot(t, s).Attempts[second.Attempt.ID], "r"))
	_, third := dispatch(t, s, mustSnapshot(t, s).Items[task.ID])
	st := mustSnapshot(t, s)
	if n := claimedDeaths(st.tx(), st.Attempts[third.Attempt.ID], st.Items[task.Plan].StoppedAt); n != 1 {
		t.Fatalf("claimed deaths before the third attempt: %d, want 1", n)
	}
}

// A hold follows an execution that ended, never stops one, holds the task
// as the operator's stop does, back in todo off the merge queue, and is the
// operator's to lift; their resume clears whose it was.
func TestARecoveryHoldHoldsAnEndedTaskUntilTheOperatorResumesIt(t *testing.T) {
	t.Parallel()
	s, task, worker, at := coordinatedTask(t)
	hold := Request{Op: "recovery-hold", ID: task.ID, Key: "h", Transition: &Transition{Attempt: at.ID, Reason: "it keeps crashing"}}
	reject(t, s, coordinator, hold, 409)
	task = mustSnapshot(t, s).Items[task.ID]
	call(t, s, worker, Request{Op: "state", ID: task.ID, Version: task.Version, State: "in-review", Item: Item{PR: good().PR}})
	call(t, s, worker, ready(task.ID, good()))
	editAttempt(t, s.Store, at.ID, func(a *Attempt) { a.State, a.Reason = "ended", EndVanished })
	out := call(t, s, coordinator, hold)
	if !out.Item.Held || out.Item.HeldBy != HeldByRecovery || out.Item.State != "todo" || !strings.Contains(out.Updates[len(out.Updates)-1].Body, "recovery held the task (it keeps crashing)") {
		t.Fatalf("held %+v, %+v", out.Item, out.Updates)
	}
	if q := call(t, s, op, Request{Op: "merge-queue", ID: task.Repo}).Queue; len(q) != 0 {
		t.Fatalf("a held task kept its merge queue entry: %+v", q)
	}
	reject(t, s, coordinator, Request{Op: "recovery-hold", ID: task.ID, Key: "h2", Transition: &Transition{Attempt: at.ID}}, 409)
	reject(t, s, op, Request{Op: "claim", ID: task.ID, Version: out.Item.Version, Body: "devbox", State: "claude"}, 409)
	resumed := call(t, s, op, Request{Op: "task-resume", ID: task.ID})
	if resumed.Item.Held || resumed.Item.HeldBy != "" {
		t.Fatalf("resumed %+v", resumed.Item)
	}
	plan := mustSnapshot(t, s).Items[task.Plan]
	reject(t, s, coordinator, Request{Op: "recovery-hold", ID: plan.ID, Key: "p", Transition: &Transition{Attempt: at.ID}}, 409)
	reject(t, s, op, Request{Op: "create", Item: Item{Kind: "task", Repo: task.Repo, Plan: task.Plan, Title: "x", HeldBy: HeldByRecovery}}, 400)
}

// A hold, as a restart or move, leaves an item waiting on the operator,
// or in a stopped plan, to them: its state and merge queue entry stay.
func TestARecoveryHoldLeavesTheOperatorsItemsAlone(t *testing.T) {
	t.Parallel()
	cases := map[string]func(s Service, task Item, worker Actor){
		"question": func(s Service, task Item, worker Actor) {
			call(t, s, worker, Request{Op: "ask", ID: task.ID, Body: "which?", Class: "product"})
		},
		"needs-human": func(s Service, task Item, worker Actor) {
			call(t, s, worker, Request{Op: "state", ID: task.ID, Version: 2, State: "needs-human"})
		},
		"plan stopped": func(s Service, task Item, _ Actor) {
			plan := mustSnapshot(t, s).Items[task.Plan]
			call(t, s, op, Request{Op: "stop", ID: plan.ID, Version: plan.Version})
		},
	}
	for name, prep := range cases {
		s, task, worker, at := coordinatedTask(t)
		prep(s, task, worker)
		editAttempt(t, s.Store, at.ID, func(a *Attempt) { a.State, a.Reason = "ended", EndVanished })
		before := mustSnapshot(t, s).Items[task.ID]
		reject(t, s, coordinator, Request{Op: "recovery-hold", ID: task.ID, Key: "h", Transition: &Transition{Attempt: at.ID}}, 409)
		if after := mustSnapshot(t, s).Items[task.ID]; after.Held || after.State != before.State {
			t.Errorf("%s: %+v", name, after)
		}
	}
}

// The release of a moved attempt records the head it found and what origin
// lacks, once.
func TestMovedReleasedRecordsTheHeadAndWhatWasLeft(t *testing.T) {
	t.Parallel()
	s, task, _, at := coordinatedTask(t)
	call(t, s, coordinator, restartOf(at, "r"))
	if err := s.MovedReleased(at.ID, "abc", "2 commits"); err != nil {
		t.Fatal(err)
	}
	if err := s.MovedReleased(at.ID, "def", ""); err != nil {
		t.Fatal(err)
	}
	if got := mustSnapshot(t, s).Attempts[at.ID]; !got.MoveReleased || got.MoveHead != "abc" || got.MoveLeft != "2 commits" || got.Item != task.ID {
		t.Fatalf("released %+v", got)
	}
}
