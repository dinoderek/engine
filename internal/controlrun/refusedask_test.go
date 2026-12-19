package controlrun

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
)

const noClaude = "/h/bin/claude is not an executable claude binary: it does not exist"

// fixedClock sets c's clock to start, returning the time the test moves.
func fixedClock(c *Coordinator) (*time.Time, time.Time) {
	start := c.Service.Now()
	now := start
	c.Service.Now = func() time.Time { return now }
	return &now, start
}

// passTo runs a pass a minute, as the coordinator's are, until start+d.
func passTo(t *testing.T, c *Coordinator, now *time.Time, start time.Time, d time.Duration) {
	t.Helper()
	for now.Before(start.Add(d)) {
		*now = now.Add(time.Minute)
		if now.After(start.Add(d)) {
			*now = start.Add(d)
		}
		pass(t, c)
	}
}

// refusedAsks are the questions about launches a host refuses.
func refusedAsks(c *Coordinator) []control.Update {
	var out []control.Update
	for _, q := range hostQuestions(c) {
		if strings.Contains(q.Body, " cannot start: ") {
			out = append(out, q)
		}
	}
	return out
}

// The question waits the stall notice's wait.
func TestTheRefusedLaunchQuestionWaitsAsLongAsAStallNotice(t *testing.T) {
	t.Parallel()
	if control.RefusedAskAfter != reconcile.StallWait {
		t.Errorf("asks after %s, a stall notice after %s", control.RefusedAskAfter, reconcile.StallWait)
	}
}

// A dispatch its host keeps refusing, for a transient reason, is asked
// about once it has been refused for ten minutes, not at nine, and never
// again. The separate notice goes out after 30 minutes.
func TestADispatchRefusedForTenMinutesIsAskedAboutOnce(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	now, start := fixedClock(c)
	h.refuse, h.refuseCause = "window demo-3 is already open", hostops.CauseTransient
	pass(t, c) // the plan is planned
	pass(t, c) // the dispatch is refused
	passTo(t, c, now, start, 9*time.Minute)
	if qs := refusedAsks(c); len(qs) != 0 {
		t.Fatalf("asked at 9 minutes: %+v", qs)
	}
	passTo(t, c, now, start, 10*time.Minute)
	qs := refusedAsks(c)
	if len(qs) != 1 || qs[0].Lead != task.ID+" cannot start: devbox refuses to launch claude." || !strings.HasPrefix(qs[0].Detail, "devbox refused: window demo-3 is already open") ||
		qs[0].Notice != control.NoticeFleetQuestion || qs[0].Class != "environment" || qs[0].Choices[0] != control.ChoiceWaitFix || *qs[0].Recommended != 0 {
		t.Fatalf("questions %+v", qs)
	}
	passAt(t, c, now, start, 20*time.Minute, time.Hour, 3*time.Hour)
	if qs := refusedAsks(c); len(qs) != 1 {
		t.Errorf("asked again: %+v", qs)
	}
	if n := refusedNotices(t, c, task); n != 1 {
		t.Errorf("%d refusal notices, want 1", n)
	}
	// Once the host accepts it, the question resolves itself.
	h.refuse = ""
	pass(t, c)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if at := st.Attempts[st.Items[task.ID].Attempt]; at.State != "running" || !resolvedAs(st, qs[0].ID, control.ResolutionStarted) {
		t.Errorf("after the launch: %+v, question %d unresolved", at, qs[0].ID)
	}
}

// A stop answer to a transient refusal stops the dispatch as `engine task
// stop` does: the task is held, the note names no refused stop, and the
// dispatch ends with no further launch.
func TestAStopAnswerEndsARefusedDispatch(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	now, start := fixedClock(c)
	h.refuse, h.refuseCause = "window demo-3 is already open", hostops.CauseTransient
	pass(t, c) // the plan is planned
	pass(t, c) // the dispatch is refused
	passTo(t, c, now, start, 10*time.Minute)
	qs := refusedAsks(c)
	if len(qs) != 1 {
		t.Fatalf("questions %+v", qs)
	}
	execute(t, c.Service, control.Request{Op: "resolve", ReplyTo: qs[0].ID, Body: qs[0].Choices[1]})
	pass(t, c) // refused again, then the answer is run
	h.refuse = ""
	for range 3 {
		pass(t, c)
	}
	st, _ := snapshotOf(c.Service.Store)
	at := st.Attempts[st.Items[task.ID].Attempt]
	if item := st.Items[task.ID]; !item.Held || item.State != "todo" || at.State != "ended" || at.Ending != control.EndStopped || len(h.launches) != 0 {
		t.Fatalf("after the stop: %+v, %+v, launches %v", item, at, h.launches)
	}
	for _, u := range st.Updates {
		if u.Author == "coordinator" && u.Kind == "say" && strings.Contains(u.Body, "As answered") && strings.Contains(u.Body, "refused to stop") {
			t.Errorf("note %q", u.Body)
		}
	}
}

// resolvedAs reports whether question q was resolved as body.
func resolvedAs(st snapshot, q int, body string) bool {
	for _, u := range st.Updates {
		if u.ReplyTo == q && u.Kind == "resolved" && u.Body == body {
			return true
		}
	}
	return false
}

// A ready task that placement holds back because its only pair cannot
// launch is asked about once it has waited ten minutes, not at nine.
func TestATaskAnUnlaunchablePairHoldsBackIsAskedAboutAfterTenMinutes(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	now, start := fixedClock(c)
	h.status.Unlaunchable = map[string]string{"claude": noClaude}
	pass(t, c) // the plan is planned
	passTo(t, c, now, start, 9*time.Minute)
	if qs := refusedAsks(c); len(qs) != 0 || h.calls != 0 {
		t.Fatalf("asked at 9 minutes, or dispatched: %+v, %d calls", qs, h.calls)
	}
	passTo(t, c, now, start, 10*time.Minute)
	qs := refusedAsks(c)
	if len(qs) != 1 || qs[0].Lead != task.ID+" cannot start: devbox refuses to launch claude." || !strings.HasPrefix(qs[0].Detail, "devbox refused: "+noClaude) {
		t.Fatalf("questions %+v", qs)
	}
	passTo(t, c, now, start, time.Hour)
	if qs := refusedAsks(c); len(qs) != 1 {
		t.Fatalf("asked again: %+v", qs)
	}
	// A stop holds the task, which then waits for no question.
	execute(t, c.Service, control.Request{Op: "resolve", ReplyTo: qs[0].ID, Body: qs[0].Choices[1]})
	pass(t, c)
	h.status.Unlaunchable = nil
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if !st.Items[task.ID].Held || h.calls != 0 {
		t.Errorf("the stop did not hold the task: %+v, %d calls", st.Items[task.ID], h.calls)
	}
}

// A refusal that clears before ten minutes asks nothing.
func TestARefusalThatClearsBeforeTenMinutesAsksNothing(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	now, start := fixedClock(c)
	h.refuse, h.refuseCause = "window demo-3 is already open", hostops.CauseTransient
	pass(t, c)
	pass(t, c)
	h.refuse = ""
	passAt(t, c, now, start, 5*time.Minute, 10*time.Minute, 20*time.Minute, time.Hour)
	st, _ := snapshotOf(c.Service.Store)
	if qs := refusedAsks(c); len(qs) != 0 || st.Attempts[st.Items[task.ID].Attempt].State != "running" {
		t.Errorf("questions %+v", qs)
	}
	if rec := st.Hosts["devbox"]; rec.Refusals != nil {
		t.Errorf("the wait was kept: %+v", rec.Refusals)
	}
}

// A launch its host's setup keeps refusing, with no other pair, is
// re-placed and refused again after each hold, yet asked about once: its
// wait runs from the first refusal across its attempts.
func TestAConfigRefusalWithNoOtherPairIsAskedAboutOnceAcrossItsRetries(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	now, start := fixedClock(c)
	h.refuse, h.refuseCause = "host devbox does not run claude", hostops.CauseConfig
	pass(t, c)
	pass(t, c)
	passTo(t, c, now, start, 9*time.Minute)
	if qs := refusedAsks(c); len(qs) != 0 {
		t.Fatalf("asked at 9 minutes: %+v", qs)
	}
	passAt(t, c, now, start, control.RefusedHold, control.RefusedHold+30*time.Second)
	passTo(t, c, now, start, time.Hour)
	qs := refusedAsks(c)
	if len(qs) != 1 || qs[0].Lead != task.ID+" cannot start: devbox refuses to launch claude." || !strings.HasPrefix(qs[0].Detail, "devbox refused: host devbox does not run claude") || qs[0].Class != "environment" {
		t.Fatalf("questions %+v", qs)
	}
	if h.calls < 3 {
		t.Errorf("the task was not retried after each hold: %d calls", h.calls)
	}
	// Once the host runs the harness, the next try after the hold launches
	// the task and the question resolves itself.
	h.refuse = ""
	passTo(t, c, now, start, time.Hour+control.RefusedHold+time.Minute)
	st, _ := snapshotOf(c.Service.Store)
	if at := st.Attempts[st.Items[task.ID].Attempt]; at.State != "running" || !resolvedAs(st, qs[0].ID, control.ResolutionStarted) {
		t.Errorf("after the launch: %+v, question %d unresolved", at, qs[0].ID)
	}
}

// A planner's refused dispatch is asked about too.
func TestAPlannersRefusedDispatchIsAskedAbout(t *testing.T) {
	t.Parallel()
	c, h, _, plan, task := setup(t)
	mutate(t, c.Service.Store, func(tx *control.Tx) error { tx.DeleteItem(task.ID); return nil })
	now, start := fixedClock(c)
	h.refuse, h.refuseCause = "host devbox does not run claude", hostops.CauseConfig
	pass(t, c)
	passTo(t, c, now, start, 9*time.Minute)
	if qs := refusedAsks(c); len(qs) != 0 {
		t.Fatalf("asked at 9 minutes: %+v", qs)
	}
	passTo(t, c, now, start, 10*time.Minute)
	qs := refusedAsks(c)
	if len(qs) != 1 || qs[0].Lead != plan.ID+" cannot start: devbox refuses to launch claude." || qs[0].Choices[1] != "Stop "+plan.ID {
		t.Fatalf("questions %+v", qs)
	}
}

// A wait for something else between two refusals ends the first one's
// wait: a transient refusal after a long wait for a slot asks nothing
// before it has itself lasted ten minutes.
func TestAFreshRefusalAfterAWaitForSlotsAsksOnlyAfterTenMinutes(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	now, start := fixedClock(c)
	h.status.Unlaunchable = map[string]string{"claude": noClaude}
	pass(t, c) // the plan is planned
	passAt(t, c, now, start, 30*time.Second)
	h.status.Unlaunchable = nil
	free, heavy := h.status.FreeSlots, h.status.FreeHeavySlots
	h.status.FreeSlots, h.status.FreeHeavySlots = 0, 0
	passTo(t, c, now, start, 14*time.Minute)
	if h.calls != 0 {
		t.Fatalf("dispatched without a slot: %d calls", h.calls)
	}
	h.status.FreeSlots, h.status.FreeHeavySlots = free, heavy
	h.refuse, h.refuseCause = "window demo-3 is already open", hostops.CauseTransient
	passTo(t, c, now, start, 24*time.Minute)
	if qs := refusedAsks(c); len(qs) != 0 || h.calls == 0 {
		t.Fatalf("asked within ten minutes of the refusal: %+v, %d calls", qs, h.calls)
	}
	passTo(t, c, now, start, 25*time.Minute)
	if qs := refusedAsks(c); len(qs) != 1 || qs[0].Lead != task.ID+" cannot start: devbox refuses to launch claude." || !strings.HasPrefix(qs[0].Detail, "devbox refused: window demo-3 is already open") {
		t.Errorf("questions %+v", qs)
	}
}

// A launch refused long ago dates no later wait: once a task that waited
// for slots since is held back by a pair status says cannot launch, it is
// asked about only after ten minutes of that.
func TestAnOldRefusalDatesNoLaterWait(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	now, start := fixedClock(c)
	h.refuse, h.refuseCause = "host devbox does not run claude", hostops.CauseConfig
	pass(t, c) // the plan is planned
	pass(t, c) // the dispatch is refused and ends
	free, heavy := h.status.FreeSlots, h.status.FreeHeavySlots
	h.status.FreeSlots, h.status.FreeHeavySlots = 0, 0
	passTo(t, c, now, start, time.Hour)
	if qs := refusedAsks(c); len(qs) != 0 {
		t.Fatalf("asked while it waited for slots: %+v", qs)
	}
	h.refuse = ""
	h.status.FreeSlots, h.status.FreeHeavySlots = free, heavy
	h.status.Unlaunchable = map[string]string{"claude": noClaude}
	passTo(t, c, now, start, time.Hour+9*time.Minute)
	if qs := refusedAsks(c); len(qs) != 0 {
		t.Fatalf("asked within ten minutes of the unlaunchable pair: %+v", qs)
	}
	passTo(t, c, now, start, time.Hour+11*time.Minute)
	if qs := refusedAsks(c); len(qs) != 1 || qs[0].Lead != task.ID+" cannot start: devbox refuses to launch claude." || !strings.HasPrefix(qs[0].Detail, "devbox refused: "+noClaude) {
		t.Errorf("questions %+v", qs)
	}
}

// A planner stopped by the answer and run again much later, its dispatch
// still refused, is not asked about again at once: its new wait goes back
// no further than the passes that saw it.
func TestAPlannerRunAgainAfterAStopIsNotAskedAtOnce(t *testing.T) {
	t.Parallel()
	c, h, _, plan, task := setup(t)
	mutate(t, c.Service.Store, func(tx *control.Tx) error { tx.DeleteItem(task.ID); return nil })
	now, start := fixedClock(c)
	h.refuse, h.refuseCause = "host devbox does not run claude", hostops.CauseConfig
	pass(t, c)
	passTo(t, c, now, start, 10*time.Minute)
	qs := refusedAsks(c)
	if len(qs) != 1 {
		t.Fatalf("questions %+v", qs)
	}
	execute(t, c.Service, control.Request{Op: "resolve", ReplyTo: qs[0].ID, Body: qs[0].Choices[1]})
	pass(t, c)
	*now = start.Add(3 * time.Hour)
	execute(t, c.Service, control.Request{Op: "run", ID: plan.ID})
	passTo(t, c, now, start, 3*time.Hour+7*time.Minute)
	if qs := refusedAsks(c); len(qs) != 1 {
		t.Fatalf("asked again within minutes of the run: %+v", qs)
	}
	passTo(t, c, now, start, 3*time.Hour+10*time.Minute)
	if qs := refusedAsks(c); len(qs) != 2 {
		t.Errorf("not asked once refused for ten minutes since the run: %+v", qs)
	}
}
