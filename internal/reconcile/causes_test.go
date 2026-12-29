package reconcile

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// waitingFor is a session idle at its prompt for d by t0.
func waitingFor(d time.Duration) Session {
	return Session{Live: true, WindowID: "@1", Waiting: true, Spawned: t0.Add(-6 * time.Hour), WaitingSince: t0.Add(-d), LastActivity: t0.Add(-d)}
}

// causeIDs are the causes, each as its item, reason and key.
func causeIDs(causes []control.Cause) []string {
	out := []string{}
	for _, c := range causes {
		out = append(out, c.Item+" "+c.Reason+" "+c.Key)
	}
	return out
}

// Each cause starts at the limit its notice does, stands however often the
// operator was told of it, and is absent for a session at a limit that
// resets, one that asked, and one whose merge is queued.
func TestCausesStandWhileTheirConditionDoes(t *testing.T) {
	t.Parallel()
	told := waitingFor(StallWait)
	told.StallNoted = told.WaitingSince
	limited := waitingFor(2 * StallWait)
	limited.Limited, limited.ResetsAt = true, t0.Add(time.Hour).Unix()
	held := limited
	held.ResetsAt, held.ResumeAt, held.StuckNoted = t0.Add(-time.Hour).Unix(), t0.Add(-resumeWait), true
	unclaimed := Session{Live: true, WindowID: "@1", Working: true, Spawned: t0.Add(-ClaimWait), LastActivity: t0}
	unclaimed.StallNoted = unclaimed.Spawned
	asked := with(task(2, "running"), waitingFor(StallWait))
	asked.Question = 9
	queued := with(task(2, "in-review"), waitingFor(StallWait))
	queued.Merge = &control.Update{ID: 8}
	stopped := with(task(2, "running"), waitingFor(StallWait))
	stopped.Stopped = true
	nowhere := task(2, "todo")
	nowhere.Requires = []string{"gpu"}
	left := moved(2, "todo", "mac", "")
	left.Current.Recovery, left.Current.MoveReleased, left.Current.MoveLeft = "i1", true, "2 commits"
	planning := plan("approved")
	planning.Attempt = "a1"
	planning.Current = control.Attempt{ID: "a1", Item: "p1", Host: "devbox", State: "running"}
	planner := waitingFor(StallWait)
	planning.Session = &planner
	lint := view(plan("planned"))
	lint.Lint = []string{"t2 has no Tests"}
	noHarness := view(plan("approved"))
	noHarness.Root.Harness = "other"
	at := func(d time.Duration) string { return itoa(t0.Add(-d).Unix()) }
	for name, c := range map[string]struct {
		v    View
		want []string
	}{
		"waiting for StallWait":          {view(plan("planned"), with(task(2, "running"), waitingFor(StallWait))), []string{"t2 waiting stall/a2/" + at(StallWait)}},
		"waiting, and told":              {view(plan("planned"), with(task(2, "running"), told)), []string{"t2 waiting stall/a2/" + at(StallWait)}},
		"waiting a second less":          {view(plan("planned"), with(task(2, "running"), waitingFor(StallWait-time.Second))), nil},
		"waiting on its question":        {view(plan("planned"), asked), nil},
		"waiting on its merge":           {view(plan("planned"), queued), nil},
		"stopped":                        {view(plan("planned"), stopped), nil},
		"quiet for QuietWait":            {view(plan("planned"), with(task(2, "running"), quietWorking(QuietWait))), []string{"t2 quiet quiet/a2/" + at(QuietWait)}},
		"quiet a second less":            {view(plan("planned"), with(task(2, "running"), quietWorking(QuietWait-time.Second))), nil},
		"at a limit that resets":         {view(plan("planned"), with(task(2, "running"), limited)), nil},
		"still limited after its resume": {view(plan("planned"), with(task(2, "running"), held)), []string{"t2 blocked limit/stuck/a2/" + at(time.Hour)}},
		"unclaimed for ClaimWait":        {view(plan("planned"), with(task(2, "todo"), unclaimed)), []string{"t2 waiting stall/a2/" + at(ClaimWait)}},
		"nowhere to start":               {view(plan("planned"), nowhere), []string{"t2 blocked placement/3"}},
		"work a recovery move left":      {view(plan("planned"), left), []string{"t2 blocked moved-left/a2"}},
		"a planner waiting":              {view(planning), []string{"p1 waiting stall/a1/" + at(StallWait)}},
		"a plan that fails its lint":     {lint, []string{"p1 failed lint/2"}},
		"a planner's missing harness":    {noHarness, []string{"p1 blocked planner-harness/2"}},
	} {
		if got := causeIDs(Causes(c.v, nil, nil)); !slices.Equal(got, append([]string{}, c.want...)) {
			t.Errorf("%s: causes %q, want %q", name, got, c.want)
		}
		for _, cause := range Causes(c.v, nil, nil) {
			if cause.Text == "" || cause.Next == "" || !slices.Contains(control.StuckReasons, cause.Reason) {
				t.Errorf("%s: cause %+v", name, cause)
			}
		}
	}
}

// Every notice whose condition waits for the operator has a reason, and
// every reason a notice of that class: neither is told without the other.
func TestAStuckNoticeHasAReasonAndAnyOtherHasNone(t *testing.T) {
	t.Parallel()
	limit := view(plan("planned"), with(task(2, "running"), waitingFor(StallWait)), with(task(3, "running"), quietWorking(QuietWait)))
	dead := with(task(4, "todo"), Session{Spawned: t0.Add(-time.Hour)})
	limit.Tasks = append(limit.Tasks, dead)
	limit.Fleet.Limits = []control.HarnessLimit{{Host: "devbox", Harness: "claude", Ended: t0.Add(-time.Hour), Since: t0.Add(-2 * ProbeNote), Probes: 3}}
	seen := map[string]bool{}
	for _, a := range Decide(limit) {
		if a.Kind != Notice {
			continue
		}
		class := control.NoticeClass(a.Parts.Notice)
		seen[class] = true
		if (class == control.ClassStuck) != (a.Stuck != "") || (class == control.ClassHost) != (a.Host != "") {
			t.Errorf("notice %s of class %s has reason %q and host %q", a.Key, class, a.Stuck, a.Host)
		}
	}
	if len(seen) != 3 {
		t.Errorf("classes seen %v, want stuck, host and commentary", seen)
	}
}

// A cause recovery handles is marked so, one of a session whose host went
// unread is kept, and one of another execution is not.
func TestCausesLeaveRecoverysAndKeepAnUnreadHosts(t *testing.T) {
	t.Parallel()
	v := view(plan("planned"), with(task(2, "running"), waitingFor(StallWait)))
	handled := []Sighting{{Trigger: SessionTrigger{}, Observation: Observation{
		IncidentKey: control.IncidentKey{Target: "t2", Cause: CauseStalled}, Attempt: "a2"}}}
	if got := Causes(v, handled, nil); len(got) != 1 || !got[0].Handled {
		t.Errorf("recovery's cause: %+v", got)
	}
	had := Causes(v, nil, nil)
	unread := waitingFor(0)
	unread.Unknown, unread.Live = true, false
	v.Tasks[0] = with(task(2, "running"), unread)
	if got := Causes(v, nil, had); !slices.Equal(causeIDs(got), causeIDs(had)) || len(got) != 1 {
		t.Errorf("an unread host's cause: %+v, want %+v", got, had)
	}
	had[0].Ended = true
	if got := Causes(v, nil, had); len(got) != 0 {
		t.Errorf("one that ended: %+v", got)
	}
	had[0].Ended, had[0].Attempt = false, "a1"
	if got := Causes(v, nil, had); len(got) != 0 {
		t.Errorf("another execution's cause: %+v", got)
	}
}

// A cause's text stays the same as it ages: the reader has its start.
func TestACausesTextDoesNotAge(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]func(time.Duration) Session{"waiting": waitingFor, "quiet": quietWorking} {
		one := Causes(view(plan("planned"), with(task(2, "running"), tc(2*time.Hour))), nil, nil)
		two := Causes(view(plan("planned"), with(task(2, "running"), tc(3*time.Hour))), nil, nil)
		if len(one) != 1 || len(two) != 1 || one[0].Text != two[0].Text || !strings.Contains(one[0].Text, "demo-2") {
			t.Errorf("%s: %+v then %+v", name, one, two)
		}
	}
}

// A wait that only an unread host makes is marked, so it counts at its limit
// and not after one failed read.
func TestCausesMarkAnUnreadHostsWait(t *testing.T) {
	t.Parallel()
	keyed := task(2, "todo")
	keyed.APIKeyName, keyed.Harness = "k", "claude"
	unread := func(v View) View {
		v.Fleet.Hosts = slices.Clone(v.Fleet.Hosts)
		for i := range v.Fleet.Hosts {
			v.Fleet.Hosts[i].Unreachable = "timeout"
		}
		return v
	}
	scoped := func(v View, err error) View {
		v.Fleet.CheckKeyHost = func(string, string, string) error { return err }
		return v
	}
	gone := recoveredBy(2, "")
	gone.Current.Host = "elsewhere"
	for name, c := range map[string]struct {
		v    View
		want bool
	}{
		"a keyed task's hosts unread":            {scoped(unread(view(plan("planned"), keyed)), nil), true},
		"a keyed task no host's key declares":    {scoped(unread(view(plan("planned"), keyed)), errors.New("outside the key scope")), false},
		"a keyed task's hosts read, key unready": {scoped(view(plan("planned"), keyed), nil), false},
		"a moved task's old host unread":         {unread(view(plan("planned"), moved(2, "todo", "mac", ""))), true},
		"a moved task's old host removed":        {view(plan("planned"), gone), false},
	} {
		got := Causes(c.v, nil, nil)
		if len(got) != 1 || got[0].Item != "t2" || got[0].Reason != control.StuckBlocked || (got[0].After == control.RefusedWaitLimit) != c.want {
			t.Errorf("%s: causes %+v, want one, unread %v", name, got, c.want)
		}
	}
}

// A merged task's session that is still at its limit after a continue, or
// hangs in its cleanup turn, keeps a slot until the operator acts; one that
// still works, or reported its cleanup, does not. Recovery's handling of the
// cleanup replaces both.
func TestCausesOfAMergedTasksSession(t *testing.T) {
	t.Parallel()
	merged := func(s Session) Item { return mergedAt(with(task(2, "done"), s), 5*time.Hour) }
	atLimit := waitingFor(0)
	atLimit.Limited, atLimit.ResetsAt, atLimit.ResumeAt = true, t0.Add(-time.Hour).Unix(), t0.Add(-resumeWait)
	hung := []string{"t2 quiet quiet/a2/" + itoa(t0.Add(-QuietWait).Unix())}
	for name, c := range map[string]struct {
		task Item
		want []string
	}{
		"still limited":       {merged(atLimit), []string{"t2 blocked limit/stuck/a2/" + itoa(t0.Add(-time.Hour).Unix())}},
		"hung in its turn":    {merged(quietWorking(QuietWait)), hung},
		"working in its turn": {merged(quietWorking(QuietWait - time.Second)), nil},
		"cleaned, then hung":  {cleaned(merged(quietWorking(QuietWait)), ""), nil},
	} {
		for _, state := range []string{"planned", "done"} {
			got := Causes(view(plan(state), c.task), nil, nil)
			got = slices.DeleteFunc(got, func(c control.Cause) bool { return c.Item != "t2" })
			if !slices.Equal(causeIDs(got), append([]string{}, c.want...)) || len(got) > 0 && !got[0].Landed {
				t.Errorf("%s, plan %s: causes %+v, want %q", name, state, got, c.want)
			}
		}
	}
	v := view(plan("done"), merged(quietWorking(QuietWait)))
	handled := v.Sightings([]Trigger{CleanupTrigger{}})
	if got := Causes(v, handled, nil); len(handled) != 1 || len(got) != 0 {
		t.Errorf("recovery handles %+v, yet causes %+v", handled, got)
	}
	for _, a := range Decide(v) {
		if a.Stuck != "" && (!strings.Contains(a.Parts.Detail, "end its turn") || strings.Contains(a.Parts.Detail, "task stop")) {
			t.Errorf("a done task's ways out: %q", a.Parts.Detail)
		}
	}
}
