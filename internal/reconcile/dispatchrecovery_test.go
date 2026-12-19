package reconcile

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/session"
)

// reserving is t with a dispatching attempt to devbox with claude,
// reserved ago before t0, set as set says.
func reserving(t Item, ago time.Duration, set func(*control.Attempt)) Item {
	at := control.Attempt{ID: "a" + t.ID[1:], Item: t.ID, Host: "devbox", Harness: "claude", RunID: "demo-" + t.ID[1:] + "-a" + t.ID[1:],
		State: "dispatching", Started: t0.Add(-ago)}
	if set != nil {
		set(&at)
	}
	t.Current, t.Attempt = at, at.ID
	return t
}

// refusing sets an attempt refused transiently since ago before t0.
func refusing(ago time.Duration) func(*control.Attempt) {
	return func(at *control.Attempt) {
		at.Refusals, at.RefusedSince, at.Refusal, at.RefusalCause = 4, t0.Add(-ago), "a window demo-2 exists", hostops.CauseTransient
	}
}

// devboxAndMac is devbox and mac, each running claude with a free slot.
func devboxAndMac() Fleet {
	f := atT0(fleet(1))
	f.Hosts = append(f.Hosts, HostLoad{Name: "mac", Harnesses: []string{"claude"}, FreeSlots: 1, FreeHeavySlots: 1})
	return f
}

// observed is the one observation the dispatch trigger makes of v, or
// none.
func observed(t *testing.T, v View) (Observation, bool) {
	t.Helper()
	all := DispatchTrigger{}.Observe(v)
	if len(all) > 1 {
		t.Fatalf("observations %+v", all)
	}
	if len(all) == 0 {
		return Observation{}, false
	}
	return all[0], true
}

// The trigger sees a dispatch refused, of unknown outcome or reserved
// unlaunched past DispatchWait, a planner's too, and at once a ready task
// with nowhere to start, or held by a pair refused within its hold; never
// one the operator holds, stops or ends.
func TestTheDispatchTriggerSeesEachWayAnItemIsKeptFromStarting(t *testing.T) {
	launching := func(at *control.Attempt) { at.Launching = true }
	unresolved := func(at *control.Attempt) {
		at.Unresolved, at.Refusals, at.RefusedSince = true, 1, t0.Add(-DispatchWait)
	}
	ending := func(at *control.Attempt) { refusing(DispatchWait)(at); at.Ending = control.EndStopped }
	held := reserving(task(2, "running"), DispatchWait, refusing(DispatchWait))
	held.Held = true
	stopped := refusedOn(task(2, "todo"), "devbox", "claude", time.Minute)
	stopped.Stopped = true
	capability := task(2, "todo")
	capability.Requires = []string{"gpu"}
	refusedPair := refusedOn(task(2, "todo"), "devbox", "claude", time.Minute)
	refusedPair.Current.RefusedSince, refusedPair.Refused[0].RefusedSince = t0.Add(-DispatchWait), t0.Add(-DispatchWait)
	recent := refusedOn(task(2, "todo"), "devbox", "claude", time.Minute)
	recent.Current.RefusedSince, recent.Refused[0].RefusedSince = t0.Add(-time.Minute), t0.Add(-time.Minute)
	planner := reserving(plan("approved"), DispatchWait, refusing(DispatchWait))
	for _, c := range []struct {
		name  string
		v     View
		cause string
		text  string
	}{
		{"refused", view(plan("planned"), reserving(task(2, "running"), time.Hour, refusing(DispatchWait))), CauseRefused, "has been refused (transient) since 2026-11-07T08:50:00Z"},
		{"refused too recently", view(plan("planned"), reserving(task(2, "running"), time.Hour, refusing(DispatchWait-time.Second))), "", ""},
		{"in flight", view(plan("planned"), reserving(task(2, "running"), DispatchWait, launching)), CauseUncertain, "unknown launch outcome"},
		{"in flight too recently", view(plan("planned"), reserving(task(2, "running"), DispatchWait-time.Second, launching)), "", ""},
		{"unresolved, then refused", view(plan("planned"), reserving(task(2, "running"), DispatchWait, unresolved)), CauseUncertain, "unknown launch outcome"},
		{"reserved", view(plan("planned"), reserving(task(2, "running"), DispatchWait, nil)), CauseStale, "stayed reserved without launching"},
		{"held by the operator", view(plan("planned"), held), "", ""},
		{"ended by the operator", view(plan("planned"), reserving(task(2, "running"), DispatchWait, ending)), "", ""},
		{"stopped", view(plan("planned"), stopped), "", ""},
		{"a planner's", View{Now: t0, Root: planner, Fleet: atT0(fleet(1))}, CauseRefused, "p1's dispatch a1 to devbox with claude has been refused"},
		{"nowhere has the capability", view(plan("planned"), capability), CauseHeld, "cannot start on any host and harness, even with every slot free"},
		{"a refused pair", View{Now: t0, Root: plan("planned"), Tasks: []Item{refusedPair}, Fleet: atT0(fleet(1))}, CauseHeld, "t2 cannot start: devbox refused to launch claude, which would take it"},
		{"a pair refused a minute ago", View{Now: t0, Root: plan("planned"), Tasks: []Item{recent}, Fleet: atT0(fleet(1))}, CauseHeld, "devbox refused to launch claude"},
		{"a pair refused past its hold", View{Now: t0, Root: plan("planned"), Tasks: []Item{refusedOn(task(2, "todo"), "devbox", "claude", control.RefusedHold)}, Fleet: atT0(fleet(1))}, "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			o, ok := observed(t, c.v)
			if c.cause == "" {
				if ok {
					t.Fatalf("observed %+v", o)
				}
				return
			}
			want := c.v.Tasks
			if len(want) == 0 {
				want = []Item{c.v.Root}
			}
			it := want[0]
			if !ok || o.Class != string(recovery.Dispatch) || o.Cause != c.cause || o.Target != it.ID || o.Generation != it.Current.ID ||
				o.Attempt != it.Current.ID || o.Run != it.Current.RunID || !strings.Contains(o.Evidence.Summary, c.text) || o.Evidence.Refs[0] != "item:"+it.ID {
				t.Fatalf("observed %+v, %t", o, ok)
			}
		})
	}
}

// A pair that cannot launch, all that keeps a task from starting while
// its other harness is at its cap, holds it at once: a confirmed fault.
func TestAnUnlaunchablePairHoldsATaskAtOnce(t *testing.T) {
	f := cannotLaunch(atT0(fleet(1)), "claude")
	f.Hosts[0].Harnesses = []string{"claude", "codex"}
	f.Caps["codex"], f.HarnessRatio["codex"] = 0, 1
	v := View{Now: t0, Root: plan("planned"), Tasks: []Item{task(2, "todo")}, Fleet: f}
	o, ok := observed(t, v)
	if !ok || o.Cause != CauseHeld || !strings.Contains(o.Evidence.Summary, "devbox cannot launch claude") || o.Generation != "" {
		t.Fatalf("observed %+v, %t", o, ok)
	}
}

// Only a hold's notice that no host can take a task is replaced.
func TestTheDispatchClassReplacesOnlyTheHoldNotice(t *testing.T) {
	held := Observation{IncidentKey: control.IncidentKey{Cause: CauseHeld, Target: "t2"}}
	refused := Observation{IncidentKey: control.IncidentKey{Cause: CauseRefused, Target: "t2"}}
	notice := Action{Kind: Notice, Item: "t2", Key: "placement/3"}
	for _, c := range []struct {
		o    Observation
		a    Action
		want bool
	}{
		{held, notice, true},
		{refused, notice, false},
		{held, Action{Kind: Notice, Item: "t3", Key: "placement/3"}, false},
		{held, Action{Kind: Notice, Item: "t2", Key: "stall/a2/1"}, false},
		{held, Action{Kind: Dispatch, Item: "t2"}, false},
	} {
		if got := (DispatchTrigger{}).Replaces(c.o, c.a); got != c.want {
			t.Errorf("Replaces(%+v, %+v) = %t", c.o, c.a, got)
		}
	}
}

// Only an item that started, or is done, is progress.
func TestTheDispatchClassVerifiesOnlyAStart(t *testing.T) {
	inc := control.Incident{IncidentKey: control.IncidentKey{Target: "t2"}}
	for _, c := range []struct {
		it   Item
		want bool
		text string
	}{
		{with(task(2, "running"), working()), true, "t2 started on devbox"},
		{task(2, "done"), true, "t2 is done"},
		{reserving(task(2, "running"), time.Hour, nil), false, "its current attempt a2 is dispatching"},
		{task(2, "todo"), false, "its current attempt none is none"},
	} {
		met, found := DispatchTrigger{}.Verified(view(plan("planned"), c.it), inc, control.RecoveryAction{})
		if met != c.want || !strings.Contains(found, c.text) {
			t.Errorf("%s: %t %q", c.it.State, met, found)
		}
	}
	if met, found := (DispatchTrigger{}).Verified(view(plan("planned")), inc, control.RecoveryAction{}); met || !strings.Contains(found, "no longer in its plan") {
		t.Errorf("a gone item: %t %q", met, found)
	}
}

// dispatchDecision is action on item t's incident of cause, as seen now.
func dispatchDecision(t Item, cause string, action recovery.Action) Decision {
	return Decision{Item: t.ID, Cause: cause, Action: action, Attempt: t.Current.ID, Run: t.Current.RunID, Host: t.Current.Host}
}

// A decision on an item no longer kept from starting for its cause is
// refused; so is a reassign of a dispatch that may have launched, of a
// planner's, or with nowhere else to go.
func TestTheDispatchRecheckGuardsReassign(t *testing.T) {
	refused := reserving(task(2, "running"), time.Hour, refusing(time.Hour))
	twoPairs := View{Now: t0, Root: plan("planned"), Tasks: []Item{refused}, Fleet: devboxAndMac()}
	planner := reserving(plan("approved"), time.Hour, refusing(time.Hour))
	for _, c := range []struct {
		name string
		v    View
		d    Decision
		why  string
	}{
		{"elsewhere", twoPairs, dispatchDecision(refused, CauseRefused, recovery.Reassign), ""},
		{"a wait", twoPairs, dispatchDecision(refused, CauseRefused, recovery.Wait), ""},
		{"another cause", twoPairs, dispatchDecision(refused, CauseStale, recovery.Reassign), "no longer kept from starting for reservation-stale"},
		{"nowhere else", view(plan("planned"), refused), dispatchDecision(refused, CauseRefused, recovery.Reassign), "no other host and harness can take t2"},
		{"a planner's", View{Now: t0, Root: planner, Fleet: devboxAndMac()}, dispatchDecision(planner, CauseRefused, recovery.Reassign), "a planner starts only"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := (DispatchTrigger{}).Recheck(c.v, c.d); !strings.Contains(got, c.why) || (c.why == "") != (got == "") {
				t.Fatalf("got %q, want %q", got, c.why)
			}
		})
	}
	if got := (DispatchTrigger{}).Recheck(twoPairs, Decision{Host: "devbox", Action: recovery.Probe}); got != "" {
		t.Errorf("a host decision: %q", got)
	}
	for _, c := range []struct {
		it  Item
		why string
	}{
		{reserving(task(2, "running"), time.Hour, func(at *control.Attempt) { at.Launching = true }), "never reassigned"},
		{reserving(task(2, "running"), time.Hour, func(at *control.Attempt) { at.Ending = control.EndMoved }), "the operator's moved ends t2's dispatch"},
		{task(2, "todo"), "no reserved dispatch to reassign"},
		{movedToMac(), "no other host and harness can take t2"},
	} {
		if got := twoPairs.Reassignable(c.it); !strings.Contains(got, c.why) {
			t.Errorf("%+v: %q", c.it.Current, got)
		}
	}
}

// A reconcile needs this pass's successful read of the dispatch's host,
// run records included, to show nothing of it; never a planner's.
func TestTheDispatchRecheckGuardsReconcile(t *testing.T) {
	launch := reserving(task(2, "running"), time.Hour, func(at *control.Attempt) { at.Launching = true })
	read := func(set func(*HostLoad)) View {
		v := view(plan("planned"), launch)
		v.Fleet = atT0(v.Fleet)
		set(&v.Fleet.Hosts[0])
		return v
	}
	for _, c := range []struct {
		name string
		v    View
		it   Item
		why  string
	}{
		{"nothing there", read(func(*HostLoad) {}), launch, ""},
		{"unread", read(func(h *HostLoad) { h.Unreachable = "timeout" }), launch, "could not be read"},
		{"runs unreadable", read(func(h *HostLoad) { h.Status.RunsError = "permission denied" }), launch, "run records are unreadable"},
		{"a window", read(func(h *HostLoad) { h.Status.Windows = []hostops.Window{{Name: "demo-2"}} }), launch, "has a window demo-2"},
		{"a run record", read(func(h *HostLoad) {
			h.Status.Runs = []hostops.Run{{Name: "demo-2", Record: session.Record{RunID: launch.Current.RunID, Tmux: "engine:@3"}}}
		}), launch, "has a run record"},
		{"a planner's", View{Now: t0, Root: reserving(plan("approved"), time.Hour, nil), Fleet: atT0(fleet(1))}, reserving(plan("approved"), time.Hour, nil), "never reconciled"},
		{"started", view(plan("planned"), with(task(2, "running"), working())), with(task(2, "running"), working()), "no reserved dispatch to reconcile"},
		{"gone from hosts.toml", read(func(h *HostLoad) { h.Name = "old" }), launch, "host devbox is not configured"},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := c.v.Reconcilable(c.it); !strings.Contains(got, c.why) || (c.why == "") != (got == "") {
				t.Fatalf("got %q, want %q", got, c.why)
			}
		})
	}
	if got := (DispatchTrigger{}).Recheck(read(func(*HostLoad) {}), dispatchDecision(launch, CauseUncertain, recovery.Reconcile)); got != "" {
		t.Errorf("recheck of a proven absent launch: %q", got)
	}
}

// What a host shows of a dispatch: a window of its name, dead or alive,
// or its run's record, complete or not, is something; anything else is
// nothing.
func TestDispatchLeftNothing(t *testing.T) {
	at := control.Attempt{ID: "a2", Host: "devbox", RunID: "demo-2-a2"}
	for _, c := range []struct {
		windows []hostops.Window
		runs    []hostops.Run
		why     string
	}{
		{nil, []hostops.Run{{Record: session.Record{RunID: "demo-2-a1", Tmux: "engine:@1"}}}, ""},
		{[]hostops.Window{{Name: "demo-2", Alive: false}}, nil, "has a window demo-2"},
		{nil, []hostops.Run{{Dir: "/runs/x", Record: session.Record{RunID: "demo-2-a2"}}}, "remove /runs/x on the host"},
		{nil, []hostops.Run{{Record: session.Record{RunID: "demo-2-a2", Tmux: "engine:@4"}}}, "has a run record for demo-2-a2"},
	} {
		if got := DispatchLeftNothing(c.windows, c.runs, "demo-2", at); !strings.Contains(got, c.why) || (c.why == "") != (got == "") {
			t.Errorf("got %q, want %q", got, c.why)
		}
	}
}

// Each cause says what kept the item from starting.
func TestDispatchCause(t *testing.T) {
	for cause, want := range map[string]string{CauseRefused: "kept refusing", CauseHeld: "nowhere could start it",
		CauseStale: "stayed reserved", CauseUncertain: "stayed unknown", "other": "other"} {
		if got := DispatchCause(cause); !strings.Contains(got, want) {
			t.Errorf("%s: %q", cause, got)
		}
	}
}

// movedToMac is task 2 the operator moved to mac, whose dispatch there mac
// keeps refusing: ended, it is placed on mac again, as the move pins it.
func movedToMac() Item {
	t := reserving(task(2, "running"), time.Hour, func(at *control.Attempt) { refusing(time.Hour)(at); at.Host = "mac" })
	t.Moved = control.Attempt{ID: "a1", Item: t.ID, State: "ended", Reason: control.EndMoved, Host: "devbox", Harness: "claude", MoveHost: "mac"}
	return t
}
