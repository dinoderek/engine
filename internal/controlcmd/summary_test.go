package controlcmd

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func TestSummaryCommandReadsButDoesNotAnswer(t *testing.T) {
	t.Parallel()
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--slug", "team/web", "--title", "Web", "--remote", "remote").Item
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Filter results").Item
	q := command(t, e, "ask", plan.ID, "Keep existing filters?", "--choice", "Keep", "--choice", "Drop", "--recommend", "0").Updates[0]
	out := e.Out.(*bytes.Buffer)
	out.Reset()
	if code := Main([]string{"summary"}, e); code != 0 {
		t.Fatalf("summary: %d %s", code, e.Err)
	}
	for _, want := range []string{"#" + itoa(q.ID), "Keep existing filters?", "Keep / Drop", "Recommended — Keep",
		"engine inbox --operator --after", "engine resolve", "team/web · Filter results", "awaiting approval"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %s", want, out)
		}
	}
	out.Reset()
	if code := Main([]string{"summary", "--json"}, e); code != 0 {
		t.Fatal(e.Err)
	}
	var got control.WorkSummary
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || len(got.Attention) != 1 || got.Attention[0].Question != q.ID ||
		len(got.Pending) != 1 || got.Pending[0].ID != plan.ID || got.Running == nil {
		t.Fatalf("summary JSON: %v %s", err, out)
	}
	if inbox := command(t, e, "inbox", "--operator").Updates; len(inbox) != 1 || inbox[0].ID != q.ID {
		t.Fatal(inbox)
	}
}

func TestSummaryRendersSectionsAndProgress(t *testing.T) {
	t.Parallel()
	s := &control.WorkSummary{
		Attention: []control.Attention{{Target: "mac", Reason: "It waits for input.", Stuck: control.StuckWaiting, Since: time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC), Next: "engine attach t4"}},
		Running: []control.SummaryPlan{{ID: "p2", Repo: "example/app", Title: "Search", Status: "executing", Done: 1, Total: 3,
			Sessions: []control.SummarySession{{ID: "t4", Title: "Build\nindex", Host: "mac", Observed: "working", State: "in-review",
				Started: time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC), Progress: "CI pending", PR: "review-url"}}}},
		Pending: []control.SummaryPlan{{ID: "p5", Repo: "example/app", Title: "Sort", Status: "waiting", Waiting: []string{"waiting on p2"}}},
	}
	var buf bytes.Buffer
	if err := printSummary(&buf, s, false); err != nil {
		t.Fatal(err)
	}
	want := `1. Open questions and items needing attention
   •  mac — It waits for input. (waiting since 07 Nov 08:00 UTC)
      Next — engine attach t4

2. Running tasks and plans
   p2  example/app · Search — executing · coordination stopped · 1/3 tasks done
      t4  Build index — in-review · working on mac · since 07 Nov 09:00 UTC
          CI pending
          review-url

3. Pending plans
   p5  example/app · Sort — waiting
      waiting on p2
`
	if buf.String() != want {
		t.Fatalf("summary:\n%s\nwant:\n%s", &buf, want)
	}
	buf.Reset()
	if err := printSummary(&buf, &control.WorkSummary{}, false); err != nil || strings.Count(buf.String(), "None.") != 3 {
		t.Fatal(err, &buf)
	}
	if err := printSummary(&buf, nil, false); err == nil {
		t.Fatal("reported a missing summary as empty")
	}
}

func TestSummaryGroupsAnInitiativesPlansAndSaysWhatWaits(t *testing.T) {
	t.Parallel()
	in := &control.InitiativeRef{ID: "n9", Name: "app-goal-n9", Title: "Reach\nthe goal"}
	s := &control.WorkSummary{
		Waiting: []control.WaitingRound{{Initiative: *in, Kind: control.RoundInvites, Since: time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC), Text: "The next step is ready: Pick one", Next: "engine attach n9"}},
		Pending: []control.SummaryPlan{
			{ID: "p1", Repo: "example/app", Title: "Sort", Status: "approved", Initiative: in, Waiting: []string{"awaiting dispatch"}},
			{ID: "p2", Repo: "example/app", Title: "Alone", Status: "approved"},
			{ID: "p3", Repo: "example/app", Title: "Search", Status: "approved", Initiative: in},
		},
	}
	var buf bytes.Buffer
	if err := printSummary(&buf, s, false); err != nil {
		t.Fatal(err)
	}
	want := `1. Open questions and items needing attention
   Waiting for you
   •  app-goal-n9  Reach the goal — The next step is ready: Pick one (since 07 Nov 08:00 UTC)
      Next — engine attach n9

2. Running tasks and plans
   None.

3. Pending plans
   Initiative app-goal-n9  Reach the goal
     p1  example/app · Sort — approved
        awaiting dispatch
     p3  example/app · Search — approved
   p2  example/app · Alone — approved
`
	if buf.String() != want {
		t.Fatalf("summary:\n%s\nwant:\n%s", &buf, want)
	}
}
