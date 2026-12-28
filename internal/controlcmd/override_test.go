package controlcmd

import (
	"strings"
	"testing"
)

func TestOverrideCLI(t *testing.T) {
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "remote").Item
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature", "--body", "Requirements").Item
	task := command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", plan.ID, "--title", "Task", "--body", "## Outcome\nWorks\n").Item
	pr := "https://github.com/owner/demo/pull/" + "7"
	if got := command(t, e, "task", "override", task.ID, "--state", "done", "--pr", pr, "--why", "Merged by hand.").Item; got.State != "done" || got.PR != pr {
		t.Fatalf("the task: %+v", got)
	}
	if got := command(t, e, "plan", "override", "--force", plan.ID, "--state", "done", "--why", "Merged by hand.").Item; got.State != "done" {
		t.Fatalf("the plan: %+v", got)
	}
	for _, args := range []string{"repo override r1 --state done --why x", "task override t1 --why x", "task override --state done --why x"} {
		if _, err := Parse(strings.Fields(args), e); err == nil {
			t.Errorf("%s parsed", args)
		}
	}
	if !strings.Contains(Usage, "engine plan|task override <id> --state <state> --why <text>") {
		t.Error("the usage does not show override")
	}
}
