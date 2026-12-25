package controlrun

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
)

// An unclaimed session still working, its activity advancing, is a wait:
// recovery diagnoses it, does nothing, and holds the claim notice back;
// once the session claims, the incident closes.
func TestAProgressingUnclaimedSessionIsLeftToWork(t *testing.T) {
	t.Parallel()
	r := newSessionRig(t, recovery.Auto, false)
	r.run(t, reconcile.ClaimWait+2*time.Minute, r.works)
	r.run(t, 8*time.Minute, r.works)
	inc := r.only(t)
	if inc.Cause != reconcile.CauseUnclaimed || inc.State == control.IncidentClosed || r.h.calls() == 0 || len(inc.Actions) != 0 {
		t.Fatalf("incident %+v, %d diagnoses", inc, r.h.calls())
	}
	if n := r.operatorNotes(t, claimNotice); len(n) != 0 || len(r.woke) != 0 {
		t.Fatalf("legacy notices %q, typed %q", n, r.woke)
	}
	setState(t, r.c, r.task.ID, "running")
	r.run(t, time.Minute, r.works)
	if inc := r.only(t); inc.State != control.IncidentClosed || !strings.Contains(inc.Reason, "no longer observed") {
		t.Fatalf("after the claim: %+v", inc)
	}
	if at := r.current(t); at.Reason != "" || at.State != "running" {
		t.Errorf("the session was replaced: %+v", at)
	}
}

// An idle session stalled on input is woken once: the coordinator's
// message, which the inbox points the session at. The pointer's own echo
// in the transcript verifies nothing; the session's next update does.
func TestAnIdleStalledSessionIsWokenOnceThenVerified(t *testing.T) {
	t.Parallel()
	r := newSessionRig(t, recovery.Auto, true)
	r.h.answer = decide(recovery.Wake, 10)
	r.waits()
	r.run(t, reconcile.StallWait+12*time.Minute, nil)
	if n := r.recoverySays(t, r.task.ID, "Recovery: your session has waited for input"); n != 1 || r.typedPointers() != 1 {
		t.Fatalf("%d wake messages, typed %q", n, r.woke)
	}
	wantStuck(t, r.c, "while recovery handles the wait")
	// A pass reads the host before it types: the next one sees the echo.
	r.run(t, time.Minute, nil)
	if a := r.only(t).Actions; len(a) != 1 || a[0].Action != string(recovery.Wake) || a[0].Status != control.ActionApplied {
		t.Fatalf("verified by the pointer's echo: %+v", a)
	}
	r.tells(t)
	r.run(t, time.Minute, nil)
	inc := r.only(t)
	if inc.State != control.IncidentClosed || inc.Actions[0].Status != control.ActionVerified || !strings.Contains(inc.Actions[0].Result, "wrote update") {
		t.Fatalf("after its update: %+v", inc)
	}
	if n := r.operatorNotes(t, waitNotice); len(n) != 0 {
		t.Errorf("legacy stall notices %q", n)
	}
}

// A session that answers each wake then waits again spends its budget: a
// wake's success resets none, so once its interventions (two) are spent
// the operator is told and the legacy stall notice resumes, rather than
// recovery nudging it for ever.
func TestRepeatedWakesSpendTheBudgetAndEscalate(t *testing.T) {
	t.Parallel()
	r := newSessionRig(t, recovery.Auto, true)
	r.h.answer = decide(recovery.Wake, 10)
	for range 4 {
		r.waits()
		r.run(t, reconcile.StallWait+12*time.Minute, nil)
		r.tells(t)
		r.run(t, 4*time.Minute, r.works)
	}
	if r.h.calls() != 3 || r.recoverySays(t, r.task.ID, "Recovery: your session") != 2 {
		t.Fatalf("%d diagnoses, %d wakes", r.h.calls(), r.recoverySays(t, r.task.ID, "Recovery: your session"))
	}
	if n := r.operatorNotes(t, "Recovery hands its"); len(n) != 1 || !strings.Contains(n[0], "2 interventions are spent") {
		t.Errorf("escalations %q", n)
	}
	// The escalated wait and the next one are each told, as in legacy.
	if n := r.operatorNotes(t, waitNotice); len(n) != 2 {
		t.Errorf("legacy stall notices once spent %q", n)
	}
}

// A wake its session does not answer fails at its next check, and a
// second wake is no decision: its rejection escalates, nothing is typed
// again, and the legacy stall notice resumes.
func TestASecondWakeIsRejectedAndEscalates(t *testing.T) {
	t.Parallel()
	r := newSessionRig(t, recovery.Auto, true)
	r.h.answer = decide(recovery.Wake, 5)
	r.waits()
	r.run(t, reconcile.StallWait+12*time.Minute, nil)
	r.run(t, 16*time.Minute, nil)
	inc := r.only(t)
	if inc.State != control.IncidentEscalated || inc.Actions[0].Status != control.ActionFailed || len(inc.Actions) != 1 {
		t.Fatalf("incident %+v, rounds %q", inc, outcomes(inc))
	}
	if last := outcomes(inc)[len(inc.Rounds)-1]; !strings.Contains(last, "invalid") || !strings.Contains(last, "wake") {
		t.Errorf("rounds %q", outcomes(inc))
	}
	if n := r.recoverySays(t, r.task.ID, "Recovery:"); n != 1 {
		t.Errorf("%d wake messages", n)
	}
	if n := r.operatorNotes(t, waitNotice); len(n) != 1 {
		t.Errorf("legacy stall notices after the escalation %q", n)
	}
}

// A wake decided for a session working in a turn is refused before its
// intent: nothing is said or typed, whatever the decision.
func TestAWakeIsNeverTypedIntoATurn(t *testing.T) {
	t.Parallel()
	r := newSessionRig(t, recovery.Auto, true)
	r.h.answer = decide(recovery.Wake, 10)
	r.works()
	r.run(t, reconcile.QuietWait+4*time.Minute, nil)
	inc := r.only(t)
	if inc.Cause != reconcile.CauseQuiet || len(inc.Actions) != 0 || !strings.Contains(strings.Join(outcomes(inc), " "), "not idle") {
		t.Fatalf("incident %+v, rounds %q", inc, outcomes(inc))
	}
	if r.recoverySays(t, r.task.ID, "Recovery:") != 0 || len(r.woke) != 0 {
		t.Errorf("woke a working session: %q", r.woke)
	}
}

// A working session with no activity for QuietWait is restarted in place:
// its replacement runs on the same host, the quiet notice held back.
func TestAHungSessionIsRestartedInPlace(t *testing.T) {
	t.Parallel()
	r := newSessionRig(t, recovery.Auto, true)
	r.h.answer = decide(recovery.Restart, 10)
	first := r.current(t)
	r.works()
	r.run(t, reconcile.QuietWait+4*time.Minute, nil)
	r.until(t, 6, "the restart verified", func() bool { return r.only(t).State == control.IncidentClosed })
	next := r.current(t)
	if next.ID == first.ID || next.Host != "devbox" || r.stateOf(t) != "running" {
		t.Fatalf("replacement %+v of %+v", next, first)
	}
	if inc := r.only(t); inc.Actions[0].Status != control.ActionVerified || !strings.Contains(inc.Reason, "runs again as "+next.ID) {
		t.Fatalf("incident %+v", inc)
	}
	if n := r.operatorNotes(t, quietText); len(n) != 0 {
		t.Errorf("legacy quiet notices %q", n)
	}
}

// A session held at a dialog goes to the operator at once, with no
// diagnosis and nothing typed; the legacy dialog notice then follows.
func TestADialogHeldSessionEscalatesWithoutAWake(t *testing.T) {
	t.Parallel()
	r := newSessionRig(t, recovery.Auto, true)
	r.h.answer = decide(recovery.Wake, 10)
	r.waits()
	r.window().State, r.window().Dialog = "waiting", true
	r.run(t, reconcile.StallWait+12*time.Minute, nil)
	inc := r.only(t)
	if inc.State != control.IncidentEscalated || len(inc.Rounds) != 0 || r.h.calls() != 0 || !strings.Contains(inc.Escalation, "held at a dialog") {
		t.Fatalf("incident %+v, %d diagnoses", inc, r.h.calls())
	}
	if len(r.woke) != 0 || r.recoverySays(t, r.task.ID, "Recovery:") != 0 {
		t.Errorf("typed into a dialog: %q", r.woke)
	}
	if n := r.operatorNotes(t, "likely held at a dialog"); len(n) != 1 {
		t.Errorf("legacy dialog notices %q", n)
	}
}

// A stall after a permission denial is the Permission hard stop: it goes
// to the operator at once, naming the tool, its input and the reason.
func TestAPermissionDenialStallEscalatesNamingIt(t *testing.T) {
	t.Parallel()
	r := newSessionRig(t, recovery.Auto, true)
	r.waits()
	r.window().Denial = &hostops.Denial{At: r.now, Tool: "Bash", Input: json.RawMessage(`{"command":"git push --force"}`), Decision: "deny", Reason: "force push is not allowed"}
	r.run(t, reconcile.StallWait+4*time.Minute, nil)
	inc := r.only(t)
	if inc.State != control.IncidentEscalated || r.h.calls() != 0 {
		t.Fatalf("incident %+v", inc)
	}
	wantStuck(t, r.c, "once recovery gave up", r.task.ID+"/recovery")
	notes := r.operatorNotes(t, "Recovery hands its")
	for _, want := range []string{"Permission hard stop", "Bash", "git push --force", "force push is not allowed"} {
		if len(notes) != 1 || !strings.Contains(notes[0], want) {
			t.Errorf("escalation %q lacks %q", notes, want)
		}
	}
}

// A quiet planner that wrote a card is restarted in place and resumes
// told to reuse it: no card is created twice.
func TestAQuietPlannerRestartsWithoutDuplicatingCards(t *testing.T) {
	t.Parallel()
	r := newPlannerSessionRig(t, recovery.Auto)
	r.h.answer = decide(recovery.Restart, 10)
	st, _ := snapshotOf(r.c.Service.Store)
	first := st.Attempts[st.Items[r.plan.ID].Attempt]
	r.works()
	r.run(t, reconcile.QuietWait+4*time.Minute, nil)
	r.until(t, 6, "the planner restarted", func() bool { return r.only(t).State == control.IncidentClosed })
	st, _ = snapshotOf(r.c.Service.Store)
	next := st.Attempts[st.Items[r.plan.ID].Attempt]
	if next.ID == first.ID || next.Host != "devbox" || st.Items[r.plan.ID].State != "approved" {
		t.Fatalf("planner %+v after %+v, plan %s", next, first, st.Items[r.plan.ID].State)
	}
	if kickoff := r.h.launches[next.RunID].Spawn.Kickoff; !strings.Contains(kickoff, "reuse those engine task list "+r.plan.ID+" shows") {
		t.Errorf("kickoff %s", kickoff)
	}
	cards := 0
	for _, it := range st.Items {
		if it.Kind == "task" && it.Plan == r.plan.ID {
			cards++
		}
	}
	if cards != 1 {
		t.Errorf("%d cards", cards)
	}
}

// In advise mode a stall's decision is recommended in place of its
// notice, and nothing is said, typed or restarted.
func TestAdviseRecommendsAndChangesNothing(t *testing.T) {
	t.Parallel()
	r := newSessionRig(t, recovery.Advise, true)
	r.h.answer = decide(recovery.Wake, 10)
	first := r.current(t)
	r.waits()
	r.run(t, reconcile.StallWait+8*time.Minute, nil)
	if n := r.operatorNotes(t, "Recovery recommends wake"); len(n) != 1 {
		t.Fatalf("recommendations %q", n)
	}
	if r.recoverySays(t, r.task.ID, "Recovery:") != 0 || len(r.woke) != 0 || r.current(t).ID != first.ID {
		t.Errorf("advise acted: typed %q", r.woke)
	}
	if a := r.only(t).Actions; len(a) != 1 || a[0].Status != control.ActionProposed {
		t.Errorf("actions %+v", a)
	}
}

// In legacy mode, the class registered, each of its causes is told as it
// always was, once, and recovery opens nothing: a claim, a stall and a
// hung session.
func TestLegacyKeepsTheSessionNotices(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		claimed bool
		session func(*sessionRig)
		wait    time.Duration
		notice  string
	}{
		{"unclaimed", false, (*sessionRig).works, reconcile.ClaimWait + 4*time.Minute, claimNotice},
		{"stalled", true, (*sessionRig).waits, reconcile.StallWait + 12*time.Minute, "without asking through the server"},
		{"quiet", true, (*sessionRig).works, reconcile.QuietWait + 8*time.Minute, quietText},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newSessionRig(t, recovery.Legacy, tc.claimed)
			r.h.answer = decide(recovery.Wake, 10)
			tc.session(r)
			r.run(t, tc.wait, nil)
			if n := r.operatorNotes(t, tc.notice); len(n) != 1 {
				t.Fatalf("notices %q", n)
			}
			if len(r.incidents(t)) != 0 || r.h.calls() != 0 || r.recoverySays(t, r.task.ID, "Recovery:") != 0 {
				t.Errorf("legacy recovered: %d incidents, %d diagnoses", len(r.incidents(t)), r.h.calls())
			}
		})
	}
}

// A session only the operator can move on is handed to them at once even
// when its host's fleet incident correlates it, which holds its rounds:
// a hand-off is no round, and its legacy notice then follows.
func TestAHandOffIsNotHeldByAFleetIncident(t *testing.T) {
	t.Parallel()
	r := newSessionRig(t, recovery.Auto, true)
	fleet, err := r.c.incident("incident-open", "", "test/fleet", control.IncidentRequest{
		IncidentKey: control.IncidentKey{Class: string(recovery.Host), Cause: "sessions-lost", Host: "devbox", Generation: "g1"},
		Evidence:    &control.RecoveryEvidence{Summary: "devbox's tmux restarted"}})
	if err != nil {
		t.Fatal(err)
	}
	r.waits()
	r.window().State, r.window().Dialog = "waiting", true
	r.run(t, reconcile.StallWait+12*time.Minute, nil)
	var inc control.Incident
	for _, i := range r.incidents(t) {
		if i.Class == string(recovery.Session) {
			inc = i
		}
	}
	if inc.Parent != fleet.Incident.ID || inc.State != control.IncidentEscalated || r.h.calls() != 0 || !strings.Contains(inc.Escalation, "held at a dialog") {
		t.Fatalf("session incident %+v under %s", inc, fleet.Incident.ID)
	}
	if n := r.operatorNotes(t, "likely held at a dialog"); len(n) != 1 {
		t.Errorf("legacy dialog notices %q", n)
	}
}
