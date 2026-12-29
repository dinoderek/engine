// Package lint checks a plan before its tasks run: the rules in the engine
// skill's cards reference (references/cards.md, "Breakdown"). It reads a server
// plan's tasks and never writes.
package lint

import (
	"github.com/dinoderek/engine/internal/control"

	"fmt"
	"slices"
)

// Problem is one broken rule.
type Problem struct {
	// Task names the task the problem is on; empty for the plan as a whole.
	Task string
	Text string
	// Gap is set when the plan only lacks its final task, which the
	// operator's drops and edits may leave once it runs: its delivery waits.
	Gap bool
}

func (p Problem) String() string {
	if p.Task == "" {
		return p.Text
	}
	return p.Task + ": " + p.Text
}

// task is what the plan rules read of one task: the name problems give it,
// its body, and the names of the tasks it depends on.
type task struct {
	name string
	body string
	deps []string
}

// planProblems are the rules across tasks: no cycle, one acceptance task,
// and one owner per open question.
func planProblems(tasks []task) []Problem {
	problems := cycleProblems(tasks)
	problems = append(problems, acceptanceProblems(tasks)...)
	return append(problems, sharedQuestions(tasks)...)
}

// blockers maps each task to the tasks of the plan it depends on.
func blockers(tasks []task) map[string][]string {
	in := map[string]bool{}
	for _, t := range tasks {
		in[t.name] = true
	}
	edges := map[string][]string{}
	for _, t := range tasks {
		for _, d := range t.deps {
			if in[d] {
				edges[t.name] = append(edges[t.name], d)
			}
		}
	}
	return edges
}

// cycleProblems reports each task that depends on itself through others.
func cycleProblems(tasks []task) []Problem {
	edges := blockers(tasks)
	var problems []Problem
	for _, t := range tasks {
		if slices.Contains(Upstream(edges, t.name), t.name) {
			problems = append(problems, Problem{Task: t.name, Text: "is in a dependency cycle"})
		}
	}
	return problems
}

// Upstream returns every task that from is blocked by, directly or through
// others, given each task's direct blockers.
func Upstream[K comparable](edges map[K][]K, from K) []K {
	seen := map[K]bool{}
	var order []K
	stack := slices.Clone(edges[from])
	for len(stack) > 0 {
		r := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[r] {
			continue
		}
		seen[r] = true
		order = append(order, r)
		stack = append(stack, edges[r]...)
	}
	return order
}

// acceptanceProblems needs one task blocked, directly or not, by every other.
// A plan of one task is its own acceptance task.
func acceptanceProblems(tasks []task) []Problem {
	edges := blockers(tasks)
	for _, t := range tasks {
		up := Upstream(edges, t.name)
		if len(up) >= len(tasks)-1 && !slices.Contains(up, t.name) {
			return nil
		}
	}
	return []Problem{{Text: "no acceptance task: no task is blocked by every other task", Gap: true}}
}

// sharedQuestions finds an open question on more than one card, by its text
// as control.OpenQuestions reads it. Each question has one
// owner card.
func sharedQuestions(tasks []task) []Problem {
	owner := map[string]string{}
	var problems []Problem
	for _, t := range tasks {
		for _, q := range control.OpenQuestions(t.body) {
			prev, ok := owner[q]
			switch {
			case !ok:
				owner[q] = t.name
			case prev != t.name:
				problems = append(problems, Problem{Task: t.name, Text: fmt.Sprintf("open question %q is also on %s: give it one owner card", q, prev)})
			}
		}
	}
	return problems
}
