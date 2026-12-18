package reconcile

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/dinoderek/engine/internal/control"
)

// place dispatches the ready tasks, in start order, on the hosts placement
// picks. A task no host could take even with every slot free is a notice.
func place(v View) []Action {
	cands, placed := placements(v)
	var acts []Action
	for i, p := range placed {
		t := cands[i]
		switch {
		case p.Wait == "":
			acts = append(acts, Action{Kind: Dispatch, Item: t.ID, Host: p.Host, Harness: p.Harness, Rule: p.Rule, Resume: t.Resume, Text: "ready, on " + p.Host})
		case p.Notify:
			acts = append(acts, notice(t, fmt.Sprintf("placement/%d", t.Version), control.NoticeOf(control.NoticeHost,
				t.ID+" cannot start on any host, even with every slot free.", p.Wait, "")))
		}
	}
	return acts
}

// placements are the ready tasks, in start order, and where placement
// starts each, or why it waits, in the same order.
func placements(v View) ([]Item, []Placement) {
	cands := ready(v)
	wants := make([]Want, len(cands))
	for i, t := range cands {
		wants[i] = want(t)
	}
	return cands, v.Fleet.Place(wants)
}

// want is what placement is asked for t: a task the operator moved goes
// only where its move sends it, though a dispatch there was refused, and a
// task avoids the host and harness of each launch refused for the host's
// own setup.
func want(t Item) Want {
	key, harness := control.DispatchAuthentication(t.Item, t.Current)
	w := Want{ID: t.ID, Repo: t.Repo, Requires: control.Requires(control.Item{Requires: t.RepoRequires}, t.Item), Harness: harness, APIKeyName: key, Refused: t.Refused}
	at := t.Current
	if !at.Moved() {
		at = t.Moved
	}
	if at.Moved() {
		if at.MoveHarness != "" && (key == "" || at.MoveHarness == harness) {
			w.Harness, w.Pin = at.MoveHarness, control.RuleMove
		}
		w.Host, w.Avoid = at.MoveHost, at.Host
		if at.MoveHost != "" {
			w.Avoid = ""
		}
	}
	return w
}

// ready are the tasks to dispatch, in start order. A held task is not ready.
// A task whose session is live, or unknown, is not ready; nor is one whose
// window is live on any host that answered, as an earlier attempt's may be,
// nor a moved one that waits for its old host (moveHeld).
func ready(v View) []Item {
	var cands []Item
	for _, t := range v.Tasks {
		s := t.observed()
		if v.Allowed != nil && !v.Allowed[t.ID] {
			continue
		}
		if t.open() && !t.Held && len(t.Blocked) == 0 && t.PlanHold == 0 && !t.taken() && !s.Live && !s.Unknown && !v.Fleet.LiveAnywhere(t.Name) && !v.moveHeld(t) {
			cands = append(cands, t)
		}
	}
	order(v.Tasks, cands)
	return cands
}

// order sorts cands for starting: most open tasks downstream first, then
// deep before standard before light, then the lowest number.
func order(all, cands []Item) {
	downstream := map[string]int{}
	edges := dependencies(all)
	for _, t := range all {
		if !t.open() {
			continue
		}
		for _, up := range upstream(edges, t.ID) {
			downstream[up]++
		}
	}
	rank := map[string]int{"deep": 0, "standard": 1, "light": 2}
	tier := func(t Item) int { return rank[cmp.Or(t.Tier, "standard")] }
	slices.SortStableFunc(cands, func(a, b Item) int {
		return cmp.Or(
			cmp.Compare(downstream[b.ID], downstream[a.ID]),
			cmp.Compare(tier(a), tier(b)),
			cmp.Compare(control.Number(a.ID), control.Number(b.ID)))
	})
}

// dependencies maps each task to the tasks it depends on.
func dependencies(all []Item) map[string][]string {
	edges := map[string][]string{}
	for _, t := range all {
		edges[t.ID] = append(edges[t.ID], t.Depends...)
	}
	return edges
}

// upstream returns every task that from depends on, directly or through
// others.
func upstream(edges map[string][]string, from string) []string {
	seen := map[string]bool{}
	var out []string
	stack := slices.Clone(edges[from])
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
		stack = append(stack, edges[id]...)
	}
	return out
}

// Starts returns only placement actions for a later dispatch turn.
func Starts(v View) []Action { return place(v) }

// WaitingStarts counts time ready for dispatch, excluding holds and live work.
func WaitingStarts(v View) []string {
	if v.Root.State == "approved" && len(v.Tasks) == 0 && v.Root.Question == 0 && v.Root.Session == nil {
		return []string{v.Root.ID}
	}
	if v.Root.State != "planned" || len(v.Lint) > 0 {
		return nil
	}
	var out []string
	for _, t := range ready(v) {
		out = append(out, t.ID)
	}
	return out
}
