package control

import (
	"context"
	"strings"
	"testing"
	"time"
)

// dueOf is the task's pending GitHub fetch, if any.
func dueOf(t *testing.T, s *Store, task string) (GitHubDue, bool) {
	t.Helper()
	var d GitHubDue
	var ok bool
	if err := s.Read(context.Background(), func(tx *Tx) error { d, ok = tx.GitHubDueOf(task); return nil }); err != nil {
		t.Fatal(err)
	}
	return d, ok
}

// landTask records task's merge or integration, of kind, at minute 10, as
// the coordinator does: done, unless it is a plan's acceptance task.
func landTask(t *testing.T, s *Store, task, kind string, done bool) {
	t.Helper()
	edit(t, s, func(tx *Tx) {
		item := tx.item(task)
		item.State = map[bool]string{true: "done", false: "running"}[done]
		tx.PutItem(item)
		tx.AppendUpdate(coordinatorAt, Request{ID: task}, kind, "landed", minute(10))
	})
}

func TestAMergeOrIntegrationThatFinishesATaskMakesItsGitHubFetchDueOnce(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	merged, integrated, accepted := newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID)
	landTask(t, s.Store, merged.ID, MergeMerged, true)
	landTask(t, s.Store, integrated.ID, KindIntegrated, true)
	// A plan's acceptance task is not finished by its integration.
	landTask(t, s.Store, accepted.ID, KindIntegrated, false)
	for task, want := range map[string]bool{merged.ID: true, integrated.ID: true, accepted.ID: false} {
		if d, ok := dueOf(t, s.Store, task); ok != want || ok && !d.Due.Equal(minute(10)) {
			t.Errorf("%s: due %+v %v, want %v", task, d, ok, want)
		}
	}
	if err := s.RecordGitHubTimes(merged.ID, nil, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := dueOf(t, s.Store, merged.ID); ok {
		t.Fatal("still due after its fetch")
	}
	// Another merged update never fetches again, and nor does a record of
	// a task with nothing due.
	landTask(t, s.Store, merged.ID, MergeMerged, true)
	if _, ok := dueOf(t, s.Store, merged.ID); ok {
		t.Fatal("due again")
	}
	before := stored(t, s.Store, merged.ID)
	if err := s.RecordGitHubTimes(merged.ID, []TimelineEvent{{Source: SourceGitHub, SourceID: "push/1", At: minute(1), Kind: EventPush}}, ""); err != nil {
		t.Fatal(err)
	}
	if got := stored(t, s.Store, merged.ID); len(got) != len(before) {
		t.Fatalf("a second fetch recorded %d events", len(got)-len(before))
	}
}

func TestAFailedGitHubFetchIsLoggedAndRetriedLaterUntilAbandoned(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	landTask(t, s.Store, task.ID, MergeMerged, true)
	now := minute(10)
	s.Now = func() time.Time { return now }
	for n := 1; n < maxGitHubFailures; n++ {
		if err := s.RecordGitHubTimes(task.ID, nil, "gh: HTTP 502"); err != nil {
			t.Fatal(err)
		}
		d, ok := dueOf(t, s.Store, task.ID)
		wait := min(githubRetry<<(n-1), githubRetryMax)
		if !ok || d.Failures != n || !d.Due.Equal(now.Add(wait)) {
			t.Fatalf("after failure %d: %+v %v, want due after %s", n, d, ok, wait)
		}
		now = d.Due
	}
	if err := s.RecordGitHubTimes(task.ID, nil, "gh: HTTP 502"); err != nil {
		t.Fatal(err)
	}
	if _, ok := dueOf(t, s.Store, task.ID); ok {
		t.Fatal("still due after the last failure")
	}
	got := strings.Join(stored(t, s.Store, task.ID), "\n")
	if strings.Count(got, `"kind":"github-failed"`) != maxGitHubFailures || !strings.Contains(got, `"kind":"github-abandoned"`) ||
		!strings.Contains(got, "gh: HTTP 502; retried after 1m0s") {
		t.Fatalf("stored:\n%s", got)
	}
}

func TestAFetchWithAnEventGitHubCannotGiveIsAFailure(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	landTask(t, s.Store, task.ID, MergeMerged, true)
	for name, e := range map[string]TimelineEvent{
		"another source": {Source: "audit", SourceID: "x", At: minute(1), Kind: "k"},
		"the fetch mark": {Source: SourceGitHub, SourceID: githubFetched, At: minute(1), Kind: EventGitHubFetched},
		"no time":        {Source: SourceGitHub, SourceID: "push/1", Kind: EventPush},
	} {
		if err := s.RecordGitHubTimes(task.ID, []TimelineEvent{e}, ""); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if d, ok := dueOf(t, s.Store, task.ID); !ok || d.Failures == 0 {
			t.Fatalf("%s: recorded as fetched", name)
		}
	}
}
