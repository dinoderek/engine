package controlrun

import (
	"cmp"
	"slices"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// The recovery scenario suite proves the recovery matrix end to end: each
// class the coordinator recovers, in advise and in auto, on progressing,
// stalled and unsafe work, and in legacy. Every scenario registers every
// class, as serve does, and auto is the shipped default: the policy of a
// hosts.toml with no [recovery] table. Evidence is the fixture hosts'
// readings and each diagnosis a canned answer through the fake host: no
// model runs. The watcher's server class has its own suite
// (internal/watch).

// scenarioCase is what the work in a scenario does.
type scenarioCase string

// The cases.
const (
	// progressing work advances past its clock and keeps its place.
	progressing scenarioCase = "progressing"
	// stalled work makes no progress until recovery acts.
	stalled scenarioCase = "stalled"
	// unsafe work offers an action recovery must not take.
	unsafe scenarioCase = "unsafe"
)

var scenarioCases = []scenarioCase{progressing, stalled, unsafe}

// scenario is one cell of the matrix: run drives its class's rig in mode,
// advise or auto, and asserts the persisted records and side effects, or
// their absence in advise.
type scenario struct {
	class recovery.Class
	kind  scenarioCase
	run   func(t *testing.T, mode recovery.Mode)
}

// legacyScenario proves a class in legacy keeps today's handling: no
// incident and no diagnosis.
type legacyScenario struct {
	class recovery.Class
	run   func(t *testing.T)
}

// scenarios and legacyScenarios are every class's cells.
var (
	scenarios       = slices.Concat(mergeScenarios, sessionScenarios, deathScenarios, dispatchScenarios, limitScenarios, hostScenarios, cleanupScenarios)
	legacyScenarios = slices.Concat(mergeLegacy, sessionLegacy, deathLegacy, dispatchLegacy, limitLegacy, hostLegacy, cleanupLegacy)
)

func TestRecoveryScenarios(t *testing.T) {
	for _, s := range scenarios {
		for _, mode := range []recovery.Mode{recovery.Advise, recovery.Auto} {
			t.Run(string(s.class)+"/"+string(s.kind)+"/"+string(mode), func(t *testing.T) { s.run(t, mode) })
		}
	}
	for _, s := range legacyScenarios {
		t.Run(string(s.class)+"/legacy", s.run)
	}
}

// The suite has one cell per class the coordinator recovers and case, each
// run in advise and auto, and one legacy cell per class.
func TestTheScenarioSuiteCoversTheMatrix(t *testing.T) {
	for _, rc := range RecoveryClasses() {
		class := rc.Class()
		for _, kind := range scenarioCases {
			if n := len(slices.DeleteFunc(slices.Clone(scenarios), func(s scenario) bool { return s.class != class || s.kind != kind })); n != 1 {
				t.Errorf("%s/%s: %d scenarios, want 1", class, kind, n)
			}
		}
		if !slices.ContainsFunc(legacyScenarios, func(s legacyScenario) bool { return s.class == class }) {
			t.Errorf("%s: no legacy scenario", class)
		}
	}
	if n, want := len(scenarios), len(RecoveryClasses())*len(scenarioCases); n != want {
		t.Errorf("%d scenarios, want %d", n, want)
	}
}

// everyClass registers every class the coordinator recovers, as serve
// does, under the policy in mode (policyIn), and keeps c as the scenario's
// coordinator (ranOn).
func everyClass(c *Coordinator, mode recovery.Mode) {
	ranOn = c
	c.Recovery = RecoveryClasses()
	c.Config.Recovery = policyIn(mode)
}

// ranOn is the coordinator of the scenario that ran last.
var ranOn *Coordinator

// policyIn is the policy in mode: in auto the shipped default, a hosts.toml
// with no [recovery] table; else a [recovery] table naming the mode alone.
func policyIn(mode recovery.Mode) recovery.Policy {
	if mode == recovery.Auto {
		return recovery.Default()
	}
	return recovery.Effective(recovery.Settings{Mode: mode})
}

// incidentsOf are every incident of class, open or closed, oldest first.
func incidentsOf(t *testing.T, c *Coordinator, class recovery.Class) []control.Incident {
	t.Helper()
	var out []control.Incident
	err := read(c.Service.Store, func(tx *control.Tx) error {
		for _, inc := range append(tx.ClosedIncidents(50), tx.OpenIncidents()...) {
			if inc.Class == string(class) {
				out = append(out, inc)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(out, func(a, b control.Incident) int { return control.Number(a.ID) - control.Number(b.ID) })
	return out
}

// oneOf is the one incident of class there is.
func oneOf(t *testing.T, c *Coordinator, class recovery.Class) control.Incident {
	t.Helper()
	all := incidentsOf(t, c, class)
	if len(all) != 1 {
		t.Fatalf("%s incidents: %+v", class, all)
	}
	return all[0]
}

// noIncidents fails if any incident of any class opened, or any diagnosis
// was dispatched: legacy's parity.
func noIncidents(t *testing.T, c *Coordinator, diagnoses int) {
	t.Helper()
	for _, rc := range RecoveryClasses() {
		if got := incidentsOf(t, c, rc.Class()); len(got) != 0 {
			t.Errorf("legacy opened %s incidents: %+v", rc.Class(), got)
		}
	}
	if diagnoses != 0 {
		t.Errorf("legacy dispatched %d diagnoses", diagnoses)
	}
}

// onlyProposals fails unless every action recorded, of any class, is a
// proposal and no budget counts an intervention: what advise may leave.
func onlyProposals(t *testing.T, c *Coordinator) {
	t.Helper()
	for _, rc := range RecoveryClasses() {
		for _, inc := range incidentsOf(t, c, rc.Class()) {
			for _, a := range inc.Actions {
				if a.Status != control.ActionProposed {
					t.Errorf("advise recorded %s %s as %s on %s", inc.Class, a.Action, a.Status, inc.ID)
				}
			}
			var b control.RecoveryBudget
			if err := read(c.Service.Store, func(tx *control.Tx) error {
				b = tx.RecoveryBudget(inc.Class, cmp.Or(inc.Target, inc.Host))
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if b.Interventions != 0 {
				t.Errorf("advise counted %d interventions on %s", b.Interventions, inc.ID)
			}
		}
	}
}

// persisted fails unless inc recorded what the operator reads of it: its
// evidence summary, each round under the policy in mode, and each action
// with its reason, in mode.
func persisted(t *testing.T, inc control.Incident, mode recovery.Mode) {
	t.Helper()
	if inc.Evidence.Summary == "" || len(inc.Rounds) == 0 {
		t.Errorf("%s: no evidence summary or round: %+v", inc.ID, inc)
	}
	for _, rd := range inc.Rounds {
		if rd.Policy != policyIn(mode).Revision {
			t.Errorf("%s: round under policy %q, want %q", inc.ID, rd.Policy, policyIn(mode).Revision)
		}
	}
	for _, a := range inc.Actions {
		if a.Reason == "" || a.Mode != string(mode) {
			t.Errorf("%s: action %s with reason %q in mode %q", inc.ID, a.Action, a.Reason, a.Mode)
		}
	}
}

// proposed fails unless inc recorded action as a proposal.
func proposed(t *testing.T, inc control.Incident, action recovery.Action) {
	t.Helper()
	if !slices.ContainsFunc(inc.Actions, func(a control.RecoveryAction) bool {
		return a.Action == string(action) && a.Status == control.ActionProposed
	}) {
		t.Errorf("%s did not propose %s: %+v", inc.ID, action, inc.Actions)
	}
}

// unchanged fails unless each item kept, since before, its version, state
// and attempt.
func unchanged(t *testing.T, c *Coordinator, before snapshot, ids ...string) {
	t.Helper()
	after, err := snapshotOf(c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range ids {
		a, b := after.Items[id], before.Items[id]
		if a.Version != b.Version || a.State != b.State || a.Attempt != b.Attempt {
			t.Errorf("%s changed: %s v%d %s → %s v%d %s", id, b.State, b.Version, b.Attempt, a.State, a.Version, a.Attempt)
		}
	}
}
