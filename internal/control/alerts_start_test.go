package control

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// What the records say of one start in several ways is one cause, told by what
// says most of it now: placement, then a host's refusal, then recovery that
// gave up. What recovery still handles holds nothing.
func TestWhatOneStartWaitsOnIsOneCause(t *testing.T) {
	t.Parallel()
	hour := stuckAt.Add(time.Hour)
	gaveUp := func(tx *Tx, items ...string) {
		for _, id := range items {
			tx.PutIncident(Incident{ID: "i" + id, IncidentKey: IncidentKey{Class: classDispatch, Cause: causeHeld, Target: id}, Attempt: tx.item(id).Attempt, Escalated: stuckAt, Escalation: "spent"})
		}
	}
	held := func(tx *Tx, handled bool, ways ...string) {
		var causes []Cause
		for _, id := range []string{"t3", "t5"} {
			causes = append(causes, Cause{Item: id, Reason: StuckBlocked, Key: "placement/1", Ways: ways, Handled: handled, Text: "No host."})
		}
		since := stuckAt
		if handled {
			since = since.Add(-time.Minute) // before recovery gives up on it
		}
		tx.putCauses("p2", causes, since)
	}
	refusedSince := func(tx *Tx, since time.Time, items ...string) {
		waits := map[string]RefusedWait{}
		for _, id := range items {
			waits[id] = RefusedWait{Since: since}
		}
		tx.PutHost("mac", HostRecord{Refusals: map[string]RefusedAsk{"h": {Items: waits}}})
	}
	refused := func(tx *Tx, items ...string) { refusedSince(tx, stuckAt, items...) }
	for name, tc := range map[string]struct {
		change func(*Tx)
		want   []string
	}{
		"one of the ways refused for long": {func(tx *Tx) {
			refused(tx, "t5")
			held(tx, false, "refused/box/h", "refused/mac/h")
		}, []string{"cause/refused/box/h+refused/mac/h: t3/blocked t5/blocked | "}},
		"recovery gave up on one start": {func(tx *Tx) {
			gaveUp(tx, "t5")
			held(tx, false, "refused/mac/h")
		}, []string{"cause/refused/mac/h: t3/blocked t5/recovery | "}},
		"a refusal long past": {func(tx *Tx) {
			refused(tx, "t5")
			held(tx, false, "signed-out/mac/h")
		}, []string{"cause/signed-out/mac/h: t3/blocked t5/blocked | "}},
		"recovery gave up on both, on record as refused": {func(tx *Tx) {
			refusedSince(tx, hour.Add(-time.Minute), "t3", "t5")
			gaveUp(tx, "t3", "t5")
		}, []string{"cause/refused/mac/h: t3/recovery t5/recovery | "}},
		"recovery gave up on what it handled": {func(tx *Tx) {
			held(tx, true, "signed-out/mac/h")
			gaveUp(tx, "t3", "t5")
		}, []string{"cause/signed-out/mac/h: t3/recovery t5/recovery | "}},
		"recovery handles it": {func(tx *Tx) { held(tx, true, "signed-out/mac/h") }, nil},
		"refused on an API key": {func(tx *Tx) {
			changeItem(tx, "t5", func(it *Item) { it.APIKeyName = "team" })
			refused(tx, "t3", "t5")
		}, []string{"cause/refused/mac/h: t3/refused | ", "cause/refused/mac/h/team: t5/refused | "}},
	} {
		s := service(t)
		edit(t, s.Store, func(tx *Tx) {
			stuckWorld(tx)
			changeAttempt(tx, "a4", func(at *Attempt) { at.State, at.Reason, at.Ended = "ended", EndWaiting, stuckAt })
			tc.change(tx)
		})
		if got := alertsOf(t, s, hour); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
		for _, e := range readStuck(t, s, hour) {
			if e.Reason == StuckRecovery && !strings.HasPrefix(e.Text, "Recovery gave up") {
				t.Errorf("%s: %s says %q", name, e.ID, e.Text)
			}
		}
	}
	// It is stuck from when recovery let go of it.
	s := service(t)
	edit(t, s.Store, func(tx *Tx) { stuckWorld(tx); held(tx, true, "w") })
	edit(t, s.Store, func(tx *Tx) {
		tx.putCauses("p2", []Cause{{Item: "t5", Reason: StuckBlocked, Key: "placement/1", Ways: []string{"w"}, Text: "No host."}}, stuckAt)
	})
	if got := readStuck(t, s, hour); len(got) != 1 || !got[0].Since.Equal(stuckAt) {
		t.Errorf("no longer handled: %+v", got)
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
			tx.putCauses("p2", []Cause{{Item: "t5", Reason: StuckBlocked, Key: "placement/1", Ways: []string{"refused/box/h", "refused/mac/h"}, Since: stuckAt, Text: "No host."}}, stuckAt)
		}, false},
		"no host for another reason": {func(tx *Tx) {
			tx.putCauses("p2", []Cause{{Item: "t5", Reason: StuckBlocked, Key: "placement/1", Since: stuckAt, Text: "Signed out."}}, stuckAt)
		}, true},
		"another pair's refusal": {func(tx *Tx) {
			tx.putCauses("p2", []Cause{{Item: "t5", Reason: StuckBlocked, Key: "placement/1", Ways: []string{"refused/box/h"}, Since: stuckAt, Text: "No host."}}, stuckAt)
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
