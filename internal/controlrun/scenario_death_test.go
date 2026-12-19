package controlrun

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
)

var deathScenarios = []scenario{
	{recovery.Death, progressing, deathProgressing},
	{recovery.Death, stalled, deathStalled},
	{recovery.Death, unsafe, deathUnsafe},
}

var deathLegacy = []legacyScenario{{recovery.Death, deathLegacyParity}}

// newDeathScenario is a death rig, with no other task, whose store's path
// a restart reopens, with every class registered in mode.
func newDeathScenario(t *testing.T, mode recovery.Mode, claimed bool, answers ...answer) *deathRig {
	t.Helper()
	path := t.TempDir() + "/db"
	c, h, _, plan, task := setupAt(t, path)
	// The fake host never gives a slot back: one more for the next dispatch.
	h.status.FreeSlots, h.status.FreeHeavySlots = 2, 2
	for range 3 {
		pass(t, c)
	}
	if claimed {
		claim(t, c, task)
		pass(t, c)
	}
	s := &script{answers: answers}
	r := &deathRig{recoveryRig: &recoveryRig{c: c, h: &diagHost{host: h, answer: s.answer}, task: task, plan: plan, now: c.Service.Now(), path: path}, s: s}
	c.Service.Now = func() time.Time { return r.now }
	c.Client = func(hosts.Host) remote.Client { return r.h }
	c.Service.Hosts = readHosts(c, "devbox")
	everyClass(c, mode)
	return r
}

// serveAgain reopens the rig's store under a new coordinator with every
// class registered and the same hosts, clock and policy: engine serve
// started again, with only the durable state. The new coordinator is the
// scenario's from then on.
func serveAgain(t *testing.T, r *recoveryRig) {
	t.Helper()
	if err := r.c.Service.Store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(r.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	old := r.c
	svc := old.Service
	svc.Store = store
	r.c = &Coordinator{Service: svc, URL: old.URL, Config: old.Config, Host: old.Host, Client: old.Client, Logf: old.Logf,
		Wake: old.Wake, Resume: old.Resume, Recovery: RecoveryClasses()}
	ranOn = r.c
}

// updatesHolding are item id's updates whose body holds text.
func updatesHolding(t *testing.T, c *Coordinator, id, text string) []control.Update {
	t.Helper()
	st, err := snapshotOf(c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	var out []control.Update
	for _, u := range st.Updates {
		if u.Item == id && strings.Contains(u.Body, text) {
			out = append(out, u)
		}
	}
	return out
}

// An early death is diagnosed before its task is dispatched again. In auto
// the resume releases the dispatch; engine serve restarts, over the same
// store, between the resume's apply and its verification, and the resume
// is neither applied nor dispatched twice: one replacement, whose claim
// verifies it. Advise recommends the resume and lets legacy dispatch the
// task once its round ends, holding nothing.
func deathProgressing(t *testing.T, mode recovery.Mode) {
	r := newDeathScenario(t, mode, false, answer{action: recovery.Resume, minutes: 20})
	dead := r.die(t, r.task, "claude: crashed")
	r.pass(t)
	if cur := r.currentOf(t, r.task.ID); cur.ID != dead.ID {
		t.Fatalf("dispatched before the diagnosis: %+v", cur)
	}
	r.pass(t)
	inc := oneOf(t, r.c, recovery.Death)
	persisted(t, inc, mode)
	if mode == recovery.Advise {
		proposed(t, inc, recovery.Resume)
		if notes := r.operatorNotes(t, "Recovery recommends resume on "+r.task.ID); len(notes) != 1 {
			t.Fatalf("recommendations %q", notes)
		}
		r.until(t, 3, "legacy dispatches it after the advice", func() bool { return r.currentOf(t, r.task.ID).ID != dead.ID })
		if it := r.item(t, r.task.ID); it.Held {
			t.Fatalf("advise held the task: %+v", it)
		}
		onlyProposals(t, r.c)
		return
	}
	if len(inc.Actions) != 1 || inc.Actions[0].Status != control.ActionApplied {
		t.Fatalf("the resume: %+v", inc.Actions)
	}
	serveAgain(t, r.recoveryRig)
	r.until(t, 4, "the resume dispatches it again", func() bool { return r.currentOf(t, r.task.ID).ID != dead.ID })
	claim(t, r.c, r.task)
	r.pass(t)
	r.pass(t)
	inc = oneOf(t, r.c, recovery.Death)
	if inc.State != control.IncidentClosed || len(inc.Actions) != 1 || inc.Actions[0].Status != control.ActionVerified {
		t.Fatalf("after the restart: %+v", inc)
	}
	st, _ := snapshotOf(r.c.Service.Store)
	if n := len(st.Attempts); n != 2 || len(r.h.launches) != 2 {
		t.Fatalf("the resume dispatched twice: %d attempts, %d launches", n, len(r.h.launches))
	}
	if n := len(updatesHolding(t, r.c, r.task.ID, "Recovery dispatches "+r.task.ID+" again")); n != 1 {
		t.Fatalf("%d revival notes", n)
	}
}

// Repeated crashes back off, then hold, with the crash count carried
// across replacements and the budget kept: auto holds the task as
// recovery's. Advise recommends a hold after each crash, holds nothing,
// and legacy dispatches the task again until the crash cap fails it,
// which no diagnosis or incident ever handles.
func deathStalled(t *testing.T, mode recovery.Mode) {
	r := newDeathScenario(t, mode, true,
		answer{action: recovery.Resume, minutes: 20}, answer{action: recovery.Wait, minutes: 10}, answer{action: recovery.Hold, minutes: 20})
	if mode == recovery.Advise {
		deathAdvisedToTheCap(t, r)
		return
	}
	first := r.die(t, r.task, "panic: one")
	r.until(t, 5, "the resume dispatches it again", func() bool { return r.currentOf(t, r.task.ID).ID != first.ID })
	claim(t, r.c, r.task)
	r.pass(t)
	crash := r.die(t, r.task, "panic: two")
	r.pass(t)
	r.pass(t)
	if cur := r.currentOf(t, r.task.ID); cur.ID != crash.ID {
		t.Fatalf("a back-off dispatched it again: %+v", cur)
	}
	if got := r.s.read(); got[len(got)-1].Items[0].Death.Crashes != 2 {
		t.Errorf("the bundle counts %d crashes in a row", got[len(got)-1].Items[0].Death.Crashes)
	}
	r.advance(10 * time.Minute)
	r.pass(t)
	r.pass(t)
	held := r.item(t, r.task.ID)
	if !held.Held || held.HeldBy != control.HeldByRecovery || held.State != "todo" {
		t.Fatalf("the task is not held: %+v", held)
	}
	inc := incidentsOf(t, r.c, recovery.Death)
	last := inc[len(inc)-1]
	persisted(t, last, mode)
	if a := last.Actions; len(a) != 1 || a[0].Action != string(recovery.Hold) {
		t.Fatalf("the hold: %+v", a)
	}
	if b := r.budget(t, r.task.ID); b.Rounds > 3 || b.Interventions > 2 {
		t.Errorf("the budget overran: %+v", b)
	}
}

// Recovery never acts on a death it cannot see or has no valid diagnosis
// for (deathOffAnUnreadHost, deathWithAFailedDiagnostician).
func deathUnsafe(t *testing.T, mode recovery.Mode) {
	t.Run("unread host", func(t *testing.T) { deathOffAnUnreadHost(t, mode) })
	t.Run("failed diagnostician", func(t *testing.T) { deathWithAFailedDiagnostician(t, mode) })
}

// deathAdvisedToTheCap crashes r's task, advised a hold each time, until
// control.DeathCap crashes in a row fail it.
func deathAdvisedToTheCap(t *testing.T, r *deathRig) {
	r.s.answers = []answer{{action: recovery.Hold, minutes: 20}}
	r.h.status.FreeSlots = control.DeathCap + 1
	var last control.Attempt
	for i := range control.DeathCap {
		if i > 0 {
			r.until(t, 5, "legacy dispatches it after the advice", func() bool { return r.currentOf(t, r.task.ID).State == "running" })
			claim(t, r.c, r.task)
			r.pass(t)
		}
		last = r.die(t, r.task, "panic")
		if i < control.DeathCap-1 {
			r.pass(t)
			r.pass(t)
		}
	}
	if last.Reason != control.EndFailed || r.item(t, r.task.ID).State != "failed" || r.item(t, r.task.ID).Held {
		t.Fatalf("the cap's crash: %+v, task %+v", last, r.item(t, r.task.ID))
	}
	r.pass(t)
	incs := incidentsOf(t, r.c, recovery.Death)
	if len(incs) != control.DeathCap-1 {
		t.Fatalf("%d incidents for %d crashes before the cap: %+v", len(incs), control.DeathCap-1, incs)
	}
	for _, inc := range incs {
		proposed(t, inc, recovery.Hold)
		persisted(t, inc, recovery.Advise)
		if inc.Generation == last.ID {
			t.Errorf("the cap's crash opened incident %+v", inc)
		}
	}
	onlyProposals(t, r.c)
}

// A death whose host then goes unread is never moved off it by recovery:
// each move decided is superseded while the host cannot be read, nothing
// launches elsewhere, and once its diagnoses are spent the incident
// escalates once and legacy's handling resumes, dispatching the task once.
// Advise proposes the move and leaves the dispatch to legacy.
func deathOffAnUnreadHost(t *testing.T, mode recovery.Mode) {
	r := newDeathScenario(t, mode, true, answer{action: recovery.Move, minutes: 10})
	mac := r.addHost("mac", 8<<30)
	r.pass(t)
	r.die(t, r.task, "panic")
	r.h.outage = true
	r.c.Service.Hosts = readHosts(r.c, "mac")
	if mode == recovery.Advise {
		r.pass(t)
		r.pass(t)
		proposed(t, oneOf(t, r.c, recovery.Death), recovery.Move)
		r.until(t, 6, "legacy dispatches it after the advice", func() bool { return len(mac.launches) == 1 })
		onlyProposals(t, r.c)
		return
	}
	for range 16 {
		r.advance(6 * time.Minute)
		r.pass(t)
		if inc := oneOf(t, r.c, recovery.Death); !inc.Escalated.IsZero() {
			break
		}
		if len(mac.launches) != 0 {
			t.Fatalf("moved off the unread host before escalating: %+v", oneOf(t, r.c, recovery.Death))
		}
	}
	inc := oneOf(t, r.c, recovery.Death)
	persisted(t, inc, mode)
	if inc.Escalated.IsZero() || len(inc.Actions) != 0 || len(inc.Rounds) != 3 || !strings.Contains(inc.Rounds[0].Outcome, "host devbox could not be read") {
		t.Fatalf("the unread host's death: %+v, rounds %q", inc, outcomes(inc))
	}
	r.until(t, 4, "legacy dispatches it once recovery escalated", func() bool { return len(mac.launches) == 1 })
	for range 3 {
		r.advance(6 * time.Minute)
		r.pass(t)
	}
	if len(mac.launches) != 1 || len(r.s.read()) != 3 || len(r.operatorNotes(t, "Recovery hands its death incident")) != 1 {
		t.Fatalf("after the escalation: %d launches, %d diagnoses, escalations %q", len(mac.launches), len(r.s.read()), r.operatorNotes(t, "Recovery hands"))
	}
}

// A diagnostician that fails ends in one escalation: no action, no
// diagnosis of the failure and no other round, the operator told once,
// and legacy's handling dispatching the task again.
func deathWithAFailedDiagnostician(t *testing.T, mode recovery.Mode) {
	r := newDeathScenario(t, mode, true)
	r.h.answer = func(recovery.Bundle) (hostops.Diagnosis, error) {
		return hostops.Diagnosis{}, errors.New("the harness crashed")
	}
	dead := r.die(t, r.task, "panic")
	r.pass(t)
	r.pass(t)
	r.until(t, 4, "legacy dispatches it once recovery escalated", func() bool { return r.currentOf(t, r.task.ID).ID != dead.ID })
	for range 3 {
		r.advance(10 * time.Minute)
		r.pass(t)
	}
	inc := oneOf(t, r.c, recovery.Death)
	if inc.Escalated.IsZero() || len(inc.Rounds) != 1 || len(inc.Actions) != 0 || r.h.calls() != 1 {
		t.Fatalf("the failed diagnosis: %+v, rounds %q, %d diagnoses", inc, outcomes(inc), r.h.calls())
	}
	if notes := r.operatorNotes(t, "Recovery hands its death incident"); len(notes) != 1 {
		t.Fatalf("escalations %q", notes)
	}
	for _, rc := range RecoveryClasses() {
		if rc.Class() != recovery.Death && len(incidentsOf(t, r.c, rc.Class())) != 0 {
			t.Errorf("the failure opened a %s incident", rc.Class())
		}
	}
}

// In legacy an early death is recorded and the task dispatched again at
// once, as before recovery, with every class registered: the usual notice,
// no incident and no diagnosis.
func deathLegacyParity(t *testing.T) {
	r := newDeathScenario(t, recovery.Legacy, false, answer{action: recovery.Hold})
	dead := r.die(t, r.task, "claude: crashed")
	if dead.Reason != control.EndEarlyDeath || !dead.Early {
		t.Fatalf("the death: %+v", dead)
	}
	r.until(t, 3, "the task is dispatched again", func() bool { return r.currentOf(t, r.task.ID).ID != dead.ID })
	if next := r.currentOf(t, r.task.ID); next.State != "running" {
		t.Fatalf("the task was not dispatched again: %+v", next)
	}
	if notes := taskNotices(r.c, r.task); len(notes) != 1 || !strings.Contains(notes[0], "the task is dispatched again once") {
		t.Errorf("notices: %q", notes)
	}
	noIncidents(t, r.c, r.h.calls())
}
