package watch

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/serverops"
)

// round runs one diagnosis round on this host and acts on its decision.
// The round is saved before the diagnostician runs, so a restart of the
// watcher finds it and escalates instead of running it twice. A diagnosis
// that cannot run, fails or gives no valid decision escalates.
func (s *step) round(unit serverops.Unit, uerr error) error {
	b := s.bundle(unit, uerr)
	key := fmt.Sprintf("r%d", len(s.o.Rounds)+1)
	s.o.Rounds = append(s.o.Rounds, control.RecoveryRound{Key: key, Harness: s.w.Recovery.Harness, Policy: s.pol.Revision,
		Prompt: recovery.PromptVersion, Started: s.now})
	if s.w.Recovery.Harness == "" {
		s.o.endRound(s.now, "unavailable: this host runs no harness", nil, time.Time{})
		s.escalate("no diagnosis could run: this host runs no harness")
		return nil
	}
	if err := s.w.save(*s.st); err != nil {
		return err
	}
	evidence, _ := json.Marshal(b) // a bundle is plain data, which always encodes
	reply, err := s.w.Recovery.Diagnose(hostops.DiagnoseRequest{Harness: s.w.Recovery.Harness, Prompt: recovery.Prompt(b),
		Schema: json.RawMessage(recovery.Schema(b)), Evidence: evidence, TimeoutSeconds: s.pol.Limit(recovery.DiagnosisSeconds)})
	s.now = s.w.Now()
	cost := costOf(reply)
	switch {
	case err != nil:
		s.o.endRound(s.now, "unavailable: "+err.Error(), cost, time.Time{})
		s.escalate("its diagnosis could not run: " + err.Error())
		return nil
	case reply.Failed != "":
		outcome := "unavailable: "
		if reply.TimedOut {
			outcome = "timeout: "
		}
		s.o.endRound(s.now, outcome+reply.Failed, cost, time.Time{})
		s.escalate("its diagnosis failed: " + reply.Failed)
		return nil
	}
	return s.decided(b, reply.Answer, cost)
}

// decided acts on a diagnosis's answer, checked against the bundle and the
// policy as it stands now, so a policy narrowed meanwhile refuses it.
func (s *step) decided(b recovery.Bundle, text string, cost *float64) error {
	s.pol = s.w.policy()
	a, err := recovery.ParseAnswer(text)
	if err == nil {
		err = b.Check(a, s.pol)
	}
	if err != nil {
		s.o.endRound(s.now, "invalid: "+err.Error(), cost, time.Time{})
		s.escalate("its diagnosis gave no valid decision: " + err.Error())
		return nil
	}
	next := s.now.Add(time.Duration(a.NextCheck) * time.Minute)
	act := control.RecoveryAction{Key: string(a.Action) + "/" + s.o.running().Key, Round: s.o.running().Key, Action: string(a.Action),
		Target: a.Target, Reason: clip(a.Reason), Evidence: a.Evidence, Success: clip(a.Success), NextCheck: next,
		Mode: string(recovery.Narrower(b.Mode, s.pol.Class(recovery.Server).Mode))}
	switch {
	case a.Action == recovery.Escalate:
		s.o.endRound(s.now, "escalate", cost, time.Time{})
		s.escalate("its diagnosis chose to escalate: " + a.Reason)
	case a.Action == recovery.Wait || a.Action == recovery.Probe:
		// A probe reruns the service-status read, which every round does.
		s.o.endRound(s.now, string(a.Action), cost, next)
		s.o.Next = next
	case act.Mode == string(recovery.Advise):
		act.Status, act.Recorded = control.ActionProposed, s.now
		s.o.Actions = append(s.o.Actions, act)
		s.o.endRound(s.now, "advise: "+string(a.Action), cost, next)
		s.o.Next = next
		s.st.Notices = append(s.st.Notices, AdviseMessage(s.o.Host, act.Reason))
	default:
		return s.startService(act, cost)
	}
	return nil
}

// costOf is a diagnosis's cost in dollars, nil when unknown.
func costOf(reply hostops.Diagnosis) *float64 {
	if reply.Usage == nil {
		return nil
	}
	return reply.Usage.CostUSD
}

// bundle is the evidence a round reads: the outage, what recovery tried,
// its budget, and the read of the server's unit. It allows start-service
// only on positive evidence of a failed unit, with an intervention left,
// and, in auto mode, a fresh policy: this host's revision is the one the
// server last held.
func (s *step) bundle(unit serverops.Unit, uerr error) recovery.Bundle {
	target := recovery.NewTarget(recovery.HostTarget, s.o.Host)
	ref := probeRef(s.o.Host)
	mode := s.pol.Class(recovery.Server).Mode
	interventions := 0
	if s.o.startAction() != nil {
		interventions = 1
	}
	start := uerr == nil && unit.Failed() && !unit.Marked && interventions == 0 &&
		s.pol.Limit(recovery.MaxInterventions) > 0 && (mode == recovery.Advise || s.st.Policy == s.pol.Revision)
	var allowed []recovery.Action
	for _, a := range s.pol.Class(recovery.Server).Actions {
		if a != recovery.StartService || start {
			allowed = append(allowed, a)
		}
	}
	b := recovery.Bundle{Prompt: recovery.PromptVersion, Now: s.now, Class: recovery.Server, Mode: mode, Allowed: allowed,
		Targets: []recovery.Target{target}, Probes: recovery.Probes(recovery.Server), MaxWaitMinutes: s.pol.Limit(recovery.MaxWaitMinutes),
		Incident: recovery.IncidentEv{Ref: "incident:" + s.o.ID, ID: s.o.ID, Cause: control.OutageCause, Host: s.o.Host,
			Generation: s.o.ID, State: control.IncidentDiagnosing, Opened: s.o.Since, Seen: s.o.Last, Observations: s.o.Failures,
			Summary: s.o.Unit, Refs: []string{ref}, Rounds: outcomes(s.o.Rounds), Actions: actionEvs(s.o.Actions)},
		Budget: &recovery.BudgetEv{Rounds: len(s.o.Rounds), MaxDiagnoses: s.pol.Limit(recovery.MaxDiagnoses),
			Interventions: interventions, MaxInterventions: min(1, s.pol.Limit(recovery.MaxInterventions))},
		Hosts:   []recovery.HostEv{{Ref: target.Ref, Name: s.o.Host, Reachable: uerr == nil, Untrusted: errText(uerr)}},
		Results: []recovery.ProbeResult{{Ref: ref, Name: recovery.ServiceStatus, Target: target.Ref, At: s.now, OK: uerr == nil, Untrusted: s.o.Unit}},
	}
	return b.Bounded()
}

func outcomes(rounds []control.RecoveryRound) []string {
	var out []string
	for _, rd := range rounds {
		out = append(out, rd.Outcome)
	}
	return slices.DeleteFunc(out, func(o string) bool { return o == "" })
}

func actionEvs(actions []control.RecoveryAction) []recovery.ActionEv {
	var out []recovery.ActionEv
	for _, a := range actions {
		out = append(out, recovery.ActionEv{Action: a.Action, Target: a.Target, Status: a.Status, At: a.Recorded, Result: a.Result})
	}
	return out
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
