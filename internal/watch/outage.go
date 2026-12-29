package watch

import (
	"context"
	"errors"
	"fmt"
	"html"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// maxReports bounds the ended outages kept for their report: past it the
// oldest is dropped.
const maxReports = 10

// Outage is one outage's recovery, as the watcher keeps it while the
// server is down and until its report is recorded: one incident of class
// server, with its rounds and actions in the server's own records' shape.
type Outage struct {
	// ID is the outage's identity: the server's host and the outage's
	// first failure. It keys the incident the server records.
	ID       string    `json:"id"`
	Host     string    `json:"host"`
	Since    time.Time `json:"since"`
	Last     time.Time `json:"last,omitzero"`
	Failures int       `json:"failures"`
	Ended    time.Time `json:"ended,omitzero"`
	// Unit is the last read of the server's unit, or why it failed.
	Unit string `json:"unit,omitempty"`
	// Held says why no round may start now: a maintenance mark, a unit
	// stopped on purpose, or a legacy policy.
	Held       string                   `json:"held,omitempty"`
	Rounds     []control.RecoveryRound  `json:"rounds,omitempty"`
	Actions    []control.RecoveryAction `json:"actions,omitempty"`
	Next       time.Time                `json:"next_check,omitzero"`
	Escalated  time.Time                `json:"escalated,omitzero"`
	Escalation string                   `json:"escalation,omitempty"`
	Outcome    string                   `json:"outcome,omitempty"`
}

// outageID is the identity of host's outage that began at since.
func outageID(host string, since time.Time) string {
	return host + "@" + since.UTC().Format(time.RFC3339)
}

// startAction is the outage's latest start-service action recorded in
// auto mode, or nil. Only one is not superseded: a start the maintenance
// mark refused never ran.
func (o *Outage) startAction() *control.RecoveryAction {
	for i := len(o.Actions) - 1; i >= 0; i-- {
		if a := &o.Actions[i]; a.Action == string(recovery.StartService) && a.Mode == string(recovery.Auto) {
			return a
		}
	}
	return nil
}

// started reports whether the outage made its one start: one not
// superseded.
func (o *Outage) started() bool {
	a := o.startAction()
	return a != nil && a.Status != control.ActionSuperseded
}

// running is the outage's round that has not ended, or nil.
func (o *Outage) running() *control.RecoveryRound {
	if n := len(o.Rounds); n > 0 && o.Rounds[n-1].Ended.IsZero() {
		return &o.Rounds[n-1]
	}
	return nil
}

// endRound ends the running round with its outcome and next check.
func (o *Outage) endRound(now time.Time, outcome string, cost *float64, next time.Time) {
	if rd := o.running(); rd != nil {
		rd.Ended, rd.Millis, rd.Cost = now, now.Sub(rd.Started).Milliseconds(), cost
		rd.Outcome, rd.NextCheck = clip(outcome), next
	}
}

// end settles the outage as the server answering again at now: a start
// applied is verified, one never confirmed applied is superseded, and a
// round left running ends.
func (o *Outage) end(now time.Time) {
	o.Ended = now
	o.endRound(now, "superseded: the server answers again", nil, time.Time{})
	if a := o.startAction(); a != nil {
		switch a.Status {
		case control.ActionApplied:
			a.Status, a.Settled, a.Result = control.ActionVerified, now, "the server answers again"
		case control.ActionIntent:
			a.Status, a.Settled, a.Result = control.ActionSuperseded, now, "the server answered before the start was confirmed"
		}
	}
	o.Outcome = "the server answers again"
	if a := o.startAction(); a != nil && a.Status == control.ActionVerified {
		o.Outcome += " after recovery started its unit"
	}
}

// report is the outage as the server records it.
func (o Outage) report() control.OutageReport {
	last := o.Last
	if last.Before(o.Since) {
		last = o.Since
	}
	ended := o.Ended
	if ended.Before(last) {
		ended = last
	}
	return control.OutageReport{Host: o.Host, Outage: o.ID, Since: o.Since, Last: last, Ended: ended, Failures: max(o.Failures, 1),
		Evidence: control.RecoveryEvidence{Summary: recovery.Clip(o.Unit, 2000), Refs: []string{probeRef(o.Host)}},
		Rounds:   o.Rounds, Actions: o.Actions, Escalated: o.Escalated, Escalation: o.Escalation, Outcome: o.Outcome}
}

// probeRef is the reference of the service-status probe of host.
func probeRef(host string) string {
	return recovery.ProbeRef(recovery.ServiceStatus, recovery.NewTarget(recovery.HostTarget, host).Ref)
}

// clip cuts text to what an incident records.
func clip(text string) string { return recovery.Clip(text, recovery.MaxAnswerText) }

// sendReports records each ended outage on the server, oldest first. One
// the server refuses is dropped, as resending cannot change its answer; the
// first that cannot be sent waits for the next pass with the rest.
func (w *Watcher) sendReports(ctx context.Context, st *State) error {
	for len(st.Reports) > 0 {
		o := st.Reports[0]
		err := w.Recovery.Report(ctx, o.report())
		var refused *control.Problem
		switch {
		case errors.As(err, &refused) && refused.Status < 500:
			w.logf("engine watch: the server refused the report of outage %s: %v", o.ID, err)
		case err != nil:
			return fmt.Errorf("report outage %s: %w", o.ID, err)
		}
		st.Reports = st.Reports[1:]
	}
	st.Reports = nil
	return nil
}

// sendNotices sends the recovery messages not yet sent, in order; one that
// fails waits for the next pass with the rest.
func (w *Watcher) sendNotices(ctx context.Context, st *State) error {
	for len(st.Notices) > 0 {
		if err := w.Send(ctx, st.Notices[0], false); err != nil {
			return fmt.Errorf("send the recovery message: %w", err)
		}
		st.Notices = st.Notices[1:]
	}
	st.Notices = nil
	return nil
}

// tellRoutine queues what recovery did or recommends, which the down message
// and an escalation leave nothing to add to: only with every message on.
func (st *State) tellRoutine(text string) {
	if st.Routine {
		st.Notices = append(st.Notices, text)
	}
}

func (w *Watcher) logf(format string, args ...any) {
	if w.Logf != nil {
		w.Logf(format, args...)
	}
}

// StartedMessage tells the operator recovery started the server's unit, in
// Telegram HTML.
func StartedMessage(host, unit, reason string) string {
	return fmt.Sprintf("🔧 <b>Engine server unit started</b> · %s\nRecovery started %s, which had failed: %s",
		html.EscapeString(host), html.EscapeString(unit), html.EscapeString(reason))
}

// AdviseMessage is recovery's recommendation, in advise mode, to start the
// server's failed unit, in Telegram HTML.
func AdviseMessage(host, reason string) string {
	return fmt.Sprintf("💡 <b>Engine server recovery recommends a start</b> · %s\n%s\nRestart it: <code>engine server restart</code>",
		html.EscapeString(host), html.EscapeString(reason))
}

// EscalationMessage hands the outage to the operator, in Telegram HTML.
func EscalationMessage(host, why string) string {
	return fmt.Sprintf("⚠️ <b>Engine server recovery escalated</b> · %s\n%s\nDiagnose it: <code>engine server status</code>",
		html.EscapeString(host), html.EscapeString(why))
}
