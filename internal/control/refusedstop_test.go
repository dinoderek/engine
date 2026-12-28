package control

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// refusedDispatch is a task whose dispatch its host refused, transiently,
// count times since the service's now, as the coordinator records it:
// each launch checked (CheckDispatch), then refused.
func refusedDispatch(t *testing.T, s Service, count int) (Item, Attempt) {
	t.Helper()
	task, at := coordinatedDispatch(t, s)
	for i := range count {
		version, err := s.CheckDispatch(task.ID, at.ID)
		if err != nil {
			t.Fatal(err)
		}
		at = refuse(t, s, Refusal{Attempt: at.ID, Version: version, Reason: []string{"the worktree is locked", "a window is open"}[i%2], Cause: "transient"})
	}
	return *call(t, s, op, Request{Op: "get", ID: task.ID}).Item, at
}

// A launch whose outcome was never resolved may have opened its window, so
// a later launch's refusal, perhaps by that very window, does not make the
// dispatch one the operator may stop or move: both keep the 409 naming the
// reconcile.
func TestAnUnresolvedLaunchIsNeverARefusedDispatch(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := coordinatedDispatch(t, s)
	if _, err := s.CheckDispatch(task.ID, at.ID); err != nil { // its outcome is lost
		t.Fatal(err)
	}
	version, err := s.CheckDispatch(task.ID, at.ID)
	if err != nil {
		t.Fatal(err)
	}
	got := refuse(t, s, Refusal{Attempt: at.ID, Version: version, Reason: "a window is open", Cause: "transient"})
	if !got.Unresolved || got.Launching || RefusedDispatch(got) {
		t.Fatalf("after an unresolved launch and a refused retry: %+v", got)
	}
	for _, r := range []Request{{Op: "task-stop", ID: task.ID}, {Op: "task-move", ID: task.ID, Move: &MoveRequest{}}} {
		r.Key = Secret()
		_, err := s.Execute(op, r)
		if msg := problemText(t, err, 409); !strings.Contains(msg, "engine attempt reconcile "+at.ID) {
			t.Errorf("%s: %q", r.Op, msg)
		}
	}
	if _, err = s.CheckDispatch(task.ID, at.ID); err != nil {
		t.Fatal(err)
	}
	if got = attemptOf(t, s, at.ID); !got.Unresolved {
		t.Errorf("a later check cleared the unresolved launch: %+v", got)
	}
}

// coordinatedDispatch is dispatching, its plan coordinating, so that the
// coordinator's check of a launch passes.
func coordinatedDispatch(t *testing.T, s Service) (Item, Attempt) {
	t.Helper()
	task, at := dispatching(t, s)
	runPlan(t, s, task.Plan)
	return task, at
}

// problemText is err's message, failing unless it is a problem of status.
func problemText(t *testing.T, err error, status int) string {
	t.Helper()
	var p *Problem
	if !errors.As(err, &p) || p.Status != status {
		t.Fatalf("got %v, want HTTP %d", err, status)
	}
	return p.Message
}

// Each launch the coordinator checks is in flight until its host refuses
// it: only then is it a refused dispatch the operator may stop or move.
func TestALaunchIsInFlightFromItsCheckUntilItsRefusal(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := coordinatedDispatch(t, s)
	if RefusedDispatch(at) {
		t.Fatal("a dispatch never refused is a refused dispatch")
	}
	version, err := s.CheckDispatch(task.ID, at.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := attemptOf(t, s, at.ID); !got.Launching || RefusedDispatch(got) {
		t.Fatalf("a checked launch is not in flight: %+v", got)
	}
	got := refuse(t, s, Refusal{Attempt: at.ID, Version: version, Reason: "a window is open", Cause: "transient"})
	if got.Launching || !RefusedDispatch(got) {
		t.Fatalf("a refused launch is still in flight: %+v", got)
	}
	if _, err = s.CheckDispatch(task.ID, at.ID); err != nil {
		t.Fatal(err)
	}
	if got = attemptOf(t, s, at.ID); !got.Launching || RefusedDispatch(got) || got.Refusals != 1 {
		t.Fatalf("a retry's launch is not in flight: %+v", got)
	}
}

// A stop the operator resumed before the pass ends its dispatch all the
// same, saying the task is no longer held.
func TestAStopResumedBeforeItsEndSaysSo(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := refusedDispatch(t, s, 1)
	call(t, s, op, Request{Op: "task-stop", ID: task.ID})
	call(t, s, op, Request{Op: "task-resume", ID: task.ID})
	if _, err := s.CheckDispatch(task.ID, at.ID); err == nil {
		t.Fatal("the resumed stop's dispatch was launched")
	}
	st, _ := s.Store.snapshot()
	if u := st.Updates[len(st.Updates)-1]; u.Body != "refused: ended the refused dispatch without launching it again, as the operator stopped the task, since resumed or overridden" {
		t.Errorf("the end posted %q", u.Body)
	}
}

// The operator's stop of a refused dispatch holds the task at once, as a
// stop does, and records the stop on the attempt, which stays dispatching;
// the coordinator's check before its next launch ends it refused, no death,
// so it is never launched again. A second stop has nothing to stop.
func TestStopOnARefusedDispatchHoldsTheTaskAndTheNextCheckEndsIt(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := refusedDispatch(t, s, 2)
	out := call(t, s, op, Request{Op: "task-stop", ID: task.ID, Version: task.Version})
	if out.Item.State != "todo" || !out.Item.Held || out.Item.Version != task.Version+1 {
		t.Fatalf("stop: task %+v", out.Item)
	}
	if got := out.Attempt; got.State != "dispatching" || got.Ending != EndStopped || got.Refusals != 2 {
		t.Fatalf("stop: attempt %+v", got)
	}
	if len(out.Updates) != 1 || out.Updates[0].Kind != "stopped" || !strings.Contains(out.Updates[0].Body, "its refused dispatch ends on the coordinator's next pass") {
		t.Errorf("stop: updates %+v", out.Updates)
	}
	reject(t, s, op, Request{Op: "task-stop", ID: task.ID}, 409)
	reject(t, s, coordinator, Request{Op: "claim", ID: task.ID, Version: out.Item.Version, Body: "devbox", State: "claude"}, 409)

	_, err := s.CheckDispatch(task.ID, at.ID)
	if msg := problemText(t, err, 409); msg != "the operator stopped the task: its refused dispatch ended" {
		t.Errorf("the check said %q", msg)
	}
	st, err := s.Store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	ended := st.Attempts[at.ID]
	if ended.State != "ended" || ended.Reason != EndRefused || ended.Ending != EndStopped || ended.Window != "" || !ended.Ended.Equal(s.now()) {
		t.Fatalf("the check left %+v", ended)
	}
	item := st.Items[task.ID]
	if item.State != "todo" || !item.Held || item.Version != out.Item.Version+1 {
		t.Errorf("the check left the task %+v", item)
	}
	if u := st.Updates[len(st.Updates)-1]; u.Kind != "execution-ended" || u.Author != "coordinator" ||
		u.Body != "refused: ended the refused dispatch without launching it again, as the operator stopped the task; it is held until resumed" {
		t.Errorf("the end posted %s %q by %s", u.Kind, u.Body, u.Author)
	}
	if uncounted(ended) || ended.Crashed || ended.Moved() {
		t.Error("the stopped dispatch counts toward the death cap, does not reset it as a stop, or reads as a move")
	}
	if _, err = s.CheckDispatch(task.ID, at.ID); problemText(t, err, 409) != "dispatch is no longer current" {
		t.Errorf("a second check: %v", err)
	}
	reject(t, s, op, Request{Op: "task-stop", ID: task.ID}, 409)
}

// The operator's move of a refused dispatch records its destination on the
// attempt, which stays dispatching, with no confirmation though the latest
// pass could not read its host: no window opened. The task keeps its state.
// The coordinator's next check ends the attempt refused, as the operator's
// move, and the task's next dispatch goes only where the move sends it.
func TestMoveOnARefusedDispatchRecordsItsTargetAndTheNextCheckEndsIt(t *testing.T) {
	t.Parallel()
	s := service(t)
	s.Hosts = func() HostStatus {
		return HostStatus{At: s.now(), Hosts: []HostRow{{Name: "devbox", Unreachable: "ssh: timed out"}, {Name: "mac"}}}
	}
	task, at := refusedDispatch(t, s, 1)
	out := call(t, s, op, Request{Op: "task-move", ID: task.ID, Version: task.Version, Move: &MoveRequest{Host: "mac", Harness: "codex"}})
	if out.Item.State != "running" || out.Item.Held || out.Item.Version != task.Version+1 {
		t.Fatalf("move: task %+v", out.Item)
	}
	if got := out.Attempt; got.State != "dispatching" || got.Ending != EndMoved || got.MoveHost != "mac" || got.MoveHarness != "codex" || got.MovedBlind {
		t.Fatalf("move: attempt %+v", got)
	}
	if want := "moved: the operator moved the task; its refused dispatch ends on the coordinator's next pass, and it is dispatched again on host mac with harness codex"; len(out.Updates) != 1 || out.Updates[0].Kind != "moved" || out.Updates[0].Body != want {
		t.Errorf("move: updates %+v", out.Updates)
	}
	// A second move, before the pass, changes where it goes.
	again := call(t, s, op, Request{Op: "task-move", ID: task.ID, Move: &MoveRequest{Host: "mac"}})
	if again.Attempt.MoveHarness != "" || again.Attempt.Ending != EndMoved {
		t.Fatalf("a second move: %+v", again.Attempt)
	}

	_, err := s.CheckDispatch(task.ID, at.ID)
	if msg := problemText(t, err, 409); msg != "the operator moved the task: its refused dispatch ended" {
		t.Errorf("the check said %q", msg)
	}
	ended := attemptOf(t, s, at.ID)
	if ended.State != "ended" || ended.Reason != EndRefused || !ended.Moved() || ended.MoveHost != "mac" {
		t.Fatalf("the check left %+v", ended)
	}
	item := *call(t, s, op, Request{Op: "get", ID: task.ID}).Item
	if item.State != "running" || item.Version != again.Item.Version+1 || item.Status != "" {
		t.Errorf("the check left the task %+v", item)
	}
	st, _ := s.Store.snapshot()
	if !Vanished(st.tx(), item) {
		t.Error("the moved task is not dispatched again")
	}
	reject(t, s, coordinator, Request{Op: "claim", ID: task.ID, Version: item.Version, Body: "devbox", State: "claude"}, 409)
	// Until its dispatch, the ended refused dispatch can be moved again,
	// with no confirmation though its host is unread: it opened no window.
	again = call(t, s, op, Request{Op: "task-move", ID: task.ID, Move: &MoveRequest{Host: "mac", Harness: "codex"}})
	if got := again.Attempt; got.MoveHarness != "codex" || got.MovedBlind || got.State != "ended" || !got.Moved() {
		t.Fatalf("a move after the end: %+v", got)
	}
	item = *again.Item
	claimed := call(t, s, coordinator, Request{Op: "claim", ID: task.ID, Version: item.Version, Body: "mac", State: "codex", Rule: RuleMove})
	if claimed.Attempt.Host != "mac" {
		t.Errorf("the move's dispatch went to %s", claimed.Attempt.Host)
	}
}

// A dispatching attempt with no refusal since its latest launch, whether
// that launch is in flight or its outcome unresolved, keeps the 409, which
// names the reconcile for an unresolved outcome. A stale version is refused.
func TestStopAndMoveRefuseADispatchInFlightOrAStaleVersion(t *testing.T) {
	t.Parallel()
	s := service(t)
	fresh, at := dispatching(t, s)
	for _, r := range []Request{{Op: "task-stop", ID: fresh.ID}, {Op: "task-move", ID: fresh.ID, Move: &MoveRequest{}}} {
		r.Key = Secret()
		_, err := s.Execute(op, r)
		if msg := problemText(t, err, 409); !strings.Contains(msg, "still in flight, or its outcome is unresolved") || !strings.Contains(msg, "engine attempt reconcile "+at.ID+" <evidence>") {
			t.Errorf("%s: %q", r.Op, msg)
		}
	}

	s = service(t)
	task, refused := refusedDispatch(t, s, 1)
	if _, err := s.CheckDispatch(task.ID, refused.ID); err != nil { // a retry is in flight
		t.Fatal(err)
	}
	reject(t, s, op, Request{Op: "task-stop", ID: task.ID}, 409)
	reject(t, s, op, Request{Op: "task-move", ID: task.ID, Move: &MoveRequest{}}, 409)

	s = service(t)
	task, _ = refusedDispatch(t, s, 1)
	for _, r := range []Request{{Op: "task-stop", ID: task.ID, Version: task.Version - 1}, {Op: "task-move", ID: task.ID, Version: task.Version - 1, Move: &MoveRequest{}}} {
		r.Key = Secret()
		_, err := s.Execute(op, r)
		if msg := problemText(t, err, 409); msg != "version is "+strconv.Itoa(task.Version) {
			t.Errorf("%s at a stale version: %q", r.Op, msg)
		}
	}
	if got := *call(t, s, op, Request{Op: "get", ID: task.ID}).Item; got.Held || got.Version != task.Version {
		t.Errorf("a refused stop or move changed the task: %+v", got)
	}
}

// A stop of a refused queued resume takes the task out of the merge queue
// at once, as any stop does.
func TestStopOnARefusedQueuedResumeLeavesTheMergeQueue(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, first := running(t, s)
	call(t, s, worker, Request{Op: "state", ID: task.ID, Version: 2, State: "in-review", Item: Item{PR: good().PR}})
	call(t, s, worker, ready(task.ID, good()))
	runPlan(t, s, task.Plan)
	editAttempt(t, s.Store, first.ID, func(at *Attempt) { at.State, at.Reason = "ended", EndVanished })
	item := *call(t, s, op, Request{Op: "get", ID: task.ID}).Item
	resumed := call(t, s, coordinator, Request{Op: "claim", ID: task.ID, Version: item.Version, Body: "devbox", State: "claude"})
	version, err := s.CheckDispatch(task.ID, resumed.Attempt.ID)
	if err != nil {
		t.Fatal(err)
	}
	refuse(t, s, Refusal{Attempt: resumed.Attempt.ID, Version: version, Reason: "a window is open", Cause: "transient"})
	if resumed.Item.State != "in-review" || len(call(t, s, op, Request{Op: "merge-queue", ID: task.Repo}).Queue) != 1 {
		t.Fatalf("the resume left the queue: %+v", resumed.Item)
	}
	out := call(t, s, op, Request{Op: "task-stop", ID: task.ID})
	if out.Item.State != "todo" || !out.Item.Held || out.Attempt.Ending != EndStopped {
		t.Fatalf("stop: %+v, %+v", out.Item, out.Attempt)
	}
	if q := call(t, s, op, Request{Op: "merge-queue", ID: task.Repo}).Queue; len(q) != 0 {
		t.Errorf("queue after the stop: %+v", q)
	}
}

// Reads show a task whose dispatch its host refused by its status: the
// count, the first refusal's time, in UTC, and the latest reason. A
// dispatch never refused, and a started one, have none.
func TestReadsShowARefusedDispatchByItsStatus(t *testing.T) {
	t.Parallel()
	s := service(t)
	start := time.Date(2026, 12, 5, 1, 45, 20, 0, time.FixedZone("CET", 3600))
	s.Now = func() time.Time { return start }
	task, _ := refusedDispatch(t, s, 2)
	want := "dispatching (refused 2 times since 2026-12-05T00:45:20Z: a window is open)"
	if task.Status != want {
		t.Errorf("get: status %q, want %q", task.Status, want)
	}
	listed := call(t, s, op, Request{Op: "list", State: "task", Waiting: true}).Items
	if i := slices.IndexFunc(listed, func(it Item) bool { return it.ID == task.ID }); i < 0 || listed[i].Status != want || listed[i].State != "running" {
		t.Errorf("ps: %+v", listed)
	}
	view := call(t, s, op, Request{Op: "plan-view", ID: task.Plan}).Items
	if i := slices.IndexFunc(view, func(it Item) bool { return it.ID == task.ID }); i < 0 || view[i].Status != want {
		t.Errorf("plan view: %+v", view)
	}
	stored, _ := s.Store.snapshot()
	if stored.Items[task.ID].Status != "" {
		t.Error("the status was stored")
	}

	for _, at := range []Attempt{
		{State: "dispatching"},
		{State: "running", Refusals: 1, Refusal: "a window is open"},
		{State: "ended", Reason: EndRefused, Refusals: 1, Refusal: "missing"},
	} {
		if got := DispatchStatus(at); got != "" {
			t.Errorf("%+v has status %q", at, got)
		}
	}
	once := Attempt{State: "dispatching", Refusals: 1, RefusedSince: start, Refusal: "the worktree is locked"}
	if got := DispatchStatus(once); got != "dispatching (refused 1 time since 2026-12-05T00:45:20Z: the worktree is locked)" {
		t.Errorf("one refusal: %q", got)
	}
}

// attemptOf is the stored attempt id.
func attemptOf(t *testing.T, s Service, id string) Attempt {
	t.Helper()
	st, err := s.Store.snapshot()
	if err != nil {
		t.Fatal(err)
	}
	return st.Attempts[id]
}

// A refused dispatch the operator stopped or moved told the operator of no
// setup refusal, so a later config refusal of the same pair is still theirs.
func TestAnOperatorEndedRefusalIsNoEarlierRefusal(t *testing.T) {
	t.Parallel()
	at := Attempt{ID: "a2", Item: "t2", Host: "devbox", Harness: "claude", Refusal: "claude is not installed"}
	for ending, want := range map[string]bool{"": true, EndStopped: false, EndMoved: false} {
		st := newRecords()
		st.Attempts["a1"] = Attempt{ID: "a1", Item: "t2", State: "ended", Reason: EndRefused, Ending: ending, Host: at.Host, Harness: at.Harness, Refusal: at.Refusal}
		if got := refusedBefore(st.load(t), at); got != want {
			t.Errorf("ending %q: refused before %v, want %v", ending, got, want)
		}
	}
}
