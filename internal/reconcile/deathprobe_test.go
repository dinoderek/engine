package reconcile

import (
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/session"
)

// deadView is t2 dead on devbox after an OOM kill, which devbox's status
// lists, with how its window ended.
func deadView(w *hostops.Window) View {
	t := dead(2, "running", control.EndVanished, func(at *control.Attempt) { at.Crashed, at.OOM, at.MemoryPeak = true, true, 3<<30 })
	t.Crashes = 2
	v := view(plan("planned"), t)
	st := &v.Fleet.Hosts[0].Status
	st.MemoryAvailable = 6 << 30
	st.Runs = []hostops.Run{{Name: "demo-2", Record: session.Record{RunID: "run-t2", Harness: "claude", Host: "devbox"}, PaneTail: "one\ntwo\n",
		OOM: &hostops.RunOOM{Result: hostops.ResultOOMKill, MemoryPeak: 3 << 30}, Limit: &hostops.RunLimit{}}}
	if w != nil {
		st.Windows = []hostops.Window{*w}
	}
	return v
}

// A dead item's run-record probe reads its run as its host listed it this
// pass: its window, exit, OOM kill, limit marker and kept pane log; a host
// status probe adds the memory the host has available.
func TestADeathsProbesReadWhatThePassRead(t *testing.T) {
	code := 137
	probe := func(v View, name recovery.ProbeName, target string) recovery.ProbeResult {
		return v.DeathProbe(Decision{Probe: name, Target: recovery.NewTarget(recovery.ItemTarget, target)})
	}
	cases := map[string]struct {
		v      View
		name   recovery.ProbeName
		target string
		ok     bool
		says   string
	}{
		"gone window":   {deadView(nil), recovery.RunRecord, "t2", true, "run run-t2 of claude on devbox; its window is gone; OOM kill (memory peak 3.0 GiB); usage limit marker set; 2 pane log lines kept"},
		"exited":        {deadView(&hostops.Window{Name: "demo-2", ExitCode: &code}), recovery.RunRecord, "t2", true, "exited with code 137"},
		"signalled":     {deadView(&hostops.Window{Name: "demo-2"}), recovery.RunRecord, "t2", true, "ended on a signal"},
		"live":          {deadView(&hostops.Window{Name: "demo-2", Alive: true}), recovery.RunRecord, "t2", true, "its window is live"},
		"no execution":  {deadView(nil), recovery.RunRecord, "t9", false, "t9 has no execution"},
		"host status":   {deadView(nil), recovery.HostStatus, "devbox", true, "6.0 GiB memory available"},
		"no such probe": {deadView(nil), recovery.PRChecks, "t2", false, "the death class runs no pr-checks probe"},
	}
	for name, c := range cases {
		r := probe(c.v, c.name, c.target)
		if r.OK != c.ok || !strings.Contains(r.Untrusted, c.says) {
			t.Errorf("%s: %+v", name, r)
		}
	}
	unread := deadView(nil)
	unread.Fleet.Hosts[0].Unreachable = "ssh: exit 255"
	if r := probe(unread, recovery.RunRecord, "t2"); r.OK || !strings.Contains(r.Untrusted, "unreachable this pass") {
		t.Errorf("an unread host: %+v", r)
	}
	unlisted := deadView(nil)
	unlisted.Fleet.Hosts[0].Status.Runs = nil
	if r := probe(unlisted, recovery.RunRecord, "t2"); r.OK || !strings.Contains(r.Untrusted, "lists no run run-t2") {
		t.Errorf("an unlisted run: %+v", r)
	}
	gone := deadView(nil)
	gone.Fleet.Hosts[0].Name = "elsewhere"
	if r := probe(gone, recovery.RunRecord, "t2"); r.OK || !strings.Contains(r.Untrusted, "not in hosts.toml") {
		t.Errorf("a host gone from hosts.toml: %+v", r)
	}
	nomem := deadView(nil)
	nomem.Fleet.Hosts[0].Status.MemoryAvailable = 0
	if r := probe(nomem, recovery.HostStatus, "devbox"); !strings.Contains(r.Untrusted, "available memory unknown") {
		t.Errorf("unknown memory: %+v", r)
	}
}

// A death's evidence says how its item died and what that counts toward,
// with the deaths near it; its host's, the memory available there.
func TestADeathsEvidenceSaysHowItDied(t *testing.T) {
	v := deadView(nil)
	v.Tasks = append(v.Tasks, dead(3, "todo", control.EndEarlyDeath, early))
	inc := control.Incident{ID: "i4", IncidentKey: control.IncidentKey{Class: "death", Cause: CauseOOM, Target: "t2", Generation: "a2"}, State: control.IncidentOpen}
	b := v.Evidence(inc, autoPolicy(), EvidenceInput{})
	d := b.Items[0].Death
	if d == nil || !d.OOM || d.MemoryPeak != "3.0 GiB" || d.Crashes != 2 || d.CrashCap != control.DeathCap || !slices.Equal(d.Near, []string{"t3"}) {
		t.Fatalf("death evidence %+v", d)
	}
	if b.Hosts[0].MemoryAvailable != "6.0 GiB" {
		t.Errorf("host evidence %+v", b.Hosts[0])
	}
	running := with(task(4, "running"), working())
	if ev := itemEv(running); ev.Death != nil {
		t.Errorf("a running item's death %+v", ev.Death)
	}
}

// A host-wide loss's decision may act on its host and every item lost
// there still waiting on recovery.
func TestAHostWideLossTargetsItsLostItems(t *testing.T) {
	released := dead(4, "running", control.EndVanished, lostAt)
	released.Revival.Action = "resume"
	v := view(plan("planned"), dead(2, "running", control.EndVanished, lostAt), dead(3, "todo", control.EndEarlyDeath, early), released)
	inc := control.Incident{ID: "i5", IncidentKey: control.IncidentKey{Class: "death", Cause: CauseHostLoss, Host: "devbox"}, State: control.IncidentOpen}
	b := v.Evidence(inc, autoPolicy(), EvidenceInput{})
	if got := refsOf(b.Targets, func(t recovery.Target) string { return t.Ref }); !slices.Equal(got, []string{"host:devbox", "item:t2"}) {
		t.Errorf("targets %v", got)
	}
}

// A resume names a host only after that host's host-wide loss: on any
// other incident the item is resumed, never its host.
func TestOnlyAHostWideLossResumesAHost(t *testing.T) {
	resume := decisionText(map[string]any{"action": "resume", "target": "host:devbox", "evidence": []string{"item:t2"}})
	crash := control.Incident{ID: "i6", IncidentKey: control.IncidentKey{Class: "death", Cause: CauseCrash, Target: "t2", Generation: "a2"}, State: control.IncidentOpen}
	v := view(plan("planned"), dead(2, "running", control.EndVanished, didCrash))
	if _, err := v.CheckDecision(crash, autoPolicy(), v.Evidence(crash, autoPolicy(), EvidenceInput{}), resume); rejection(err) != recovery.WrongTarget {
		t.Errorf("a crash's host resume: %v", err)
	}
	loss := control.Incident{ID: "i7", IncidentKey: control.IncidentKey{Class: "death", Cause: CauseHostLoss, Host: "devbox"}, State: control.IncidentOpen}
	v = view(plan("planned"), dead(2, "running", control.EndVanished, lostAt))
	d, err := v.CheckDecision(loss, autoPolicy(), v.Evidence(loss, autoPolicy(), EvidenceInput{}), resume)
	if err != nil || d.Host != "devbox" || d.Item != "" {
		t.Errorf("a loss's host resume: %+v, %v", d, err)
	}
}

// A host-wide loss's View is one still holding an item lost there, so its
// verification sees what waits in every plan.
func TestAHostWideLossIsVerifiedOnThePlanStillWaiting(t *testing.T) {
	done := view(plan("planned"), with(task(2, "running"), working()))
	waiting := view(plan("planned"), dead(3, "running", control.EndVanished, lostAt))
	waiting.Root.ID = "p9"
	loss := control.Incident{IncidentKey: control.IncidentKey{Class: "death", Cause: CauseHostLoss, Host: "devbox"}}
	if v, ok := RecoveryView([]View{done, waiting}, loss); !ok || v.Root.ID != "p9" {
		t.Errorf("view of plan %s, %v", v.Root.ID, ok)
	}
	if v, ok := RecoveryView([]View{done}, loss); !ok || v.Root.ID != "p1" {
		t.Errorf("with nothing waiting: view of plan %s, %v", v.Root.ID, ok)
	}
	if _, ok := RecoveryView(nil, loss); ok {
		t.Error("a view with no views")
	}
}

// A host-wide loss acts on its host as one: an item's own action is
// rejected, though its lost items stay targets for their evidence, and an
// item running again there is no target.
func TestAHostWideLossActsOnlyOnItsHost(t *testing.T) {
	loss := control.Incident{ID: "i8", IncidentKey: control.IncidentKey{Class: "death", Cause: CauseHostLoss, Host: "devbox"}, State: control.IncidentOpen}
	v := view(plan("planned"), dead(2, "running", control.EndVanished, lostAt), with(task(3, "running"), working()))
	b := v.Evidence(loss, autoPolicy(), EvidenceInput{})
	if got := refsOf(b.Targets, func(t recovery.Target) string { return t.Ref }); !slices.Equal(got, []string{"host:devbox", "item:t2"}) {
		t.Errorf("targets %v", got)
	}
	move := decisionText(map[string]any{"action": "move", "target": "item:t2", "evidence": []string{"item:t2"}})
	if _, err := v.CheckDecision(loss, autoPolicy(), b, move); rejection(err) != recovery.WrongTarget {
		t.Errorf("an item's move in a loss: %v", err)
	}
	wait := decisionText(map[string]any{"action": "wait", "target": "item:t2", "evidence": []string{"item:t2"}})
	if _, err := v.CheckDecision(loss, autoPolicy(), b, wait); err != nil {
		t.Errorf("a wait in a loss: %v", err)
	}
}

// A hold of a death the control server applied settles it; a proposed,
// intended or failed hold, or another action, does not.
func TestAVerifiedHoldSettlesTheDeath(t *testing.T) {
	crash := dead(2, "running", control.EndVanished, didCrash)
	inc := func(action, status string) []control.Incident {
		return []control.Incident{{Actions: []control.RecoveryAction{{Action: action, Target: "t2", Status: status}}}}
	}
	if !Settled(crash, inc("hold", control.ActionVerified)) || !Settled(crash, inc("hold", control.ActionApplied)) {
		t.Error("an applied or verified hold")
	}
	for _, c := range [][2]string{{"hold", control.ActionProposed}, {"hold", control.ActionIntent}, {"hold", control.ActionFailed}, {"resume", control.ActionVerified}} {
		if Settled(crash, inc(c[0], c[1])) {
			t.Errorf("%s %s", c[0], c[1])
		}
	}
	crash.Settled = true
	if obs := (DeathTrigger{}).Observe(view(plan("planned"), crash)); len(obs) != 0 {
		t.Errorf("a settled death is observed: %+v", obs)
	}
	if k := DeathKey("t2", crash.Current); k.Target != "t2" || k.Generation != "a2" || k.Cause != CauseCrash {
		t.Errorf("key %+v", k)
	}
}

// A death after coordination stopped is no death recovery sees, a host
// loss included; one lost at a usage limit is the limit's, never left
// waiting by its loss.
func TestADeathAfterAStopOrAtALimitIsNotRecoverys(t *testing.T) {
	stopped := view(plan("planned"), dead(2, "running", control.EndVanished, lostAt))
	stopped.Root.StoppedAt = t0
	if obs := (DeathTrigger{}).Observe(stopped); len(obs) != 0 {
		t.Errorf("a loss after a stop: %+v", obs)
	}
	limited := dead(2, "running", control.EndVanished, func(at *control.Attempt) { at.HostLost, at.Limited = true, true })
	loss := control.Incident{IncidentKey: control.IncidentKey{Class: "death", Cause: CauseHostLoss, Host: "devbox"}}
	if left := view(plan("planned"), limited).lostOn(loss); len(left) != 0 {
		t.Errorf("a limited loss waits: %v", left)
	}
}

// In advise an applied restart or move still releases, but never pins.
func TestAdviseNeverPinsAnAppliedRelease(t *testing.T) {
	crash := dead(2, "running", control.EndVanished, didCrash)
	inc := control.Incident{IncidentKey: control.IncidentKey{Class: "death", Cause: CauseCrash, Target: "t2", Generation: "a2"},
		Actions: []control.RecoveryAction{{Key: "k", Action: "move", Target: "t2", Status: control.ActionApplied}}}
	if got := Revival(crash, []control.Incident{inc}, true); got.Key != "k" || got.Status != control.ActionProposed {
		t.Errorf("advise: %+v", got)
	}
	if got := Revival(crash, []control.Incident{inc}, false); got.Status != control.ActionApplied {
		t.Errorf("auto: %+v", got)
	}
}
