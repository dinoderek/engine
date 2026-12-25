package controlrun

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
)

// In legacy, a first early death is recorded and the task dispatched again
// at once, as before: no incident, no diagnosis, the usual notice.
func TestALegacyEarlyDeathIsDispatchedAgainAsBefore(t *testing.T) {
	t.Parallel()
	r := newDeathRig(t, recovery.Legacy, false, answer{action: recovery.Hold})
	dead := r.die(t, r.task, "claude: crashed")
	if dead.Reason != control.EndEarlyDeath || !dead.Early {
		t.Fatalf("the death: %+v", dead)
	}
	r.until(t, 3, "the task is dispatched again", func() bool { return r.currentOf(t, r.task.ID).ID != dead.ID })
	if next := r.currentOf(t, r.task.ID); next.State != "running" {
		t.Fatalf("the task was not dispatched again: %+v", next)
	}
	if n := len(r.incidents(t)); n != 0 || r.h.calls() != 0 {
		t.Errorf("legacy opened %d incidents and ran %d diagnoses", n, r.h.calls())
	}
	if notes := taskNotices(r.c, r.task); len(notes) != 1 || !strings.Contains(notes[0], "the task is dispatched again once") {
		t.Errorf("notices: %q", notes)
	}
}

// In auto, a first early death is recorded as legacy records it, then
// diagnosed before anything is dispatched; the diagnosis's resume releases
// the dispatch, and the replacement's claim verifies it.
func TestAnAutoEarlyDeathIsDiagnosedBeforeItIsDispatchedAgain(t *testing.T) {
	t.Parallel()
	r := newDeathRig(t, recovery.Auto, false, answer{action: recovery.Resume, minutes: 20})
	dead := r.die(t, r.task, "claude: crashed")
	if dead.Reason != control.EndEarlyDeath || !dead.Early || r.item(t, r.task.ID).State != "todo" {
		t.Fatalf("the death is recorded as legacy records it: %+v", dead)
	}
	if notes := taskNotices(r.c, r.task); len(notes) != 1 || !strings.Contains(notes[0], "recovery chooses how the task goes on") {
		t.Errorf("notices: %q", notes)
	}
	r.pass(t)
	if cur := r.currentOf(t, r.task.ID); cur.ID != dead.ID {
		t.Fatalf("dispatched before the diagnosis: %+v", cur)
	}
	b := r.s.read()
	if len(b) != 1 || b[0].Class != recovery.Death || b[0].Incident.Cause != reconcile.CauseEarlyDeath || b[0].Items[0].Death == nil || !b[0].Items[0].Death.Early {
		t.Fatalf("bundles: %+v", b)
	}
	r.pass(t) // collects the resume and applies it
	inc := r.only(t)
	if inc.Target != r.task.ID || inc.Generation != dead.ID || len(inc.Actions) != 1 || inc.Actions[0].Status != control.ActionApplied {
		t.Fatalf("incident: %+v", inc)
	}
	r.until(t, 3, "the resume dispatches it again", func() bool { return r.currentOf(t, r.task.ID).ID != dead.ID })
	if next := r.currentOf(t, r.task.ID); next.State != "running" || next.Host != "devbox" {
		t.Fatalf("the resume did not dispatch it again: %+v", next)
	}
	claim(t, r.c, r.task)
	r.pass(t)
	if inc := r.only(t); inc.State != control.IncidentClosed || inc.Actions[0].Status != control.ActionVerified {
		t.Fatalf("the replacement's claim does not verify the resume: %+v", inc)
	}
	if b := r.budget(t, r.task.ID); b.Rounds != 0 || b.Interventions != 0 {
		t.Errorf("verified progress keeps the budget: %+v", b)
	}
}

// Repeated crashes back off, then hold, within the budget, and the strike
// count carries across replacements: a crash's resume is verified only by
// its replacement's claim.
func TestRepeatedCrashesBackOffThenHold(t *testing.T) {
	t.Parallel()
	r := newDeathRig(t, recovery.Auto, true,
		answer{action: recovery.Resume, minutes: 20}, answer{action: recovery.Wait, minutes: 10}, answer{action: recovery.Hold, minutes: 20})
	first := r.die(t, r.task, "panic: one")
	if !first.Crashed || first.Reason != control.EndVanished {
		t.Fatalf("the first crash: %+v", first)
	}
	r.until(t, 5, "the resume dispatches it again", func() bool { return r.currentOf(t, r.task.ID).ID != first.ID })
	claim(t, r.c, r.task)
	r.pass(t)
	crash := r.die(t, r.task, "panic: two")
	if !crash.Crashed || r.item(t, r.task.ID).State == "failed" {
		t.Fatalf("the second crash is short of the cap: %+v", crash)
	}
	r.pass(t) // diagnoses: wait
	r.pass(t)
	if cur := r.currentOf(t, r.task.ID); cur.ID != crash.ID {
		t.Fatalf("a back-off dispatched it again: %+v", cur)
	}
	if got := r.s.read(); got[len(got)-1].Items[0].Death.Crashes != 2 {
		t.Errorf("the bundle counts %d crashes in a row", got[len(got)-1].Items[0].Death.Crashes)
	}
	r.advance(10 * time.Minute)
	r.pass(t) // diagnoses again: hold
	r.pass(t)
	held := r.item(t, r.task.ID)
	if !held.Held || held.HeldBy != control.HeldByRecovery || held.State != "todo" {
		t.Fatalf("the task is not held: %+v", held)
	}
	r.pass(t)
	if cur := r.currentOf(t, r.task.ID); cur.ID != crash.ID {
		t.Fatalf("a held task was dispatched: %+v", cur)
	}
	if b := r.budget(t, r.task.ID); b.Rounds > r.c.RecoveryPolicy().Limit(recovery.MaxDiagnoses) || b.Interventions > r.c.RecoveryPolicy().Limit(recovery.MaxInterventions) {
		t.Errorf("the budget overran: %+v", b)
	}
}

// The crash that makes control.DeathCap in a row still fails the task, in
// auto as in legacy: it is the cap's, never recovery's.
func TestTheCrashCapStillFailsTheTask(t *testing.T) {
	t.Parallel()
	r := newDeathRig(t, recovery.Auto, true, answer{action: recovery.Resume, minutes: 20})
	r.h.status.FreeSlots = control.DeathCap + 1
	var last control.Attempt
	for i := range control.DeathCap {
		if i > 0 {
			r.until(t, 5, "the task runs again", func() bool { return r.currentOf(t, r.task.ID).State == "running" })
			claim(t, r.c, r.task)
			r.pass(t)
		}
		last = r.die(t, r.task, "panic")
	}
	if last.Reason != control.EndFailed || r.item(t, r.task.ID).State != "failed" {
		t.Fatalf("the cap's crash: %+v, task %s", last, r.item(t, r.task.ID).State)
	}
	r.pass(t)
	for _, inc := range r.incidents(t) {
		if inc.Generation == last.ID {
			t.Errorf("the cap's crash opened incident %+v", inc)
		}
	}
}

// After an OOM kill, a move goes to the other host with the most memory
// available.
func TestAnOOMDeathMovesToTheHostWithMoreMemory(t *testing.T) {
	t.Parallel()
	r := newDeathRig(t, recovery.Auto, true, answer{action: recovery.Move, minutes: 20})
	small := r.addHost("mac", 2<<30)
	large := r.addHost("zeus", 64<<30)
	r.pass(t)
	at := killWindow(t, r.c, r.h.host, r.task, "Killed")
	for i, run := range r.h.status.Runs {
		if run.Record.RunID == at.RunID {
			r.h.status.Runs[i].OOM = &hostopsOOM
		}
	}
	r.pass(t)
	dead := r.attempt(t, at.ID)
	if !dead.OOM || dead.MemoryPeak != hostopsOOM.MemoryPeak || !dead.Crashed {
		t.Fatalf("the OOM death is recorded: %+v", dead)
	}
	r.pass(t)
	if b := r.s.read(); len(b) != 1 || b[0].Incident.Cause != reconcile.CauseOOM || !b[0].Items[0].Death.OOM {
		t.Fatalf("bundles: %+v", b)
	}
	r.pass(t)
	r.pass(t)
	next := r.currentOf(t, r.task.ID)
	if next.ID == dead.ID || next.Host != "zeus" || len(large.launches) != 1 || len(small.launches) != 0 {
		t.Fatalf("the move went to %s (zeus %d, mac %d launches)", next.Host, len(large.launches), len(small.launches))
	}
}

// A host-wide loss is one incident for its host, not one per task; its
// resume dispatches every task lost there again, uncounted.
func TestAHostWideLossIsOneIncidentAndResumesUncounted(t *testing.T) {
	t.Parallel()
	r := newDeathRigOf(t, recovery.Auto, true, 1, answer{action: recovery.Resume, kind: recovery.HostTarget, minutes: 20})
	other := r.others[0]
	lost := map[string]string{r.task.ID: r.currentOf(t, r.task.ID).ID, other.ID: r.currentOf(t, other.ID).ID}
	r.h.status.Windows, r.h.status.TmuxStart = nil, 2000
	r.h.status.FreeSlots = 2
	r.pass(t)
	for id, at := range lost {
		if a := r.attempt(t, at); !a.HostLost || a.Crashed {
			t.Fatalf("%s's loss: %+v", id, a)
		}
	}
	r.pass(t)
	all := r.incidents(t)
	if len(all) != 1 || all[0].Cause != reconcile.CauseHostLoss || all[0].Target != "" || all[0].Host != "devbox" {
		t.Fatalf("incidents: %+v", all)
	}
	if notes := r.operatorNotes(t, "devbox's tmux restarted; 2 tasks lost: recovery chooses how they go on"); len(notes) != 1 {
		t.Errorf("the host's notice: %q", r.operatorNotes(t, "tmux restarted"))
	}
	r.pass(t)
	r.pass(t)
	for id, at := range lost {
		if cur := r.currentOf(t, id); cur.ID == at || cur.State != "running" {
			t.Errorf("%s was not dispatched again: %+v", id, cur)
		}
	}
	r.pass(t)
	if inc := r.only(t); inc.State != control.IncidentClosed || inc.Actions[0].Status != control.ActionVerified {
		t.Errorf("the loss's resume is not verified: %+v", inc)
	}
	// The loss's rounds count against its host, reset by the verified resume.
	if b := r.budget(t, "devbox"); b.Rounds != 0 {
		t.Errorf("the host's budget after the resume: %+v", b)
	}
}

// A death during an upgrade keeps its engine-bug notice; recovery then
// diagnoses it as its own cause.
func TestAnUpgradeDeathKeepsItsEngineBugNotice(t *testing.T) {
	t.Parallel()
	r := newDeathRig(t, recovery.Auto, true, answer{action: recovery.Resume, minutes: 20})
	execute(t, r.c.Service, control.Request{Op: "upgrade", State: control.UpgradeStart})
	dead := r.die(t, r.task, "panic: the plugin moved")
	if !dead.Upgraded || dead.Crashed {
		t.Fatalf("the upgrade death: %+v", dead)
	}
	notes := taskNotices(r.c, r.task)
	if len(notes) != 1 || !strings.Contains(notes[0], "engine bug") || !strings.Contains(notes[0], "panic: the plugin moved") {
		t.Fatalf("notices: %q", notes)
	}
	r.pass(t)
	if inc := r.only(t); inc.Cause != reconcile.CauseUpgrade {
		t.Errorf("incident: %+v", inc)
	}
}

// Advise recommends through the operator's notices and mutates nothing:
// once it has recommended a hold, the task is dispatched as legacy
// dispatches it, and nothing holds it.
func TestAnAdvisedDeathRecommendsAndMutatesNothing(t *testing.T) {
	t.Parallel()
	r := newDeathRig(t, recovery.Advise, true, answer{action: recovery.Hold, minutes: 20})
	dead := r.die(t, r.task, "panic")
	before := r.item(t, r.task.ID)
	r.pass(t)
	r.pass(t)
	if notes := r.operatorNotes(t, "Recovery recommends hold on "+r.task.ID); len(notes) != 1 {
		t.Fatalf("recommendations: %q", notes)
	}
	r.until(t, 3, "the task is dispatched again", func() bool { return r.currentOf(t, r.task.ID).ID != dead.ID })
	next, after := r.currentOf(t, r.task.ID), r.item(t, r.task.ID)
	if next.State != "running" || after.Held || after.Version != before.Version+1 {
		t.Fatalf("advise changed the dispatch: %+v, task %+v", next, after)
	}
	if inc := r.only(t); len(inc.Actions) != 1 || inc.Actions[0].Status != control.ActionProposed {
		t.Errorf("incident: %+v", inc)
	}
}

// A planner that dies without writing a task is diagnosed before a new one
// starts, and the second such death still stops the plan's coordination.
func TestAPlannerDeathIsDiagnosedAndItsCapStillStopsCoordination(t *testing.T) {
	t.Parallel()
	c, h, plan := plannerSetup(t)
	s := &script{answers: []answer{{action: recovery.Restart, minutes: 20}}}
	d := &diagHost{host: h, answer: s.answer}
	c.Client = func(hosts.Host) remote.Client { return d }
	c.Recovery = []RecoveryClass{DeathRecovery()}
	c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: recovery.Auto})
	passWait := func() { pass(t, c); c.state().wg.Wait() }
	first := plannerGone(t, c, h, plan, "tail one")
	if first.Reason != control.EndEarlyDeath {
		t.Fatalf("the first planner's end: %+v", first)
	}
	if n := taskNotices(c, plan); len(n) != 1 || !strings.Contains(n[0], "without writing any task; recovery chooses how the plan goes on") {
		t.Fatalf("the first death's notice: %q", n)
	}
	passWait()
	if st, _ := snapshotOf(c.Service.Store); len(st.Attempts) != 1 || len(s.read()) != 1 || s.read()[0].Incident.Cause != reconcile.CauseEarlyDeath {
		t.Fatalf("a planner started before the diagnosis: %d attempts, bundles %+v", len(st.Attempts), s.read())
	}
	passWait()
	passWait()
	st, _ := snapshotOf(c.Service.Store)
	if next := st.Attempts[st.Items[plan.ID].Attempt]; next.ID == first.ID || next.State != "running" {
		t.Fatalf("the restart started no planner: %+v", next)
	}
	second := plannerGone(t, c, h, plan, "tail two")
	if st, _ = snapshotOf(c.Service.Store); second.Reason != control.EndFailed || st.Items[plan.ID].Coordinating {
		t.Fatalf("the second planner death: %+v, coordinating %v", second, st.Items[plan.ID].Coordinating)
	}
}

// An advised death whose task finds no free slot keeps its one incident
// until the task is dispatched: no new diagnosis, recommendation or spent
// round while it waits, past the advice's next check, and the dispatch
// follows once a slot frees.
func TestAnAdvisedDeathWaitingForASlotIsDiagnosedOnce(t *testing.T) {
	t.Parallel()
	r := newDeathRig(t, recovery.Advise, true, answer{action: recovery.Resume, minutes: 5})
	dead := r.die(t, r.task, "panic")
	r.h.status.FreeSlots, r.h.status.FreeHeavySlots = 0, 0
	for range 40 {
		r.advance(time.Minute)
		r.pass(t)
	}
	if next := r.currentOf(t, r.task.ID); next.ID != dead.ID {
		t.Fatalf("dispatched with no free slot: %+v", next)
	}
	if notes := r.operatorNotes(t, "Recovery recommends resume on "+r.task.ID); len(notes) != 1 || len(r.s.read()) != 1 {
		t.Fatalf("recommendations %q, diagnoses %d", notes, len(r.s.read()))
	}
	if inc := r.only(t); inc.State != control.IncidentOpen || !inc.Escalated.IsZero() || r.budget(t, r.task.ID).Rounds != 1 {
		t.Fatalf("incident %+v, budget %+v", inc, r.budget(t, r.task.ID))
	}
	r.h.status.FreeSlots, r.h.status.FreeHeavySlots = 1, 1
	r.until(t, 3, "the task is dispatched once a slot frees", func() bool { return r.currentOf(t, r.task.ID).ID != dead.ID })
	r.pass(t)
	if inc := r.only(t); inc.State != control.IncidentClosed {
		t.Errorf("the incident outlived the dispatch: %+v", inc)
	}
}

// An advised wait recommends nothing, yet releases the dispatch once its
// round ends: advise never keeps a death from legacy past its advice, and
// the death's notice says the dispatch waits for that advice.
func TestAnAdvisedWaitReleasesTheDispatchOnceItsRoundEnds(t *testing.T) {
	t.Parallel()
	r := newDeathRig(t, recovery.Advise, true, answer{action: recovery.Wait, minutes: 30})
	dead := r.die(t, r.task, "panic")
	if notes := taskNotices(r.c, r.task); len(notes) != 1 || !strings.Contains(notes[0], "dispatched again as a resume, after recovery's advice") {
		t.Fatalf("the death's notice: %q", notes)
	}
	r.until(t, 3, "the task is dispatched after the wait's round", func() bool { return r.currentOf(t, r.task.ID).ID != dead.ID })
	if len(r.s.read()) != 1 || len(r.operatorNotes(t, "Recovery recommends")) != 0 {
		t.Errorf("diagnoses %d, recommendations %q", len(r.s.read()), r.operatorNotes(t, "Recovery recommends"))
	}
}

// Two crashes close together on one host: the resume of one, dispatched
// again, is no new evidence for the other, whose wait stands until its
// next check.
func TestAReleasedNearDeathDoesNotCutAnotherDeathsWaitShort(t *testing.T) {
	t.Parallel()
	r := newDeathRigOf(t, recovery.Auto, true, 1)
	other := r.others[0]
	r.s.targets = map[string]answer{r.task.ID: {action: recovery.Resume, minutes: 30}, other.ID: {action: recovery.Wait, minutes: 30}}
	r.policy(recovery.Settings{Mode: recovery.Auto, Limits: map[string]int{recovery.MaxConcurrent: 4}})
	dead := killWindow(t, r.c, r.h.host, r.task, "panic")
	killWindow(t, r.c, r.h.host, other, "panic")
	r.pass(t)
	r.until(t, 4, "the resumed task is dispatched again", func() bool { return r.currentOf(t, r.task.ID).ID != dead.ID })
	for range 3 {
		r.advance(time.Minute)
		r.pass(t)
	}
	i := slices.IndexFunc(r.incidents(t), func(inc control.Incident) bool { return inc.Target == other.ID })
	if i < 0 || len(r.incidents(t)[i].Rounds) != 1 {
		t.Errorf("the waiting death's incident: %+v", r.incidents(t))
	}
}

// Once a task's rounds are spent, its next death is left to legacy, and
// its notice says what legacy does next, not that recovery chooses.
func TestADeathOnASpentSubjectIsToldAsLegacy(t *testing.T) {
	t.Parallel()
	r := newDeathRig(t, recovery.Auto, true, answer{action: recovery.Wait, minutes: 1})
	r.policy(recovery.Settings{Mode: recovery.Auto, Limits: map[string]int{recovery.MaxDiagnoses: 1}})
	first := r.die(t, r.task, "panic")
	r.pass(t)
	r.advance(2 * time.Minute)
	r.until(t, 4, "legacy dispatches it after the escalation", func() bool { return r.currentOf(t, r.task.ID).ID != first.ID })
	claim(t, r.c, r.task)
	r.pass(t)
	r.die(t, r.task, "panic again")
	notes := taskNotices(r.c, r.task)
	if last := notes[len(notes)-1]; !strings.Contains(last, "dispatched again as a resume") || strings.Contains(last, "recovery chooses") {
		t.Errorf("the spent subject's death notice: %q", last)
	}
}

// A released restart pins its placement only while the death class is
// not legacy: from the pass it turns legacy, placement is legacy's.
func TestARevivalIsReadOnlyOutsideLegacy(t *testing.T) {
	t.Parallel()
	r := newDeathRig(t, recovery.Auto, true, answer{action: recovery.Restart, minutes: 20})
	r.die(t, r.task, "panic")
	r.until(t, 4, "the restart is applied", func() bool {
		all := r.incidents(t)
		return len(all) == 1 && len(all[0].Actions) == 1 && all[0].Actions[0].Status == control.ActionApplied
	})
	revival := func() string {
		var got string
		if err := read(r.c.Service.Store, func(tx *control.Tx) error {
			v := r.c.view(tx, r.plan.ID, reconcile.Fleet{})
			for _, it := range v.Tasks {
				if it.ID == r.task.ID {
					got = it.Revival.Action
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := revival(); got != string(recovery.Restart) {
		t.Fatalf("auto's revival %q", got)
	}
	r.policy(recovery.Settings{Mode: recovery.Legacy})
	r.c.reloadPolicy(r.c.Config, r.c.Host.Name)
	if got := revival(); got != "" {
		t.Errorf("legacy's revival %q", got)
	}
}

// A death in a host-wide loss is its host's loss's incident, keyed by when
// the loss was settled; any other is the attempt's own.
func TestADeathsKeyIsItsLossOrItsAttempt(t *testing.T) {
	t.Parallel()
	lostAt := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	lost := reconcile.DeathKey("t3", control.Attempt{ID: "a9", Host: "devbox", HostLost: true, LostAt: lostAt, Upgraded: true})
	own := reconcile.DeathKey("t3", control.Attempt{ID: "a9", Host: "devbox", Crashed: true})
	if lost.Target != "" || lost.Host != "devbox" || lost.Cause != reconcile.CauseHostLoss || lost.Generation != "2026-11-07T09:00:00Z" {
		t.Errorf("a lost death's key %+v", lost)
	}
	if own.Target != "t3" || own.Generation != "a9" || own.Cause != reconcile.CauseCrash {
		t.Errorf("a crash's key %+v", own)
	}
}

// A dead task in a later priority turn of its plan is held for recovery
// as one in the first turn is: the turn's starts never redispatch it.
func TestADeathInALaterPriorityTurnIsHeldToo(t *testing.T) {
	t.Parallel()
	r := newDeathRigOf(t, recovery.Auto, true, 1, answer{action: recovery.Hold, minutes: 20})
	other := r.item(t, r.others[0].ID)
	execute(t, r.c.Service, control.Request{Op: "priority", ID: other.ID, Version: other.Version, Item: control.Item{Priority: "P0"}})
	dead := r.die(t, r.task, "panic")
	r.pass(t)
	if next := r.currentOf(t, r.task.ID); next.ID != dead.ID {
		t.Fatalf("a later turn dispatched the dead task again: %+v", next)
	}
	r.until(t, 4, "recovery holds the task", func() bool { return r.item(t, r.task.ID).Held })
	if next := r.currentOf(t, r.task.ID); next.ID != dead.ID || len(r.s.read()) != 1 {
		t.Errorf("after the hold: %+v, %d diagnoses", next, len(r.s.read()))
	}
}

// A death notice says recovery chooses only for a death recovery sees: a
// task's crash, never a planner's death after it wrote tasks.
func TestADeathNoticeNamesRecoveryOnlyForADeathItSees(t *testing.T) {
	t.Parallel()
	r := newDeathRig(t, recovery.Auto, true)
	r.c.reloadPolicy(r.c.Config, r.c.Host.Name)
	if got := r.c.nextAfterDeath(r.plan.ID, control.Attempt{ID: "a9", Upgraded: true, Reason: control.EndVanished}, "legacy", "the work"); got != "legacy" {
		t.Errorf("a planner's upgrade death after its tasks: %q", got)
	}
	if got := r.c.nextAfterDeath(r.task.ID, control.Attempt{ID: "a9", Crashed: true, Reason: control.EndVanished}, "legacy", "the task"); !strings.Contains(got, "recovery chooses how the task goes on") {
		t.Errorf("a task's crash: %q", got)
	}
}

// While recovery handles a death, the dead task is withheld from placement,
// so its slot goes to other tasks; legacy places it as before.
func TestAHeldDeathIsWithheldFromPlacement(t *testing.T) {
	t.Parallel()
	r := newDeathRig(t, recovery.Auto, true, answer{action: recovery.Wait, minutes: 30})
	r.die(t, r.task, "panic")
	r.pass(t)
	withheld := func() bool {
		var got bool
		if err := read(r.c.Service.Store, func(tx *control.Tx) error {
			for _, it := range r.c.view(tx, r.plan.ID, reconcile.Fleet{}).Tasks {
				got = got || it.ID == r.task.ID && it.Withheld
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return got
	}
	if !withheld() {
		t.Fatal("a death recovery handles is placed")
	}
	r.policy(recovery.Settings{Mode: recovery.Legacy})
	r.c.reloadPolicy(r.c.Config, r.c.Host.Name)
	if withheld() {
		t.Error("legacy withholds a death")
	}
}
