package control

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTaskFloorSumsAttemptSpansBeforeTakingPercentiles(t *testing.T) {
	t.Parallel()
	now := fixtureNow()
	since := now.AddDate(0, 0, -30)
	completions := []Update{
		{Item: "several", At: since}, {Item: "one", At: now},
		{Item: "long", At: now}, {Item: "none", At: now}, {Item: "medium", At: now},
		{Item: "unfinished"}, {Item: "old", At: since.Add(-time.Second)},
		{Item: "future", At: now.Add(time.Second)},
	}
	// In order: 0, 10, 15.5 (2.5 + 5.5 + 7.5), 25, 90 minutes.
	// The open attempt and each out-of-period task would skew the result.
	byTask := map[string][]Attempt{
		"several":    {floorAttempt(now, 150), floorAttempt(now, 330), floorAttempt(now, 450), {State: "running", Started: since}},
		"one":        {floorAttempt(now, 600)},
		"long":       {floorAttempt(now, 5400)},
		"medium":     {floorAttempt(now, 1500)},
		"unfinished": {floorAttempt(now, 240)},
		"old":        {floorAttempt(now, 240)},
		"future":     {floorAttempt(now, 240)},
	}
	for _, tt := range []struct {
		name  string
		tasks []Update
		want  TaskFloor
	}{
		{"no tasks", nil, TaskFloor{}},
		{"no eligible tasks", completions[5:], TaskFloor{}},
		{"one task with one attempt", completions[1:2], TaskFloor{1, 10, 10}},
		{"one task with several attempts", completions[:1], TaskFloor{1, 16, 16}},
		{"even sample", completions[:2], TaskFloor{2, 10, 13}},
		{"odd sample with a second-ranked quartile", completions, TaskFloor{5, 10, 16}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := computeTaskFloor(tt.tasks, since, now, func(id string) []Attempt { return byTask[id] })
			if got != tt.want {
				t.Fatalf("task floor = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func floorAttempt(end time.Time, seconds int) Attempt {
	return Attempt{State: "ended", Started: end.Add(-time.Duration(seconds) * time.Second), Ended: end}
}

func TestTaskFloorReadMatchesTheModuleOverASeededStore(t *testing.T) {
	t.Parallel()
	s := service(t)
	now := s.now()
	repo, plan := repoPlan(t, s)
	other := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "repo", Title: "Other", Slug: "owner/other", Remote: "git@example.test:owner/other.git"}}).Item
	completions, attempts := seedTaskFloor(t, s, repo, plan, other)
	want := computeTaskFloor(completions, now.AddDate(0, 0, -30), now, func(id string) []Attempt { return attempts[id] })
	if want != (TaskFloor{2, 0, 12}) {
		t.Fatalf("fixture task floor = %+v, want two tasks with 0 and 24 minutes", want)
	}
	token := Secret()
	server := httptest.NewServer(Handler(s, token, t.Logf))
	defer server.Close()
	client := Client{URL: server.URL, Token: token}
	r := Request{Op: "timeline-floor", ID: repo.ID}
	out, err := client.Call(t.Context(), r)
	if err != nil || out.TaskFloor == nil || *out.TaskFloor != want {
		t.Fatalf("served floor = %s, err = %v, want %+v", Encode(out), err, want)
	}

	r.Since = now.Add(-time.Hour)
	if got := call(t, s, op, r).TaskFloor; got == nil || *got != (TaskFloor{1, 24, 24}) {
		t.Fatalf("inclusive completion cutoff = %+v, want only the 24-minute task", got)
	}
	worker := Actor{Name: "planner", Role: "worker", Attempt: "a900"}
	r.Since = time.Time{}
	if got := call(t, s, worker, r).TaskFloor; got == nil || *got != want {
		t.Fatalf("planner's repository floor = %+v, want %+v", got, want)
	}
	reject(t, s, worker, Request{Op: r.Op, ID: other.ID}, 403)
	reject(t, s, op, Request{Op: r.Op}, 400)
	reject(t, s, op, Request{Op: r.Op, ID: plan.ID}, 404)
	reject(t, s, op, Request{Op: "get", ID: repo.ID, Since: now}, 400)
}

func seedTaskFloor(t *testing.T, s Service, repo, plan, other Item) ([]Update, map[string][]Attempt) {
	t.Helper()
	now := s.now()
	recent := now.Add(-time.Hour)
	entries := []struct {
		task Item
		at   time.Time
		kind string
	}{
		{Item{ID: "t901", Kind: "task", Repo: repo.ID, Plan: plan.ID, State: "done"}, recent, KindIntegrated},
		{Item{ID: "t902", Kind: "task", Repo: repo.ID, Plan: plan.ID, State: "done"}, now.AddDate(0, 0, -10), "complete-external"},
		{Item{ID: "t903", Kind: "task", Repo: repo.ID, Plan: plan.ID, State: "running"}, recent, KindIntegrated},
		{Item{ID: "t904", Kind: "task", Repo: repo.ID, Plan: plan.ID, State: "done"}, now.AddDate(0, 0, -31), "state"},
		{Item{ID: "t905", Kind: "task", Repo: other.ID, State: "done"}, recent, MergeMerged},
	}
	dispatch, retry, move := floorAttempt(recent.Add(-2*time.Hour), 420), floorAttempt(recent.Add(-time.Hour), 480), floorAttempt(recent, 540)
	retry.Reason = EndMoved
	attempts := map[string][]Attempt{
		"t901": {dispatch, retry, move},
		"t903": {floorAttempt(recent, 240)},
		"t905": {floorAttempt(recent, 600)},
	}
	var completions []Update
	err := s.Store.Write(context.Background(), func(tx *Tx) error {
		plan.Attempt = "a900"
		tx.PutItem(plan)
		tx.PutAttempt(Attempt{ID: plan.Attempt, Item: plan.ID, State: "running"})
		for _, entry := range entries {
			tx.PutItem(entry.task)
			u := tx.AppendUpdate(op, Request{ID: entry.task.ID}, entry.kind, "", entry.at)
			if entry.task.Repo == repo.ID && entry.task.State == "done" {
				completions = append(completions, u)
			}
			for _, at := range attempts[entry.task.ID] {
				at.ID, at.Item = tx.NextID("a"), entry.task.ID
				tx.PutAttempt(at)
			}
			tx.AppendUpdate(op, Request{ID: entry.task.ID}, "say", "Later message", now)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return completions, attempts
}

func TestTaskFloorCountsExternalCompletionInAMigratedStore(t *testing.T) {
	t.Parallel()
	s := Service{Store: openAt(t, fixtureDB(t)), Now: fixtureNow}
	if got := call(t, s, op, Request{Op: "timeline-floor", ID: "r1"}).TaskFloor; got == nil || *got != (TaskFloor{Tasks: 1}) {
		t.Errorf("the migrated store's task floor: %+v", got)
	}
}
