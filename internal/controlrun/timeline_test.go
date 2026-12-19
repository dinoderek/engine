package controlrun

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// cannedGH answers the GitHub times' gh calls with GitHub's canned output,
// failing them while fail is set, and counts them.
type cannedGH struct {
	fail  error
	calls []string
}

func (g *cannedGH) run(_ string, _ []string, name string, args ...string) (string, error) {
	line := name + " " + strings.Join(args, " ")
	g.calls = append(g.calls, line)
	if g.fail != nil {
		return "", g.fail
	}
	switch {
	case strings.Contains(line, "pr view"):
		return `{"number":42,"createdAt":"2026-11-07T08:30:00Z","mergedAt":"2026-11-07T09:00:00Z","headRefName":"engine/p2-t3"}`, nil
	case strings.Contains(line, "/activity"):
		return `[{"id":77,"timestamp":"2026-11-07T08:20:00Z","activity_type":"push","before":"aaaaaaaa","after":"bbbbbbbb"}]`, nil
	}
	return `{"workflow_runs":[{"id":5,"run_attempt":1,"name":"gates","event":"pull_request","head_sha":"bbbbbbbb","status":"completed",
 "conclusion":"success","created_at":"2026-11-07T08:31:00Z","run_started_at":"2026-11-07T08:32:00Z","updated_at":"2026-11-07T08:40:00Z"}]}`, nil
}

// timesMerger is a merging host whose gh reads GitHub times from g.
type timesMerger struct {
	*merger
	gh *cannedGH
}

func (m timesMerger) GitHubTimes(r hostops.TimesRequest) (hostops.Times, error) {
	return hostops.GitHubTimes(hostops.Deps{Run: m.gh.run}, r)
}

// timelineOf is the task's timeline as the server reads it.
func timelineOf(t *testing.T, c *Coordinator, task string) control.Timeline {
	t.Helper()
	out, err := c.Service.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: "timeline", ID: task})
	if err != nil {
		t.Fatal(err)
	}
	return *out.Timeline
}

// storedEvents are the task's stored events, as source:id.
func storedEvents(t *testing.T, c *Coordinator, task string) []string {
	t.Helper()
	var out []string
	err := c.Service.Store.Read(context.Background(), func(tx *control.Tx) error {
		for _, e := range tx.TimelineOf(task) {
			out = append(out, e.Source+":"+e.SourceID)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

func TestAMergedTasksGitHubTimesAreFetchedOnceAndAFailureIsRetriedLater(t *testing.T) {
	t.Parallel()
	c, m, task, _ := requested(t, reply(hostops.CodeMerged, "merged at "+reviewedHead))
	gh := &cannedGH{fail: errors.New("gh: HTTP 502")}
	c.Client = func(hosts.Host) remote.Client { return timesMerger{merger: m, gh: gh} }
	now := c.Service.Now()
	c.Service.Now = func() time.Time { return now }
	pass(t, c) // merges the task, which makes its fetch due
	pass(t, c) // fetches, and fails
	if len(gh.calls) != 1 || !slices.Contains(storedEvents(t, c, task.ID), "github:failed/1") {
		t.Fatalf("calls %q, stored %v", gh.calls, storedEvents(t, c, task.ID))
	}
	pass(t, c) // the retry is not due yet
	if len(gh.calls) != 1 {
		t.Fatalf("retried at once: %q", gh.calls)
	}
	gh.fail = nil
	now = now.Add(time.Hour)
	pass(t, c)
	pass(t, c)
	if len(gh.calls) != 4 { // the PR, then its one branch's pushes and runs
		t.Fatalf("calls %q", gh.calls)
	}
	for _, want := range []string{"github:pr/opened", "github:pr/merged", "github:push/77", "github:ci/5/1", "github:fetched", "update:"} {
		if !slices.ContainsFunc(storedEvents(t, c, task.ID), func(e string) bool { return strings.HasPrefix(e, want) }) {
			t.Errorf("no stored %s in %v", want, storedEvents(t, c, task.ID))
		}
	}
	tl := timelineOf(t, c, task.ID)
	i := slices.IndexFunc(tl.Events, func(e control.TimelineEvent) bool { return e.Kind == control.EventCI })
	if i < 0 || tl.Events[i].Phase != control.PhaseCI || tl.Events[i].Detail != "gates (pull_request) on bbbbbbb: success" {
		t.Fatalf("the CI run %+v", tl.Events)
	}
}

func TestATaskWithNothingOnGitHubIsFetchedWithoutAHostCall(t *testing.T) {
	t.Parallel()
	c, m, task, _ := requested(t, reply(hostops.CodeMerged, "merged at "+reviewedHead))
	gh := &cannedGH{}
	c.Client = func(hosts.Host) remote.Client { return timesMerger{merger: m, gh: gh} }
	pass(t, c)
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(task.ID)
		item.PR = ""
		tx.PutItem(item)
		at, _ := tx.Attempt(item.Attempt)
		at.Branch = ""
		tx.PutAttempt(at)
		return nil
	})
	pass(t, c)
	if len(gh.calls) != 0 || !slices.Contains(storedEvents(t, c, task.ID), "github:fetched") {
		t.Fatalf("calls %q, stored %v", gh.calls, storedEvents(t, c, task.ID))
	}
}

func TestAPassStoresItsSessionsTimelinesAndTheIdleSpellsItSawEnd(t *testing.T) {
	t.Parallel()
	c, m, task, _ := requested(t, reply(hostops.CodePendingChecks, "checks are running"))
	start := c.Service.Now()
	m.status.Windows[0].State = session.StateWaiting
	pass(t, c)
	later := start.Add(OutageGap / 2) // no outage between the passes
	c.Service.Now = func() time.Time { return later }
	m.status.Windows[0].State = session.StateWorking
	pass(t, c)
	tl := timelineOf(t, c, task.ID)
	i := slices.IndexFunc(tl.Events, func(e control.TimelineEvent) bool { return e.Kind == control.EventIdle })
	if i < 0 || !tl.Events[i].At.Equal(start) || !tl.Events[i].End.Equal(later) || tl.Events[i].Open {
		t.Fatalf("the idle spell in %+v", tl.Events)
	}
	stored := storedEvents(t, c, task.ID)
	for _, want := range []string{"attempt:" + tl.Events[i].Attempt + "/idle/", "update:"} {
		if !slices.ContainsFunc(stored, func(e string) bool { return strings.HasPrefix(e, want) }) {
			t.Errorf("no stored %s in %v", want, stored)
		}
	}
	if slices.ContainsFunc(stored, func(e string) bool { return strings.HasSuffix(e, "/session") }) {
		t.Errorf("stored the open session: %v", stored)
	}
}

func TestGitHubEventsAreTheTimesAsTimelineEvents(t *testing.T) {
	t.Parallel()
	at := func(m int) time.Time { return time.Date(2026, 11, 7, 9, m, 0, 0, time.UTC) }
	events := githubEvents(hostops.Times{
		PR:     &hostops.PRTimes{Number: 4, Opened: at(1)},
		Pushes: []hostops.Push{{ID: 8, At: at(2), Branch: "b", Before: "0123456789", After: "abc", Forced: true}, {ID: 9}},
		Runs: []hostops.CIRun{{ID: 5, Name: "gates", Event: "push", Head: "abcdef0123", Status: "in_progress", Created: at(3)},
			{ID: 6, Attempt: 2, Name: "gates", Status: "completed", Conclusion: "failure", Started: at(4), Updated: at(9)},
			{ID: 7, Status: "queued"}},
	})
	var got []string
	for _, e := range events {
		got = append(got, e.SourceID+" "+e.Kind+" "+e.Detail+" "+e.End.Format("04"))
	}
	want := []string{"pr/opened pr-opened #" + "4 00", "push/8 push b 0123456..abc, forced 00",
		"ci/5/1 ci gates (push) on abcdef0: in_progress 00", "ci/6/2 ci gates () on : failure 09"}
	if !slices.Equal(got, want) {
		t.Fatalf("events\n got %q\nwant %q", got, want)
	}
	if merged := githubEvents(hostops.Times{PR: &hostops.PRTimes{Number: 5, Merged: at(3)}}); len(merged) != 1 || merged[0].Kind != control.EventPRMerged {
		t.Fatalf("a PR without its opening: %+v", merged)
	}
}
