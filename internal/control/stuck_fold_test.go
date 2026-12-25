package control

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// refusedT3 is t3's dispatch refused since stuckAt, and gaveUp recovery's
// incident on it, escalated 15 minutes later.
func refusedT3(tx *Tx) {
	dispatchingT3(func(at *Attempt) { at.Refusals, at.RefusedSince, at.Refusal = 3, stuckAt, "no space" })(tx)
}

func gaveUp(id, cause string) func(*Tx) {
	return func(tx *Tx) {
		tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: "dispatch", Cause: cause, Target: id}, Escalated: stuckAt.Add(15 * time.Minute), Escalation: "the budget is spent"})
	}
}

// startAsked is the open fleet question 21 about id's refused start.
func startAsked(id string) func(*Tx) {
	return func(tx *Tx) {
		tx.PutUpdate(Update{ID: 21, Host: "devbox", Kind: "ask", Recipient: "operator", RequiresReply: true, At: stuckAt.Add(16 * time.Minute), Body: "Stop?"})
		tx.PutHost("devbox", HostRecord{Refusals: map[string]RefusedAsk{"h": {Items: map[string]RefusedWait{id: {Since: stuckAt, Question: 21}}}}})
	}
}

func nowhere(tx *Tx) {
	tx.putCauses("p2", []Cause{{Item: "t5", Reason: StuckBlocked, Key: "placement", Text: "No host can start it.", Next: "engine host status"}}, stuckAt)
}

// What recovery gave up on, and recovery giving up, are one entry whose ID
// stays while the refusal's own limit passes, and so are a placement with
// nowhere to go and the refusal that leaves it so. A question about the start
// covers it from the moment it is asked.
func TestOneConditionIsOneEntry(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		set      []func(*Tx)
		after    time.Duration
		want     string
		question int
		text     []string
		next     string
	}{
		"given up, before the refusal's limit": {[]func(*Tx){refusedT3, gaveUp("t3", "dispatch-refused")}, 20 * time.Minute, "t3/recovery", 0, []string{"gave up"}, "engine recovery status"},
		"given up, after the refusal's limit":  {[]func(*Tx){refusedT3, gaveUp("t3", "dispatch-refused")}, 40 * time.Minute, "t3/recovery", 0, []string{"no space", "gave up"}, "engine setup --host devbox"},
		"given up and asked, before the limit": {[]func(*Tx){refusedT3, gaveUp("t3", "dispatch-refused"), startAsked("t3")}, 20 * time.Minute, "t3/recovery", 21, []string{"gave up"}, "engine recovery status"},
		"given up and asked, after the limit":  {[]func(*Tx){refusedT3, gaveUp("t3", "dispatch-refused"), startAsked("t3")}, 40 * time.Minute, "t3/recovery", 21, []string{"no space", "gave up"}, "engine setup --host devbox"},
		"given up with nowhere to go":          {[]func(*Tx){nowhere, gaveUp("t5", "start-held")}, 20 * time.Minute, "t5/recovery", 0, []string{"No host can start it.", "gave up"}, "engine host status"},
		"nowhere to go for a refusal":          {[]func(*Tx){nowhere, refusedAt("devbox", RefusedWait{Since: stuckAt})}, 40 * time.Minute, "t5/blocked", 0, []string{"No host can start it.", "refused"}, "engine setup --host devbox"},
		"nowhere to go, and asked":             {[]func(*Tx){nowhere, startAsked("t5")}, 20 * time.Minute, "t5/blocked", 21, []string{"No host can start it."}, "engine host status"},
		"a failed task recovery gave up on": {[]func(*Tx){func(tx *Tx) {
			changeItem(tx, "t3", func(it *Item) { it.State = "failed" })
			changeAttempt(tx, "a4", func(at *Attempt) { at.State, at.Ended, at.Reason = "ended", stuckAt, EndFailed })
		}, gaveUp("t3", "died")}, 20 * time.Minute, "t3/recovery", 0, []string{"failed", "gave up"}, "engine task state t3 --version 7 --state todo"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := service(t)
			edit(t, s.Store, stuckWorld)
			for _, set := range c.set {
				edit(t, s.Store, set)
			}
			got := readStuck(t, s, stuckAt.Add(c.after))
			if !slices.Equal(entryIDs(got), []string{c.want}) || got[0].Question != c.question || got[0].Next != c.next {
				t.Fatalf("stuck %+v, want %s, question %d, next %q", got, c.want, c.question, c.next)
			}
			for _, text := range c.text {
				if !strings.Contains(got[0].Text, text) {
					t.Errorf("text %q does not say %q", got[0].Text, text)
				}
			}
		})
	}
}

// A wait on a host that could not be read counts once it lasted
// RefusedWaitLimit, whatever read failed; a keyed dispatch's other waits
// count at once.
func TestAnUnreadHostsWaitCountsAtTheLimit(t *testing.T) {
	t.Parallel()
	s := service(t)
	clock := stuckAt
	s.Now = func() time.Time { return clock }
	edit(t, s.Store, stuckWorld)
	edit(t, s.Store, dispatchingT3(func(at *Attempt) { at.APIKeyName, at.Started = "k", stuckAt.Add(-time.Hour) }))
	wait := func(at time.Duration, reason string, unread bool, want ...string) {
		t.Helper()
		after := time.Duration(0)
		if unread {
			after = RefusedWaitLimit
		}
		clock = stuckAt.Add(at)
		if err := s.WaitForReplay("a4", reason, unread); err != nil {
			t.Fatal(err)
		}
		if err := s.SawCauses("p2", []Cause{{Item: "t5", Reason: StuckBlocked, Key: "move-wait", After: after, Text: "It waits for host mac."}}); err != nil {
			t.Fatal(err)
		}
		if got := entryIDs(readStuck(t, s, clock)); !slices.Equal(got, append([]string{}, want...)) {
			t.Errorf("%s at %s: stuck %q, want %q", reason, at, got, want)
		}
	}
	both := []string{"t3/blocked", "t5/blocked"}
	wait(0, "status unread", true)
	wait(RefusedWaitLimit-time.Second, "records unread", true)
	wait(RefusedWaitLimit, "records unread", true, both...)
	wait(RefusedWaitLimit+time.Minute, "another key", false, both...)
	wait(RefusedWaitLimit+2*time.Minute, "status unread", true, "t5/blocked")
	// A cause with no limit counts, though a read's clock is behind it.
	wait(RefusedWaitLimit+3*time.Minute, "another key", false, both...)
	if got := entryIDs(readStuck(t, s, stuckAt.Add(-time.Minute))); !slices.Equal(got, both) {
		t.Errorf("read a little early: stuck %q, want %q", got, both)
	}
}

// A done task's session that only the operator can end is stuck until its
// execution ends; a cause found while the task was open ends with it.
func TestADoneTasksSessionIsStuckUntilItEnds(t *testing.T) {
	t.Parallel()
	s := service(t)
	cause := Cause{Item: "t3", Reason: StuckQuiet, Key: "quiet", Attempt: "a4", Text: "It may be hung."}
	saw := func(landed bool) []string {
		cause.Landed = landed
		edit(t, s.Store, func(tx *Tx) { tx.putCauses("p2", []Cause{cause}, stuckAt) })
		return entryIDs(readStuck(t, s, stuckAt))
	}
	edit(t, s.Store, stuckWorld)
	edit(t, s.Store, func(tx *Tx) { changeItem(tx, "t3", func(it *Item) { it.State = "done" }) })
	if got := saw(false); len(got) != 0 {
		t.Errorf("a cause of the open task outlived it: %q", got)
	}
	if got := saw(true); !slices.Equal(got, []string{"t3/quiet"}) {
		t.Errorf("a landed task's hung session: %q", got)
	}
	edit(t, s.Store, func(tx *Tx) { changeAttempt(tx, "a4", func(at *Attempt) { at.State = "ended" }) })
	if got := saw(true); len(got) != 0 {
		t.Errorf("its execution ended: %q", got)
	}
}
