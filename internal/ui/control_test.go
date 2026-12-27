package ui

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestPlanActionsFollowTheStoredState(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		state                 string
		approved, coordinated bool
		want                  []string
	}{
		{"a prepared plan is approved", "prepare", false, false, []string{"approve"}},
		{"approval of a plan with an old approval is still offered", "prepare", true, false, []string{"approve"}},
		{"an approved plan is run", "approved", true, false, []string{"run"}},
		{"a planned plan is run", "planned", true, false, []string{"run"}},
		{"a coordinating plan is stopped", "planned", true, true, []string{"stop"}},
		{"a done plan has none", "done", true, false, []string{}},
		{"a done plan that is still coordinating has none", "done", true, true, []string{}},
		{"a cancelled plan has none", "cancelled", true, false, []string{}},
		{"an unapproved plan cannot be run", "approved", false, false, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := planActions(tc.state, tc.approved, tc.coordinated); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("planActions(%q, approved %t, coordinating %t) = %v, want %v", tc.state, tc.approved, tc.coordinated, got, tc.want)
			}
		})
	}
}

func TestAnIdeaIsNotOfferedForApproval(t *testing.T) {
	idea := control.Item{Kind: "plan", State: "prepare", Version: 1, Initiative: &control.InitiativeLink{ID: "n1", Idea: true}}
	if got := itemControls(idea, control.Attempt{}, surroundings{}); !reflect.DeepEqual(got.Actions, []string{"priority", "drop", "delete"}) {
		t.Fatalf("idea actions = %v, want no approve", got.Actions)
	}
	idea.Initiative.Idea = false
	if got := itemControls(idea, control.Attempt{}, surroundings{}); got.Actions[0] != actApprove {
		t.Fatalf("a prepared plan of an initiative has actions %v, want approve", got.Actions)
	}
}

func TestAWaitingPlanIsRunNowOrStoppedToDropTheWait(t *testing.T) {
	waiting := control.Item{Kind: "plan", State: "approved", ApprovedVersion: 2, Version: 3, After: []string{"p1"}}
	if got := itemControls(waiting, control.Attempt{}, surroundings{}); !reflect.DeepEqual(got.Actions, []string{"run", "stop", "priority", "drop", "delete"}) {
		t.Fatalf("waiting plan actions = %v, want run and stop", got.Actions)
	}
	waiting.Coordinating = true
	if got := itemControls(waiting, control.Attempt{}, surroundings{}); !reflect.DeepEqual(got.Actions, []string{"stop", "priority", "drop", "delete"}) {
		t.Fatalf("coordinating plan actions = %v, want stop", got.Actions)
	}
}

func TestTaskActionsFollowTheStateAndTheExecution(t *testing.T) {
	started := control.Attempt{ID: "a1", State: "running"}
	ended := control.Attempt{ID: "a1", State: "ended"}
	dispatching := control.Attempt{ID: "a1", State: "dispatching"}
	refused := control.Attempt{ID: "a1", State: "dispatching", Refusals: 2, Refusal: "the worktree is locked"}
	retrying := refused
	retrying.Launching = true
	for _, tc := range []struct {
		name  string
		state string
		held  bool
		at    control.Attempt
		want  []string
	}{
		{"a running task with a session is stopped", "running", false, started, []string{"task-stop"}},
		{"an in-review task with a session is stopped", "in-review", false, started, []string{"task-stop"}},
		{"a task at a hard stop is stopped", "needs-human", false, started, []string{"task-stop"}},
		{"a running task whose attempt ended has nothing to stop", "running", false, ended, []string{}},
		{"a running task whose dispatch is in flight is left alone", "running", false, dispatching, []string{}},
		{"a running task whose dispatch was refused is stopped or moved", "running", false, refused, []string{"task-stop", "move"}},
		{"a queued resume whose dispatch was refused is stopped or moved", "in-review", false, refused, []string{"task-stop", "move"}},
		{"a refused dispatch being launched again is left alone", "running", false, retrying, []string{}},
		{"a todo task is completed by hand", "todo", false, control.Attempt{}, []string{"complete-external"}},
		{"a todo task being dispatched is left alone", "todo", false, dispatching, []string{}},
		{"a held task is resumed or completed by hand", "todo", true, ended, []string{"resume", "complete-external"}},
		{"a held task whose refused dispatch has yet to end is resumed", "todo", true, refused, []string{"resume"}},
		{"a failed task is retried or completed by hand", "failed", false, ended, []string{"retry", "complete-external"}},
		{"a done task has none", "done", false, ended, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := taskActions(tc.state, tc.held, tc.at); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("taskActions(%q, held %t, %+v) = %v, want %v", tc.state, tc.held, tc.at, got, tc.want)
			}
		})
	}
}

func TestItemControlsCarryTheVersionTheWritesSend(t *testing.T) {
	plan := control.Item{ID: "p1", Kind: "plan", State: "prepare", Version: 4}
	if got := itemControls(control.Item{Kind: "task", State: "cancelled", Version: 2}, control.Attempt{State: "ended"}, surroundings{}); !reflect.DeepEqual(got.Actions, []string{"reopen", "delete"}) {
		t.Fatalf("a cancelled task's actions: %v", got.Actions)
	}
	if got := itemControls(plan, control.Attempt{State: "running"}, surroundings{}); got.Version != 4 || !reflect.DeepEqual(got.Actions, []string{"approve", "priority", "drop", "delete"}) {
		t.Fatalf("plan controls = %+v", got)
	}
	task := control.Item{ID: "t1", Kind: "task", State: "failed", Version: 7}
	if got := itemControls(task, control.Attempt{}, surroundings{}); got.Version != 7 || !reflect.DeepEqual(got.Actions, []string{"retry", "complete-external", "priority", "drop", "delete"}) {
		t.Fatalf("task controls = %+v", got)
	}
}

func TestCurrentAttempt(t *testing.T) {
	attempts := []control.Attempt{{ID: "a1", State: "ended"}, {ID: "a2", State: "dispatching"}}
	if currentAttempt(attempts, "a2") != attempts[1] || currentAttempt(attempts, "a3") != (control.Attempt{}) || currentAttempt(nil, "") != (control.Attempt{}) {
		t.Fatal("the current attempt is the one of that ID, else none")
	}
}

// The item read asks for the attempts of an unfinished task that has one, and its
// controls say whether an execution is live.
func TestItemRouteOffersControls(t *testing.T) {
	fc := newFakeControl(t)
	items := map[string]control.Item{
		"t1": {ID: "t1", Kind: "task", Repo: "r1", Plan: "p5", Title: "Failed", State: "failed", Version: 3, Attempt: "a39"},
		"t2": {ID: "t2", Kind: "task", Repo: "r1", Plan: "p5", Title: "Held", State: "todo", Held: true, Version: 5, Attempt: "a39"},
		"t3": {ID: "t3", Kind: "task", Repo: "r1", Plan: "p5", Title: "Starting", State: "todo", Version: 2, Attempt: "a40"},
		"p5": {ID: "p5", Kind: "plan", Repo: "r1", Title: "Plan", State: "prepare", Version: 9},
		"t4": {ID: "t4", Kind: "task", Repo: "r1", Plan: "p5", Title: "Running", State: "running", Version: 6, Attempt: "a41"},
		"t7": {ID: "t7", Kind: "task", Repo: "r1", Plan: "p5", Title: "Lost", State: "running", Version: 6, Attempt: "a39"},
		"t8": {ID: "t8", Kind: "task", Repo: "r1", Plan: "p5", Title: "Failing", State: "failed", Version: 8, Attempt: "a41"},
		"t9": {ID: "t9", Kind: "task", Repo: "r1", Plan: "p5", Title: "Done", State: "done", Version: 8, Attempt: "a39"},
	}
	fc.reads = func(r control.Request) (control.Response, bool) {
		it, ok := items[r.ID]
		return control.Response{Item: &it}, ok
	}
	d := newDashboard(fc.client())
	type offer struct {
		version int
		actions []string
		held    bool
	}
	for _, c := range []struct {
		id   string
		want offer
	}{
		{"t1", offer{3, []string{"retry", "complete-external", "priority", "drop", "delete"}, false}},
		{"t2", offer{5, []string{"resume", "complete-external", "priority", "drop", "delete"}, true}},
		{"t3", offer{2, []string{"priority", "drop", "delete"}, false}},
		{"p5", offer{9, []string{"approve", "priority", "drop", "delete"}, false}},
		{"t4", offer{6, []string{"task-stop", "priority", "drop", "delete"}, false}},
		{"t7", offer{6, []string{"priority", "drop", "delete"}, false}},
		{"t8", offer{8, []string{"retry", "priority", "drop", "delete"}, false}},
		{"t9", offer{8, []string{}, false}},
	} {
		id, want := c.id, c.want
		res, body := d.get(t, "GET", "127.0.0.1:7332", "/api/items/"+id)
		var env struct{ Data ItemDetail }
		if err := json.Unmarshal([]byte(body), &env); err != nil || res.StatusCode != 200 {
			t.Fatalf("GET %s = %d %s %v", id, res.StatusCode, body, err)
		}
		if env.Data.Version != want.version || !reflect.DeepEqual(env.Data.Actions, want.actions) || env.Data.Held != want.held {
			t.Errorf("%s: version %d, actions %v, held %t; want %+v", id, env.Data.Version, env.Data.Actions, env.Data.Held, want)
		}
	}
	want := "get,attempts,get,attempts,get,attempts,get,list,get,attempts,get,attempts,get,attempts,get"
	if got := strings.Join(fc.calls(), ","); got != want {
		t.Fatalf("calls = %s: attempts are read for each unfinished task that has one, and an open plan's tasks", got)
	}
}
