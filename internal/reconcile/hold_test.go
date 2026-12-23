package reconcile

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// held is a todo task the operator stopped, its attempt on devbox ended
// stopped and its session released, or not yet.
func held(n int, released bool) Item {
	t := task(n, "todo")
	t.Held, t.Stopped, t.Resume = true, true, true
	t.Current = control.Attempt{ID: "a" + t.ID[1:], Item: t.ID, Host: "devbox", Window: "@1", State: "ended", Reason: control.EndStopped, MoveReleased: released}
	t.Attempt = t.Current.ID
	return t
}

func TestPlacementSkipsAHeldTaskAndTakesItAfterResume(t *testing.T) {
	t.Parallel()
	stopped := held(2, true)
	if got := shows(Decide(view(plan("planned"), stopped))); got != "" {
		t.Fatalf("a held task was placed: %q", got)
	}
	// Another ready task is placed meanwhile; the held one still waits.
	if got := shows(Decide(view(plan("planned"), stopped, task(3, "todo")))); got != "dispatch t3 devbox claude false" {
		t.Fatalf("with another task ready: %q", got)
	}
	stopped.Held = false
	if got := shows(Decide(view(plan("planned"), stopped))); got != "dispatch t2 devbox claude true" {
		t.Fatalf("after the resume: %q", got)
	}
}

// A stopped session is released as a moved one is, pushing first, whether
// its window is live, dead or gone, and whether or not the task was resumed
// meanwhile; nothing is placed in that pass.
func TestAStoppedTasksSessionIsReleasedPushingItsBranch(t *testing.T) {
	t.Parallel()
	for name, s := range map[string]Session{"live": working(), "dead window": {DeadWindow: true, Spawned: t0.Add(-time.Hour)}, "gone": gone()} {
		for _, hold := range []bool{true, false} {
			stopped := held(2, false)
			stopped.Held, stopped.Strays = hold, []Stray{{Attempt: stopped.Current, Session: s}}
			acts := Decide(view(plan("planned"), stopped))
			if len(acts) != 1 || acts[0].Kind != Release || !acts[0].Moved || acts[0].Stopped || acts[0].Done || acts[0].Attempt != "a2" || acts[0].Item != "t2" {
				t.Errorf("%s, held %v: actions %+v", name, hold, acts)
			}
		}
	}
}

// No resume starts before the release is recorded: an unread host is told
// once the hold is lifted, not before.
func TestAStoppedTasksResumeWaitsForItsRecordedRelease(t *testing.T) {
	t.Parallel()
	v := view(plan("planned"), held(2, false))
	v.Fleet.Hosts[0].Unreachable = "ssh: exit 255"
	if got := shows(Decide(v)); got != "" {
		t.Errorf("held, on an unreadable host: %q", got)
	}
	v.Tasks[0].Held = false
	if got := shows(Decide(v)); got != "notice t2 move-wait/a2" {
		t.Errorf("resumed, on an unreadable host: %q", got)
	}
	v.Tasks[0].Current.MoveReleased = true
	if got := v.MoveWait(v.Tasks[0]); got != "" {
		t.Errorf("once released it still waits: %q", got)
	}
}

// Uncommitted changes a stop left keep the resume on their host, through
// dispatches refused since; and a stop whose host is unread holds the task
// though a refused dispatch followed it.
func TestAStopsWorkHoldsThroughARefusedDispatch(t *testing.T) {
	t.Parallel()
	stop := held(2, true).Current
	stop.MoveLeft = "uncommitted changes in /wt"
	refused := held(2, true)
	refused.Held, refused.Stopped, refused.Vanished = false, false, true
	refused.Current = control.Attempt{ID: "a5", Item: "t2", Host: "devbox", State: "ended", Reason: control.EndRefused, Ending: control.EndStopped}
	refused.Moved = stop
	if w := want(refused); w.Host != "devbox" {
		t.Errorf("placement is asked for %+v, want devbox", w)
	}
	refused.Moved.MoveReleased, refused.StrayUnknown = false, true
	if got := (View{Fleet: moveHosts()}).MoveWait(refused); !strings.Contains(got, "host devbox, which could not be read") {
		t.Errorf("with the stop's host unread: %q", got)
	}
}
