package control

import (
	"strings"
	"testing"
)

// graph is tasks t1… with the given dependencies, by task.
func graph(deps map[string][]string, ids ...string) []Item {
	var out []Item
	for _, id := range ids {
		out = append(out, Item{ID: id, Kind: "task", Depends: deps[id]})
	}
	return out
}

func TestTheAcceptanceTaskIsTheSoleTerminalTaskEveryOtherBlocks(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		tasks []Item
		want  string // the acceptance task, or a fragment of the refusal
		ok    bool
	}{
		{"a chain", graph(map[string][]string{"t2": {"t1"}, "t3": {"t2"}}, "t1", "t2", "t3"), "t3", true},
		{"a diamond", graph(map[string][]string{"t2": {"t1"}, "t3": {"t1"}, "t4": {"t2", "t3"}}, "t1", "t2", "t3", "t4"), "t4", true},
		{"one task", graph(nil, "t1"), "t1", true},
		{"a dependency outside the plan", graph(map[string][]string{"t2": {"t1", "t9"}}, "t1", "t2"), "t2", true},
		{"no tasks", nil, "no tasks", false},
		{"two terminal tasks", graph(map[string][]string{"t3": {"t1"}}, "t1", "t2", "t3"), "2 tasks are terminal (t2, t3)", false},
		{"independent tasks", graph(nil, "t1", "t2"), "2 tasks are terminal (t1, t2)", false},
		{"a cycle only", graph(map[string][]string{"t1": {"t2"}, "t2": {"t1"}}, "t1", "t2"), "cycle", false},
		{"a cycle beside the terminal task", graph(map[string][]string{"t2": {"t3"}, "t3": {"t2"}}, "t1", "t2", "t3"), "t1 is the only terminal task, but t2 does not block it", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := AcceptanceTask(c.tasks)
			switch {
			case c.ok && (err != nil || got != c.want):
				t.Fatalf("got %q, %v; want %q", got, err, c.want)
			case !c.ok && (err == nil || !strings.Contains(err.Error(), c.want)):
				t.Fatalf("got %q, %v; want a refusal naming %q", got, err, c.want)
			}
		})
	}
}

func TestAnEditThatAddsATerminalTaskOrDropsAnEdgeLosesTheAcceptanceTask(t *testing.T) {
	t.Parallel()
	deps := map[string][]string{"t2": {"t1"}, "t3": {"t1", "t2"}}
	if got, err := AcceptanceTask(graph(deps, "t1", "t2", "t3")); err != nil || got != "t3" {
		t.Fatalf("the plan before the edit: %q, %v", got, err)
	}
	added := graph(deps, "t1", "t2", "t3", "t4")
	if _, err := AcceptanceTask(added); err == nil || !strings.Contains(err.Error(), "(t3, t4)") {
		t.Fatalf("a second terminal task: %v", err)
	}
	dropped := graph(map[string][]string{"t2": {"t1"}, "t3": {"t1"}}, "t1", "t2", "t3")
	if _, err := AcceptanceTask(dropped); err == nil || !strings.Contains(err.Error(), "(t2, t3)") {
		t.Fatalf("an edge to the acceptance task dropped: %v", err)
	}
	moved := graph(map[string][]string{"t2": {"t1"}, "t3": {"t1", "t2"}, "t4": {"t3"}}, "t1", "t2", "t3", "t4")
	if got, err := AcceptanceTask(moved); err != nil || got != "t4" {
		t.Fatalf("a new task after the acceptance task becomes it: %q, %v", got, err)
	}
}
