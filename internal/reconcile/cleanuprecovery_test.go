package reconcile

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
)

// landed is task 2, done and merged d before t0, with session s.
func landed(s Session, d time.Duration) Item { return mergedAt(with(task(2, "done"), at(s)), d) }

// failingFor is t with its release failing since d before t0, last at t0.
func failingFor(t Item, d time.Duration) Item {
	t.ReleaseFailed = &ReleaseFailure{Since: t0.Add(-d), Last: t0, Err: "tmux is busy"}
	return t
}

// windowOn is fleet f with a window of name on host, alive or not.
func windowOn(f Fleet, host, name, id string, alive bool) Fleet {
	f.Hosts = slices.Clone(f.Hosts)
	for i := range f.Hosts {
		if f.Hosts[i].Name == host {
			f.Hosts[i].Status.Windows = append(slices.Clone(f.Hosts[i].Status.Windows), hostops.Window{Name: name, ID: id, Alive: alive})
		}
	}
	return f
}

// causes are the cleanup causes observed in v, as "<cause> <target> <generation>".
func causes(v View) string {
	var out []string
	for _, o := range (CleanupTrigger{}).Observe(v) {
		out = append(out, o.Cause+" "+o.Target+" "+o.Generation)
	}
	return strings.Join(out, "\n")
}

// Each stall the legacy cleanup ends in a release or notice is observed,
// a release failing only once it has failed for ReleaseFailWait, and then
// for that alone; a session waiting within its bounds, or gone, is not.
func TestCleanupTriggerObservesEachStall(t *testing.T) {
	kept := ended(mergedAt(task(2, "done"), time.Hour))
	kept.Integrated = &control.TaskIntegration{Commit: "c1"}
	kept.Current = control.Attempt{ID: "a2", Host: "devbox", State: "ended"}
	releasedKept := view(plan("done"), failingFor(kept, ReleaseFailWait))
	releasedKept.Root.Delivered = &control.PlanDelivery{ReleasedTasks: []string{"t2"}}
	deliveredKept := view(plan("done"), failingFor(kept, ReleaseFailWait))
	deliveredKept.Root.Delivered = &control.PlanDelivery{}
	notKept := failingFor(ended(landed(gone(), time.Hour)), ReleaseFailWait)
	for _, tc := range []struct {
		name string
		v    View
		want string
	}{
		{"idle within the wait", view(plan("planned"), landed(waiting(0), CleanupWait-time.Second)), ""},
		{"idle past the wait, uncleaned", view(plan("planned"), landed(waiting(0), CleanupWait)), "cleanup-overdue t2 a2"},
		{"window gone: released at once", view(plan("planned"), landed(gone(), CleanupWait)), ""},
		{"busy at the cap, uncleaned", view(plan("planned"), landed(working(), CleanupCap)), "cleanup-busy t2 a2"},
		{"busy at the cap, cleaned", view(plan("planned"), cleaned(landed(working(), CleanupCap), "")), "cleanup-busy t2 a2"},
		{"a background job at release", view(plan("planned"), landed(background(0), CleanupWait)), "background-job t2 a2"},
		{"a background job, done plan", view(plan("done"), cleaned(landed(background(0), time.Minute), "")), "background-job t2 a2"},
		{"a release failing within its wait", view(plan("planned"), failingFor(landed(waiting(0), CleanupWait), ReleaseFailWait-time.Second)), "cleanup-overdue t2 a2"},
		{"a release failing past its wait", view(plan("planned"), failingFor(landed(waiting(0), CleanupWait), ReleaseFailWait)), "release-failed t2 a2"},
		{"a kept release failing past its wait", deliveredKept, "kept-release-failed t2 a2"},
		{"a kept release before delivery", view(plan("done"), failingFor(kept, ReleaseFailWait)), ""},
		{"an ended attempt not kept", view(plan("done"), notKept), ""},
		{"a kept run recorded released", releasedKept, ""},
		{"an open task", view(plan("planned"), with(task(2, "running"), waiting(time.Hour))), ""},
		{"an open task's release failing", view(plan("planned"), failingFor(with(task(2, "running"), waiting(time.Hour)), time.Hour)), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := causes(tc.v); got != tc.want {
				t.Errorf("observed %q, want %q", got, tc.want)
			}
		})
	}
}

// A live window of an item's name is orphaned only on a host that answered
// and where no attempt of the item owns it: not the current attempt's
// host while it runs or was stopped, nor a moved attempt's still to be
// released.
func TestCleanupTriggerObservesOrphanedWindows(t *testing.T) {
	two := fleet(2)
	two.Hosts = append(two.Hosts, HostLoad{Name: "mac", Harnesses: []string{"claude"}})
	running := with(task(2, "running"), working())
	stopped := ended(running)
	stopped.Stopped = true
	moved := running
	moved.Strays = []Stray{{Attempt: control.Attempt{ID: "a1", Host: "mac"}}}
	unread := two
	unread.Hosts = slices.Clone(two.Hosts)
	unread.Hosts[1].Unreachable = "ssh timed out"
	for _, tc := range []struct {
		name  string
		t     Item
		fleet Fleet
		want  string
	}{
		{"its running attempt's window", running, windowOn(two, "devbox", "demo-2", "@1", true), ""},
		{"a window on another host", running, windowOn(two, "mac", "demo-2", "@7", true), "orphaned-session t2 mac/@7"},
		{"a dead window on another host", running, windowOn(two, "mac", "demo-2", "@7", false), ""},
		{"another name", running, windowOn(two, "mac", "demo-9", "@7", true), ""},
		{"a moved attempt's window", moved, windowOn(two, "mac", "demo-2", "@7", true), ""},
		{"a stopped attempt's window", stopped, windowOn(two, "devbox", "demo-2", "@1", true), ""},
		{"an ended attempt's window", ended(running), windowOn(two, "devbox", "demo-2", "@1", true), "orphaned-session t2 devbox/@1"},
		{"a host not read", running, windowOn(unread, "mac", "demo-2", "@7", true), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := view(plan("planned"), tc.t)
			v.Fleet = tc.fleet
			if got := causes(v); got != tc.want {
				t.Errorf("observed %q, want %q", got, tc.want)
			}
		})
	}
}

// While recovery handles a stall, the legacy release or notice of that
// attempt, and the plan's stop that would abandon its window, are
// dropped; nothing of another task, an orphan or a kept release is.
func TestCleanupTriggerReplacesTheLegacyReleaseAndStop(t *testing.T) {
	o := Observation{IncidentKey: control.IncidentKey{Cause: CauseOverdue, Target: "t2"}, Attempt: "a2"}
	for _, tc := range []struct {
		name string
		o    Observation
		a    Action
		want bool
	}{
		{"its release", o, Action{Kind: Release, Item: "t2", Attempt: "a2"}, true},
		{"its busy notice", o, Action{Kind: Notice, Item: "t2", Key: "cleanup-busy/a2"}, true},
		{"the done plan's stop", o, Action{Kind: Stop, Item: "p1", Key: StopCleanedUp}, true},
		{"another stop", o, Action{Kind: Stop, Item: "p1"}, false},
		{"another attempt's release", o, Action{Kind: Release, Item: "t2", Attempt: "a1"}, false},
		{"a moved window's release", o, Action{Kind: Release, Item: "t2", Attempt: "a2", Moved: true}, false},
		{"another task's release", o, Action{Kind: Release, Item: "t3", Attempt: "a3"}, false},
		{"another notice", o, Action{Kind: Notice, Item: "t2", Key: "cleaned/a2"}, false},
		{"an orphan holds the done plan's stop", Observation{IncidentKey: control.IncidentKey{Cause: CauseOrphan, Target: "t2"}}, Action{Kind: Stop, Item: "p1", Key: StopCleanedUp}, true},
		{"an orphan drops no release", Observation{IncidentKey: control.IncidentKey{Cause: CauseOrphan, Target: "t2"}, Attempt: "a2"}, Action{Kind: Release, Item: "t2", Attempt: "a2"}, false},
		{"a kept release holds no stop", Observation{IncidentKey: control.IncidentKey{Cause: CauseKeptRelease, Target: "t2"}}, Action{Kind: Stop, Item: "p1", Key: StopCleanedUp}, false},
		{"a kept release drops nothing", Observation{IncidentKey: control.IncidentKey{Cause: CauseKeptRelease, Target: "t2"}, Attempt: "a2"},
			Action{Kind: Release, Item: "t2", Attempt: "a2"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := (CleanupTrigger{}).Replaces(tc.o, tc.a); got != tc.want {
				t.Errorf("Replaces = %v, want %v", got, tc.want)
			}
		})
	}
}

// A session's cleanup verifies once its attempt ends or changes; a kept
// release once the delivery records it released; an orphan never.
func TestCleanupTriggerVerified(t *testing.T) {
	inc := control.Incident{IncidentKey: control.IncidentKey{Cause: CauseOverdue, Target: "t2"}, Attempt: "a2"}
	live := view(plan("planned"), landed(waiting(0), time.Hour))
	released := view(plan("planned"), ended(landed(gone(), time.Hour)))
	delivered := view(plan("done"), ended(landed(gone(), time.Hour)))
	delivered.Root.Delivered = &control.PlanDelivery{ReleasedTasks: []string{"t2"}}
	keptInc := inc
	keptInc.Cause = CauseKeptRelease
	orphan := inc
	orphan.Cause = CauseOrphan
	for _, tc := range []struct {
		name string
		v    View
		inc  control.Incident
		want bool
	}{
		{"still live", live, inc, false},
		{"released", released, inc, true},
		{"a kept release not recorded", released, keptInc, false},
		{"a kept release recorded", delivered, keptInc, true},
		{"an orphan", released, orphan, false},
		{"gone from the plan", view(plan("planned")), inc, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, why := (CleanupTrigger{}).Verified(tc.v, tc.inc, control.RecoveryAction{}); got != tc.want || why == "" {
				t.Errorf("Verified = %v (%s), want %v", got, why, tc.want)
			}
		})
	}
	for _, c := range []struct {
		v   View
		inc control.Incident
	}{{released, inc}, {delivered, keptInc}} {
		if ok, why := (CleanupTrigger{}).Verified(c.v, c.inc, control.RecoveryAction{Action: string(recovery.Preserve)}); !ok || !strings.Contains(why, "kept for the operator") {
			t.Errorf("a preserve of %s verified as %v: %s", c.inc.Cause, ok, why)
		}
	}
}

// A decision is refused once its stall clears, and any intervention on an
// orphaned window; waiting on an orphan is not.
func TestCleanupTriggerRecheck(t *testing.T) {
	v := view(plan("planned"), landed(waiting(0), CleanupWait))
	orphaned := view(plan("planned"), ended(with(task(2, "done"), working())))
	orphaned.Fleet = windowOn(orphaned.Fleet, "devbox", "demo-2", "@1", true)
	integrated := landed(waiting(0), CleanupWait)
	integrated.Integrated = &control.TaskIntegration{Commit: "c1"}
	kept := view(plan("planned"), integrated)
	for _, tc := range []struct {
		name string
		v    View
		d    Decision
		want string
	}{
		{"still overdue", v, Decision{Item: "t2", Cause: CauseOverdue, Action: recovery.RetryCleanup}, ""},
		{"cleared", view(plan("planned"), landed(waiting(0), time.Minute)), Decision{Item: "t2", Cause: CauseOverdue, Action: recovery.RetryCleanup}, "no longer stalls"},
		{"another cause", v, Decision{Item: "t2", Cause: CauseBusy, Action: recovery.Preserve}, "no longer stalls"},
		{"retry an orphan", orphaned, Decision{Item: "t2", Cause: CauseOrphan, Action: recovery.RetryCleanup}, "never closes or removes"},
		{"preserve an orphan", orphaned, Decision{Item: "t2", Cause: CauseOrphan, Action: recovery.Preserve}, "never closes or removes"},
		{"wait on an orphan", orphaned, Decision{Item: "t2", Cause: CauseOrphan, Action: recovery.Wait}, ""},
		{"no item", v, Decision{Host: "devbox", Cause: CauseOverdue}, ""},
		{"preserve an integrated session", kept, Decision{Item: "t2", Cause: CauseOverdue, Action: recovery.Preserve}, "until its plan's delivery"},
		{"retry an integrated session", kept, Decision{Item: "t2", Cause: CauseOverdue, Action: recovery.RetryCleanup}, ""},
		{"retry a busy session never cleaned", view(plan("planned"), landed(working(), CleanupCap)), Decision{Item: "t2", Cause: CauseBusy, Action: recovery.RetryCleanup}, "never cuts short a turn"},
		{"preserve a busy session never cleaned", view(plan("planned"), landed(working(), CleanupCap)), Decision{Item: "t2", Cause: CauseBusy, Action: recovery.Preserve}, "never cuts short a turn"},
		{"preserve mid-turn a session whose release fails", view(plan("planned"), failingFor(cleaned(landed(working(), 20*time.Minute), ""), ReleaseFailWait)), Decision{Item: "t2", Cause: CauseReleaseFailed, Action: recovery.Preserve}, "never cuts short a turn"},
		{"preserve mid-turn an uncleaned session whose release fails", view(plan("planned"), failingFor(landed(working(), 20*time.Minute), ReleaseFailWait)), Decision{Item: "t2", Cause: CauseReleaseFailed, Action: recovery.Preserve}, "never cuts short a turn"},
		{"wait on a busy session", view(plan("planned"), landed(working(), CleanupCap)), Decision{Item: "t2", Cause: CauseBusy, Action: recovery.Wait}, ""},
		{"retry a busy session cleaned", view(plan("planned"), cleaned(landed(working(), CleanupCap), "")), Decision{Item: "t2", Cause: CauseBusy, Action: recovery.RetryCleanup}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := (CleanupTrigger{}).Recheck(tc.v, tc.d)
			if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
				t.Errorf("Recheck = %q, want %q", got, tc.want)
			}
		})
	}
}

// Cleaning up could lose uncommitted changes, unpublished commits other
// than the landed head, an unchecked origin or an open PR's branch; a live
// window, a merged PR and unread PRs hold nothing.
func TestUniqueWork(t *testing.T) {
	for _, tc := range []struct {
		name string
		w    hostops.Work
		head string
		want string
	}{
		{"clean and published", hostops.Work{Head: "h1"}, "h1", ""},
		{"window live, PRs merged or unread", hostops.Work{Head: "h1", Problem: "window still live, merged PR https://x/1 at branch head; verify, branch PRs unread"}, "h1", ""},
		{"origin deleted the merged branch", hostops.Work{Head: "h1", Problem: hostops.IssueUnpublished}, "h1", ""},
		{"commits past the merge", hostops.Work{Head: "h2", Problem: hostops.IssueUnpublished}, "h1", "commits on its branch that origin lacks, at h2"},
		{"no landed head", hostops.Work{Head: "h1", Problem: hostops.IssueUnpublished}, "", "commits on its branch"},
		{"dirty", hostops.Work{Head: "h1", Problem: "window still live, " + hostops.IssueDirty}, "h1", "uncommitted changes in its worktree"},
		{"origin unread", hostops.Work{Head: "h1", Problem: hostops.IssueOriginUnread}, "h1", "could not be compared with origin"},
		{"an open PR", hostops.Work{Head: "h1", Problem: hostops.IssueOpenPR + "https://x/2"}, "h1", "an open PR https://x/2 on its branch"},
		{"a problem it does not know", hostops.Work{Head: "h1", Problem: "submodule detached"}, "h1", "what its host reports as submodule detached"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := UniqueWork(tc.w, tc.head); tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
				t.Errorf("UniqueWork = %q, want %q", got, tc.want)
			}
		})
	}
}

// The evidence of a done item's cleanup holds how it landed, its report,
// its run and a failing release; the probes read the View; a retried
// release is legacy's, notices and all.
func TestCleanupEvidenceProbeAndRetry(t *testing.T) {
	it := failingFor(cleaned(landed(waiting(0), time.Hour), "a volume"), time.Hour)
	it.MergedHead = "h1"
	v := view(plan("planned"), it)
	ev := v.cleanupEv(it)
	if ev == nil || ev.Landed != "merged" || ev.Head != "h1" || !ev.Cleaned || ev.Worktree != "/w/demo-2" || ev.Branch != "task/demo-2" ||
		!ev.ReleaseFailing.Equal(t0.Add(-time.Hour)) || !strings.Contains(ev.Untrusted, "a volume") || !strings.Contains(ev.Untrusted, "tmux is busy") {
		t.Fatalf("cleanup evidence %+v", ev)
	}
	if v.cleanupEv(with(task(3, "running"), working())) != nil {
		t.Error("an open task has cleanup evidence")
	}
	// The retry is the release legacy makes once due, notices and all.
	for name, tc := range map[string]struct {
		v    View
		want string
	}{
		"uncleaned":        {view(plan("planned"), landed(waiting(0), time.Hour)), "release t2 a2 uncleaned/a2"},
		"cleaned and busy": {view(plan("planned"), cleaned(landed(working(), time.Hour), "a volume")), "notice t2 cleaned/a2\nrelease t2 a2 cleaned-busy/a2"},
		"background job":   {view(plan("planned"), cleaned(landed(background(0), time.Hour), "")), "release t2 a2 released/a2"},
		"done plan":        {view(plan("done"), with(task(2, "done"), background(0))), "release t2 a2 released/a2"},
		"done task":        {view(plan("planned"), with(task(2, "done"), waiting(StallWait))), "release t2 a2"},
	} {
		acts, ok := tc.v.RetryRelease("t2")
		var got []string
		for _, a := range acts {
			line := show(a)
			if a.Key != "" && a.Kind == Release {
				line += " " + a.Key
			}
			got = append(got, line)
		}
		if !ok || strings.Join(got, "\n") != tc.want {
			t.Errorf("%s: retry %q, want %q", name, strings.Join(got, "\n"), tc.want)
		}
	}
	if _, ok := view(plan("planned"), ended(landed(gone(), time.Hour))).RetryRelease("t2"); ok {
		t.Error("a released session retried")
	}
	plain := view(plan("done"), with(task(2, "done"), waiting(0)))
	if acts, _ := plain.RetryRelease("t2"); acts[0].Text != "the work is done" {
		t.Errorf("a done plan's retry says %q", acts[0].Text)
	}
}

// Recovery retries no release legacy would not make that pass, and
// observes no stall of an item waiting on the operator or in a pass
// legacy does not reap.
func TestCleanupRetriesOnlyWhatLegacyReleases(t *testing.T) {
	for name, v := range map[string]View{
		"busy and uncleaned, its release failing": view(plan("planned"), failingFor(landed(working(), CleanupWait), ReleaseFailWait)),
		"busy and cleaned before the cap":         view(plan("planned"), failingFor(cleaned(landed(working(), CleanupWait), ""), ReleaseFailWait)),
		"a done task not yet idle long":           view(plan("planned"), with(task(2, "done"), waiting(0))),
		"a plan whose lint failed":                withLint(view(plan("planned"), with(task(2, "done"), waiting(StallWait)))),
	} {
		if acts, ok := v.RetryRelease("t2"); ok {
			t.Errorf("%s: retried %+v", name, acts)
		}
		if why := (CleanupTrigger{}).Recheck(v, Decision{Item: "t2", Cause: CauseReleaseFailed, Action: recovery.RetryCleanup}); why != "" && !strings.Contains(why, "never cuts short a turn") && !strings.Contains(why, "no longer stalls") {
			t.Errorf("%s: recheck %q", name, why)
		}
	}
	if why := (CleanupTrigger{}).Recheck(view(plan("planned"), failingFor(landed(working(), CleanupWait), ReleaseFailWait)),
		Decision{Item: "t2", Cause: CauseReleaseFailed, Action: recovery.RetryCleanup}); !strings.Contains(why, "never cuts short a turn") {
		t.Errorf("a busy session's failing release retried: %q", why)
	}
	if obs := (CleanupTrigger{}).Observe(view(plan("planned"), question(failingFor(landed(waiting(0), time.Hour), ReleaseFailWait), 7))); len(obs) != 0 {
		t.Errorf("an item waiting on the operator observed: %+v", obs)
	}
	stopped := failingFor(landed(waiting(0), time.Hour), ReleaseFailWait)
	stopped.Stopped = true
	if obs := (CleanupTrigger{}).Observe(view(plan("planned"), stopped)); len(obs) != 0 {
		t.Errorf("a stopped item observed: %+v", obs)
	}
	atLimit := landed(limited(time.Hour, 0), CleanupCap)
	if obs := (CleanupTrigger{}).Observe(view(plan("planned"), atLimit)); len(obs) != 0 {
		t.Errorf("a session at its usage limit observed by cleanup: %+v", obs)
	}
	if !limitObserved(atLimit) {
		t.Error("a landed session at its usage limit is not the limit class's")
	}
	if obs := (CleanupTrigger{}).Observe(withLint(view(plan("planned"), landed(waiting(0), time.Hour)))); len(obs) != 0 {
		t.Errorf("a stall observed in a pass legacy does not reap: %+v", obs)
	}
}
