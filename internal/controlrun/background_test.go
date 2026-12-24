package controlrun

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/session"
)

// An executor that waits for its merge in a background job is still woken
// by the merge, and its window, still busy only in that job, is released
// once the report window has passed, with a notice.
func TestASessionBusyOnlyInABackgroundJobIsWokenAndReleased(t *testing.T) {
	t.Parallel()
	c, m, task, at := mergeRequested(t)
	m.status.Windows[0].State, m.status.Windows[0].Background = session.StateWorking, true
	var texts []string
	c.Wake = func(_ reconcile.Session, text string) error { texts = append(texts, text); return nil }
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if st.Items[task.ID].State != "done" || len(m.status.Windows) != 1 {
		t.Fatalf("task %s, windows %v: want merged with the window kept to report", st.Items[task.ID].State, m.status.Windows)
	}
	if len(texts) != 1 || !strings.Contains(texts[0], "engine updates "+task.ID+" --after") {
		t.Fatalf("woke with %q, want one pointer at the merge", texts)
	}
	pass(t, c)
	if len(texts) != 1 {
		t.Fatalf("woke %d times for one merge", len(texts))
	}
	later := c.Service.Now().Add(reconcile.CleanupWait)
	c.Service.Now = func() time.Time { return later }
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	if len(m.status.Windows) != 0 || st.Attempts[at.ID].State != "ended" {
		t.Fatalf("windows %v, attempt %s after the report window", m.status.Windows, st.Attempts[at.ID].State)
	}
	if n := releaseNotices(st, task.ID); len(n) != 1 || !strings.Contains(n[0].Detail, "A background job was still running") || n[0].Notice != control.NoticeSession {
		t.Fatalf("release notices %+v, want one naming the background job", n)
	}
}

// A session busy in a turn is never typed into, and its done task's window
// stays open until it is idle.
func TestASessionBusyInATurnIsLeftAlone(t *testing.T) {
	t.Parallel()
	c, m, task, at := mergeRequested(t)
	m.status.Windows[0].State = session.StateWorking
	woke := 0
	c.Wake = func(reconcile.Session, string) error { woke++; return nil }
	pass(t, c)
	later := c.Service.Now().Add(reconcile.CleanupWait + reconcile.StallWait)
	c.Service.Now = func() time.Time { return later }
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if st.Items[task.ID].State != "done" || woke != 0 || len(m.status.Windows) != 1 || st.Attempts[at.ID].State == "ended" {
		t.Fatalf("task %s, woke %d, windows %v, attempt %s: want merged, untouched and open",
			st.Items[task.ID].State, woke, m.status.Windows, st.Attempts[at.ID].State)
	}
}

func releaseNotices(st snapshot, id string) []control.Update {
	var out []control.Update
	for _, u := range st.Updates {
		if u.Item == id && u.Recipient == "operator" && strings.Contains(u.Body, "was released") {
			out = append(out, u)
		}
	}
	return out
}

// A wait that follows a background spell starts its own clock: the stall
// counts the wait, while release counts the whole idle spell.
func TestAWaitAfterABackgroundSpellStartsItsOwnClock(t *testing.T) {
	t.Parallel()
	start, later := time.Date(2026, 11, 9, 9, 0, 0, 0, time.UTC), time.Date(2026, 11, 9, 9, 15, 0, 0, time.UTC)
	bg := reconcile.Session{Live: true, Background: true}
	at := kept(control.Attempt{}, bg, start, true)
	if !at.IdleSince.Equal(start) || !at.WaitingSince.IsZero() {
		t.Fatalf("background: idle %v, waiting %v", at.IdleSince, at.WaitingSince)
	}
	wait := reconcile.Session{Live: true, Waiting: true}
	at = kept(at, wait, later, true)
	if !at.IdleSince.Equal(start) || !at.WaitingSince.Equal(later) {
		t.Fatalf("waiting after background: idle %v, waiting %v; want %v, %v", at.IdleSince, at.WaitingSince, start, later)
	}
	at = kept(at, reconcile.Session{Live: true}, later, true)
	if !at.IdleSince.IsZero() || !at.WaitingSince.IsZero() {
		t.Fatalf("busy in a turn: idle %v, waiting %v; want both cleared", at.IdleSince, at.WaitingSince)
	}
}

// The session last spoke at its transcript's last activity once a turn ended,
// however short the turn; a host that does not know it dates the idle spell.
func TestAnIdleSessionRecordsWhenItLastSpoke(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 9, 9, 0, 0, 0, time.UTC)
	idle := func(last time.Time) reconcile.Session {
		return reconcile.Session{Live: true, Waiting: true, LastActivity: last}
	}
	at := kept(control.Attempt{}, reconcile.Session{Live: true, Working: true, LastActivity: now}, now, true)
	if !at.SessionSpoke.IsZero() {
		t.Fatalf("a session in a turn spoke at %v", at.SessionSpoke)
	}
	first, second := now.Add(time.Minute), now.Add(90*time.Second)
	for _, tc := range []struct{ last, want time.Time }{{first, first}, {second, second}, {first, second}, {time.Time{}, second}} {
		if at = kept(at, idle(tc.last), now.Add(2*time.Minute), true); !at.SessionSpoke.Equal(tc.want) {
			t.Errorf("last active %v: spoke %v, want %v", tc.last, at.SessionSpoke, tc.want)
		}
	}
	if at = kept(control.Attempt{}, idle(time.Time{}), now, true); !at.SessionSpoke.Equal(now) {
		t.Errorf("activity unknown: spoke %v, want the start of the idle spell", at.SessionSpoke)
	}
}
