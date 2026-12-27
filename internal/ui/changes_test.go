package ui

import (
	"encoding/json"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// Which of drop, delete, reopen and restore an item allows, by its state and
// what surrounds it.
func TestLifecycleActionsFollowTheState(t *testing.T) {
	t.Parallel()
	task := func(state string, set ...func(*control.Item)) control.Item {
		it := control.Item{ID: "t5", Kind: "task", Plan: "p2", State: state, Version: 1}
		for _, f := range set {
			f(&it)
		}
		return it
	}
	plan := func(state string) control.Item {
		return control.Item{ID: "p2", Kind: "plan", State: state, Version: 1}
	}
	pending := func(it *control.Item) { it.Dropped = &control.Drop{Pending: true} }
	deleting := func(it *control.Item) { it.Dropped = &control.Drop{Pending: true, Delete: true} }
	dropped := func(it *control.Item) { it.Dropped = &control.Drop{State: "todo"} }
	deleted := func(it *control.Item) { it.Deleted = &control.Deletion{} }
	with := func(it control.Item, set func(*control.Item)) control.Item { set(&it); return it }
	open := surroundings{Plan: plan("planned")}
	oneShot := func(it control.Item) surroundings { it.OneShot = true; return surroundings{Plan: it} }
	for _, tc := range []struct {
		name   string
		it     control.Item
		around surroundings
		want   []string
	}{
		{"a todo task", task("todo"), open, []string{"drop", "delete"}},
		{"a running task", task("running"), open, []string{"drop", "delete"}},
		{"an in-review task", task("in-review"), open, []string{"drop", "delete"}},
		{"a task at a hard stop", task("needs-human"), open, []string{"drop", "delete"}},
		{"a failed task", task("failed"), open, []string{"drop", "delete"}},
		{"a done task", task("done"), open, nil},
		{"an integrated task still open is not deleted", task("in-review", func(it *control.Item) { it.Integrated = &control.TaskIntegration{} }), open, []string{"drop"}},
		{"a task whose drop waits is called back, or deleted", task("running", pending), open, []string{"reopen", "delete"}},
		{"a task whose delete waits", task("running", deleting), open, []string{"reopen"}},
		{"an integrated task whose drop waits", task("running", pending, func(it *control.Item) { it.Integrated = &control.TaskIntegration{} }), open, []string{"reopen"}},
		{"a plan whose drop waits", with(plan("planned"), pending), surroundings{}, []string{"reopen", "delete"}},
		{"a dropped task", task("cancelled", dropped), open, []string{"reopen", "delete"}},
		{"a dropped task of a dropped plan returns with it", task("cancelled", dropped), surroundings{Plan: with(plan("cancelled"), dropped)}, []string{"delete"}},
		{"a dropped task of a plan about to be dropped", task("cancelled", dropped), surroundings{Plan: with(plan("planned"), pending)}, []string{"delete"}},
		{"a dropped task of a done plan", task("cancelled", dropped), surroundings{Plan: plan("done")}, []string{"delete"}},
		{"a dropped one-shot's task", task("cancelled", dropped), oneShot(with(plan("cancelled"), dropped)), []string{"reopen", "delete"}},
		{"a deleted task", task("cancelled", dropped, deleted), open, []string{"restore"}},
		{"a deleted task of a dropped plan", task("cancelled", dropped, deleted), surroundings{Plan: with(plan("cancelled"), dropped)}, []string{"restore"}},
		{"a task deleted with its plan returns with it", task("cancelled", dropped, deleted), surroundings{Plan: with(plan("cancelled"), deleted)}, nil},
		{"a deleted one-shot's task", task("cancelled", dropped, deleted), oneShot(with(plan("cancelled"), deleted)), []string{"restore"}},
		{"a plan in preparation", plan("prepare"), surroundings{}, []string{"drop", "delete"}},
		{"a planned plan", plan("planned"), surroundings{}, []string{"drop", "delete"}},
		{"a plan with merged work is not deleted", plan("planned"), surroundings{Merged: true}, []string{"drop"}},
		{"a one-shot whose work merged", with(plan("planned"), func(it *control.Item) { it.OneShot = true }), surroundings{Merged: true}, nil},
		{"a done plan", plan("done"), surroundings{Merged: true}, nil},
		{"a dropped plan", with(plan("cancelled"), dropped), surroundings{}, []string{"reopen", "delete"}},
		{"a dropped plan with merged work", with(plan("cancelled"), dropped), surroundings{Merged: true}, []string{"reopen"}},
		{"a deleted plan", with(with(plan("cancelled"), dropped), deleted), surroundings{}, []string{"restore"}},
	} {
		if got := lifecycleActions(tc.it, tc.around); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

// A plan whose drop waits is not run or stopped, which the server refuses.
func TestAPlanAboutToBeDroppedIsNeitherRunNorStopped(t *testing.T) {
	t.Parallel()
	for _, coordinating := range []bool{true, false} {
		it := control.Item{ID: "p2", Kind: "plan", State: "planned", Version: 1, ApprovedVersion: 1, Coordinating: coordinating, Dropped: &control.Drop{Pending: true}}
		if got := itemControls(it, control.Attempt{}, surroundings{}).Actions; !slices.Equal(got, []string{"priority", "reopen", "delete"}) {
			t.Errorf("coordinating %t: %v", coordinating, got)
		}
	}
}

func TestShownStateSaysWhatIsDeletedOrAboutToGo(t *testing.T) {
	t.Parallel()
	for want, it := range map[string]control.Item{
		"running":                 {State: "running"},
		"blocked":                 {State: "planned", Status: "blocked"},
		"cancelled":               {State: "cancelled", Dropped: &control.Drop{}},
		"running (to be dropped)": {State: "running", Dropped: &control.Drop{Pending: true}},
		"running (to be deleted)": {State: "running", Dropped: &control.Drop{Pending: true, Delete: true}},
		"deleted":                 {State: "cancelled", Dropped: &control.Drop{}, Deleted: &control.Deletion{}},
	} {
		if got := shownState(it); got != want {
			t.Errorf("%+v is shown as %q, want %q", it, got, want)
		}
	}
}

// A plan pane offers each row what its plan allows, and an item read asks for
// what its record does not say.
func TestPlanAndItemReadsOfferTheLifecycle(t *testing.T) {
	t.Parallel()
	plan := control.Item{ID: "p2", Kind: "plan", Repo: "r1", State: "cancelled", Version: 3, Dropped: &control.Drop{State: "planned"}}
	done := control.Item{ID: "t5", Kind: "task", Plan: "p2", State: "done", Version: 4}
	gone := control.Item{ID: "t6", Kind: "task", Plan: "p2", State: "cancelled", Version: 5, Dropped: &control.Drop{Plan: "p2"}}
	items := map[string]control.Item{"p2": plan, "t5": done, "t6": gone}
	c := &recorder{aggregates: true, reply: func(r control.Request) (control.Response, error) {
		switch r.Op {
		case "get":
			it := items[r.ID]
			return control.Response{Item: &it}, nil
		case "list":
			return control.Response{Items: []control.Item{done, gone}}, nil
		}
		return control.Response{Items: []control.Item{plan, done, gone}}, nil
	}}
	up := newUpstream(c, time.Now, t.Logf)
	env, _ := up.plan(t.Context(), "p2")
	d := env.Data.(PlanDetail)
	if !slices.Equal(d.Actions, []string{"reopen"}) || len(d.Tasks[0].Actions) != 0 || !slices.Equal(d.Tasks[1].Actions, []string{"delete"}) {
		t.Errorf("the dropped plan offers %v, its done task %v and its dropped task %v", d.Actions, d.Tasks[0].Actions, d.Tasks[1].Actions)
	}
	for id, want := range map[string][]string{"p2": {"reopen"}, "t5": {}, "t6": {"delete"}} {
		env, status := up.item(t.Context(), id)
		if got := env.Data.(ItemDetail); status != 200 || !slices.Equal(got.Actions, want) {
			t.Errorf("the panel of %s offers %v (%d), want %v", id, got.Actions, status, want)
		}
	}
}

// A write's reply carries what the server did, and whether it can be undone.
func TestAChangeReturnsTheReplyAndItsUndo(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		op, body, state string
		undo            bool
	}{
		{"drop", `{"key":"k","version":1}`, "dropped", true},
		{"drop", `{"key":"k","version":1}`, "dropping", true},
		{"delete", `{"key":"k","version":1}`, "deleted", true},
		{"delete", `{"key":"k","version":1}`, "deleting", true},
		{"reopen", `{"key":"k"}`, "reopened", false},
		{"restore", `{"key":"k"}`, "restored", false},
	} {
		changes := []control.Change{{Item: "p2", State: tc.state}, {Item: "t5", Name: "eng-fix-t5", State: tc.state, Notes: []string{"Withdrew question 9."}}}
		c := &recorder{reply: func(control.Request) (control.Response, error) {
			return control.Response{Item: &control.Item{ID: "t5", Version: 2}, Changes: changes}, nil
		}}
		_, env := send(t, newWriter(c), "/api/items/t5/"+tc.op, tc.body)
		raw, err := json.Marshal(env.Data)
		if err != nil {
			t.Fatal(err)
		}
		var got Applied
		if err := json.Unmarshal(raw, &got); err != nil || got.Undo != tc.undo || !reflect.DeepEqual(got.Changes, changes) {
			t.Errorf("%s leaving it %s returned %s, want undo %t", tc.op, tc.state, raw, tc.undo)
		}
	}
}

func TestThePreviewRouteReadsWhatAChangeWouldDo(t *testing.T) {
	t.Parallel()
	c := &recorder{reply: func(r control.Request) (control.Response, error) {
		if r.ID == "t9" {
			return control.Response{}, &control.Problem{Status: 409, Message: "t9 is done: merged work is not deleted"}
		}
		return control.Response{Effects: []string{"No session is running."}}, nil
	}}
	d := newDashboard(c)
	for _, tc := range []struct {
		target string
		status int
		says   string
	}{
		{"/api/items/t5/preview?change=drop", 200, `{"effects":["No session is running."]}`},
		{"/api/items/p2/preview?change=delete", 200, "No session is running."},
		{"/api/items/t9/preview?change=delete", 409, "merged work is not deleted"},
		{"/api/items/t5/preview?change=restore", 400, "a drop or a delete"},
		{"/api/items/t5/preview", 400, "a drop or a delete"},
		{"/api/items/r1/preview?change=drop", 404, "unknown item"},
	} {
		res, body := d.get(t, "GET", "127.0.0.1", tc.target)
		if res.StatusCode != tc.status || !strings.Contains(body, tc.says) {
			t.Errorf("GET %s = %d %s, want %d %q", tc.target, res.StatusCode, body, tc.status, tc.says)
		}
	}
	want := []control.Request{{Op: control.OpChangePreview, ID: "t5", State: "drop"}, {Op: control.OpChangePreview, ID: "p2", State: "delete"}, {Op: control.OpChangePreview, ID: "t9", State: "delete"}}
	if got := c.sent(); !reflect.DeepEqual(got, want) {
		t.Errorf("sent %+v, want %+v", got, want)
	}
}

// Deleted work shows under its own state filter and no other: newest delete
// first, a one-shot as one row, a task by itself as a task.
func TestOnlyTheDeletedFilterListsDeletedWork(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	gone := func(id, kind, title string, hours int) control.Item {
		return control.Item{ID: id, Kind: kind, Repo: "r1", Title: title, State: "cancelled", Deleted: &control.Deletion{At: at.Add(time.Duration(hours) * time.Hour)}}
	}
	single := gone("p8", "plan", "One-shot", 3)
	single.OneShot, single.DisplayTask = true, "t9"
	child := gone("t9", "task", "Fix it", 3)
	child.Plan, child.Name = "p8", "eng-fix-t9"
	deleted := []control.Item{gone("p7", "plan", "Old search", 1), gone("t12", "task", "Unused card", 2), single, child}
	down := false
	c := &recorder{aggregates: true, reply: func(r control.Request) (control.Response, error) {
		switch {
		case r.Op == control.OpDeleted && down:
			return control.Response{}, &control.Problem{Status: 503, Message: "busy"}
		case r.Op == control.OpDeleted:
			return control.Response{Items: deleted}, nil
		}
		return control.Response{Items: append(fixtureRepos(), fixturePlans()...)}, nil
	}}
	up := newUpstream(c, time.Now, t.Logf)
	read := func(q string) (PlanList, Envelope) {
		v, _ := url.ParseQuery(q)
		env, _ := up.plans(t.Context(), filterOf(v), v.Get("cached") == "1")
		return env.Data.(PlanList), env
	}
	got, _ := read("state=deleted")
	if !slices.Equal(ids(got.Plans), []string{"p8", "t12", "p7"}) || got.Total != 3 || len(got.Repos) != 2 || slices.Contains(got.States, "deleted") {
		t.Fatalf("deleted list %+v", got)
	}
	if one, task := got.Plans[0], got.Plans[1]; one.Task != "t9" || one.Name != "eng-fix-t9" || one.Title != "Fix it" || one.Kind != "" || task.Kind != "task" || task.State != "deleted" || !task.Updated.Equal(at.Add(2*time.Hour)) {
		t.Errorf("rows %+v", got.Plans)
	}
	if got, _ = read("state=deleted&q=unused&cached=1"); !slices.Equal(ids(got.Plans), []string{"t12"}) {
		t.Errorf("searched: %v", ids(got.Plans))
	}
	for _, state := range []string{"all", "running", "cancelled"} {
		if got, _ = read("state=" + state); slices.ContainsFunc(got.Plans, func(p PlanRow) bool { return p.State == "deleted" }) {
			t.Errorf("the %s filter shows deleted work: %v", state, ids(got.Plans))
		}
	}
	deleted = deleted[:1]
	if got, _ = read("state=deleted&cached=1"); !slices.Equal(ids(got.Plans), []string{"p7"}) {
		t.Errorf("after a restore the cached plan list shows %v", ids(got.Plans))
	}
	down = true
	if got, env := read("state=deleted"); !env.Stale || !slices.Equal(ids(got.Plans), []string{"p7"}) {
		t.Errorf("while the server fails: %+v", env)
	}
}
