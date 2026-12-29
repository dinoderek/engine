package reconcile

import (
	"cmp"
	"slices"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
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
			acts = append(acts, Action{Kind: Dispatch, Item: t.ID, Lender: p.Lender, Host: p.Host, Harness: p.Harness, Rule: p.Rule, Resume: t.Resume, Text: "ready, on " + p.Host})
		case p.Notify:
			acts = append(acts, v.unplaceable(t, p))
		}
	}
	return acts
}

// unplaceable says that no host could start t, as its placement p found.
func (v View) unplaceable(t Item, p Placement) Action {
	a := stuck(t, placementKey(t),
		t.ID+" cannot start on any host, even with every slot free.", p.Wait, "engine host status")
	a.Unread = v.Fleet.keyUnread(want(t))
	a.Why = "No host can start it, even with every slot free: " + control.Summary(p.Wait)
	a.Ways = p.Ways
	return a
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

// want is what placement is asked for t: a moved task goes only where its
// move sends it, though a dispatch there was refused, and a task avoids the
// host and harness of each launch refused for the host's own setup. A task
// that was stopped, or waited on another, goes back to its host when it left
// uncommitted changes there. After a death, recovery's applied restart
// keeps the dead session's host and harness, and its move avoids that
// host, preferring the most available memory after an OOM kill.
func want(t Item) Want {
	key, harness := control.DispatchAuthentication(t.Item, t.Current)
	w := Want{Executor: !t.Resume, ID: t.ID, Repo: t.Repo, Requires: control.Requires(control.Item{Requires: t.RepoRequires}, t.Item), Harness: harness, APIKeyName: key, Refused: t.Refused}
	at := t.Current
	if resume := t.LimitResume; resume.ID != "" {
		w.Host, w.Harness, w.Pin = resume.Host, resume.Harness, control.RuleMove
		return w
	}
	if !at.Moved() && !at.Shelved() {
		at = t.Moved
	}
	if at.Shelved() && at.MoveLeft != "" {
		// Only its own host holds the uncommitted changes it left.
		w.Host = at.Host
	}
	if at.Moved() {
		w.LimitMove = recoveringLimitMove(at)
		pin(&w, at.MoveHarness, key, harness)
		w.Host, w.Avoid = at.MoveHost, at.Host
		if at.MoveHost != "" {
			w.Avoid = ""
		}
	}
	if r := t.Revival; r.Status == control.ActionApplied || r.Status == control.ActionVerified {
		switch recovery.Action(r.Action) {
		case recovery.Restart:
			pin(&w, t.Current.Harness, key, harness)
			w.Host = t.Current.Host
		case recovery.Move:
			w.Avoid, w.Memory = t.Current.Host, t.Current.OOM
		}
	}
	return w
}

// pin pins w to to, a move's or restart's harness, unless the task runs on
// a named key of another harness, harness.
func pin(w *Want, to, key, harness string) {
	if to != "" && (key == "" || to == harness) {
		w.Harness, w.Pin = to, control.RuleMove
	}
}

// ready are the tasks to dispatch, in start order. A held task is not
// ready, nor is one whose dispatch recovery withholds.
// A task whose session is live, or unknown, is not ready; nor is one whose
// window is live on any host that answered, as an earlier attempt's may be,
// nor a moved, stopped or waiting one whose old host has not released it (moveHeld). No task of a plan
// in plan delivery starts while its integration branch is not usable.
func ready(v View) []Item {
	var cands []Item
	if v.branchHeld() {
		return nil
	}
	for _, t := range v.Tasks {
		s := t.observed()
		if v.Allowed != nil && !v.Allowed[t.ID] {
			continue
		}
		if t.open() && !t.Held && !t.Withheld && !t.LimitHeld && len(t.Blocked) == 0 && t.PlanHold == 0 && !t.taken() && !s.Live && !s.Unknown && !v.Fleet.LiveAnywhere(t.Name) && !v.moveHeld(t) {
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
