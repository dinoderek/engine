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

// probeOf runs probe on target in v.
func probeOf(v View, probe recovery.ProbeName, kind recovery.TargetKind, target string) recovery.ProbeResult {
	return v.DispatchProbe(Decision{Probe: probe, Target: recovery.NewTarget(kind, target)})
}

// Each probe reports what this pass read, and fails on a host it could
// not read or does not know.
func TestTheDispatchProbesReadThePass(t *testing.T) {
	launch := reserving(task(2, "running"), time.Hour, func(at *control.Attempt) { at.Launching = true })
	v := view(plan("planned"), launch)
	v.Fleet.Hosts[0].Harnesses = []string{"claude", "codex", "pi"}
	v.Fleet.Hosts[0].Status = hostops.Status{SignedOut: []string{"codex"}, Unlaunchable: map[string]string{"pi": "no binary"},
		TmuxCwdGone: &hostops.TmuxCwdGone{Reason: "cwd gone"},
		Windows:     []hostops.Window{{Name: "demo-2", Alive: true}},
		Runs:        []hostops.Run{{Name: "demo-2", Record: session.Record{RunID: launch.Current.RunID, Tmux: "engine:@3"}}}}
	v.Fleet.Hosts[0].Ready = map[string]Readiness{"r1": {Known: true, Unready: "dev doctor fails"}}
	v.Fleet.Hosts[0].Live = []string{"demo-2"}
	unread := view(plan("planned"), launch)
	unread.Fleet.Hosts[0].Unreachable = "timeout"
	runsBad := view(plan("planned"), launch)
	runsBad.Fleet.Hosts[0].Status.RunsError = "permission denied"
	for _, c := range []struct {
		name   string
		v      View
		probe  recovery.ProbeName
		kind   recovery.TargetKind
		target string
		ok     bool
		text   string
	}{
		{"host status", v, recovery.HostStatus, recovery.HostTarget, "devbox", true, "reachable; 2 free slots; 1 live windows; cwd gone"},
		{"host status unread", unread, recovery.HostStatus, recovery.HostTarget, "devbox", false, "unreachable this pass: timeout"},
		{"host status unknown", v, recovery.HostStatus, recovery.HostTarget, "mac", false, "mac is not in hosts.toml"},
		{"readiness", v, recovery.Readiness, recovery.HostTarget, "devbox", true,
			"paused false; unready: cwd gone; claude launchable; codex signed out; pi cannot launch: no binary; repo r1: probed true, dev doctor fails"},
		{"readiness unread", unread, recovery.Readiness, recovery.HostTarget, "devbox", false, "unreachable"},
		{"readiness unknown", v, recovery.Readiness, recovery.HostTarget, "mac", false, "not in hosts.toml"},
		{"run record", v, recovery.RunRecord, recovery.ItemTarget, "t2", true, `a2 on devbox is dispatching; window demo-2 alive true; run record of demo-2-a2, tmux "engine:@3"`},
		{"run record unread", unread, recovery.RunRecord, recovery.ItemTarget, "t2", false, "unreachable"},
		{"run records unreadable", runsBad, recovery.RunRecord, recovery.ItemTarget, "t2", false, "run records unreadable: permission denied"},
		{"nothing there", view(plan("planned"), launch), recovery.RunRecord, recovery.ItemTarget, "t2", true, "no window demo-2; no run record of demo-2-a2"},
		{"no attempt", view(plan("planned"), task(2, "todo")), recovery.RunRecord, recovery.ItemTarget, "t2", false, "t2 has no attempt"},
		{"another probe", v, recovery.PRChecks, recovery.ItemTarget, "t2", false, "runs no pr-checks probe"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := probeOf(c.v, c.probe, c.kind, c.target)
			if r.OK != c.ok || !strings.Contains(r.Untrusted, c.text) || r.Name != c.probe || r.Target != c.target || !r.At.Equal(t0) {
				t.Fatalf("got %+v", r)
			}
		})
	}
	moved := reserving(task(2, "running"), time.Hour, func(at *control.Attempt) { at.Host = "gone" })
	if r := probeOf(view(plan("planned"), moved), recovery.RunRecord, recovery.ItemTarget, "t2"); r.OK || !strings.Contains(r.Untrusted, "gone is not in hosts.toml") {
		t.Errorf("a host not in hosts.toml: %+v", r)
	}
}

// A diagnosis's evidence holds a reserved dispatch's launch and refusals,
// the host's refusal untrusted, or why placement holds a ready task.
func TestTheEvidenceHoldsTheDispatch(t *testing.T) {
	inc := control.Incident{ID: "i1", IncidentKey: control.IncidentKey{Class: string(recovery.Dispatch), Cause: CauseRefused, Target: "t2"}}
	p := recovery.Effective(recovery.Settings{Mode: recovery.Auto})
	refused := reserving(task(2, "running"), time.Hour, refusing(time.Hour))
	refused.Current.ReplayWait = "key not ready"
	b := view(plan("planned"), refused).Evidence(inc, p, EvidenceInput{})
	d := b.Items[0].Dispatch
	if d == nil || d.Refusals != 4 || !d.RefusedSince.Equal(t0.Add(-time.Hour)) || d.RefusalCause != hostops.CauseTransient ||
		!d.Reserved.Equal(t0.Add(-time.Hour)) || d.Untrusted != "a window demo-2 exists; key not ready" {
		t.Fatalf("dispatch evidence %+v", d)
	}
	pair := refusedOn(task(2, "todo"), "devbox", "claude", time.Minute)
	pair.Refused[0].RefusedSince = t0.Add(-time.Hour)
	inc.Cause = CauseHeld
	b = View{Now: t0, Root: plan("planned"), Tasks: []Item{pair}, Fleet: atT0(fleet(1))}.Evidence(inc, p, EvidenceInput{})
	if d := b.Items[0].Dispatch; d == nil || !strings.Contains(d.Untrusted, "devbox refused to launch claude") || !d.RefusedSince.Equal(t0.Add(-time.Hour)) {
		t.Fatalf("held evidence %+v", d)
	}
	b = view(plan("planned"), with(task(2, "running"), working())).Evidence(inc, p, EvidenceInput{})
	if b.Items[0].Dispatch != nil {
		t.Errorf("a started task's evidence: %+v", b.Items[0].Dispatch)
	}
}
