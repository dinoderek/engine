package controlrun

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
)

// endFirstAttempt runs the task's first attempt until its session dies and
// the task fails, leaves the task's window as alive says, as a window opened
// again by hand would be, and returns the task to todo for a retry. Earlier
// claimed deaths, recorded before it, make its death the cap's.
func endFirstAttempt(t *testing.T, c *Coordinator, h *host, task control.Item, alive bool) control.Attempt {
	t.Helper()
	pass(t, c)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	first := st.Attempts[st.Items[task.ID].Attempt]
	crashedBefore(t, c, first)
	claim(t, c, task)
	h.status.Windows[0].Alive = false
	if err := c.ConfirmEnded(first.ID); err != nil {
		t.Fatal(err)
	}
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	if st.Items[task.ID].State != "failed" || len(h.status.Windows) != 1 || len(h.released) != 0 {
		t.Fatalf("the dead attempt left %s, windows %v, released %v", st.Items[task.ID].State, h.status.Windows, h.released)
	}
	h.status.Windows[0].Alive = alive
	execute(t, c.Service, control.Request{Op: "state", ID: task.ID, Version: st.Items[task.ID].Version, State: "todo"})
	return first
}

// crashedBefore records DeathCap-1 claimed deaths of at's task, numbered
// below at, on another host so that no release acts on them.
func crashedBefore(t *testing.T, c *Coordinator, at control.Attempt) {
	t.Helper()
	if control.Number(at.ID) < control.DeathCap {
		t.Fatalf("attempt %s leaves no room for earlier deaths", at.ID)
	}
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		for i := 1; i < control.DeathCap; i++ {
			id := fmt.Sprintf("a%d", control.Number(at.ID)-control.DeathCap+i)
			if _, taken := tx.Attempt(id); taken {
				return fmt.Errorf("attempt %s exists", id)
			}
			tx.PutAttempt(control.Attempt{ID: id, Item: at.Item, Host: "elsewhere", State: "ended", Window: "@9", Reason: control.EndVanished, Crashed: true})
		}
		return nil
	})
}

func refusedNotices(t *testing.T, c *Coordinator, task control.Item) int {
	t.Helper()
	st, _ := snapshotOf(c.Service.Store)
	n := 0
	for _, u := range st.Updates {
		if u.Item == task.ID && u.Recipient == "operator" && strings.Contains(u.Body, "refused to start this execution") {
			n++
		}
	}
	return n
}

func TestRetryReleasesTheDeadWindowOfTheEndedAttemptFirst(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	h.branch = "engine/p2-t3-2"
	first := endFirstAttempt(t, c, h, task, false)
	pass(t, c)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	retry := st.Attempts[st.Items[task.ID].Attempt]
	if retry.ID == first.ID || retry.State != "running" {
		t.Fatalf("the retry did not start: %+v", retry)
	}
	if want := []string{h.status.Windows[0].Name}; !slices.Equal(h.released, want) {
		t.Errorf("released %v, want the task's window once", h.released)
	}
	if request := h.launches[retry.RunID]; !request.Spawn.Resume || request.Branch != h.branch || retry.Branch != h.branch {
		t.Errorf("the retry did not resume the recorded branch: %q requested, %q stored", request.Branch, retry.Branch)
	}
	if refusedNotices(t, c, task) != 0 {
		t.Error("a dispatch the host accepted posted a refusal")
	}
}

// A live window holds the task in placement, so the retry never launches;
// releaseEnded's own guard is in TestReleaseEndedActsOnlyOnAReadThatShowsTheWindowGone.
func TestRetryIsNotDispatchedPastALiveWindow(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	first := endFirstAttempt(t, c, h, task, true)
	for range 3 {
		pass(t, c)
	}
	if len(h.released) != 0 || h.calls != 1 {
		t.Errorf("released %v and dispatched %d times past a live window, want neither", h.released, h.calls-1)
	}
	st, _ := snapshotOf(c.Service.Store)
	if st.Items[task.ID].Attempt != first.ID {
		t.Error("a retry was dispatched past a live window")
	}
}

// A transient refusal is retried on the same host and harness each pass,
// recorded on the attempt. The latest reason is included in the single
// notice once the refusals have lasted 30 minutes.
func TestATransientRefusalNoticesOnceAfterThirtyMinutes(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	now, start := fixedClock(c)
	h.refuseCause = hostops.CauseTransient
	h.refuse = "a window is open"
	pass(t, c) // the plan is planned
	pass(t, c) // first refusal
	passAt(t, c, now, start, 29*time.Minute, 30*time.Minute-time.Nanosecond)
	if n := refusedNotices(t, c, task); n != 0 {
		t.Fatalf("%d refusal notices before 30 minutes", n)
	}
	h.refuse = "the worktree is locked"
	passAt(t, c, now, start, 30*time.Minute)
	if n := refusedNotices(t, c, task); n != 1 {
		t.Fatalf("%d refusal notices at 30 minutes, want 1", n)
	}
	h.refuse = "the index is locked"
	passAt(t, c, now, start, 31*time.Minute, time.Hour)
	st, _ := snapshotOf(c.Service.Store)
	at := st.Attempts[st.Items[task.ID].Attempt]
	if at.State != "dispatching" || at.Refusals != 6 || h.calls != 6 || at.Refusal != h.refuse || at.RefusalCause != hostops.CauseTransient || !at.RefusedSince.Equal(start) {
		t.Fatalf("the refusals were not recorded on one attempt: %+v", at)
	}
	if n := refusedNotices(t, c, task); n != 1 {
		t.Errorf("%d refusal notices after another reason, want 1", n)
	}
	for _, u := range operatorNotices(t, c, task.ID) {
		if strings.Contains(u.Lead, "refused to start this execution") && (u.Notice != control.NoticeStuck || u.Detail != "the worktree is locked") {
			t.Errorf("refusal notice has incorrect parts: %+v", u)
		}
	}
	h.refuse = ""
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	if got := st.Attempts[st.Items[task.ID].Attempt]; got.ID != at.ID || got.State != "running" {
		t.Errorf("once the host accepts, the execution is %+v, want %s running", got, at.ID)
	}
}

func TestAReplayedDispatchNeverReleases(t *testing.T) {
	t.Parallel()
	c, h, _, _, task := setup(t)
	endFirstAttempt(t, c, h, task, false)
	h.unresolved = true
	pass(t, c)
	if len(h.released) != 1 {
		t.Fatalf("the new execution released %v, want the dead window once", h.released)
	}
	// The host may still be running the unresolved spawn: a window it opened
	// is not the earlier attempt's to release, dead or not.
	h.status.Windows = append(h.status.Windows, hostops.Window{Name: h.released[0], ID: "@2"})
	for range 3 {
		pass(t, c)
	}
	if len(h.released) != 1 || h.calls < 3 {
		t.Errorf("replays released %v over %d dispatch calls, want no release", h.released[1:], h.calls)
	}
}

func TestReleaseEndedActsOnlyOnAReadThatShowsTheWindowGone(t *testing.T) {
	t.Parallel()
	a2 := control.Attempt{ID: "a2", Item: "t2", Host: "devbox", State: "dispatching", RunID: "run-2"}
	task := control.Item{ID: "t2", Repo: "r1"}
	store := seeded(t, []control.Item{{ID: "r1", Slug: "owner/demo"}, task}, []control.Attempt{
		{ID: "a1", Item: "t2", Host: "devbox", State: "ended", Window: "@1", RunID: "run-1"}, a2})
	dead := hostops.Window{Name: "demo-2", ID: "@1"}
	tests := []struct {
		name    string
		status  hostops.Status
		outage  bool
		current control.Attempt
		want    bool
	}{
		{name: "dead window", status: hostops.Status{Windows: []hostops.Window{dead}}, want: true},
		{name: "absent window", want: true},
		{name: "live window", status: hostops.Status{Windows: []hostops.Window{{Name: "demo-2", ID: "@1", Alive: true}}}},
		{name: "host unreadable", outage: true},
		{name: "run records unreadable", status: hostops.Status{Windows: []hostops.Window{dead}, RunsError: "run.json: bad"}},
		{name: "newest run is this execution's own", status: hostops.Status{Runs: []hostops.Run{{Name: "demo-2", Record: session.Record{RunID: "run-2"}}}}},
		{name: "earlier attempt on another host", status: hostops.Status{Windows: []hostops.Window{dead}}, current: control.Attempt{ID: "a2", Item: "t2", Host: "other", RunID: "run-2"}},
		{name: "no earlier attempt", status: hostops.Status{Windows: []hostops.Window{dead}}, current: control.Attempt{ID: "a1", Item: "t2", Host: "devbox", RunID: "run-1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &host{status: tt.status, outage: tt.outage}
			c := &Coordinator{Logf: t.Logf}
			current := tt.current
			if current.ID == "" {
				current = a2
			}
			inTx(t, store, func(tx *control.Tx) { c.releaseEnded(tx, task, current, h) })
			if got := slices.Equal(h.released, []string{"demo-2"}); got != tt.want {
				t.Errorf("released %v, want a release %v", h.released, tt.want)
			}
		})
	}
}

func TestReleaseEndedLogsAFailedRelease(t *testing.T) {
	t.Parallel()
	task := control.Item{ID: "t2", Repo: "r1"}
	store := seeded(t, []control.Item{{ID: "r1", Slug: "owner/demo"}, task},
		[]control.Attempt{{ID: "a1", Item: "t2", Host: "devbox", State: "ended", Window: "@1"}})
	var logged []string
	c := &Coordinator{Logf: func(f string, a ...any) { logged = append(logged, f) }}
	inTx(t, store, func(tx *control.Tx) {
		c.releaseEnded(tx, task, control.Attempt{ID: "a2", Item: "t2", Host: "devbox"}, failingRelease{&host{}})
	})
	if len(logged) != 1 || !strings.Contains(logged[0], "release the ended session") {
		t.Errorf("logged %v", logged)
	}
}

type failingRelease struct{ *host }

func (failingRelease) Release(string, hostops.Outcome, string) (hostops.Released, error) {
	return hostops.Released{}, errors.New("tmux is gone")
}
