package controlrun

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// paged gives plan an initiative that keeps a page, and returns its ID.
func paged(t *testing.T, s control.Service, plan control.Item) string {
	t.Helper()
	in := execute(t, s, control.Request{Op: "create", Item: control.Item{Kind: control.KindInitiative, Repo: plan.Repo, Word: "speed", Title: "Speed"}})
	path, text := "docs/speed.md", "Half the time"
	execute(t, s, control.Request{Op: "edit", ID: plan.ID, Set: []string{"initiative"}, Item: control.Item{Initiative: &control.InitiativeLink{ID: in.ID}}})
	execute(t, s, control.Request{Op: control.OpPageEdit, ID: in.ID, Change: &control.InitiativeChange{Path: &path, Text: &text}})
	return in.ID
}

func TestTheTaskThatEndsAPlanIsToldToWriteThePage(t *testing.T) {
	t.Parallel()
	c, h, _, plan, _ := setup(t)
	want := "engine initiative page " + paged(t, c.Service, plan) + " --write"
	pass(t, c)
	pass(t, c)
	if len(h.launches) != 1 {
		t.Fatalf("%d launches", len(h.launches))
	}
	for _, r := range h.launches {
		if !strings.Contains(r.Spawn.Kickoff, want) || !strings.Contains(r.Spawn.Kickoff, "records as a finding what anyone else changed") {
			t.Errorf("the kickoff lacks %q: %s", want, r.Spawn.Kickoff)
		}
	}
}

func TestNoTaskIsToldOfAPageThatIsNotKept(t *testing.T) {
	t.Parallel()
	c, h, _, _, _ := setup(t)
	pass(t, c)
	pass(t, c)
	for _, r := range h.launches {
		if strings.Contains(r.Spawn.Kickoff, "initiative page") {
			t.Errorf("without a page: %s", r.Spawn.Kickoff)
		}
	}
}

func TestInPlanDeliveryOnlyTheAcceptanceTaskIsToldOfThePage(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	paged(t, d.c.Service, d.plan)
	d.started()
	if len(d.h.launches) != 3 {
		t.Fatalf("%d launches", len(d.h.launches))
	}
	for _, r := range d.h.launches {
		if strings.Contains(r.Spawn.Kickoff, "initiative page") {
			t.Errorf("a task that does not end the plan: %s", r.Spawn.Kickoff)
		}
	}
}
