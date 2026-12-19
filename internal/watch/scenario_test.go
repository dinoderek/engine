package watch

import (
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// The server class's cells of the recovery scenario suite: the watcher's
// recovery of a failed control server, in advise and in auto, on
// progressing, stalled and unsafe outages, and in legacy. Auto is the
// shipped default, the policy of a hosts.toml with no [recovery] table.
// Evidence is the fake unit's reading and each diagnosis a canned answer
// through the fake boundary: no model runs.

// serverCase is what the outage in a scenario does.
type serverCase string

// The cases.
const (
	// serverProgressing is a server on its way back by itself.
	serverProgressing serverCase = "progressing"
	// serverStalled is a server that stays down until recovery acts.
	serverStalled serverCase = "stalled"
	// serverUnsafe is an outage recovery must not start the unit for.
	serverUnsafe serverCase = "unsafe"
)

var serverCases = []serverCase{serverProgressing, serverStalled, serverUnsafe}

// serverScenario is one cell: run drives the watcher in mode, advise or
// auto, and asserts its starts, messages and report, or their absence in
// advise.
type serverScenario struct {
	kind serverCase
	run  func(t *testing.T, mode recovery.Mode)
}

var serverScenarios = []serverScenario{
	{serverProgressing, serverProgressingCell},
	{serverStalled, serverStalledCell},
	{serverUnsafe, serverUnsafeCell},
}

func TestServerRecoveryScenarios(t *testing.T) {
	for _, s := range serverScenarios {
		for _, mode := range []recovery.Mode{recovery.Advise, recovery.Auto} {
			t.Run(string(s.kind)+"/"+string(mode), func(t *testing.T) { s.run(t, mode) })
		}
	}
	t.Run("legacy", serverLegacyCell)
}

// The server class has one cell per case, each run in advise and auto.
func TestTheServerScenariosCoverEveryCase(t *testing.T) {
	for _, kind := range serverCases {
		if n := len(slices.DeleteFunc(slices.Clone(serverScenarios), func(s serverScenario) bool { return s.kind != kind })); n != 1 {
			t.Errorf("%s: %d scenarios, want 1", kind, n)
		}
	}
	if len(serverScenarios) != len(serverCases) {
		t.Errorf("%d scenarios, want %d", len(serverScenarios), len(serverCases))
	}
}

// serverPolicy is the Mac's policy in mode: in auto the shipped default;
// else a [recovery] table naming the mode alone.
func serverPolicy(mode recovery.Mode) recovery.Policy {
	if mode == recovery.Auto {
		return recovery.Default()
	}
	return recovery.Effective(recovery.Settings{Mode: mode})
}

// newServerScenario is a watcher with recovery under the policy in mode,
// whose server answered one pass, reporting that policy's revision, and is
// down from the next: the outage at outageAt. The unit has failed.
func newServerScenario(t *testing.T, mode recovery.Mode) (*rig, *fakeRecovery) {
	t.Helper()
	r := newRig(t)
	f := newFakeRecovery(t, mode)
	f.pol = serverPolicy(mode)
	f.served = f.pol.Revision
	r.w.Recovery = f.recovery()
	r.passesOK(t, 1)
	r.up = false
	return r, f
}

// report is the outage's report the server recorded.
func (f *fakeRecovery) report(t *testing.T) control.OutageReport {
	t.Helper()
	rep, ok := f.reports[outageID("devbox", outageAt)]
	if !ok {
		t.Fatalf("no report of the outage: %+v", f.reports)
	}
	return rep
}

// reported fails unless rep records the outage's rounds under the policy
// in mode and its actions in mode: what the operator reads of it.
func reported(t *testing.T, rep control.OutageReport, mode recovery.Mode) {
	t.Helper()
	if rep.Evidence.Summary == "" || len(rep.Rounds) == 0 {
		t.Errorf("no evidence summary or round: %+v", rep)
	}
	for _, rd := range rep.Rounds {
		if rd.Policy != serverPolicy(mode).Revision || rd.Harness != "claude" {
			t.Errorf("round %+v, want policy %s", rd, serverPolicy(mode).Revision)
		}
	}
	for _, a := range rep.Actions {
		if a.Mode != string(mode) || a.Reason == "" {
			t.Errorf("action %+v, want mode %s with a reason", a, mode)
		}
	}
}

// alertsKept fails unless the independent outage alert and its recovery
// message were each sent once.
func alertsKept(t *testing.T, r *rig) {
	t.Helper()
	if len(r.sentWith("Engine server down")) != 1 || len(r.sentWith("answers again")) != 1 {
		t.Errorf("the outage alerts: %q", r.sent)
	}
}

// A unit already starting again, as after a restart or an upgrade's gap, is
// waited out: no start is offered or made, the server returns by itself,
// and the report holds only the waits.
func serverProgressingCell(t *testing.T, mode recovery.Mode) {
	r, f := newServerScenario(t, mode)
	f.unit.Active, f.unit.Sub, f.unit.Result = "activating", "start", "success"
	f.answers = []string{answer(recovery.Wait, 2)}
	r.passesOK(t, 4)
	r.up = true
	r.passesOK(t, 1)
	if f.starts != 0 || len(f.requests) == 0 || strings.Contains(string(f.requests[0].Schema), "start-service") {
		t.Fatalf("starts %d, diagnoses %d", f.starts, len(f.requests))
	}
	alertsKept(t, r)
	rep := f.report(t)
	reported(t, rep, mode)
	if len(rep.Actions) != 0 || rep.Outcome != "the server answers again" || rep.Rounds[0].Outcome != "wait" {
		t.Errorf("report %+v", rep)
	}
}

// A failed unit is started once in auto, through the service control
// path; a watcher restarted before the server answers starts nothing
// again, as its saved state holds the start; the server answering
// verifies it. Advise recommends the start once and makes none.
func serverStalledCell(t *testing.T, mode recovery.Mode) {
	r, f := newServerScenario(t, mode)
	f.answers = []string{answer(recovery.StartService, 5)}
	r.passesOK(t, 2)
	r.restart(f)
	r.passesOK(t, 1)
	r.up = true
	r.passesOK(t, 1)
	alertsKept(t, r)
	rep := f.report(t)
	reported(t, rep, mode)
	if mode == recovery.Advise {
		if f.starts != 0 || len(r.sentWith("recommends a start")) != 1 || len(rep.Actions) != 1 || rep.Actions[0].Status != control.ActionProposed {
			t.Errorf("advise: starts %d, sent %q, report %+v", f.starts, r.sent, rep)
		}
		return
	}
	if f.starts != 1 || len(r.sentWith("Engine server unit started")) != 1 {
		t.Fatalf("starts %d, sent %q", f.starts, r.sent)
	}
	if len(rep.Actions) != 1 || rep.Actions[0].Action != string(recovery.StartService) || rep.Actions[0].Status != control.ActionVerified ||
		rep.Outcome != "the server answers again after recovery started its unit" {
		t.Errorf("report %+v", rep)
	}
}

// Nothing is started for an outage recovery must leave alone, whatever
// the diagnosis answers: engine upgrade's maintenance mark or a stop on
// purpose holds it with no diagnosis; network silence with the unit active
// or unread is never offered the start; and a diagnostician that fails
// escalates once. The independent outage alert is sent each time.
func serverUnsafeCell(t *testing.T, mode recovery.Mode) {
	for _, c := range []struct {
		name string
		set  func(*fakeRecovery)
		// held outages run no diagnosis; escalates is the escalations sent.
		held      bool
		escalates int
	}{
		{"maintenance", func(f *fakeRecovery) { f.unit.Marked, f.unit.Maintenance = true, "2026-11-22T17:00:00Z" }, true, 0},
		{"stopped", func(f *fakeRecovery) { f.unit.Active, f.unit.Sub, f.unit.Result = "inactive", "dead", "success" }, true, 0},
		{"silence", func(f *fakeRecovery) { f.unit.Active, f.unit.Sub, f.unit.Result = "active", "running", "success" }, false, 1},
		{"unread", func(f *fakeRecovery) { f.unitErr = errBoom }, false, 1},
		{"failed agent", func(f *fakeRecovery) { f.failed = "exit status 1" }, false, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, f := newServerScenario(t, mode)
			f.answers = []string{answer(recovery.StartService, 5)}
			c.set(f)
			r.passesOK(t, 6)
			r.up = true
			r.passesOK(t, 1)
			if f.starts != 0 || len(r.sentWith("recovery escalated")) != c.escalates || len(r.sentWith("recommends a start")) != 0 {
				t.Errorf("starts %d, sent %q", f.starts, r.sent)
			}
			if c.held != (len(f.requests) == 0) {
				t.Errorf("held %v, diagnoses %d", c.held, len(f.requests))
			}
			for _, req := range f.requests {
				if strings.Contains(string(req.Schema), "start-service") && c.name != "failed agent" {
					t.Errorf("offered the start: %s", req.Schema)
				}
			}
			alertsKept(t, r)
			if rep := f.report(t); len(rep.Actions) != 0 || (c.escalates > 0) != (rep.Escalation != "") {
				t.Errorf("report %+v", rep)
			}
		})
	}
}

// In legacy a failed unit gets today's handling: the outage alert and its
// recovery message, with no diagnosis, start or report.
func serverLegacyCell(t *testing.T) {
	r, f := newServerScenario(t, recovery.Legacy)
	f.answers = []string{answer(recovery.StartService, 5)}
	r.passesOK(t, 5)
	r.up = true
	r.passesOK(t, 1)
	if len(f.requests) != 0 || f.starts != 0 || len(f.reports) != 0 || len(r.sent) != 2 {
		t.Errorf("diagnoses %d, starts %d, reports %d, sent %q", len(f.requests), f.starts, len(f.reports), r.sent)
	}
	alertsKept(t, r)
}
