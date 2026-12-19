package control

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// conflict fails t unless err is a 409 problem holding text.
func conflict(t *testing.T, err error, text string) {
	t.Helper()
	p, ok := errors.AsType[*Problem](err)
	if !ok || p.Status != 409 || !strings.Contains(p.Message, text) {
		t.Fatalf("got %v, want a 409 with %q", err, text)
	}
}

// coordinatorSaid are the coordinator's updates on item holding text.
func coordinatorSaid(st records, item, text string) []Update {
	var out []Update
	for _, u := range st.Updates {
		if u.Item == item && u.Author == "coordinator" && strings.Contains(u.Body, text) {
			out = append(out, u)
		}
	}
	return out
}

// Recovery's reassign ends a refused dispatch as a refusal for the host's
// setup does, so placement avoids its pair, and tells the task's thread;
// applied again, it changes nothing.
func TestReassignEndsAReservedDispatchOnce(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := coordinated(t, s)
	refuse(t, s, Refusal{Attempt: at.ID, Version: task.Version, Reason: "a window is open", Cause: "transient"})
	got, err := s.Reassign(at.ID, at.RunID, task.Version, "its host kept refusing to launch it")
	if err != nil {
		t.Fatal(err)
	}
	st := mustSnapshot(t, s)
	if got.State != "ended" || got.Reason != EndRefused || got.Refusal != "a window is open" || st.Attempts[at.ID] != got {
		t.Fatalf("attempt %+v", got)
	}
	if item := st.Items[task.ID]; item.State != "todo" || item.Version != task.Version+1 {
		t.Errorf("task %+v", item)
	}
	said := coordinatorSaid(st, task.ID, "Recovery reassigned")
	if len(said) != 1 || said[0].Recipient != "" ||
		!strings.Contains(said[0].Body, "as its host kept refusing to launch it. The task goes to the next eligible host and harness; devbox with claude is avoided for 10m0s.") {
		t.Fatalf("updates %+v", said)
	}
	again, err := s.Reassign(at.ID, at.RunID, task.Version, "again")
	if err != nil || again.State != "ended" || len(coordinatorSaid(mustSnapshot(t, s), task.ID, "Recovery reassigned")) != 1 {
		t.Errorf("applied again: %+v, %v", again, err)
	}
}

// A reserved dispatch that was never refused is reassigned as reassigned.
func TestAReassignedReservationNamesRecovery(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := coordinated(t, s)
	got, err := s.Reassign(at.ID, at.RunID, task.Version, "it stayed reserved without launching")
	if err != nil || got.Refusal != "reassigned by recovery" || got.Reason != EndRefused {
		t.Fatalf("%+v, %v", got, err)
	}
}

// Reassign refuses a launch in flight or of unknown outcome, the
// operator's stop or move, a version, run or attempt it did not see, a
// planner's dispatch, and a plan no longer coordinated.
func TestReassignRefusesWhatMayHaveLaunched(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := coordinated(t, s)
	if _, err := s.Reassign("a99", at.RunID, task.Version, "x"); err == nil || !strings.Contains(err.Error(), "unknown execution") {
		t.Errorf("unknown attempt: %v", err)
	}
	_, err := s.Reassign(at.ID, "other-run", task.Version, "x")
	conflict(t, err, "run is")
	_, err = s.Reassign(at.ID, at.RunID, task.Version+1, "x")
	conflict(t, err, "version is")
	setAttempt(t, s, at.ID, func(a *Attempt) { a.Ending = EndStopped })
	_, err = s.Reassign(at.ID, at.RunID, task.Version, "x")
	conflict(t, err, "the operator's stopped ends")
	setAttempt(t, s, at.ID, func(a *Attempt) { a.Ending = "" })
	if _, err := s.CheckDispatch(task.ID, at.ID); err != nil {
		t.Fatal(err)
	}
	_, err = s.Reassign(at.ID, at.RunID, task.Version, "x")
	conflict(t, err, "never reassigned")
	setAttempt(t, s, at.ID, func(a *Attempt) { a.Launching, a.Unresolved = false, true })
	_, err = s.Reassign(at.ID, at.RunID, task.Version, "x")
	conflict(t, err, "never reassigned")
	setAttempt(t, s, at.ID, func(a *Attempt) { a.Unresolved = false })
	stopPlanOf(t, s, task)
	_, err = s.Reassign(at.ID, at.RunID, task.Version, "x")
	conflict(t, err, "coordination was stopped")
	if st := mustSnapshot(t, s); st.Attempts[at.ID].State != "dispatching" {
		t.Errorf("a refused reassign ended %+v", st.Attempts[at.ID])
	}

	s = service(t)
	_, plan := repoPlan(t, s)
	plan = approve(t, s, plan)
	runPlan(t, s, plan.ID)
	_, out := dispatch(t, s, plan)
	_, err = s.Reassign(out.Attempt.ID, out.Attempt.RunID, out.Item.Version, "x")
	conflict(t, err, "a planner's dispatch")
}

// Recovery's reconcile ends a reserved dispatch vanished, as the operator's
// attempt reconcile does, and returns the task to todo; applied again, it
// changes nothing. A started attempt, and one the operator's move ends,
// is refused.
func TestEndUnlaunchedEndsAReservedDispatchAsVanishedOnce(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := coordinated(t, s)
	got, err := s.EndUnlaunched(at.ID, at.RunID, "host devbox showed nothing")
	if err != nil {
		t.Fatal(err)
	}
	st := mustSnapshot(t, s)
	if got.State != "ended" || got.Reason != EndVanished || st.Items[task.ID].State != "todo" || st.Items[task.ID].Version != task.Version+1 {
		t.Fatalf("attempt %+v, task %+v", got, st.Items[task.ID])
	}
	ended := coordinatorSaid(st, task.ID, "vanished: host devbox showed nothing")
	if len(ended) != 1 || ended[0].Kind != "execution-ended" {
		t.Fatalf("updates %+v", ended)
	}
	if again, err := s.EndUnlaunched(at.ID, at.RunID, "again"); err != nil || again.State != "ended" ||
		len(coordinatorSaid(mustSnapshot(t, s), task.ID, "vanished:")) != 1 {
		t.Errorf("applied again: %+v, %v", again, err)
	}

	s3 := service(t)
	task3, at3 := coordinated(t, s3)
	setAttempt(t, s3, at3.ID, func(a *Attempt) { a.Ending = EndMoved })
	_, err = s3.EndUnlaunched(at3.ID, at3.RunID, "x")
	conflict(t, err, "the operator's moved ends")
	if st := mustSnapshot(t, s3); st.Attempts[at3.ID].State != "dispatching" || st.Items[task3.ID].Version != task3.Version {
		t.Errorf("a move under way was overridden: %+v", st.Attempts[at3.ID])
	}

	s2 := service(t)
	task2, at2 := coordinated(t, s2)
	if err := s2.Started(at2.ID, "@1", "", ""); err != nil {
		t.Fatal(err)
	}
	_, err = s2.EndUnlaunched(at2.ID, at2.RunID, "x")
	conflict(t, err, "no longer current")
	if st := mustSnapshot(t, s2); st.Attempts[at2.ID].State != "running" || st.Items[task2.ID].State == "todo" {
		t.Errorf("a started attempt was ended: %+v", st.Attempts[at2.ID])
	}
}

// While recovery handles an attempt's refusals, its 30-minute notice waits;
// once it no longer does, the next refusal posts it, once.
func TestARecoveredRefusalPostsNoNoticeUntilRecoveryLetsGo(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, at := coordinated(t, s)
	start := s.now()
	refuse(t, s, Refusal{Attempt: at.ID, Version: task.Version, Reason: "busy", Cause: "transient", Recovered: true})
	s.Now = func() time.Time { return start.Add(time.Hour) }
	got := refuse(t, s, Refusal{Attempt: at.ID, Version: task.Version, Reason: "busy", Cause: "transient", Recovered: true})
	if got.RefusalNoticed || len(inbox(t, s, task.ID)) != 0 {
		t.Fatalf("a recovered refusal noticed: %+v, inbox %q", got, inbox(t, s, task.ID))
	}
	for range 2 {
		refuse(t, s, Refusal{Attempt: at.ID, Version: task.Version, Reason: "busy", Cause: "transient"})
	}
	if got := inbox(t, s, task.ID); len(got) != 1 || !strings.Contains(got[0], "refused to start this execution for 30 minutes") {
		t.Errorf("inbox %q", got)
	}
}

// A wait recovery handles is recorded but never asked about; once recovery
// lets it go, it is asked about at once, from when it began.
func TestARecoveredWaitIsRecordedButNotAskedAbout(t *testing.T) {
	t.Parallel()
	s, tasks, now := refusing(t)
	t1 := tasks[0].ID
	read := refusedOn(t1)
	read.Recovered = true
	readTo(t, s, now, RefusedAskAfter+5*time.Minute, read)
	st := mustSnapshot(t, *s)
	if qs := fleetQuestions(st); len(qs) != 0 {
		t.Fatalf("asked about a recovered wait: %+v", qs)
	}
	if w := st.Hosts["devbox"].Refusals["claude"].Items[t1]; !w.Since.Equal(stretch.Add(time.Minute)) {
		t.Fatalf("wait %+v", st.Hosts["devbox"].Refusals)
	}
	sawRefusals(t, s, refusedOn(t1))
	if qs := fleetQuestions(mustSnapshot(t, *s)); len(qs) != 1 {
		t.Errorf("questions once recovery let go: %+v", qs)
	}
}

// coordinated is dispatching, with the task's plan coordinated.
func coordinated(t *testing.T, s Service) (Item, Attempt) {
	t.Helper()
	task, at := dispatching(t, s)
	runPlan(t, s, task.Plan)
	return itemOf(t, s, task.ID), at
}

// setAttempt changes attempt id's record as set says.
func setAttempt(t *testing.T, s Service, id string, set func(*Attempt)) {
	t.Helper()
	if err := s.write(func(tx *Tx) error {
		at, _ := tx.Attempt(id)
		set(&at)
		tx.PutAttempt(at)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// stopPlanOf stops coordination of item's plan.
func stopPlanOf(t *testing.T, s Service, item Item) {
	t.Helper()
	if err := s.write(func(tx *Tx) error {
		plan := tx.item(item.Plan)
		plan.Coordinating = false
		tx.PutItem(plan)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
