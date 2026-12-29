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
	covered.Question, waited.Answered, waited.Folded = 7, true, []string{"t2/blocked"}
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
	if a.Question() != 7 || !a.Answered() || !slices.Equal(a.IDs(), []string{"t2/refused", "t2/blocked", "t1/refused"}) {
		t.Errorf("a shared cause with a question: %d, answered %v, tells %v", a.Question(), a.Answered(), a.IDs())
	}
}

// The records name the shared causes: a host that refuses a harness, a parent
// incident, and an item whose failure stops those after it.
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

	s = service(t)
	edit(t, s.Store, func(tx *Tx) {
		stuckWorld(tx)
		for i, id := range []string{"t3", "t5"} {
			tx.PutIncident(Incident{ID: []string{"i1", "i2"}[i], IncidentKey: IncidentKey{Class: "session", Cause: "idle", Target: id}, Parent: "i9", Escalated: stuckAt, Escalation: "spent",
				Rounds: make([]RecoveryRound, i+1), Actions: []RecoveryAction{{Action: "resume", Status: ActionVerified}, {Action: "restart", Status: ActionProposed}}})
		}
		tx.PutItem(Item{ID: "p8", Kind: "plan", Repo: "r1", State: "planned", Title: "Later", After: []string{"t5"}, AfterNotice: "n", AfterSince: stuckAt})
	})
	got := readStuck(t, s, hour)
	alerts := Alerts(got)
	if len(alerts) == 0 || alerts[0].ID != "cause/incident/i9" || len(alerts[0].Entries) != 2 {
		t.Fatalf("one parent incident: %+v", got)
	}
	if a, b := alerts[0].Entries[0].Tried, alerts[0].Entries[1].Tried; a != "1 diagnosis, resume (verified)" || b != "2 diagnoses, resume (verified)" {
		t.Errorf("recovery tried %q and %q", a, b)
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
