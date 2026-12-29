package control

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// alertsOf are the alerts at now, each as "id: entries | held".
func alertsOf(t *testing.T, s Service, now time.Time) []string {
	t.Helper()
	out := []string{}
	for _, a := range Alerts(readStuck(t, s, now)) {
		out = append(out, a.ID+": "+strings.Join(entryIDs(a.Entries), " ")+" | "+strings.Join(entryIDs(a.Held), " "))
	}
	return out
}

// Every reason but an open question is an alert of its own.
func TestEveryReasonIsAnAlertExceptAQuestion(t *testing.T) {
	t.Parallel()
	for _, reason := range StuckReasons {
		got := Alerts([]Stuck{{ID: "t1/" + reason, Item: "t1", Reason: reason}})
		if want := reason != StuckQuestion; (len(got) == 1) != want {
			t.Errorf("%s: alerts %+v", reason, got)
		} else if want && (got[0].ID != "t1/"+reason || !got[0].Owed()) {
			t.Errorf("%s: alert %+v", reason, got[0])
		}
	}
}

// Entries are one alert only where the records prove one cause.
func TestAlertsGroupOnlyByAProvenCause(t *testing.T) {
	t.Parallel()
	entry := func(id, shared string, on ...string) Stuck {
		item, reason, _ := strings.Cut(id, "/")
		return Stuck{ID: id, Item: item, Reason: reason, causes: []stuckCause{{shared: shared, on: on}}}
	}
	for name, tc := range map[string]struct {
		stuck []Stuck
		want  string
	}{
		"nothing":                         {nil, ""},
		"alike, with no cause named":      {[]Stuck{entry("t1/blocked", ""), entry("t2/blocked", "")}, "t1/blocked=t1/blocked+ t2/blocked=t2/blocked+"},
		"one cause named":                 {[]Stuck{entry("t1/refused", "h"), entry("t2/refused", "h"), entry("t3/refused", "g")}, "cause/h=t1/refused,t2/refused+ cause/g=t3/refused+"},
		"held by a failure":               {[]Stuck{entry("t2/blocked", "", "t1"), entry("t1/failed", "")}, "t1/failed=t1/failed+t2/blocked"},
		"held by one of a shared cause":   {[]Stuck{entry("t1/blocked", "c"), entry("t2/blocked", "c"), entry("t3/blocked", "", "t2")}, "cause/c=t1/blocked,t2/blocked+t3/blocked"},
		"held by two":                     {[]Stuck{entry("t1/failed", ""), entry("t2/failed", ""), entry("t3/blocked", "", "t1", "t2")}, "t1/failed=t1/failed+t3/blocked t2/failed=t2/failed+t3/blocked"},
		"held by one that tells nothing":  {[]Stuck{entry("t1/failed", ""), entry("t3/blocked", "", "t1", "p9")}, "t1/failed=t1/failed+ t3/blocked=t3/blocked+"},
		"held by one stuck for a session": {[]Stuck{entry("t1/waiting", ""), entry("t3/blocked", "", "t1")}, "t1/waiting=t1/waiting+ t3/blocked=t3/blocked+"},
		"each held by the other":          {[]Stuck{entry("t1/blocked", "", "t2"), entry("t2/blocked", "", "t1")}, "t1/blocked=t1/blocked+ t2/blocked=t2/blocked+"},
	} {
		var got []string
		for _, a := range Alerts(tc.stuck) {
			got = append(got, a.ID+"="+strings.Join(a.IDs(), ",")+"+"+strings.Join(entryIDs(a.Held), ","))
		}
		if out := strings.Join(got, " "); out != tc.want {
			t.Errorf("%s: %s, want %s", name, out, tc.want)
		}
	}
}

// A question about the refusals, or its answer, covers the entries that carry
// it, and only the refusal: an alert is owed for any other entry or cause.
func TestAQuestionCoversOnlyTheRefusalsItIsAbout(t *testing.T) {
	t.Parallel()
	refusal, other := stuckCause{shared: "h", start: true}, stuckCause{text: "Another."}
	entry := func(item string, question int, answered bool, causes ...stuckCause) Stuck {
		return Stuck{ID: item + "/blocked", Item: item, Reason: StuckBlocked, Question: question, Answered: answered, causes: causes}
	}
	for name, tc := range map[string]struct {
		stuck []Stuck
		owed  []bool
		first string
	}{
		"asked":                     {[]Stuck{entry("t1", 7, false, refusal)}, []bool{false}, "t1"},
		"answered":                  {[]Stuck{entry("t1", 0, true, refusal)}, []bool{false}, "t1"},
		"one asked, one answered":   {[]Stuck{entry("t1", 7, false, refusal), entry("t2", 0, true, refusal)}, []bool{false}, "t1"},
		"one asked, one not":        {[]Stuck{entry("t1", 7, false, refusal), entry("t2", 0, false, refusal)}, []bool{true}, "t2"},
		"asked, with another cause": {[]Stuck{entry("t1", 7, false, refusal, other)}, []bool{true}, "t1"},
		"answered, another cause":   {[]Stuck{entry("t1", 0, true, other)}, []bool{true}, "t1"},
		"asked, and the fleet's":    {[]Stuck{entry("t1", 7, false, refusal, stuckCause{shared: "f", fleet: true})}, []bool{true, false}, "t1"},
	} {
		var owed []bool
		alerts := Alerts(tc.stuck)
		for _, a := range alerts {
			owed = append(owed, a.Owed())
		}
		if !slices.Equal(owed, tc.owed) || alerts[0].Entries[0].Item != tc.first {
			t.Errorf("%s: owed %v, first %+v", name, owed, alerts[0].Entries[0])
		}
	}
}

// The records name the shared causes: a host that refuses a harness, and an item
// whose failure stops those after it.
func TestTheStoreProvesSharedCauses(t *testing.T) {
	t.Parallel()
	s := service(t)
	edit(t, s.Store, func(tx *Tx) {
		stuckWorld(tx)
		refusedOnMac(refusedForSetup)(tx)
		refusedAt("mac", RefusedWait{Since: stuckAt})(tx)
	})
	hour := stuckAt.Add(time.Hour)
	if got := alertsOf(t, s, hour); !slices.Equal(got, []string{"cause/refused/mac/h: t3/refused t5/refused | "}) {
		t.Errorf("one host's refusals: %q", got)
	}

	// Any other refusal is of the one execution, though it is on the same pair.
	s = service(t)
	edit(t, s.Store, func(tx *Tx) {
		stuckWorld(tx)
		refusedOnMac("transient")(tx)
		refusedAt("mac", RefusedWait{Since: stuckAt})(tx)
	})
	if got := alertsOf(t, s, hour); !slices.Equal(got, []string{"t3/refused: t3/refused | ", "cause/refused/mac/h: t5/refused | "}) {
		t.Errorf("a refusal of its own: %q", got)
	}

	// A failed task holds up the plan that waits on its plan.
	s = service(t)
	edit(t, s.Store, func(tx *Tx) {
		waitsOnAFailure(tx)
	})
	if got := alertsOf(t, s, hour); !slices.Equal(got, []string{"t3/failed: t3/failed | p8/blocked"}) {
		t.Errorf("a wait on a failed task: %q", got)
	}
}

// What the records say of one refusal in several ways is one cause: by one of
// the pairs that all refuse, and as what recovery gave up on. Work on an API key
// is refused for that key.
func TestWhichRefusalsAreOneCause(t *testing.T) {
	t.Parallel()
	hour := stuckAt.Add(time.Hour)
	for name, tc := range map[string]struct {
		change func(*Tx)
		want   []string
	}{
		"one of the pairs that refuse": {func(*Tx) {}, []string{"cause/refused/box/h+mac/h: t3/blocked t5/blocked | "}},
		"recovery gave up on one start": {func(tx *Tx) {
			tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: classDispatch, Cause: causeHeld, Target: "t5"}, Escalated: stuckAt, Escalation: "spent"})
		}, []string{"cause/refused/box/h+mac/h: t3/blocked t5/recovery | "}},
		"one runs on an API key": {func(tx *Tx) {
			changeItem(tx, "t5", func(it *Item) { it.APIKeyName = "team" })
		}, []string{"cause/refused/box/h+mac/h: t3/blocked | ", "cause/refused/box/h+mac/h/team: t5/blocked | "}},
	} {
		s := service(t)
		edit(t, s.Store, func(tx *Tx) {
			stuckWorld(tx)
			changeAttempt(tx, "a4", func(at *Attempt) { at.State, at.Reason, at.Ended = "ended", EndWaiting, stuckAt })
			refusedAt("mac", RefusedWait{Since: stuckAt})(tx)
			var causes []Cause
			for _, id := range []string{"t3", "t5"} {
				causes = append(causes, Cause{Item: id, Reason: StuckBlocked, Key: "placement/1", Refused: []string{"mac/h", "box/h"}, Since: stuckAt, Text: "No host."})
			}
			tx.putCauses("p2", causes, stuckAt)
			tc.change(tx)
		})
		if got := alertsOf(t, s, hour); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

func refusedOnMac(cause string) func(*Tx) {
	return dispatchingT3(func(at *Attempt) { at.Refusals, at.RefusedSince, at.Host, at.RefusalCause = 3, stuckAt, "mac", cause })
}

func waitsOnAFailure(tx *Tx) {
	stuckWorld(tx)
	changeItem(tx, "t3", func(it *Item) { it.State = "failed" })
	changeAttempt(tx, "a4", func(at *Attempt) { at.State, at.Reason, at.Ended = "ended", EndFailed, stuckAt })
	tx.PutItem(Item{ID: "p8", Kind: "plan", Repo: "r1", State: "planned", Title: "Later", After: []string{"p2"}, AfterNotice: "n", AfterSince: stuckAt})
}

// Incidents under one parent escalate each for its own reason: the parent says
// only which host incident was open when they began.
func TestSiblingIncidentsAreAlertsOfTheirOwn(t *testing.T) {
	t.Parallel()
	s := service(t)
	edit(t, s.Store, func(tx *Tx) {
		stuckWorld(tx)
		for i, id := range []string{"t3", "t5"} {
			tx.PutIncident(Incident{ID: []string{"i1", "i2"}[i], IncidentKey: IncidentKey{Class: "session", Cause: "idle", Target: id}, Parent: "i9", Escalated: stuckAt, Escalation: "spent",
				Rounds: make([]RecoveryRound, i+1), Actions: []RecoveryAction{{Action: "resume", Status: ActionVerified}, {Action: "restart", Status: ActionProposed}}})
		}
	})
	hour := stuckAt.Add(time.Hour)
	if got := alertsOf(t, s, hour); !slices.Equal(got, []string{"t3/recovery: t3/recovery | ", "t5/recovery: t5/recovery | "}) {
		t.Fatalf("siblings: %q", got)
	}
	got := readStuck(t, s, hour)
	if a, b := got[0].Tried, got[1].Tried; a != "1 diagnosis, resume (verified)" || b != "2 diagnoses, resume (verified)" {
		t.Errorf("recovery tried %q and %q", a, b)
	}
}

// A cause of the item's own is never told by the alert of another item: it
// takes the entry out of a refusal's alert and out of the one it waits on.
func TestASecondCauseIsAnAlertOfItsOwn(t *testing.T) {
	t.Parallel()
	own := func(tx *Tx, reason string) {
		tx.putCauses("p2", []Cause{{Item: "t5", Reason: reason, Key: "k", Since: stuckAt, Text: "Its own trouble.", Next: "engine updates t5"}}, stuckAt)
	}
	waits := func(tx *Tx) {
		stuckWorld(tx)
		changeItem(tx, "t3", func(it *Item) { it.State = "failed" })
		tx.PutAttempt(Attempt{ID: "a5", Item: "t5", State: "ended", Reason: EndWaiting, Ended: stuckAt})
		changeItem(tx, "t5", func(it *Item) {
			it.Attempt, it.Depends, it.AfterNotice, it.AfterSince = "a5", []string{"t3"}, "n", stuckAt
		})
	}
	for name, tc := range map[string]struct {
		cause func(*Tx)
		want  []string
	}{
		"beside a refusal": {func(tx *Tx) {
			stuckWorld(tx)
			refusedOnMac(refusedForSetup)(tx)
			refusedAt("mac", RefusedWait{Since: stuckAt})(tx)
			own(tx, StuckRefused)
		}, []string{"cause/refused/mac/h: t3/refused | ", "t5/refused: t5/refused | "}},
		"a wait alone":  {waits, []string{"t3/failed: t3/failed | t5/blocked"}},
		"beside a wait": {func(tx *Tx) { waits(tx); own(tx, StuckBlocked) }, []string{"t3/failed: t3/failed | ", "t5/blocked: t5/blocked | "}},
	} {
		s := service(t)
		edit(t, s.Store, tc.cause)
		got := alertsOf(t, s, stuckAt.Add(time.Hour))
		slices.Sort(got)
		slices.Sort(tc.want)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}

// A cause of the whole fleet rings apart from what else holds the item, and a
// question about the item's start does not cover it.
func TestAFleetCauseIsAnAlertBesideTheItemsOwn(t *testing.T) {
	t.Parallel()
	s := service(t)
	now := stuckAt
	s.Now = func() time.Time { return now }
	hour := stuckAt.Add(time.Hour)
	edit(t, s.Store, func(tx *Tx) {
		stuckWorld(tx)
		changeAttempt(tx, "a9", func(at *Attempt) { at.State = "dispatching" })
		tx.PutUpdate(Update{ID: 21, Host: "mac", Kind: "ask", Recipient: "operator", RequiresReply: true, At: stuckAt, Body: "Stop?"})
		tx.PutHost("mac", HostRecord{Refusals: map[string]RefusedAsk{"h": {Items: map[string]RefusedWait{"p2": {Since: hour, Question: 21}}}}})
	})
	for ; !now.After(hour); now = now.Add(SchedulerFailLimit / 2) {
		if err := s.PassFailed(errors.New("disk full"), false); err != nil {
			t.Fatal(err)
		}
	}
	if entry := readStuck(t, s, hour)[0]; entry.Question != 0 {
		t.Errorf("the question covers the entry: %+v", entry)
	}
	alone := Alerts(readStuck(t, s, hour))
	if len(alone) != 1 || alone[0].ID != "cause/scheduler" || !alone[0].Owed() || alone[0].Entries[0].ID != "p2/blocked" {
		t.Fatalf("beside a question about its start: %+v", alone)
	}
	edit(t, s.Store, func(tx *Tx) {
		tx.putCauses("p2", []Cause{{Item: "p2", Reason: StuckBlocked, Key: "k", Since: stuckAt.Add(-time.Hour), Text: "Its own trouble.", Next: "engine updates p2"}}, stuckAt)
	})
	both := Alerts(readStuck(t, s, hour))
	if len(both) != 2 {
		t.Fatalf("beside a cause of its own: %+v", both)
	}
	fleet, own := both[0], both[1]
	if fleet.ID != "cause/scheduler" || fleet.Entries[0].Next != "engine server status" || strings.Contains(fleet.Entries[0].Text, "own trouble") || slices.Contains(fleet.IDs(), "p2/blocked") || !fleet.Owed() || fleet.Entries[0].Question != 0 {
		t.Errorf("the fleet's: %+v", fleet)
	}
	if own.ID != "p2/blocked" || own.Entries[0].Next != "engine updates p2" || strings.Contains(own.Entries[0].Text, "scheduler") || !own.Owed() {
		t.Errorf("its own: %+v", own)
	}

	// Two of the fleet's are two alerts, and none for the plan. One that recovery
	// gave up on is in the fleet's alert too.
	edit(t, s.Store, func(tx *Tx) {
		tx.putCauses("p2", []Cause{{Item: "p2", Reason: StuckBlocked, Key: "configuration", Shared: "configuration", Since: stuckAt, Text: "Unreadable.", Next: "engine setup"}}, stuckAt)
	})
	if got := alertsOf(t, s, hour); !slices.Equal(got, []string{"cause/configuration: p2/blocked | ", "cause/scheduler: p2/blocked | "}) {
		t.Errorf("two of the fleet's: %q", got)
	}
	edit(t, s.Store, func(tx *Tx) {
		tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: "session", Cause: "idle", Target: "p2"}, Escalated: stuckAt, Escalation: "spent"})
		tx.putCauses("p2", nil, stuckAt)
	})
	got := alertsOf(t, s, hour)
	if slices.Sort(got); !slices.Equal(got, []string{"cause/scheduler: p2/recovery/scheduler | ", "p2/recovery: p2/recovery | "}) {
		t.Errorf("beside what recovery gave up on: %q", got)
	}
	edit(t, s.Store, func(tx *Tx) {
		tx.putCauses("p2", []Cause{{Item: "p2", Reason: StuckBlocked, Key: "k", Since: stuckAt, Text: "Its own trouble.", Next: "engine updates p2"}}, stuckAt)
	})
	for _, a := range Alerts(readStuck(t, s, hour)) {
		if e := a.Entries[0]; a.ID == "p2/recovery" && (e.Next != "engine updates p2" || !strings.Contains(e.Text, "gave up")) {
			t.Errorf("recovery's, with what it gave up on: %+v", e)
		}
	}
}

// The operator who waits on a refusal still hears of the item's next problem.
func TestAnAnswerDoesNotCoverALaterProblem(t *testing.T) {
	t.Parallel()
	s := service(t)
	edit(t, s.Store, func(tx *Tx) {
		stuckWorld(tx)
		tx.PutUpdate(Update{ID: 21, Host: "devbox", Kind: "ask", Recipient: "operator", RequiresReply: true, At: stuckAt, Body: "Stop?"})
		tx.PutUpdate(Update{ID: 22, Kind: "resolved", ReplyTo: 21, Body: ChoiceWaitFix})
		tx.PutHost("devbox", HostRecord{Refusals: map[string]RefusedAsk{"h": {Items: map[string]RefusedWait{"t3": {Since: stuckAt, Question: 21, Acted: true}}}}})
		dispatchingT3(func(at *Attempt) { at.Refusals, at.RefusedSince = 3, stuckAt })(tx)
	})
	hour := stuckAt.Add(time.Hour)
	if got := Alerts(readStuck(t, s, hour)); len(got) != 1 || got[0].Owed() || !got[0].Entries[0].Answered {
		t.Fatalf("the refusal: %+v", got)
	}
	edit(t, s.Store, func(tx *Tx) {
		changeAttempt(tx, "a4", func(at *Attempt) { at.Refusals, at.RefusedSince, at.Launching = 0, time.Time{}, true })
	})
	got := Alerts(readStuck(t, s, hour))
	if !slices.ContainsFunc(got, func(a Alert) bool {
		return a.Owed() && strings.Contains(a.Entries[0].Next+a.Entries[0].Text, "no known outcome")
	}) {
		t.Errorf("a launch with no known outcome: %+v", got)
	}
}

// Passes that fail leave every coordinated plan stuck on one cause, from the
// first failure, until a pass succeeds.
func TestFailingPassesAreOneAlertUntilOneSucceeds(t *testing.T) {
	t.Parallel()
	s := service(t)
	now, gap := stuckAt, false
	s.Now = func() time.Time { return now }
	edit(t, s.Store, func(tx *Tx) {
		stuckWorld(tx)
		tx.PutItem(Item{ID: "p7", Kind: "plan", Repo: "r1", State: "planned", Title: "Other", Coordinating: true, ApprovedVersion: 1, Attempt: "a9"})
	})
	failed := func(why string) {
		t.Helper()
		if err := s.PassFailed(errors.New(why), gap); err != nil {
			t.Fatal(err)
		}
	}
	failed("disk full")
	now = now.Add(SchedulerFailLimit - time.Second)
	failed("disk <full>\nstill")
	if got := readStuck(t, s, now.Add(time.Hour)); len(got) != 0 {
		t.Fatalf("an hour with no pass counts: %+v", got)
	}
	if got := readStuck(t, s, now); len(got) != 0 {
		t.Fatalf("stuck before the limit: %+v", got)
	}
	now = now.Add(time.Second)
	failed("disk <full>\nstill")
	if got := alertsOf(t, s, now); !slices.Equal(got, []string{"cause/scheduler: p2/blocked p7/blocked | "}) {
		t.Fatalf("at the limit: %q", got)
	}
	if got := readStuck(t, s, now)[0]; !strings.Contains(got.Text, "disk <full>") || got.Next != "engine server status" || !got.Since.Equal(stuckAt) {
		t.Errorf("entry %+v", got)
	}
	for range 2 {
		if err := s.PassSucceeded(); err != nil {
			t.Fatal(err)
		}
		if got := readStuck(t, s, now); len(got) != 0 {
			t.Fatalf("a pass succeeded: %+v", got)
		}
	}
	failed("again")
	now, gap = now.Add(SchedulerFailLimit), true
	failed("again, after the server was down")
	if got := readStuck(t, s, now); len(got) != 0 {
		t.Errorf("a spell went on through the time with no pass: %+v", got)
	}
	for _, gap = range []bool{false, true} { // one long pass, then the server down
		now = now.Add(SchedulerFailLimit)
		if failed("again"); len(alertsOf(t, s, now)) != 1 {
			t.Errorf("gap %v: a spell that the plans are stuck by did not stand", gap)
		}
	}
	_ = s.Store.Close()
	if s.PassSucceeded() == nil || s.PassFailed(context.DeadlineExceeded, false) == nil {
		t.Error("a store that does not read was not reported")
	}
}

func TestWhichRoundCallsNeedTheOperator(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		call RoundCall
		want bool
	}{
		{"a round to decide on", RoundCall{Kind: RoundInvites}, true},
		{"a prompt", RoundCall{Kind: RoundAsks}, true},
		{"a planning session", RoundCall{Kind: PlanningInvites}, false},
		{"late with no session", RoundCall{Kind: RoundIsLate}, true},
		{"late, being prepared", RoundCall{Kind: RoundIsLate, Session: "a1"}, false},
		{"late, then closed", RoundCall{Kind: RoundIsLate, Round: Round{Closed: true}}, false},
		{"unknown", RoundCall{}, false},
	} {
		if got := tc.call.Actionable(); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
}

// The question about a refused start covers what follows from it: no host left
// to place the item on, and recovery that gave up on the start.
func TestAStartsQuestionCoversWhatFollowsFromTheRefusal(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		cause func(*Tx)
		owed  bool
	}{
		"no host to place it on": {func(tx *Tx) {
			tx.putCauses("p2", []Cause{{Item: "t5", Reason: StuckBlocked, Key: "placement/1", Refused: []string{"box/h", "mac/h"}, Since: stuckAt, Text: "No host."}}, stuckAt)
		}, false},
		"no host for another reason": {func(tx *Tx) {
			tx.putCauses("p2", []Cause{{Item: "t5", Reason: StuckBlocked, Key: "placement/1", Since: stuckAt, Text: "Signed out."}}, stuckAt)
		}, true},
		"another pair's refusal": {func(tx *Tx) {
			tx.putCauses("p2", []Cause{{Item: "t5", Reason: StuckBlocked, Key: "placement/1", Refused: []string{"box/h"}, Since: stuckAt, Text: "No host."}}, stuckAt)
		}, true},
		"another block": {func(tx *Tx) {
			tx.putCauses("p2", []Cause{{Item: "t5", Reason: StuckBlocked, Key: "push/1", Since: stuckAt, Text: "No push."}}, stuckAt)
		}, true},
		"recovery gave up on the start": {func(tx *Tx) {
			tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: classDispatch, Cause: causeRefused, Target: "t5"}, Escalated: stuckAt, Escalation: "spent"})
		}, false},
		"recovery gave up on an unknown launch": {func(tx *Tx) {
			tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: classDispatch, Cause: "launch-uncertain", Target: "t5"}, Escalated: stuckAt, Escalation: "spent"})
		}, true},
		"recovery gave up on its session": {func(tx *Tx) {
			tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: "session", Cause: "idle", Target: "t5"}, Escalated: stuckAt, Escalation: "spent"})
		}, true},
	} {
		s := service(t)
		edit(t, s.Store, func(tx *Tx) {
			stuckWorld(tx)
			tx.PutUpdate(Update{ID: 21, Host: "mac", Kind: "ask", Recipient: "operator", RequiresReply: true, At: stuckAt, Body: "Stop?"})
			refusedAt("mac", RefusedWait{Since: stuckAt, Question: 21})(tx)
			tc.cause(tx)
		})
		if got := Alerts(readStuck(t, s, stuckAt.Add(time.Hour))); len(got) != 1 || got[0].Owed() != tc.owed {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
