package controlcmd

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

const dropCard = "## Outcome\nWorks\n## Tests\nProve it"

func states(out control.Response) string {
	var all []string
	for _, c := range out.Changes {
		all = append(all, c.Item+" "+c.State)
	}
	return strings.Join(all, ", ")
}

func TestDropReopenDeleteAndRestoreTakeSeveralNamesAndIDs(t *testing.T) {
	t.Parallel()
	e, _ := environment(t)
	repo := command(t, e, "repo", "create", "--slug", "owner/demo", "--title", "Demo", "--remote", "ssh://example.test/demo").Item
	plan := command(t, e, "plan", "create", "--word", "plan", "--repo", repo.ID, "--title", "Feature", "--body", "Requirements").Item
	task := func(word string) *control.Item {
		return command(t, e, "task", "create", "--word", word, "--repo", repo.ID, "--plan", plan.ID, "--title", word, "--body", dropCard).Item
	}
	one, two, three := task("first"), task("second"), task("third")
	command(t, e, "plan", "approve", plan.ID)

	out := command(t, e, "drop", one.Name, strings.ToUpper(two.ID), "--why", "Split differently")
	if got := states(out); got != one.ID+" dropped, "+two.ID+" dropped" {
		t.Fatalf("dropped %q", got)
	}
	if d := command(t, e, "task", "show", one.ID).Item.Dropped; d == nil || d.Why != "Split differently" {
		t.Fatalf("drop record %+v", d)
	}
	if got := states(command(t, e, "reopen", one.ID+","+two.Name)); got != one.ID+" reopened, "+two.ID+" reopened" {
		t.Fatalf("reopened %q", got)
	}
	if out = command(t, e, "delete", three.ID, "--version", "1"); out.Item == nil || out.Item.Deleted == nil {
		t.Fatalf("deleted %+v", out.Item)
	}
	if got := len(command(t, e, "task", "list", plan.ID).Items); got != 2 {
		t.Fatalf("%d tasks listed", got)
	}
	if got := states(command(t, e, "restore", three.Name)); got != three.ID+" restored" {
		t.Fatalf("restored %q", got)
	}

	// The older verbs drop one, with or without a version.
	if out = command(t, e, "task", "cancel", three.ID); states(out) != three.ID+" dropped" {
		t.Fatalf("task cancel: %q", states(out))
	}
	if out = command(t, e, "plan", "cancel", plan.Name); out.Item.State != control.StateCancelled || len(out.Changes) != 3 {
		t.Fatalf("plan cancel: %+v", out.Changes)
	}
	if code, _, errOut := run(e, "drop", one.ID, plan.ID); code != 1 || !strings.Contains(errOut, "already dropped") {
		t.Errorf("a refused drop exited %d: %s", code, errOut)
	}
}
