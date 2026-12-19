package controlrun

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/session"
)

var limitScenarios = []scenario{
	{recovery.Limit, progressing, limitProgressing},
	{recovery.Limit, stalled, limitStalled},
	{recovery.Limit, unsafe, limitUnsafe},
}

var limitLegacy = []legacyScenario{{recovery.Limit, limitLegacyParity}}

// limitScenarioRig is a limit rig, its session limited until reset, with
// every class registered in mode, and the resumes typed into its session
// counted.
type limitScenarioRig struct {
	*recoveryRig
	seat    *diagHost
	resumes int
}

func newLimitScenario(t *testing.T, mode recovery.Mode, reset time.Duration) *limitScenarioRig {
	t.Helper()
	r, seat := limitRig(t, mode, reset)
	everyClass(r.c, mode)
	l := &limitScenarioRig{recoveryRig: r, seat: seat}
	r.c.Resume = func(_ reconcile.Session, logged func(string) error) error {
		l.resumes++
		return logged(ResumeText)
	}
	return l
}

// limitQuestion is the one limit question, failing without one.
func (l *limitScenarioRig) limitQuestion(t *testing.T) control.Update {
	t.Helper()
	qs := hostQuestions(l.c)
	if len(qs) != 1 {
		t.Fatalf("limit questions: %+v", qs)
	}
	return qs[0]
}

// A session limited until a known reset waits for it, then resumes. In
// auto the wait's next check is the authoritative reset, past the normal
// bound, nothing is asked or resumed before it, and the resume at the
// reset is verified once the session works again. Advise recommends the
// wait in the limit's existing question, proposes the resume at the reset,
// and types nothing into the session.
func limitProgressing(t *testing.T, mode recovery.Mode) {
	l := newLimitScenario(t, mode, time.Hour)
	first := l.current(t)
	reset := l.now.Add(time.Hour)
	l.seat.answer = func(b recovery.Bundle) (hostops.Diagnosis, error) {
		if b.Now.Before(reset) {
			return waitForLimitReset(b)
		}
		return decide(recovery.Resume, 15)(b)
	}
	l.pass(t)
	l.pass(t)
	inc := oneOf(t, l.c, recovery.Limit)
	if inc.Rounds[0].Outcome != "wait" || !inc.Rounds[0].NextCheck.Equal(reset) {
		t.Fatalf("the limit's wait: %+v", inc.Rounds)
	}
	l.advance(59 * time.Minute)
	l.pass(t)
	if mode == recovery.Advise {
		if q := l.limitQuestion(t); q.Recommend != "Recovery recommends Wait for the reset." {
			t.Fatalf("the recommendation: %q", q.Recommend)
		}
	} else if qs := hostQuestions(l.c); len(qs) != 0 {
		t.Fatalf("auto asked: %+v", qs)
	}
	if l.resumes != 0 || l.seat.calls() != 1 {
		t.Fatalf("before the reset: %d resumes, %d diagnoses", l.resumes, l.seat.calls())
	}
	l.advance(time.Minute)
	for range 3 {
		l.pass(t)
	}
	inc = oneOf(t, l.c, recovery.Limit)
	persisted(t, inc, mode)
	if mode == recovery.Advise {
		proposed(t, inc, recovery.Resume)
		onlyProposals(t, l.c)
		if l.resumes != 0 || len(l.seat.launches) != 0 || l.current(t).ID != first.ID {
			t.Fatalf("advise acted: %d resumes, %d launches", l.resumes, len(l.seat.launches))
		}
		return
	}
	if l.resumes != 1 || len(l.seat.launches) != 0 || l.current(t).ID != first.ID {
		t.Fatalf("at the reset: %d resumes, %d launches, attempt %+v", l.resumes, len(l.seat.launches), l.current(t))
	}
	l.h.status.Windows[0].State, l.h.status.Windows[0].ResetsAt = session.StateWorking, 0
	l.pass(t)
	if inc = oneOf(t, l.c, recovery.Limit); inc.State != control.IncidentClosed || inc.Actions[0].Action != string(recovery.Resume) ||
		inc.Actions[0].Status != control.ActionVerified {
		t.Fatalf("the resume is not verified: %+v", inc)
	}
}

// A limit whose reset has passed with the session still limited is stuck.
// Auto resumes it once; still limited at the resume's next check, the
// resume fails and the incident escalates once, never resuming again on
// its own. Advise proposes the resume and leaves the limit's normal
// handling as it was.
func limitStalled(t *testing.T, mode recovery.Mode) {
	l := newLimitScenario(t, mode, -time.Minute)
	l.seat.answer = func(b recovery.Bundle) (hostops.Diagnosis, error) {
		if slices.Contains(b.Allowed, recovery.Resume) {
			return decide(recovery.Resume, 10)(b)
		}
		return decide(recovery.Escalate, 10)(b)
	}
	l.pass(t)
	l.pass(t)
	if mode == recovery.Advise {
		l.pass(t)
		inc := oneOf(t, l.c, recovery.Limit)
		proposed(t, inc, recovery.Resume)
		persisted(t, inc, mode)
		onlyProposals(t, l.c)
		if l.resumes != 0 || len(l.seat.launches) != 0 {
			t.Fatalf("advise acted: %d resumes", l.resumes)
		}
		l.limitQuestion(t)
		return
	}
	l.advance(10 * time.Minute)
	for range 6 {
		l.pass(t)
	}
	inc := oneOf(t, l.c, recovery.Limit)
	persisted(t, inc, mode)
	if inc.Escalated.IsZero() || len(inc.Actions) != 1 || inc.Actions[0].Status != control.ActionFailed || l.resumes != 1 {
		t.Fatalf("the stuck limit: %+v, %d resumes", inc, l.resumes)
	}
	if n := l.operatorNotes(t, "Recovery hands its limit incident"); len(n) != 1 {
		t.Fatalf("escalations %q", n)
	}
}

// A named API key the provider rejected is never retried, swapped or
// replaced by another billing source by recovery: with only escalation
// safe, a resume decided is invalid and the incident escalates, the task
// never launched on another host or key. Advise records no action either;
// the limit's normal handling dispatches it again where it was, on its own
// key, as legacy does.
func limitUnsafe(t *testing.T, mode recovery.Mode) {
	r, other := keyedLimitRig(t)
	everyClass(r.c, mode)
	first := r.current(t)
	other.status.APIKeys = []hostops.KeyStatus{{Name: first.APIKeyName, Harness: first.Harness, Ready: true}}
	r.h.answer = decide(recovery.Resume, 10)
	other.answer = r.h.answer
	r.h.status.Windows[0].KeyAuth = session.KeyAuthRejected
	r.pass(t)
	r.pass(t)
	r.h.status.Runs[0].KeyAuth = session.KeyAuthRejected
	r.h.status.Runs[0].Limit = &hostops.RunLimit{ResetsAt: r.now.Add(time.Hour).Unix()}
	r.h.status.Windows, r.h.status.FreeSlots = nil, 2
	r.pass(t)
	r.advance(2 * time.Hour)
	for range 4 {
		r.pass(t)
	}
	inc := oneOf(t, r.c, recovery.Limit)
	persisted(t, inc, mode)
	if len(inc.Actions) != 0 || !strings.Contains(inc.Escalation, "the named key was rejected") || len(other.launches) != 0 {
		t.Fatalf("the rejected key: %+v, %d launches elsewhere", inc, len(other.launches))
	}
	for run, l := range r.h.launches {
		if l.Spawn.APIKeyName != first.APIKeyName {
			t.Fatalf("%s launched on key %q, not %q", run, l.Spawn.APIKeyName, first.APIKeyName)
		}
	}
	if n := r.operatorNotes(t, "Recovery hands its limit incident"); len(n) != 1 {
		t.Fatalf("escalations %q", n)
	}
	if mode == recovery.Advise {
		onlyProposals(t, r.c)
		return
	}
	if at := r.current(t); at.ID != first.ID || !at.APIKeyRejected || len(r.h.launches) != 1 {
		t.Fatalf("auto retried the rejected key: %+v, %d launches", at, len(r.h.launches))
	}
}

// In legacy a limit keeps today's question and resume delay, with every
// class registered: no resume at the reset, one after its delay, no
// incident and no diagnosis.
func limitLegacyParity(t *testing.T) {
	l := newLimitScenario(t, recovery.Legacy, time.Hour)
	l.pass(t)
	if len(hostQuestions(l.c)) != 1 {
		t.Fatal("legacy limit question missing")
	}
	l.advance(time.Hour)
	l.pass(t)
	if l.resumes != 0 {
		t.Fatal("legacy limit resumed at the reset")
	}
	l.advance(reconcile.ResumeDelay)
	l.pass(t)
	if l.resumes != 1 {
		t.Fatalf("legacy limit: %d resumes", l.resumes)
	}
	noIncidents(t, l.c, l.h.calls()+l.seat.calls())
}
