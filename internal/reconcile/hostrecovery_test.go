package reconcile

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
)

// onDevbox is a view of t1 running on devbox and t2 in todo, with devbox's
// load and record as set says.
func onDevbox(set func(*HostLoad)) View {
	v := view(plan("approved"), with(task(1, "running"), working()), task(2, "todo"))
	v.Fleet = atT0(devboxAndMac())
	if set != nil {
		set(&v.Fleet.Hosts[0])
	}
	return v
}

// unreachableSince makes devbox unread since ago before t0.
func unreachableSince(ago time.Duration) func(*HostLoad) {
	return func(h *HostLoad) { h.Unreachable, h.Record.UnreachableSince = "ssh: exit 255", t0.Add(-ago) }
}

// gen is the generation of a host event at ago before t0.
func gen(ago time.Duration) string { return strconv.FormatInt(t0.Add(-ago).Unix(), 10) }

// shown lists observations as "<cause> <host or target> <generation> <parent's cause>".
func shown(obs []Observation) string {
	var out []string
	for _, o := range obs {
		out = append(out, strings.Join([]string{o.Cause, o.Host + o.Target, o.Generation, o.Parent.Cause}, " "))
	}
	return strings.Join(out, "\n")
}

// Each host event is one fleet incident, keyed by its host, cause and
// generation, with a child for each attempt of the view it holds or took.
func TestTheHostTriggerSeesEachHostEventWithItsChildren(t *testing.T) {
	deaths := func(agos ...time.Duration) func(*HostLoad) {
		return func(h *HostLoad) {
			for i, ago := range agos {
				h.Record.Deaths = append(h.Record.Deaths, control.HostEvent{Item: "t" + strconv.Itoa(i+1), Attempt: "d" + strconv.Itoa(i+1), At: t0.Add(-ago)})
			}
		}
	}
	lost := func(ago time.Duration) func(*HostLoad) {
		return func(h *HostLoad) {
			h.Record.LostAt = t0.Add(-ago)
			h.Record.Lost = []control.HostEvent{{Item: "t1", Attempt: "a0", At: t0.Add(-ago)}, {Item: "t9", Attempt: "a9", At: t0.Add(-ago)}}
		}
	}
	for _, c := range []struct {
		name string
		set  func(*HostLoad)
		want string
	}{
		{"unreachable past the question's wait", unreachableSince(control.UnreachableAsk),
			"unreachable devbox " + gen(control.UnreachableAsk) + " \nunreachable t1 a1 unreachable"},
		{"unreachable not yet that long", unreachableSince(control.UnreachableAsk - time.Second), ""},
		{"a loss, within its settle", lost(HostSettle - time.Second), "sessions-lost devbox " + gen(HostSettle-time.Second) + " \nsessions-lost t1 a0 sessions-lost"},
		{"a loss, settled", lost(HostSettle), ""},
		{"a burst of deaths", deaths(20*time.Minute, 12*time.Minute), "failures devbox " + gen(20*time.Minute) + " \nfailures t1 d1 failures\nfailures t2 d2 failures"},
		{"deaths too far apart", deaths(30*time.Minute, 12*time.Minute), ""},
		{"a burst settled", deaths(45*time.Minute, HostSettle), ""},
		{"a healthy host", nil, ""},
	} {
		if got := shown((HostTrigger{}).Observe(onDevbox(c.set))); got != c.want {
			t.Errorf("%s: got\n%s\nwant\n%s", c.name, got, c.want)
		}
	}
	// With no task of the view there, an unreachable host is no event, as
	// it is never asked about.
	v := onDevbox(unreachableSince(time.Hour))
	v.Tasks = []Item{task(2, "todo")}
	if got := (HostTrigger{}).Observe(v); len(got) != 0 {
		t.Fatalf("no work there: %+v", got)
	}
}

func TestABurstIsTheLatestRunOfDeathsEachCloseToTheLast(t *testing.T) {
	at := func(agos ...time.Duration) []control.HostEvent {
		var out []control.HostEvent
		for i, ago := range agos {
			out = append(out, control.HostEvent{Item: "t" + strconv.Itoa(i), At: t0.Add(-ago)})
		}
		return out
	}
	// one is deaths of one item.
	one := func(agos ...time.Duration) []control.HostEvent {
		out := at(agos...)
		for i := range out {
			out[i].Item = "t1"
		}
		return out
	}
	for _, c := range []struct {
		deaths []control.HostEvent
		want   int
	}{
		{nil, 0},
		{at(time.Minute), 0},
		{at(time.Minute, 40*time.Minute, 35*time.Minute), 2},
		{at(2*time.Minute, 32*time.Minute, 11*time.Minute, 21*time.Minute), 3},
		// A lone death after a burst neither ends it nor joins it.
		{at(2*time.Minute, 45*time.Minute, 30*time.Minute, 20*time.Minute), 2},
		// One task's crash loop is its own failure, not its host's.
		{one(2*time.Minute, 5*time.Minute, 9*time.Minute), 0},
	} {
		if got := Burst(c.deaths); len(got) != c.want {
			t.Errorf("%v: burst %v", c.deaths, got)
		}
	}
}

// recoveryPaused sets recovery's pause of devbox for incident i1's event
// of cause, generation g.
func recoveryPaused(cause, g string) func(*HostLoad) {
	return func(h *HostLoad) {
		h.Paused, h.Record.Paused = true, true
		h.Record.Recovery = &control.RecoveryPause{Incident: "i1", Cause: cause, Generation: g}
	}
}

func both(sets ...func(*HostLoad)) func(*HostLoad) {
	return func(h *HostLoad) {
		for _, s := range sets {
			s(h)
		}
	}
}

// Recovery's pause keeps its event observed while the host is unhealthy,
// so its incident outlives neither; once healthy, nothing is observed.
func TestARecoveryPauseKeepsItsEventObservedWhileTheHostIsUnhealthy(t *testing.T) {
	unready := func(h *HostLoad) { h.Status.TmuxCwdGone = &hostops.TmuxCwdGone{Reason: "its directory is gone"} }
	v := onDevbox(both(recoveryPaused(CauseUnreachable, "77"), unready))
	got := (HostTrigger{}).Observe(v)
	if len(got) != 1 || got[0].Cause != CauseUnreachable || got[0].Generation != "77" || got[0].Host != "devbox" ||
		!strings.Contains(got[0].Evidence.Summary, "unready: its directory is gone, so recovery's pause of it holds") {
		t.Fatalf("observed %+v", got)
	}
	if got := (HostTrigger{}).Observe(onDevbox(recoveryPaused(CauseUnreachable, "77"))); len(got) != 0 {
		t.Fatalf("a healthy host's pause kept its event: %+v", got)
	}
	// An operator's pause keeps nothing.
	v = onDevbox(both(unready, func(h *HostLoad) { h.Paused, h.Record.Paused = true, true }))
	if got := (HostTrigger{}).Observe(v); len(got) != 0 {
		t.Fatalf("an operator's pause kept an event: %+v", got)
	}
}

func TestAHostIsHealthyOnceReadReadyAndEverySessionThereIsKnown(t *testing.T) {
	unknown := onDevbox(nil)
	unknown.Tasks[0].Session.Unknown = true
	for _, c := range []struct {
		v    View
		host string
		want string
	}{
		{onDevbox(nil), "devbox", ""},
		{onDevbox(nil), "nowhere", "it is not in hosts.toml"},
		{onDevbox(unreachableSince(time.Minute)), "devbox", "it could not be read"},
		{onDevbox(func(h *HostLoad) { h.Status.TmuxCwdGone = &hostops.TmuxCwdGone{Reason: "gone"} }), "devbox", "it is unready: gone"},
		{onDevbox(func(h *HostLoad) { h.Status.RunsError = "bad json" }), "devbox", "its run records could not be read"},
		{unknown, "devbox", "t1's session there is unknown"},
	} {
		if got := c.v.Unhealthy(c.host); got != c.want {
			t.Errorf("%s: got %q, want %q", c.host, got, c.want)
		}
	}
}

// A pause or evacuation is verified once the event is over and the host
// healthy; an unpause once recovery's pause of the incident is gone.
func TestHostActionsAreVerifiedOnlyByTheHostRecovering(t *testing.T) {
	inc := control.Incident{ID: "i1", IncidentKey: control.IncidentKey{Class: "host", Cause: CauseUnreachable, Host: "devbox", Generation: gen(time.Hour)}}
	pause := control.RecoveryAction{Action: string(recovery.Pause)}
	unpause := control.RecoveryAction{Action: string(recovery.Unpause)}
	for _, c := range []struct {
		name string
		v    View
		a    control.RecoveryAction
		met  bool
		text string
	}{
		{"still unreachable", onDevbox(unreachableSince(time.Hour)), pause, false, "event still holds"},
		{"read, but unready", onDevbox(func(h *HostLoad) { h.Status.TmuxCwdGone = &hostops.TmuxCwdGone{Reason: "gone"} }), pause, false, "is over, but it is unready"},
		{"healthy", onDevbox(recoveryPaused(CauseUnreachable, gen(time.Hour))), pause, true, "over and the host is healthy"},
		{"its pause holds", onDevbox(recoveryPaused(CauseUnreachable, gen(time.Hour))), unpause, false, "recovery's pause of host devbox holds"},
		{"its pause is gone", onDevbox(nil), unpause, true, "holds no pause of incident i1"},
	} {
		met, text := (HostTrigger{}).Verified(c.v, inc, c.a)
		if met != c.met || !strings.Contains(text, c.text) {
			t.Errorf("%s: %t %q", c.name, met, text)
		}
	}
}

// Recovery never evacuates a host it could not read, never pauses one
// paused already, and lifts only its own pause, once the event is over.
func TestHostDecisionsAreRecheckedAgainstTheHostAsReadNow(t *testing.T) {
	unread := onDevbox(unreachableSince(time.Hour))
	g := gen(time.Hour)
	decision := func(a recovery.Action, cause, g string) Decision {
		return Decision{Incident: "i1", Cause: cause, Generation: g, Action: a, Host: "devbox", Target: recovery.NewTarget(recovery.HostTarget, "devbox")}
	}
	unhealthyPaused := onDevbox(both(recoveryPaused(CauseUnreachable, g), func(h *HostLoad) { h.Status.RunsError = "bad json" }))
	for _, c := range []struct {
		name string
		v    View
		d    Decision
		want string
	}{
		{"pause an unreachable host", unread, decision(recovery.Pause, CauseUnreachable, g), ""},
		{"evacuate an unread host", unread, decision(recovery.Evacuate, CauseUnreachable, g), "never moves work off it blind"},
		{"evacuate unreadable run records", unhealthyPaused, decision(recovery.Evacuate, CauseUnreachable, g), "never moves work off it blind"},
		{"pause a paused host", onDevbox(both(unreachableSince(time.Hour), recoveryPaused(CauseUnreachable, g))), decision(recovery.Pause, CauseUnreachable, g), "paused already"},
		{"an event over", onDevbox(nil), decision(recovery.Pause, CauseUnreachable, g), "event is over"},
		{"another event", unread, decision(recovery.Pause, CauseLost, g), "event is over"},
		{"lift the operator's pause", onDevbox(func(h *HostLoad) { h.Paused, h.Record.Paused = true, true }), decision(recovery.Unpause, CauseUnreachable, g), "recovery never lifts the operator's"},
		{"lift while the event holds", onDevbox(both(unreachableSince(time.Hour), recoveryPaused(CauseUnreachable, g))), decision(recovery.Unpause, CauseUnreachable, g), "still holds"},
		{"lift while unhealthy", unhealthyPaused, decision(recovery.Unpause, CauseUnreachable, g), "only once the host is healthy"},
		{"lift once it is over", onDevbox(recoveryPaused(CauseUnreachable, g)), decision(recovery.Unpause, CauseUnreachable, g), ""},
		{"pause again once the operator took it over", onDevbox(both(unreachableSince(time.Hour), func(h *HostLoad) { h.Record.TakenOver = "i1" })),
			decision(recovery.Evacuate, CauseUnreachable, g), "the operator took over incident i1's pause"},
	} {
		if got := (HostTrigger{}).Recheck(c.v, c.d); !strings.Contains(got, c.want) || (c.want == "") != (got == "") {
			t.Errorf("%s: %q", c.name, got)
		}
	}
	if got := (HostTrigger{}).Recheck(unread, Decision{Item: "t1", Host: "devbox"}); got != "" {
		t.Fatalf("an item decision: %q", got)
	}
}

func TestHostProbesAndEvidenceReadThePass(t *testing.T) {
	v := onDevbox(both(unreachableSince(time.Hour), recoveryPaused(CauseUnreachable, "1")))
	r := v.HostProbe(Decision{Probe: recovery.HostStatus, Target: recovery.NewTarget(recovery.HostTarget, "devbox")})
	if r.OK || !strings.Contains(r.Untrusted, "unreachable this pass") {
		t.Fatalf("probe %+v", r)
	}
	ev := hostEv(v.Fleet.Hosts[0])
	if ev.PausedBy != control.PausedByRecovery || !ev.UnreachableSince.Equal(t0.Add(-time.Hour)) {
		t.Fatalf("evidence %+v", ev)
	}
	if (HostTrigger{}).Replaces(Observation{}, Action{Kind: Notice}) {
		t.Fatal("the host class replaces a pass's action")
	}
	if it, ok := v.Item("t1"); !ok || it.ID != "t1" {
		t.Fatal("no item t1")
	}
}

// A loss's and a burst's evidence say when they settle, as no pause of
// them verifies before.
func TestALossAndABurstSayWhenTheySettle(t *testing.T) {
	v := onDevbox(func(h *HostLoad) {
		h.Record.LostAt = t0.Add(-time.Minute)
		h.Record.Deaths = []control.HostEvent{{Item: "t1", At: t0.Add(-3 * time.Minute)}, {Item: "t2", At: t0.Add(-2 * time.Minute)}}
	})
	var settles []string
	for _, o := range (HostTrigger{}).Observe(v) {
		if o.Host != "" {
			settles = append(settles, o.Evidence.Summary)
		}
	}
	all := strings.Join(settles, "\n")
	if len(settles) != 2 || strings.Count(all, "no pause verifies before") != 2 ||
		!strings.Contains(all, "loss settles at "+stamp(t0.Add(HostSettle-time.Minute))) ||
		!strings.Contains(all, "burst settles at "+stamp(t0.Add(HostSettle-2*time.Minute))) {
		t.Fatalf("summaries %q", settles)
	}
}

// A lone death after a burst keeps the burst observed until it settles,
// and a pause of it unverified.
func TestALoneDeathAfterABurstKeepsItsEvent(t *testing.T) {
	v := onDevbox(func(h *HostLoad) {
		for i, ago := range []time.Duration{20, 15, 3} {
			h.Record.Deaths = append(h.Record.Deaths, control.HostEvent{Item: "t" + strconv.Itoa(i+1), Attempt: "d" + strconv.Itoa(i+1), At: t0.Add(-ago * time.Minute)})
		}
	})
	got := (HostTrigger{}).Observe(v)
	if len(got) == 0 || got[0].Cause != CauseFailures || got[0].Generation != gen(20*time.Minute) {
		t.Fatalf("observed %+v", got)
	}
	inc := control.Incident{ID: "i1", IncidentKey: control.IncidentKey{Class: "host", Cause: CauseFailures, Host: "devbox", Generation: gen(20 * time.Minute)}}
	if met, text := (HostTrigger{}).Verified(v, inc, control.RecoveryAction{Action: string(recovery.Pause)}); met {
		t.Fatalf("verified: %s", text)
	}
}
