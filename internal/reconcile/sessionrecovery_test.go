package reconcile

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
)

// sessionCauses are the session trigger's observations in v, as
// "target cause" lines.
func sessionCauses(v View) []string {
	var out []string
	for _, o := range (SessionTrigger{}).Observe(v) {
		out = append(out, o.Target+" "+o.Cause)
	}
	return out
}

// unclaimed is a live session started d before t0 whose state is unknown.
func unclaimed(d time.Duration) Session {
	s := working()
	s.Spawned = t0.Add(-d)
	return s
}

// The trigger observes a session exactly where the legacy rules would
// notice it: unclaimed after ClaimWait, waiting StallWait outside a hard
// stop and the merge queue, quiet QuietWait while claimed, and a planner's
// stall or quiet; a told session too, since recovery replaces the telling.
func TestSessionTriggerObservesWhatTheLegacyRulesNotice(t *testing.T) {
	stopped := with(task(2, "running"), waiting(StallWait))
	stopped.Stopped = true
	asking := with(task(2, "running"), waiting(StallWait))
	asking.Question = 7
	merging := with(task(2, "in-review"), waiting(StallWait))
	merging.Merge = &control.Update{ID: 1}
	limited := waiting(StallWait)
	limited.ResetsAt = t0.Add(time.Hour).Unix()
	rejected := waiting(StallWait)
	rejected.APIKeyRejected = true
	told := waiting(StallWait)
	told.StallNoted = told.WaitingSince
	unknown := waiting(StallWait)
	unknown.Unknown = true
	parked, denied, lapsed := waiting(StallWait), waiting(StallWait), waiting(StallWait)
	parked.EngineWait = control.EngineWait{Reason: control.WaitFinalTurn, Request: 1}
	denied.Denial = &hostops.Denial{At: denied.WaitingSince}
	lapsed.EngineWait = control.EngineWait{Request: 1, Message: 2}
	for _, tc := range []struct {
		name string
		v    View
		want []string
	}{
		{"unclaimed after ClaimWait", view(plan("planned"), with(task(2, "todo"), unclaimed(ClaimWait))), []string{"t2 " + CauseUnclaimed}},
		{"unclaimed before ClaimWait", view(plan("planned"), with(task(2, "todo"), unclaimed(ClaimWait-time.Second))), nil},
		{"stalled", view(plan("planned"), with(task(2, "running"), waiting(StallWait))), []string{"t2 " + CauseStalled}},
		{"stalled but told", view(plan("planned"), with(task(2, "running"), told)), []string{"t2 " + CauseStalled}},
		{"waiting under StallWait", view(plan("planned"), with(task(2, "running"), waiting(StallWait-time.Second))), nil},
		{"quiet", view(plan("planned"), with(task(2, "running"), quietWorking(QuietWait))), []string{"t2 " + CauseQuiet}},
		{"at a question", view(plan("planned"), asking), nil},
		{"stopped", view(plan("planned"), stopped), nil},
		{"waiting on its merge", view(plan("planned"), merging), nil},
		{"waiting on engine", view(plan("planned"), with(task(2, "running"), parked)), nil},
		{"charged for its message", view(plan("planned"), with(task(2, "running"), lapsed)), []string{"t2 " + CauseStalled}},
		{"denied permission", view(plan("planned"), with(task(2, "running"), denied)), []string{"t2 " + CauseStalled}},
		{"at a usage limit", view(plan("planned"), with(task(2, "running"), limited)), nil},
		{"key rejected", view(plan("planned"), with(task(2, "running"), rejected)), nil},
		{"unknown host", view(plan("planned"), with(task(2, "running"), unknown)), nil},
		{"done", view(plan("planned"), with(task(2, "done"), waiting(StallWait))), nil},
		{"planner stalled", view(with(plan("approved"), waiting(StallWait))), []string{"p1 " + CauseStalled}},
		{"planner quiet", view(with(plan("approved"), quietWorking(QuietWait))), []string{"p1 " + CauseQuiet}},
		{"planner at a question", func() View { p := with(plan("approved"), waiting(StallWait)); p.Question = 3; return view(p) }(), nil},
		{"planner of a planned plan", view(with(plan("planned"), waiting(StallWait))), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := sessionCauses(tc.v); !slices.Equal(got, tc.want) {
				t.Errorf("observed %q, want %q", got, tc.want)
			}
		})
	}
}

// An observation is keyed by the item's attempt, and its summary changes
// only with the wait, stretch of quiet or hold, never with age.
func TestSessionObservationChangesOnlyWithItsEvidence(t *testing.T) {
	v := view(plan("planned"), with(task(2, "running"), waiting(StallWait)))
	o := (SessionTrigger{}).Observe(v)[0]
	if o.Generation != "a2" || o.Attempt != "a2" || o.Class != string(recovery.Session) || !slices.Contains(o.Evidence.Refs, "session:t2") {
		t.Fatalf("observation %+v", o)
	}
	v.Now = v.Now.Add(time.Hour)
	if later := (SessionTrigger{}).Observe(v)[0]; later.Evidence.Summary != o.Evidence.Summary {
		t.Errorf("summary aged: %q then %q", o.Evidence.Summary, later.Evidence.Summary)
	}
	v.Tasks[0].Session.Dialog, v.Tasks[0].Session.Waiting = true, false
	if held := (SessionTrigger{}).Observe(v)[0]; !strings.Contains(held.Evidence.Summary, "held at a dialog") {
		t.Errorf("a dialog is no new evidence: %q", held.Evidence.Summary)
	}
}

// An unclaimed session's summary changes with a hold, not as the session
// flips between working and waiting, which would spend rounds.
func TestUnclaimedSummaryChangesOnlyWithAHold(t *testing.T) {
	s := unclaimed(ClaimWait)
	v := view(plan("planned"), with(task(2, "todo"), s))
	first := (SessionTrigger{}).Observe(v)[0].Evidence.Summary
	v.Tasks[0].Session.Working = true
	if working := (SessionTrigger{}).Observe(v)[0].Evidence.Summary; working != first {
		t.Errorf("working is new evidence: %q then %q", first, working)
	}
	v.Tasks[0].Session.Working, v.Tasks[0].Session.Dialog = false, true
	if held := (SessionTrigger{}).Observe(v)[0].Evidence.Summary; !strings.Contains(held, "held at a dialog") {
		t.Errorf("a dialog is no new evidence: %q", held)
	}
}

// Only the observed attempt's notice of the observation's cause is
// replaced: the stall notice for an unclaimed or stalled session, the quiet
// notice for a quiet one.
func TestSessionTriggerReplacesItsCausesNotice(t *testing.T) {
	stall := Action{Kind: Notice, Item: "t2", Attempt: "a2", Key: "stall/a2/100"}
	quietA := Action{Kind: Notice, Item: "t2", Attempt: "a2", Key: "quiet/a2/100"}
	for _, tc := range []struct {
		cause string
		a     Action
		want  bool
	}{
		{CauseUnclaimed, stall, true},
		{CauseStalled, stall, true},
		{CauseStalled, quietA, false},
		{CauseQuiet, quietA, true},
		{CauseQuiet, stall, false},
		{CauseStalled, Action{Kind: Notice, Item: "t2", Attempt: "a1", Key: "stall/a1/100"}, false},
		{CauseStalled, Action{Kind: Notice, Item: "t3", Attempt: "a2", Key: "stall/a2/100"}, false},
		{CauseStalled, Action{Kind: Release, Item: "t2", Attempt: "a2", Key: "stall/a2/100"}, false},
	} {
		o := Observation{IncidentKey: control.IncidentKey{Cause: tc.cause, Target: "t2"}, Attempt: "a2"}
		if got := (SessionTrigger{}).Replaces(o, tc.a); got != tc.want {
			t.Errorf("%s replaces %+v: %v, want %v", tc.cause, tc.a, got, tc.want)
		}
	}
}

// A wake is refused for every session that does not take typed input
// safely, whatever a decision says.
func TestWakesOnlyAnIdleReceptiveSession(t *testing.T) {
	dialog := waiting(StallWait)
	dialog.Waiting, dialog.Dialog = false, true
	denied := waiting(StallWait)
	denied.Denial = &hostops.Denial{At: denied.WaitingSince, Tool: "Bash", Decision: "deny"}
	signedOut := waiting(StallWait)
	signedOut.SignedOut, signedOut.Harness = true, "claude"
	asking := with(task(2, "running"), waiting(StallWait))
	asking.Question = 4
	stopped := with(task(2, "running"), waiting(StallWait))
	stopped.Stopped = true
	merging := with(task(2, "running"), waiting(StallWait))
	merging.Merge = &control.Update{ID: 1}
	dead := waiting(StallWait)
	dead.Live = false
	for _, tc := range []struct {
		name string
		t    Item
		want string
	}{
		{"idle", with(task(2, "running"), waiting(StallWait)), ""},
		{"only a background job", with(task(2, "running"), background(StallWait)), ""},
		{"working in a turn", with(task(2, "running"), quietWorking(QuietWait)), "not idle"},
		{"at a dialog", with(task(2, "running"), dialog), "dialog"},
		{"after a denial", with(task(2, "running"), denied), "Permission hard stop"},
		{"signed out", with(task(2, "running"), signedOut), "signed out"},
		{"at a question", asking, "hard stop or question"},
		{"stopped", stopped, "stopped"},
		{"waiting on its merge", merging, "merge"},
		{"dead", with(task(2, "running"), dead), "no live session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := view(plan("planned"), tc.t).Wakes("t2")
			if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, tc.want) {
				t.Errorf("Wakes: %q, want %q", got, tc.want)
			}
		})
	}
	if got := view(plan("planned")).Wakes("t9"); !strings.Contains(got, "no longer in plan") {
		t.Errorf("an item gone: %q", got)
	}
}

// A session at a dialog, after a permission denial or with its harness
// signed out goes to the operator with no diagnosis, the reason naming
// what holds it; a plain wait, or another execution's, does not.
func TestOperatorOnlySessions(t *testing.T) {
	inc := control.Incident{IncidentKey: control.IncidentKey{Class: string(recovery.Session), Cause: CauseStalled, Target: "t2", Generation: "a2"}}
	denied := waiting(StallWait)
	denied.Denial = &hostops.Denial{At: denied.WaitingSince, Tool: "Bash", Input: json.RawMessage(`{"command":"git push --force"}`), Decision: "deny", Reason: "force push"}
	dialog := waiting(StallWait)
	dialog.Waiting, dialog.Dialog = false, true
	signedOut := waiting(StallWait)
	signedOut.SignedOut, signedOut.Harness = true, "claude"
	for _, tc := range []struct {
		name string
		s    Session
		gen  string
		want []string
	}{
		{"plain wait", waiting(StallWait), "a2", nil},
		{"dialog", dialog, "a2", []string{"held at a dialog"}},
		{"denial", denied, "a2", []string{"Permission hard stop", "Bash", "git push --force", "force push"}},
		{"signed out", signedOut, "a2", []string{"signed out", "claude"}},
		{"another execution", dialog, "a1", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inc := inc
			inc.Generation = tc.gen
			got := (SessionTrigger{}).OperatorOnly(view(plan("planned"), with(task(2, "running"), tc.s)), inc)
			if len(tc.want) == 0 && got != "" {
				t.Fatalf("handed off: %q", got)
			}
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Errorf("%q lacks %q", got, w)
				}
			}
		})
	}
}

// A wake recovers an unclaimed session once it claims, any other once
// its session writes an update after the wake's intent; transcript
// activity alone, which the typed pointer moves, never does. A restart or
// move is verified as replaced.
func TestSessionWakeVerification(t *testing.T) {
	wake := control.RecoveryAction{Action: string(recovery.Wake), Applied: t0.Add(-time.Minute), Seen: control.ActionSeen{Attempt: "a2", Update: 40}}
	stalledInc := control.Incident{IncidentKey: control.IncidentKey{Cause: CauseStalled, Target: "t2"}}
	echoed := waiting(StallWait)
	echoed.LastActivity = t0
	wrote := func(n int) Item { x := with(task(2, "running"), echoed); x.NewestUpdate = n; return x }
	for _, tc := range []struct {
		name string
		inc  control.Incident
		t    Item
		want bool
	}{
		{"an update after the wake", stalledInc, wrote(41), true},
		{"only activity after the wake", stalledInc, wrote(40), false},
		{"claimed after an unclaimed wake", control.Incident{IncidentKey: control.IncidentKey{Cause: CauseUnclaimed, Target: "t2"}}, wrote(0), true},
		{"another execution", stalledInc, func() Item { x := wrote(41); x.Current.ID = "a3"; return x }(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, found := (SessionTrigger{}).Verified(view(plan("planned"), tc.t), tc.inc, wake); got != tc.want {
				t.Errorf("verified %v (%s), want %v", got, found, tc.want)
			}
		})
	}
	restart := control.RecoveryAction{Action: string(recovery.Restart), Seen: control.ActionSeen{Attempt: "a2", Host: "devbox"}}
	if ok, found := (SessionTrigger{}).Verified(view(plan("planned"), with(task(2, "running"), waiting(StallWait))), stalledInc, restart); ok || !strings.Contains(found, "no new session") {
		t.Errorf("a restart with the old session running: %v, %s", ok, found)
	}
}

// A decision is refused once its cause is no longer observed, and a wake
// once its session no longer takes one.
func TestSessionRecheck(t *testing.T) {
	stalled := view(plan("planned"), with(task(2, "running"), waiting(StallWait)))
	d := Decision{Item: "t2", Cause: CauseStalled, Action: recovery.Wake}
	if why := (SessionTrigger{}).Recheck(stalled, d); why != "" {
		t.Errorf("a stalled session's wake refused: %s", why)
	}
	if why := (SessionTrigger{}).Recheck(stalled, Decision{Item: "t2", Cause: CauseQuiet, Action: recovery.Restart}); !strings.Contains(why, "no longer observed") {
		t.Errorf("another cause: %q", why)
	}
	bg := view(plan("planned"), with(task(2, "running"), quietWorking(QuietWait)))
	if why := (SessionTrigger{}).Recheck(bg, Decision{Item: "t2", Cause: CauseQuiet, Action: recovery.Wake}); !strings.Contains(why, "not idle") {
		t.Errorf("a wake into a turn: %q", why)
	}
}

// A class's once-per-incident action leaves the bundle's allowed actions
// once the incident records it as more than a proposal.
func TestEvidenceAllowsAWakeOncePerIncident(t *testing.T) {
	p := recovery.Effective(recovery.Settings{Mode: recovery.Auto})
	v := view(plan("planned"), with(task(2, "running"), waiting(StallWait)))
	inc := control.Incident{ID: "i1", IncidentKey: control.IncidentKey{Class: string(recovery.Session), Cause: CauseStalled, Target: "t2", Generation: "a2"}}
	if b := v.Evidence(inc, p, EvidenceInput{}); !slices.Contains(b.Allowed, recovery.Wake) {
		t.Fatalf("allowed %v", b.Allowed)
	}
	inc.Actions = []control.RecoveryAction{{Action: string(recovery.Wake), Status: control.ActionProposed}}
	if b := v.Evidence(inc, p, EvidenceInput{}); !slices.Contains(b.Allowed, recovery.Wake) {
		t.Errorf("a proposal used the wake: %v", b.Allowed)
	}
	inc.Actions[0].Status = control.ActionFailed
	if b := v.Evidence(inc, p, EvidenceInput{}); slices.Contains(b.Allowed, recovery.Wake) || !slices.Contains(b.Allowed, recovery.Restart) {
		t.Errorf("after a wake: %v", b.Allowed)
	}
	inc.Class = string(recovery.Merge)
	if b := v.Evidence(inc, p, EvidenceInput{}); !slices.Contains(b.Allowed, recovery.Wake) {
		t.Errorf("the merge class wakes again: %v", b.Allowed)
	}
}
