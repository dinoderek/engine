package controlrun

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
)

// A planner runs on the harness's planner role and records deep; a task's
// kickoff names the reviewer role's model and effort. A role the harness
// leaves out runs at deep.
func TestRolesChooseThePlannerAndReviewerModels(t *testing.T) {
	for _, tt := range []struct {
		name                      string
		roles                     map[hosts.Tier]hosts.TierModel
		planner, reviewer, effort string
	}{
		{"roles set", map[hosts.Tier]hosts.TierModel{
			hosts.Planner:  {Model: "planner-model", Effort: "medium"},
			hosts.Reviewer: {Model: "reviewer-model", Effort: "low"}}, "planner-model", "reviewer-model", "low"},
		{"roles left out", nil, "reviewer", "reviewer", "high"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, h, _, plan, task := setup(t)
			for role, m := range tt.roles {
				c.Config.Harnesses["claude"].Tiers[role] = m
			}
			mutate(t, c.Service.Store, func(tx *control.Tx) error { tx.DeleteItem(task.ID); return nil })
			pass(t, c)
			if len(h.launches) != 1 {
				t.Fatalf("planner launches: %d", len(h.launches))
			}
			for _, req := range h.launches {
				if req.Spawn.Task != control.Number(plan.ID) || req.Spawn.Tier != "deep" || req.Spawn.Model != tt.planner {
					t.Errorf("planner spawn: tier %q model %q; want deep and %q", req.Spawn.Tier, req.Spawn.Model, tt.planner)
				}
				if want := "Reviewer model: " + tt.reviewer + ", effort " + tt.effort + "."; !strings.Contains(req.Spawn.Kickoff, want) {
					t.Errorf("kickoff lacks %q: %s", want, req.Spawn.Kickoff)
				}
			}
		})
	}
}

// A task runs at its tier, not on a role.
func TestTaskRunsAtItsTierNotARole(t *testing.T) {
	c, h, _, _, _ := setup(t)
	c.Config.Harnesses["claude"].Tiers[hosts.Planner] = hosts.TierModel{Model: "planner-model", Effort: "medium"}
	pass(t, c)
	pass(t, c)
	for _, req := range h.launches {
		if req.Spawn.Model != "executor" || req.Spawn.Tier != "standard" || !strings.Contains(req.Spawn.Kickoff, "Reviewer model: reviewer, effort high.") {
			t.Errorf("task spawn: tier %q model %q kickoff %s", req.Spawn.Tier, req.Spawn.Model, req.Spawn.Kickoff)
		}
		if req.BaseBranch != "" || req.BaseTip != "" || !strings.HasSuffix(req.Spawn.Kickoff, "Read the server plan-source reference before working.") {
			t.Errorf("task delivery received a plan-delivery kickoff: %+v", req)
		}
	}
	if len(h.launches) == 0 {
		t.Fatal("no task launch")
	}
}
