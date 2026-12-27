package reconcile

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// integrating is task id's integration entry in phase, its request built on base.
func integrating(id, phase, base, state string) QueueItem {
	return QueueItem{QueueEntry: control.QueueEntry{Task: id, Plan: "p1", Phase: phase, Request: 9},
		Request: control.Update{ID: 9, Evidence: &control.Evidence{Base: base, Head: "h-" + id}}, State: state, Host: "devbox"}
}

// A recorded call is settled first: a creation by making it again, an
// integration by a read. A branch with no tip, or held, is read. Then the
// first eligible waiting entry is integrated, or turned when its request was
// built on another tip; refreshing and ineligible entries wait.
func TestDecideIntegration(t *testing.T) {
	usable := control.Integration{Branch: "b", Base: "base", Tip: "tip"}
	with := func(f func(*control.Integration)) control.Integration { in := usable; f(&in); return in }
	asked := integrating("t2", control.QueueWaiting, "tip", "in-review")
	asked.Question = 7
	for _, tc := range []struct {
		name    string
		in      control.Integration
		entries []QueueItem
		want    string
	}{
		{"no branch yet: read", control.Integration{Branch: "b"}, nil, "read"},
		{"a recorded creation: create again", control.Integration{Branch: "b", Call: &control.BranchCall{Base: "base"}}, nil, "create base"},
		{"a recorded integrate call: read before anything is admitted", with(func(in *control.Integration) { in.Call = &control.BranchCall{Task: "t2", Request: 9} }),
			[]QueueItem{integrating("t3", control.QueueWaiting, "tip", "in-review")}, "read"},
		{"missing: read", with(func(in *control.Integration) { in.Missing = true }), []QueueItem{integrating("t3", control.QueueWaiting, "tip", "in-review")}, "read"},
		{"moved: read", with(func(in *control.Integration) { in.Moved = "x" }), nil, "read"},
		{"an empty queue: nothing", usable, nil, ""},
		{"the first eligible entry integrates", usable, []QueueItem{integrating("t2", control.QueueRefresh, "old", "in-review"), asked,
			integrating("t4", control.QueueWaiting, "tip", "running"), integrating("t5", control.QueueWaiting, "tip", "in-review")}, "integrate t5"},
		{"an entry whose drop waits is passed over", usable, []QueueItem{dropping(integrating("t2", control.QueueWaiting, "tip", "in-review"))}, ""},
		{"an entry built on another tip is turned", usable, []QueueItem{integrating("t2", control.QueueWaiting, "old", "in-review")}, "turn t2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			step, ok := DecideIntegration(IntegrationView{Plan: "p1", Integration: tc.in, Entries: tc.entries})
			got := strings.Join(strings.Fields(strings.Join([]string{string(step.Kind), step.Base, step.Entry.Task}, " ")), " ")
			if !ok {
				got = ""
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// No task of a plan in plan delivery starts until its branch is usable; a
// plan in task delivery never waits on one.
func TestATaskWaitsForItsPlansIntegrationBranch(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   *control.Integration
		mode string
		want string
	}{
		{"no branch", &control.Integration{Branch: "b"}, control.DeliveryPlan, ""},
		{"missing", &control.Integration{Branch: "b", Base: "x", Tip: "x", Missing: true}, control.DeliveryPlan, ""},
		{"usable", &control.Integration{Branch: "b", Base: "x", Tip: "x"}, control.DeliveryPlan, "dispatch t2 devbox claude false"},
		{"task delivery", nil, control.DeliveryTask, "dispatch t2 devbox claude false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := plan("planned")
			root.Coordinating, root.Delivery, root.Integration = true, tc.mode, tc.in
			if got := shows(Decide(view(root, task(2, "todo")))); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// An integrated task's session gets the merged task's cleanup turn, and is
// released keeping its worktree and branch, as a stopped one's is.
func TestAnIntegratedTasksReleaseKeepsItsBranch(t *testing.T) {
	root := plan("planned")
	root.Delivery, root.Integration = control.DeliveryPlan, &control.Integration{Branch: "b", Base: "x", Tip: "c"}
	integrated := mergedAt(with(task(2, "done"), at(waiting(0))), CleanupWait)
	integrated.Integrated = &control.TaskIntegration{Commit: "c"}
	acts := Decide(view(root, integrated))
	if len(acts) != 1 || acts[0].Kind != Release || !acts[0].Keep || acts[0].Done || !strings.Contains(acts[0].Text, "after t2 integrated") {
		t.Fatalf("actions %+v", acts)
	}
	merged := mergedAt(with(task(2, "done"), at(waiting(0))), time.Minute)
	if acts := Decide(view(plan("planned"), cleaned(merged, ""))); acts[0].Kind != Release || acts[0].Keep || !acts[0].Done {
		t.Fatalf("a merged task's release: %+v", acts[0])
	}
}
