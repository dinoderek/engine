package watch

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/serverops"
)

// Recovery is the server class of recovery, run by the watcher while the
// server cannot: during a confirmed outage it reads the server's unit over
// its own SSH channel, diagnoses on this host, and starts a failed unit at
// most once per outage. Tests replace each part.
type Recovery struct {
	// Policy is the recovery policy this host's hosts.toml states.
	Policy func() (recovery.Policy, error)
	// Revision reads the revision of the policy the server holds, "" when
	// it holds no valid one.
	Revision func(context.Context) (string, error)
	// Unit reads the server's unit and maintenance mark; Start starts it,
	// as engine upgrade does.
	Unit  func() (serverops.Unit, error)
	Start func() error
	// Diagnose runs one diagnosis on this host with Harness, which is ""
	// when this host runs none.
	Diagnose func(hostops.DiagnoseRequest) (hostops.Diagnosis, error)
	Harness  string
	// Report records an ended outage on the server.
	Report func(context.Context, control.OutageReport) error
	// failing is the policy's last error, logged once.
	failing string
}

// step is one pass's recovery of an outage.
type step struct {
	w   *Watcher
	st  *State
	o   *Outage
	pol recovery.Policy
	now time.Time
}

// recover runs the pass's recovery. While the server answers it settles
// the outage's start, keeps the server's policy revision and reports ended
// outages; once an outage is confirmed it recovers it. Then it sends the
// recovery messages.
func (w *Watcher) recover(ctx context.Context, st *State, up bool) error {
	var err error
	switch {
	case up:
		err = w.recoverUp(ctx, st)
	case st.Failures >= Strikes:
		err = w.recoverDown(st)
	}
	return errors.Join(err, w.sendNotices(ctx, st))
}

// recoverUp settles a start once the server answers, keeps the revision of
// the server's policy, read on every answer while this host's policy is not
// legacy and forgotten while it is, and reports the ended outages. A read
// that fails keeps the revision of the last answer.
func (w *Watcher) recoverUp(ctx context.Context, st *State) error {
	if o := st.Outage; o != nil {
		if a := o.startAction(); a != nil && a.Status == control.ActionApplied {
			now := w.Now()
			a.Status, a.Settled, a.Result = control.ActionVerified, now, "the server answers again"
		}
	}
	var errs []error
	if pol := w.policy(); pol.Class(recovery.Server).Mode == recovery.Legacy {
		st.Policy = ""
	} else {
		rctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
		rev, err := w.Recovery.Revision(rctx)
		cancel()
		if err != nil {
			errs = append(errs, fmt.Errorf("read the server's recovery policy: %w", err))
		} else {
			st.Policy = rev
		}
	}
	rctx, cancel := context.WithTimeout(ctx, ProbeTimeout)
	defer cancel()
	return errors.Join(append(errs, w.sendReports(rctx, st))...)
}

// policy is this host's recovery policy; one that does not load is legacy,
// so recovery takes no action on it. Each distinct error is logged once.
func (w *Watcher) policy() recovery.Policy {
	pol, err := w.Recovery.Policy()
	if err != nil {
		if err.Error() != w.Recovery.failing {
			w.logf("engine watch: the recovery policy does not load, so recovery takes no action: %v", err)
		}
		w.Recovery.failing = err.Error()
		return recovery.Off()
	}
	w.Recovery.failing = ""
	return pol
}

// recoverDown recovers a confirmed outage. A legacy policy opens none. A
// start already made is reconciled before anything else; an escalated
// outage is only watched; otherwise, at its next check, the unit is read,
// and a round runs unless a maintenance mark or a stop on purpose holds
// it, or its diagnoses are spent.
func (w *Watcher) recoverDown(st *State) error {
	s := &step{w: w, st: st, pol: w.policy(), now: w.Now()}
	mode := s.pol.Class(recovery.Server).Mode
	if st.Outage == nil && mode == recovery.Legacy {
		return nil
	}
	if st.Outage == nil {
		st.Outage = &Outage{ID: outageID(w.Host, st.Since), Host: w.Host, Since: st.Since}
	}
	s.o = st.Outage
	s.o.Last, s.o.Failures = st.Last, st.Failures
	if rd := s.o.running(); rd != nil {
		s.o.endRound(s.now, "unavailable: the watcher restarted while it ran", nil, time.Time{})
		s.escalate("its diagnosis was lost when the watcher restarted")
	}
	switch a := s.o.startAction(); {
	case a != nil && (a.Status == control.ActionIntent || a.Status == control.ActionApplied):
		s.reconcileStart(a)
		return nil
	case mode == recovery.Legacy:
		s.o.Held = "the recovery policy is legacy"
		return nil
	case !s.o.Escalated.IsZero() || s.now.Before(s.o.Next):
		return nil
	}
	unit, uerr := w.Recovery.Unit()
	s.o.Unit = unitText(unit, uerr)
	switch {
	case uerr == nil && unit.Marked:
		s.o.Held = "engine upgrade's maintenance mark, set " + unit.Maintenance
		return nil
	case uerr == nil && unit.Stopped():
		s.o.Held = "the unit was stopped on purpose"
		return nil
	}
	s.o.Held = ""
	if n := s.pol.Limit(recovery.MaxDiagnoses); len(s.o.Rounds) >= n {
		s.escalate(fmt.Sprintf("its %d diagnoses are spent", n))
		return nil
	}
	return s.round(unit, uerr)
}

// unitText is a read of the unit, or why it failed.
func unitText(u serverops.Unit, err error) string {
	if err != nil {
		return "the unit could not be read: " + err.Error()
	}
	return u.String()
}

// escalate hands the outage to the operator, once: recovery then only
// watches it.
func (s *step) escalate(why string) {
	if !s.o.Escalated.IsZero() {
		return
	}
	s.o.Escalated, s.o.Escalation = s.now, clip(why)
	s.st.Notices = append(s.st.Notices, EscalationMessage(s.o.Host, "Recovery escalated: "+why))
}

// reconcileStart settles a start made earlier in the outage before
// anything else: never a second start. One recorded but not known to have
// run is applied if the unit now runs, and failed otherwise; one applied
// fails once its next check passes with the server still not answering.
func (s *step) reconcileStart(a *control.RecoveryAction) {
	if a.Status == control.ActionIntent {
		unit, err := s.w.Recovery.Unit()
		s.o.Unit = unitText(unit, err)
		if err != nil || unit.Failed() || unit.Stopped() {
			a.Status, a.Settled, a.Result = control.ActionFailed, s.now, clip("the start may not have run: "+s.o.Unit)
			s.escalate("its start of the server's unit may not have run: " + s.o.Unit)
			return
		}
		a.Status, a.Applied, a.Result = control.ActionApplied, s.now, clip(s.o.Unit)
		return
	}
	if s.now.Before(a.NextCheck) {
		return
	}
	a.Status, a.Settled = control.ActionFailed, s.now
	a.Result = "started at " + stamp(a.Applied) + ", but the server still does not answer"
	s.escalate("it started the server's unit at " + stamp(a.Applied) + ", but the server still does not answer")
}

// startService applies a start-service decision in auto mode after
// rechecking what it rests on: the policy, still auto, allowing the start
// and fresh, and the unit, still failed with no maintenance mark. A failed
// recheck supersedes the decision until its next check. The intent is saved
// before the start runs, so a restart of the watcher never starts twice.
func (s *step) startService(a control.RecoveryAction, cost *float64) error {
	pol := s.w.policy()
	unit, err := s.w.Recovery.Unit()
	if why := startRecheck(pol, s.st.Policy, unit, err); why != "" {
		s.o.endRound(s.now, clip("superseded: "+why), cost, a.NextCheck)
		s.o.Next = a.NextCheck
		return nil
	}
	a.Status, a.Recorded = control.ActionIntent, s.now
	s.o.Actions = append(s.o.Actions, a)
	s.o.endRound(s.now, "start-service", cost, a.NextCheck)
	if err := s.w.save(*s.st); err != nil {
		return err
	}
	rec := &s.o.Actions[len(s.o.Actions)-1]
	err = s.w.Recovery.Start()
	if errors.Is(err, serverops.ErrMarked) {
		rec.Status, rec.Settled, rec.Result = control.ActionSuperseded, s.w.Now(), "a maintenance mark was set"
		s.o.Held = "engine upgrade's maintenance mark"
		return nil
	}
	if err != nil {
		rec.Status, rec.Settled, rec.Result = control.ActionFailed, s.w.Now(), clip(err.Error())
		s.escalate("its start of the server's unit failed: " + err.Error())
		return nil
	}
	rec.Status, rec.Applied = control.ActionApplied, s.w.Now()
	s.st.Notices = append(s.st.Notices, StartedMessage(s.o.Host, unit.Name, a.Reason))
	return nil
}

// startRecheck is why a start may not be applied now, or "".
func startRecheck(pol recovery.Policy, served string, unit serverops.Unit, err error) string {
	switch {
	case pol.Class(recovery.Server).Mode != recovery.Auto || !pol.Allows(recovery.Server, recovery.StartService):
		return "the policy no longer lets recovery start the server"
	case pol.Limit(recovery.MaxInterventions) < 1:
		return "the policy allows no intervention"
	case served == "" || served != pol.Revision:
		return "this host's policy is not the one the server last held"
	case err != nil:
		return "the unit could not be read again: " + err.Error()
	case unit.Marked:
		return "a maintenance mark was set"
	case !unit.Failed():
		return "the unit is no longer failed: " + unit.String()
	}
	return ""
}
