package controlrun

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// probeClass is a test-only recovery class, in the session class's place:
// while firing, it sees each task with a session under each of causes, and
// replaces that task's quiet notices. Its applier says, under the action's
// key, that it applied: a durable effect a request key dedupes.
type probeClass struct {
	// class is the class it stands in for, session when empty.
	class  recovery.Class
	firing bool
	// onHost sees one host incident on devbox instead, and plan is where
	// Apply says it acted on a host.
	onHost  bool
	plan    string
	causes  []string
	summary string
	// met is what verification finds; recheck what the class's own recheck
	// refuses with.
	met     bool
	recheck string
	// onRecheck runs in each recheck, as something else happens meanwhile.
	onRecheck func()
	// applyErr fails Apply; crashRecheck and crashApply panic in the
	// recheck or apply call with that number, as a process dying there.
	applyErr     error
	crashRecheck int
	crashApply   int
	// crashEffect panics in that apply call before its effect.
	crashEffect int
	rechecks    int
	applies     []string
	probes      []string
}

func (p *probeClass) Class() recovery.Class {
	if p.class == "" {
		return recovery.Session
	}
	return p.class
}

func (p *probeClass) Observe(v reconcile.View) []reconcile.Observation {
	if !p.firing {
		return nil
	}
	if p.onHost {
		return []reconcile.Observation{{IncidentKey: control.IncidentKey{Cause: "lost", Host: "devbox", Generation: "tmux-1000"},
			Evidence: control.RecoveryEvidence{Summary: p.summaryOr()}}}
	}
	var out []reconcile.Observation
	for _, t := range v.Tasks {
		if t.Session == nil || t.Current.ID == "" {
			continue
		}
		for _, cause := range p.causesOr() {
			out = append(out, reconcile.Observation{IncidentKey: control.IncidentKey{Cause: cause, Target: t.ID, Generation: t.Current.ID},
				Attempt: t.Current.ID, Run: t.Current.RunID, Evidence: control.RecoveryEvidence{Summary: p.summaryOr(), Refs: []string{"session:" + t.ID}}})
		}
	}
	return out
}

func (p *probeClass) causesOr() []string {
	if len(p.causes) == 0 {
		return []string{"quiet"}
	}
	return p.causes
}

func (p *probeClass) summaryOr() string {
	if p.summary == "" {
		return "no activity"
	}
	return p.summary
}

func (p *probeClass) Replaces(o reconcile.Observation, a reconcile.Action) bool {
	return a.Kind == reconcile.Notice && a.Item == o.Target && strings.HasPrefix(a.Key, "quiet/")
}

func (p *probeClass) Verified(reconcile.View, control.Incident, control.RecoveryAction) (bool, string) {
	if p.met {
		return true, "the session worked again"
	}
	return false, "still quiet"
}

func (p *probeClass) Recheck(reconcile.View, reconcile.Decision) string {
	p.rechecks++
	if p.onRecheck != nil {
		p.onRecheck()
	}
	if p.rechecks == p.crashRecheck {
		panic("crash in recheck")
	}
	return p.recheck
}

func (p *probeClass) Apply(c *Coordinator, d reconcile.Decision, key string, _ reconcile.View, _ *hosts.Config) error {
	p.applies = append(p.applies, key)
	if len(p.applies) == p.crashEffect {
		panic("crash before the effect")
	}
	if p.applyErr != nil {
		return p.applyErr
	}
	_, err := c.Service.Execute(coordinatorActor, control.Request{Op: "say", ID: cmp.Or(d.Item, p.plan), Key: key, Body: "recovery applied " + string(d.Action)})
	if len(p.applies) == p.crashApply {
		panic("crash in apply")
	}
	return err
}

func (p *probeClass) Probe(c *Coordinator, _ reconcile.View, d reconcile.Decision) recovery.ProbeResult {
	p.probes = append(p.probes, string(d.Probe))
	return recovery.ProbeResult{Name: d.Probe, Target: d.Target.ID, At: c.now(), OK: true, Untrusted: "fine"}
}

// diagHost is a host whose diagnose op answers with answer, which reads the
// request's evidence bundle. While gate is set, a call waits for it to close.
type diagHost struct {
	*host
	mu       sync.Mutex
	requests []hostops.DiagnoseRequest
	answer   func(b recovery.Bundle) (hostops.Diagnosis, error)
	gate     chan struct{}
	// entered, when set, gets a value as each call is recorded, before
	// the gate: a pass dispatches the call on a goroutine, so a test waits
	// on it (awaitCalls) before counting calls still held at the gate.
	entered chan struct{}
}

func (h *diagHost) Diagnose(r hostops.DiagnoseRequest) (hostops.Diagnosis, error) {
	h.mu.Lock()
	h.requests = append(h.requests, r)
	gate, answer, entered := h.gate, h.answer, h.entered
	h.mu.Unlock()
	if entered != nil {
		entered <- struct{}{}
	}
	if gate != nil {
		<-gate
	}
	var b recovery.Bundle
	if err := json.Unmarshal(r.Evidence, &b); err != nil {
		return hostops.Diagnosis{}, err
	}
	return answer(b)
}

// hold makes the next calls wait at a new gate until it closes, each
// signalling entered as it is recorded. entered holds 16 signals and stays
// set after the gate is dropped: a test making more calls after hold reads
// them with awaitCalls, or a call would block on it.
func (h *diagHost) hold() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.gate, h.entered = make(chan struct{}), make(chan struct{}, 16)
}

// awaitCalls waits until n more calls held by hold are recorded. A call
// that never comes fails the test rather than hanging it.
func (h *diagHost) awaitCalls(t *testing.T, n int) {
	t.Helper()
	for i := range n {
		select {
		case <-h.entered:
		case <-time.After(30 * time.Second):
			t.Fatalf("%d of %d diagnosis calls arrived", i, n)
		}
	}
}

func (h *diagHost) calls() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.requests)
}

// decide answers every diagnosis with action on the bundle's first target,
// next check in minutes, citing the incident.
func decide(action recovery.Action, minutes int) func(recovery.Bundle) (hostops.Diagnosis, error) {
	return func(b recovery.Bundle) (hostops.Diagnosis, error) {
		probe := ""
		if action == recovery.Probe {
			probe = string(b.Probes[0])
		}
		answer, _ := json.Marshal(map[string]any{"action": action, "target": b.Targets[0].Ref, "probe": probe,
			"evidence": []string{b.Incident.Ref}, "reason": "the session is quiet", "success_signal": "it works again",
			"next_check_minutes": minutes})
		cost := 0.01
		return hostops.Diagnosis{Harness: "claude", Answer: string(answer), Usage: &harness.Usage{CostUSD: &cost}}, nil
	}
}

// recoveryRig is a coordinator with a running, claimed task, the probe
// class registered, the recovery policy in mode, a fake clock and a host
// that diagnoses.
type recoveryRig struct {
	c     *Coordinator
	h     *diagHost
	class *probeClass
	task  control.Item
	plan  control.Item
	now   time.Time
	path  string
}

func newRecoveryRig(t *testing.T, mode recovery.Mode) *recoveryRig {
	t.Helper()
	path := t.TempDir() + "/db"
	c, h, _, plan, task := setupAt(t, path)
	for range 3 {
		pass(t, c)
	}
	claim(t, c, task)
	pass(t, c)
	r := &recoveryRig{c: c, h: &diagHost{host: h, answer: decide(recovery.Wait, 5)}, class: &probeClass{}, task: task, plan: plan,
		now: c.Service.Now(), path: path}
	c.Service.Now = func() time.Time { return r.now }
	c.Client = func(hosts.Host) remote.Client { return r.h }
	c.Recovery = []RecoveryClass{r.class}
	r.policy(recovery.Settings{Mode: mode})
	return r
}

// policy sets the policy hosts.toml states.
func (r *recoveryRig) policy(s recovery.Settings) { r.c.Config.Recovery = recovery.Effective(s) }

// pass runs a pass and then waits for the diagnoses it dispatched to reply.
func (r *recoveryRig) pass(t *testing.T) {
	t.Helper()
	pass(t, r.c)
	r.c.state().wg.Wait()
}

// advance moves the clock on by d.
func (r *recoveryRig) advance(d time.Duration) { r.now = r.now.Add(d) }

// incidents are every incident of the task, by ID, open or closed.
func (r *recoveryRig) incidents(t *testing.T) []control.Incident {
	t.Helper()
	var out []control.Incident
	err := read(r.c.Service.Store, func(tx *control.Tx) error {
		out = append(tx.ClosedIncidents(50), tx.OpenIncidents()...)
		slices.SortFunc(out, func(a, b control.Incident) int { return control.Number(a.ID) - control.Number(b.ID) })
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// only is the one incident there is.
func (r *recoveryRig) only(t *testing.T) control.Incident {
	t.Helper()
	all := r.incidents(t)
	if len(all) != 1 {
		t.Fatalf("incidents: %+v", all)
	}
	return all[0]
}

// operatorNotes are the operator notices whose body holds text.
func (r *recoveryRig) operatorNotes(t *testing.T, text string) []string {
	t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, u := range st.Updates {
		if u.Recipient == "operator" && strings.Contains(u.Body, text) {
			out = append(out, u.Body)
		}
	}
	return out
}

// effects are the updates the probe class's applier wrote.
func (r *recoveryRig) effects(t *testing.T) int {
	t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, u := range st.Updates {
		if strings.HasPrefix(u.Body, "recovery applied") {
			n++
		}
	}
	return n
}

// quiet makes the task's session quiet since now: working with no activity.
func (r *recoveryRig) quiet() {
	w := &r.h.status.Windows[0]
	w.State, w.LastActivity, w.Screen = session.StateWorking, r.now.Unix(), "last screen"
}

// outcomes are the incident's rounds' outcomes.
func outcomes(inc control.Incident) []string {
	out := make([]string, len(inc.Rounds))
	for i, rd := range inc.Rounds {
		out[i] = rd.Outcome
	}
	return out
}
