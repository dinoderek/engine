package control

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// Recovery that gave up on what no longer stands is no alert until its incident
// closes: the pass that found the end closes it later.
func TestWhatEndedIsNoAlertWhileItsIncidentIsOpen(t *testing.T) {
	t.Parallel()
	start := Cause{Item: "t3", Reason: StuckBlocked, Key: "placement/1", Ways: []string{"w"}, Text: "No host.", Next: "engine host status"}
	wait := Cause{Item: "t3", Reason: StuckWaiting, Key: "stall/a4/1", Attempt: "a4", Ways: []string{"w"}, Text: "It waits, signed out.", Next: "engine setup"}
	again := wait
	again.Key, again.Ways, again.Text, again.Next = "stall/a4/2", nil, "It waits.", "engine attach t3"
	other := Cause{Item: "t3", Reason: StuckBlocked, Key: "push/1", Text: "No push.", Next: "engine updates t3"}
	fleet := Cause{Item: "t3", Reason: StuckBlocked, Key: "configuration", Shared: "configuration", Text: "Unreadable.", Next: "engine setup"}
	const shared, own = "cause/w: t3/recovery | ", "t3/recovery: t3/recovery | "
	for name, tc := range map[string]struct {
		class, cause  string
		escalated     bool
		queued        bool
		first, second []Cause
		before, after []string
		text, next    string
	}{
		"a start held no more":              {classDispatch, causeHeld, true, false, []Cause{start}, nil, []string{shared}, nil, "", ""},
		"a wait that ended":                 {classSession, causeStalled, true, false, []Cause{wait}, nil, []string{shared}, nil, "", ""},
		"a wait that outlasts its repair":   {classSession, causeStalled, true, false, []Cause{wait}, []Cause{again}, []string{shared}, []string{own}, "It waits. Recovery gave up on it (i1).", "engine attach t3"},
		"a wait with no repair":             {classSession, causeStalled, true, false, []Cause{again}, []Cause{again}, []string{own}, []string{own}, "Recovery gave up on its session incident i1 (session-stalled): spent.", "engine recovery status"},
		"a start that something else holds": {classDispatch, causeHeld, true, false, []Cause{start}, []Cause{other}, []string{shared}, []string{own}, "No push.", "engine updates t3"},
		"a start, and the fleet's":          {classDispatch, causeHeld, true, false, []Cause{start}, []Cause{fleet}, []string{shared}, []string{"cause/configuration: t3/recovery | "}, "Unreadable.", "engine setup"},
		"a wait whose merge is queued":      {classSession, causeStalled, true, true, []Cause{wait}, []Cause{wait}, []string{own}, []string{own}, "Recovery gave up on its session incident i1 (session-stalled): spent.", "engine recovery status"},
		"of another class":                  {classSession, causeStalled, true, false, []Cause{start}, nil, []string{own}, []string{own}, "Recovery gave up on its session incident i1 (session-stalled): spent.", "engine recovery status"},
		"recovery still at work":            {classSession, causeStalled, false, false, []Cause{wait}, nil, []string{"cause/w: t3/waiting | "}, nil, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, now := service(t), stuckAt
			s.Now = func() time.Time { return now }
			inc := Incident{ID: "i1", IncidentKey: IncidentKey{Class: tc.class, Cause: tc.cause, Target: "t3"}, Attempt: "a4", Escalation: "spent"}
			if tc.escalated {
				inc.Escalated = stuckAt
			}
			edit(t, s.Store, func(tx *Tx) {
				stuckWorld(tx)
				tx.PutIncident(inc)
				settleT3(tx, tc.class == classSession, tc.queued)
			})
			hour := stuckAt.Add(time.Hour)
			for i, causes := range [][]Cause{tc.first, tc.second, tc.second} {
				now = now.Add(time.Minute)
				sawCauses(t, s, causes)
				want := [][]string{tc.before, tc.after, tc.after}[i]
				if got := alertsOf(t, s, hour); !slices.Equal(got, want) {
					t.Errorf("pass %d: %q, want %q", i, got, want)
				}
			}
			if got := Alerts(readStuck(t, s, hour)); tc.text != "" && (len(got) != 1 || got[0].Entries[0].Text != tc.text || got[0].Entries[0].Next != tc.next) {
				t.Errorf("alerts %+v", got)
			}
			// The entry still shows, and says as much as before.
			if got := readStuck(t, s, hour); tc.escalated && (len(got) != 1 || !strings.Contains(got[0].Text, "Recovery gave up on its")) {
				t.Errorf("entries %+v", got)
			}
			inc.Closed = stuckAt
			edit(t, s.Store, func(tx *Tx) { tx.PutIncident(inc) })
			sawCauses(t, s, nil)
			noCauses(t, s)
		})
	}
}

// settleT3 has t3's session run, or be ended as what does not start has none,
// and its merge queued or not.
func settleT3(tx *Tx, runs, queued bool) {
	if !runs {
		changeAttempt(tx, "a4", func(at *Attempt) { at.State, at.Ended = "ended", stuckAt })
	}
	if queued {
		tx.PutQueueEntry(QueueEntry{Task: "t3", Repo: "r1", Phase: QueueCheck})
	}
}

// sawCauses records causes as a pass of the plan's found them.
func sawCauses(t *testing.T, s Service, causes []Cause) {
	t.Helper()
	if err := s.SawCauses("p2", slices.Clone(causes)); err != nil {
		t.Fatal(err)
	}
}

// noCauses checks that the plan has no cause on record.
func noCauses(t *testing.T, s Service) {
	t.Helper()
	var kept []Cause
	edit(t, s.Store, func(tx *Tx) { kept = tx.Causes("p2") })
	if len(kept) != 0 {
		t.Errorf("kept once the incident closed: %+v", kept)
	}
}

// A start that was refused and is dispatched anew leaves recovery that gave up
// on it nothing to tell, though the host's record of the refusal is gone first.
func TestAStartDispatchedAnewIsNoAlert(t *testing.T) {
	t.Parallel()
	s := service(t)
	edit(t, s.Store, func(tx *Tx) {
		stuckWorld(tx)
		changeAttempt(tx, "a4", func(at *Attempt) { at.State, at.Ended = "ended", stuckAt })
		tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: classDispatch, Cause: causeHeld, Target: "t3"}, Attempt: "a4", Escalated: stuckAt, Escalation: "spent"})
	})
	hour := stuckAt.Add(time.Hour)
	if got := alertsOf(t, s, hour); !slices.Equal(got, []string{"t3/recovery: t3/recovery | "}) {
		t.Fatalf("as it is held: %q", got)
	}
	edit(t, s.Store, func(tx *Tx) {
		tx.PutAttempt(Attempt{ID: "a10", Item: "t3", State: "dispatching", Host: "devbox", Harness: "h", Started: hour})
		changeItem(tx, "t3", func(it *Item) { it.Attempt = "a10" })
	})
	if got := alertsOf(t, s, hour); len(got) != 0 {
		t.Errorf("dispatched anew: %q", got)
	}
}

// A session that ends between two passes leaves recovery that gave up on its
// wait nothing to tell, though no pass found the wait ended.
func TestASessionThatEndsBetweenPassesIsNoAlert(t *testing.T) {
	t.Parallel()
	s := service(t)
	edit(t, s.Store, func(tx *Tx) {
		stuckWorld(tx)
		tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: classSession, Cause: causeStalled, Target: "t3"}, Attempt: "a4", Escalated: stuckAt, Escalation: "spent"})
	})
	sawCauses(t, s, []Cause{{Item: "t3", Reason: StuckWaiting, Key: "stall/a4/1", Attempt: "a4", Ways: []string{"w"}, Text: "It waits, signed out."}})
	hour := stuckAt.Add(time.Hour)
	if got := alertsOf(t, s, hour); !slices.Equal(got, []string{"cause/w: t3/recovery | "}) {
		t.Fatalf("as it waits: %q", got)
	}
	if e := readStuck(t, s, hour); e[0].Over() {
		t.Errorf("over as it waits: %+v", e)
	}
	// The incident may be of an earlier reason, so the wait tells the alert.
	if a := Alerts(readStuck(t, s, hour)); a[0].Entries[0].Text != "It waits, signed out. Recovery gave up on it (i1)." {
		t.Errorf("the alert says %q", a[0].Entries[0].Text)
	}
	edit(t, s.Store, func(tx *Tx) {
		changeAttempt(tx, "a4", func(at *Attempt) { at.State, at.Ended = "ended", hour })
	})
	if got, e := alertsOf(t, s, hour), readStuck(t, s, hour); len(got) != 0 || len(e) != 1 || !e[0].Over() {
		t.Errorf("once it ended: %q of %+v", got, e)
	}
}
