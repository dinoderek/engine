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
		} else if want && (got[0].ID != "t1/"+reason || got[0].Question() != 0 || got[0].Answered()) {
			t.Errorf("%s: alert %+v", reason, got[0])
		}
	}
}

// Entries are one alert only where the records prove one cause.
func TestAlertsGroupOnlyByAProvenCause(t *testing.T) {
	t.Parallel()
	entry := func(id, shared string, on ...string) Stuck {
		item, reason, _ := strings.Cut(id, "/")
		return Stuck{ID: id, Item: item, Reason: reason, Shared: shared, On: on}
	}
	covered, waited := entry("t1/refused", "h"), entry("t2/refused", "h")
	covered.Question, waited.Answered = 7, true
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
	a := Alerts([]Stuck{waited, covered})[0]
	if a.Question() != 7 || !a.Answered() || !slices.Equal(a.IDs(), []string{"t2/refused", "t1/refused"}) {
		t.Errorf("a shared cause with a question: %d, answered %v, tells %v", a.Question(), a.Answered(), a.IDs())
	}
}

// The records name the shared causes: a host that refuses a harness, and an item
// whose failure stops those after it.
func TestTheStoreProvesSharedCauses(t *testing.T) {
	t.Parallel()
	s := service(t)
	edit(t, s.Store, func(tx *Tx) {
		stuckWorld(tx)
		dispatchingT3(func(at *Attempt) { at.Refusals, at.RefusedSince, at.Host = 3, stuckAt, "mac" })(tx)
		refusedAt("mac", RefusedWait{Since: stuckAt})(tx)
	})
	hour := stuckAt.Add(time.Hour)
	if got := alertsOf(t, s, hour); !slices.Equal(got, []string{"cause/refused/mac/h: t3/refused t5/refused | "}) {
		t.Errorf("one host's refusals: %q", got)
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
			dispatchingT3(func(at *Attempt) { at.Refusals, at.RefusedSince, at.Host = 3, stuckAt, "mac" })(tx)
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
	s.Now = func() time.Time { return stuckAt }
	hour := stuckAt.Add(time.Hour)
	edit(t, s.Store, func(tx *Tx) {
		stuckWorld(tx)
		changeAttempt(tx, "a9", func(at *Attempt) { at.State = "dispatching" })
		tx.PutUpdate(Update{ID: 21, Host: "mac", Kind: "ask", Recipient: "operator", RequiresReply: true, At: stuckAt, Body: "Stop?"})
		tx.PutHost("mac", HostRecord{Refusals: map[string]RefusedAsk{"h": {Items: map[string]RefusedWait{"p2": {Since: hour, Question: 21}}}}})
	})
	if err := s.PassFailed(errors.New("disk full")); err != nil {
		t.Fatal(err)
	}
	if entry := readStuck(t, s, hour)[0]; entry.Question != 0 {
		t.Errorf("the question covers the entry: %+v", entry)
	}
	alone := Alerts(readStuck(t, s, hour))
	if len(alone) != 1 || alone[0].ID != "cause/scheduler" || alone[0].Question() != 0 || alone[0].Entries[0].ID != "p2/blocked" {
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
	if fleet.ID != "cause/scheduler" || fleet.Entries[0].Next != "engine server status" || strings.Contains(fleet.Entries[0].Text, "own trouble") || slices.Contains(fleet.IDs(), "p2/blocked") {
		t.Errorf("the fleet's: %+v", fleet)
	}
	if own.ID != "p2/blocked" || own.Entries[0].Next != "engine updates p2" || own.Question() != 21 {
		t.Errorf("its own: %+v", own)
	}
}

// Passes that fail leave every coordinated plan stuck on one cause, from the
// first failure, until a pass succeeds.
func TestFailingPassesAreOneAlertUntilOneSucceeds(t *testing.T) {
	t.Parallel()
	s := service(t)
	now := stuckAt
	s.Now = func() time.Time { return now }
	edit(t, s.Store, func(tx *Tx) {
		stuckWorld(tx)
		tx.PutItem(Item{ID: "p7", Kind: "plan", Repo: "r1", State: "planned", Title: "Other", Coordinating: true, ApprovedVersion: 1, Attempt: "a9"})
	})
	failed := func(why string) {
		t.Helper()
		if err := s.PassFailed(errors.New(why)); err != nil {
			t.Fatal(err)
		}
	}
	failed("disk full")
	now = now.Add(SchedulerFailLimit - time.Second)
	failed("disk <full>\nstill")
	if got := readStuck(t, s, now); len(got) != 0 {
		t.Fatalf("stuck before the limit: %+v", got)
	}
	now = now.Add(time.Second)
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
	if got := readStuck(t, s, now.Add(SchedulerFailLimit-time.Second)); len(got) != 0 {
		t.Errorf("a new spell began with the old one: %+v", got)
	}
	_ = s.Store.Close()
	if s.PassSucceeded() == nil || s.PassFailed(context.DeadlineExceeded) == nil {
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
