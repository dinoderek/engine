package controlcmd

import (
	"bytes"
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestServerLintBeforeApprovalIsReadOnly(t *testing.T) {
	for _, tt := range []struct {
		name, body, want string
		tasks, code      int
	}{
		{"valid", "## Outcome\nWorks\n## Tests\nProve it", "the plan passes, 1 tasks", 1, 0},
		{"invalid", "## Outcome\nWorks", "no ## Tests section", 1, 1},
		{"empty", "", "the feature has no tasks", 0, 1},
		{"no-acceptance", "## Outcome\nWorks\n## Tests\nProve it", "no acceptance task", 2, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e, svc := environment(t)
			repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "remote").Item
			plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature").Item
			for range tt.tasks {
				command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", plan.ID, "--title", "Task", "--body", tt.body)
			}
			before := records(t, svc.Store)
			e.Out.(*bytes.Buffer).Reset()
			if code := Main([]string{"lint", plan.ID}, e); code != tt.code || !strings.Contains(e.Out.(*bytes.Buffer).String(), tt.want) {
				t.Fatalf("lint: %d, out %s, err %s", code, e.Out, e.Err)
			}
			if after := records(t, svc.Store); !reflect.DeepEqual(before, after) {
				t.Fatal("lint changed state")
			}
		})
	}
}

func TestServerLintErrors(t *testing.T) {
	e, _ := environment(t)
	for _, args := range [][]string{nil, {"t1"}, {"p0"}, {"pX"}, {"p1", "extra"}} {
		if code := Main(append([]string{"lint"}, args...), e); code != 2 {
			t.Fatal(args, code)
		}
	}
	if code := Main([]string{"lint", "p999"}, e); code != 1 {
		t.Fatal(code)
	}
	e.Client = nil
	if code := Main([]string{"lint", "p1"}, e); code != 1 {
		t.Fatal(code)
	}
}

func TestExternalCompletionCLI(t *testing.T) {
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "remote").Item
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature").Item
	task := command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", plan.ID, "--title", "Done elsewhere").Item
	pr := "https://github.com/" + repo.Slug + "/pull/" + itoa(42)
	done := command(t, e, "task", "complete-external", task.ID, "--version", "1", "--pr", pr).Item
	if done.State != "done" || done.PR != pr || done.Attempt != "" {
		t.Fatal(done)
	}
	if _, err := Parse([]string{"plan", "complete-external", plan.ID, "--version", "1", "--pr", pr}, e); err == nil {
		t.Fatal("accepted plan operation")
	}
	// Ordinary workflow transitions are not loosened by this command.
	task = command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", plan.ID, "--title", "Still todo").Item
	if code := Main([]string{"task", "state", task.ID, "--version", "1", "--state", "done"}, e); code != 1 {
		t.Fatal(code)
	}
	if code := Main([]string{"task", "complete-external", task.ID, "--pr", pr}, e); code != 1 {
		t.Fatal("accepted unversioned completion")
	}
}

// records are every record of s a Tx can read, to compare before and after a
// command.
func records(t *testing.T, s *control.Store) (out struct {
	Items    map[string]control.Item
	Attempts []control.Attempt
	Queue    []control.QueueEntry
	Hosts    map[string]control.HostRecord
	Updates  []control.Update
}) {
	t.Helper()
	out.Items = map[string]control.Item{}
	err := s.Read(context.Background(), func(tx *control.Tx) error {
		for _, item := range tx.ItemsByKindUnder("", "") {
			out.Items[item.ID] = item
		}
		out.Attempts = tx.AttemptsFor("")
		slices.SortFunc(out.Attempts, func(a, b control.Attempt) int { return control.Number(a.ID) - control.Number(b.ID) })
		out.Queue, out.Hosts = tx.QueueEntries(), tx.HostRecords()
		slices.SortFunc(out.Queue, func(a, b control.QueueEntry) int { return a.Seq - b.Seq })
		out.Updates = slices.Collect(tx.UpdatesAfter(0, ""))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// engine lint reads the plan view's tasks outside the plan, so it finds a
// cycle that only plan delivery makes: a task outside waiting on one of the
// plan's tasks waits for the whole plan.
func TestLintFindsACycleThroughATaskOutsideThePlan(t *testing.T) {
	e, svc := environment(t)
	body := "## Outcome\nWorks\n## Tests\nProve it"
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "remote").Item
	command(t, e, "repo", "gates", repo.ID, "--version", "1", "--focused", "a", "--full", "b")
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature", "--delivery", "task").Item
	other := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Other", "--delivery", "task").Item
	b := command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", plan.ID, "--title", "B", "--body", body).Item
	x := command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", other.ID, "--title", "X", "--body", body, "--depends", b.ID).Item
	a := command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", plan.ID, "--title", "A", "--body", body, "--depends", x.ID).Item
	command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", plan.ID, "--title", "Acceptance", "--body", body, "--depends", a.ID+","+b.ID)
	// A record from before the server refused such a change.
	if err := svc.Store.Write(context.Background(), func(tx *control.Tx) error {
		p, _ := tx.Item(plan.ID)
		p.Delivery = control.DeliveryPlan
		tx.PutItem(p)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	e.Out.(*bytes.Buffer).Reset()
	code := Main([]string{"lint", plan.ID}, e)
	out := e.Out.(*bytes.Buffer).String()
	want := a.ID + ": plan delivery: is in a dependency cycle through a task outside the plan"
	if code != 1 || !strings.Contains(out, want) || strings.Contains(out, b.ID+": plan delivery") || slices.Contains(strings.Fields(out), x.ID+":") {
		t.Fatalf("lint: %d %s", code, out)
	}
}
