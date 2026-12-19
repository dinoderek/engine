package watch

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/serverops"
)

// fakeRecovery is the recovery's boundary: the policy, the server's
// revision, the unit, the diagnostician and the server's report records.
type fakeRecovery struct {
	t   *testing.T
	pol recovery.Policy
	// polErr fails the policy's read.
	polErr error
	// served is the revision the server reports while it answers.
	served string
	unit   serverops.Unit
	// unitErr fails every read of the unit.
	unitErr error
	// starts counts starts; startErr fails them; onStart runs at each.
	starts   int
	startErr error
	onStart  func()
	// answers are the diagnoses' answers, in turn; past the end, the last.
	answers  []string
	failed   string
	diagErr  error
	requests []hostops.DiagnoseRequest
	// onDiagnose runs at each diagnosis, before it answers.
	onDiagnose func()
	harness    string
	// reports are the reports the server recorded, by outage; reportErr
	// fails each report.
	reports   map[string]control.OutageReport
	sends     int
	reportErr error
}

func newFakeRecovery(t *testing.T, mode recovery.Mode) *fakeRecovery {
	pol := recovery.Effective(recovery.Settings{Mode: mode})
	return &fakeRecovery{t: t, pol: pol, served: pol.Revision, harness: "claude", reports: map[string]control.OutageReport{},
		unit: serverops.Unit{Host: "devbox", Name: "engine-server.service", Active: "failed", Sub: "failed", Result: "exit-code"}}
}

func (f *fakeRecovery) recovery() *Recovery {
	return &Recovery{
		Policy: func() (recovery.Policy, error) { return f.pol, f.polErr },
		Revision: func(ctx context.Context) (string, error) {
			if _, ok := ctx.Deadline(); !ok {
				f.t.Error("the revision read has no deadline")
			}
			return f.served, nil
		},
		Unit: func() (serverops.Unit, error) { return f.unit, f.unitErr },
		Start: func() error {
			f.starts++
			if f.onStart != nil {
				f.onStart()
			}
			if f.startErr == nil {
				f.unit.Active, f.unit.Sub, f.unit.Result = "active", "running", "success"
			}
			return f.startErr
		},
		Diagnose: f.diagnose,
		Harness:  f.harness,
		Report: func(_ context.Context, rep control.OutageReport) error {
			f.sends++
			if f.reportErr != nil {
				return f.reportErr
			}
			if _, ok := f.reports[rep.Outage]; !ok {
				f.reports[rep.Outage] = rep
			}
			return nil
		},
	}
}

func (f *fakeRecovery) diagnose(r hostops.DiagnoseRequest) (hostops.Diagnosis, error) {
	f.requests = append(f.requests, r)
	if f.onDiagnose != nil {
		f.onDiagnose()
	}
	if f.diagErr != nil {
		return hostops.Diagnosis{}, f.diagErr
	}
	if f.failed != "" {
		return hostops.Diagnosis{Harness: r.Harness, Failed: f.failed, Exit: 1}, nil
	}
	answer := f.answers[min(len(f.requests)-1, len(f.answers)-1)]
	cost := 0.02
	return hostops.Diagnosis{Harness: r.Harness, Answer: answer, Usage: &harness.Usage{CostUSD: &cost}}, nil
}

// answer is a diagnostician's answer of action on the server's host,
// checking again in minutes.
func answer(action recovery.Action, minutes int) string {
	data, _ := json.Marshal(map[string]any{"action": action, "target": "host:devbox", "probe": "",
		"evidence": []string{"probe:service-status:host:devbox"}, "reason": "the unit failed with exit-code",
		"success_signal": "the server answers", "next_check_minutes": minutes})
	return string(data)
}

// recoveryRig is a watcher with recovery whose server answered one pass,
// reporting its policy's revision, and is down from the next: the outage
// at outageAt.
func recoveryRig(t *testing.T, mode recovery.Mode) (*rig, *fakeRecovery) {
	r := newRig(t)
	f := newFakeRecovery(t, mode)
	r.w.Recovery = f.recovery()
	r.passesOK(t, 1)
	r.up = false
	return r, f
}

// outageAt is when a recoveryRig's outage begins.
var outageAt = start.Add(Interval)

// passesOK runs n passes, failing on an error.
func (r *rig) passesOK(t *testing.T, n int) {
	t.Helper()
	r.passes(t, n)
}

// sentWith are the messages sent that contain part.
func (r *rig) sentWith(part string) []string {
	var out []string
	for _, m := range r.sent {
		if strings.Contains(m, part) {
			out = append(out, m)
		}
	}
	return out
}

// restart is the watcher restarted: a fresh Watcher on the same state file
// and boundary.
func (r *rig) restart(f *fakeRecovery) {
	w := *r.w
	w.Recovery = f.recovery()
	r.w = &w
}

func (r *rig) state(t *testing.T) State {
	t.Helper()
	st, err := r.w.load()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

var errBoom = errors.New("boom")
