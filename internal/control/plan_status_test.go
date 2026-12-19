package control

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPlanStatus(t *testing.T) {
	t.Parallel()
	plan := func(state string) Item { return Item{ID: "p1", Kind: "plan", State: state} }
	tasks := func(states ...string) []Item {
		var out []Item
		for _, s := range states {
			out = append(out, Item{Kind: "task", Plan: "p1", State: s})
		}
		return out
	}
	for _, tc := range []struct {
		name  string
		plan  Item
		tasks []Item
		asked bool
		want  string
	}{
		{"prepare is stored", plan("prepare"), nil, false, "prepare"},
		{"approved while planning", plan("approved"), nil, false, "approved"},
		{"a plan question blocks planning", plan("approved"), nil, true, "blocked"},
		{"planned with every task todo", plan("planned"), tasks("todo", "todo"), false, "planned"},
		{"a started task makes it executing", plan("planned"), tasks("done", "todo"), false, "executing"},
		{"in review is executing", plan("planned"), tasks("in-review"), false, "executing"},
		{"a hard stop blocks it", plan("planned"), tasks("running", "needs-human"), false, "blocked"},
		{"a failed task blocks it", plan("planned"), tasks("failed", "todo"), false, "blocked"},
		{"a plan question blocks it", plan("planned"), tasks("todo"), true, "blocked"},
		{"the acceptance task alone is still executing", plan("planned"), tasks("done", "done", "running"), false, "executing"},
		{"done stays done", plan("done"), tasks("needs-human"), true, "done"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := PlanStatus(tc.plan, tc.tasks, tc.asked); got != tc.want {
				t.Fatalf("PlanStatus = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestReadsCarryPlanStatusThatIsNeverStored(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	reject(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Forged", Status: "executing"}}, 400)
	plan = approve(t, s, plan)
	plan = *call(t, s, op, Request{Op: "state", ID: plan.ID, Version: plan.Version, State: "planned"}).Item
	for _, removed := range []string{"executing", "verifying", "blocked"} {
		reject(t, s, op, Request{Op: "state", ID: plan.ID, Version: plan.Version, State: removed}, 409)
	}
	status := func() string {
		t.Helper()
		got := call(t, s, op, Request{Op: "get", ID: plan.ID}).Item.Status
		listed := call(t, s, op, Request{Op: "list", State: "plan"}).Items[0].Status
		viewed := call(t, s, op, Request{Op: "plan-view", ID: plan.ID}).Items[0].Status
		if got != listed || got != viewed {
			t.Fatalf("get %q, list %q, plan-view %q disagree", got, listed, viewed)
		}
		return got
	}
	if got := status(); got != "planned" {
		t.Fatalf("status before dispatch = %q", got)
	}
	worker, _ := dispatch(t, s, task)
	if got := status(); got != "executing" {
		t.Fatalf("status after dispatch = %q", got)
	}
	call(t, s, worker, Request{Op: "ask", ID: plan.ID, Body: "May the feature change its API?"})
	if got := status(); got != "blocked" {
		t.Fatalf("status with a plan question = %q", got)
	}
	if got := call(t, s, op, Request{Op: "get", ID: task.ID}).Item.Status; got != "" {
		t.Fatalf("a task carries a status: %q", got)
	}
	out, err := s.Store.sql("SELECT data FROM items;")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "status") {
		t.Fatalf("a stored record carries a status: %s", out)
	}
}

func TestStoreMigratesRemovedPlanStates(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "control.db")
	records := map[string]Item{
		"item/r1": {ID: "r1", Kind: "repo", Version: 1, Title: "Demo", Slug: "o/d", Remote: "x", State: "active"},
		"item/p2": {ID: "p2", Kind: "plan", Version: 7, Repo: "r1", Title: "Executing", State: "executing", ApprovedVersion: 2},
		"item/p3": {ID: "p3", Kind: "plan", Version: 4, Repo: "r1", Title: "Verifying", State: "verifying", ApprovedVersion: 2},
		"item/p4": {ID: "p4", Kind: "plan", Version: 5, Repo: "r1", Title: "Blocked", State: "blocked", ApprovedVersion: 2},
		"item/p5": {ID: "p5", Kind: "plan", Version: 3, Repo: "r1", Title: "Planned", State: "planned", ApprovedVersion: 2},
		"item/t6": {ID: "t6", Kind: "task", Version: 2, Repo: "r1", Plan: "p4", Title: "Stopped", State: "needs-human"},
	}
	var sql strings.Builder
	sql.WriteString("CREATE TABLE records (key TEXT PRIMARY KEY, data TEXT NOT NULL);\n")
	for key, item := range records {
		b, _ := json.Marshal(item)
		sql.WriteString("INSERT INTO records VALUES ('" + key + "', '" + string(b) + "');\n")
	}
	sql.WriteString("PRAGMA user_version=1;\n")
	if _, err := fixtureSQL(context.Background(), path, sql.String()); err != nil {
		t.Fatal(err)
	}
	before := rawRecords(t, path, "SELECT key, data FROM records;")
	for range 2 { // the second open is a no-op
		store, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		st, err := store.snapshot()
		_ = store.Close()
		if err != nil {
			t.Fatal(err)
		}
		for key, item := range records {
			want := item
			if want.Kind == "plan" {
				want.State = "planned"
			}
			if got := st.Items[want.ID]; got.State != want.State || got.Version != want.Version {
				t.Fatalf("%s migrated to %+v", key, got)
			}
		}
		after := rawRecords(t, path, "SELECT 'item/' || id AS key, data FROM items;")
		for _, key := range []string{"item/r1", "item/p5", "item/t6"} {
			if after[key] != before[key] {
				t.Fatalf("%s changed: %s, was %s", key, after[key], before[key])
			}
		}
	}
	out, err := fixtureSQL(context.Background(), path, "PRAGMA user_version;")
	if err != nil || !strings.Contains(string(out), fmt.Sprintf(`"user_version":%d`, schemaVersion)) {
		t.Fatalf("schema version: %s %v", out, err)
	}
}

func rawRecords(t *testing.T, path, query string) map[string]string {
	t.Helper()
	out, err := fixtureSQL(context.Background(), path, query)
	if err != nil {
		t.Fatal(err)
	}
	var rows []struct{ Key, Data string }
	if err = json.Unmarshal(out, &rows); err != nil {
		t.Fatal(err)
	}
	raw := map[string]string{}
	for _, r := range rows {
		raw[r.Key] = r.Data
	}
	return raw
}

func TestAPlanReadCarriesItsOpenQuestionWithNoSessionAsking(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	if q := call(t, s, op, Request{Op: "get", ID: plan.ID}).Item.Question; q != nil {
		t.Fatalf("question before any ask: %+v", q)
	}
	asked := call(t, s, op, Request{Op: "ask", ID: plan.ID, Body: "Pause to decide scope"}).Updates[0]
	for name, got := range map[string]*UpdateRef{
		"get":       call(t, s, op, Request{Op: "get", ID: plan.ID}).Item.Question,
		"plan-view": call(t, s, op, Request{Op: "plan-view", ID: plan.ID}).Items[0].Question,
	} {
		if got == nil || got.Update != asked.ID || got.Item != plan.ID {
			t.Fatalf("%s question = %+v, want update %d", name, got, asked.ID)
		}
	}
	if q := call(t, s, op, Request{Op: "get", ID: task.ID}).Item.Question; q != nil {
		t.Fatalf("a task carries its plan's question: %+v", q)
	}
	reject(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Forged", Question: &UpdateRef{Update: 1}}}, 400)
	call(t, s, op, Request{Op: "resolve", ReplyTo: asked.ID, Body: "Go on"})
	if q := call(t, s, op, Request{Op: "get", ID: plan.ID}).Item.Question; q != nil {
		t.Fatalf("question after resolution: %+v", q)
	}
}

func TestPlanReadsCarryCreationAndLastUpdateThatAreNeverStored(t *testing.T) {
	t.Parallel()
	s := service(t)
	clock := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return clock }
	repo, plan := repoPlan(t, s)
	created := clock
	clock = clock.Add(time.Hour)
	reject(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Forged", Created: clock}}, 400)
	reject(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Forged", Updated: clock}}, 400)
	task := newTask(t, s, repo.ID, plan.ID)
	clock = clock.Add(time.Hour)
	said := call(t, s, op, Request{Op: "say", ID: task.ID, Body: "Later", Recipient: "operator"}).Updates[0]
	last := clock
	clock = clock.Add(time.Hour)
	call(t, s, op, Request{Op: "ack", ReplyTo: said.ID}) // an acknowledgement changes nothing
	clock = last
	for _, got := range []Item{
		*call(t, s, op, Request{Op: "get", ID: plan.ID}).Item,
		call(t, s, op, Request{Op: "list", State: "plan"}).Items[0],
		call(t, s, op, Request{Op: "overview"}).Items[1],
	} {
		if !got.Created.Equal(created) || !got.Updated.Equal(clock) {
			t.Fatalf("plan created %v, updated %v; want %v and the task's message at %v", got.Created, got.Updated, created, clock)
		}
	}
	if err := s.Store.Read(t.Context(), func(tx *Tx) error {
		if stored := tx.item(plan.ID); !stored.Created.IsZero() || !stored.Updated.IsZero() {
			t.Fatalf("stored plan carries times: %+v", stored)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
