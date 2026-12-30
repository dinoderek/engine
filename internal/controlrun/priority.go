package controlrun

import (
	"cmp"
	"context"
	"slices"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
)

// One turn per plan and distinct dispatch rank. Only the first turn runs
// housekeeping. Later turns refresh capacity and eligibility before placement.
type turn struct {
	plan    string
	rank    int
	later   bool
	allowed map[string]bool
}

func rank(value string) int {
	switch value {
	case "P0":
		return 0
	case "P1":
		return 1
	default:
		return 2
	}
}

// schedule propagates urgency towards unfinished prerequisites, including
// plans waiting via --after. A dependency never starts a stopped plan.
func schedule(tx *control.Tx, roots []control.Item) []turn {
	items := map[string]control.Item{}
	children := map[string][]string{}
	for _, p := range append(slices.Clone(roots), tx.WaitingPlans()...) {
		items[p.ID] = p
		for _, t := range tx.ItemsOfPlan(p.ID) {
			if !control.Closed(t.State) {
				items[t.ID] = t
				children[p.ID] = append(children[p.ID], t.ID)
			}
		}
	}
	ranks := map[string]int{}
	for id, it := range items {
		ranks[id] = rank(cmp.Or(it.Priority, items[it.Plan].Priority))
	}
	// A wait on a plan needs its tasks, even ones with lower overrides.
	// A wait on a task only needs that task and its prerequisites.
	edges := make(map[string][]string)
	for id, it := range items {
		edges[id] = slices.Clone(it.Depends)
		for _, dep := range append(slices.Clone(it.After), items[it.Plan].After...) {
			edges[id] = append(edges[id], dep)
			edges[id] = append(edges[id], children[dep]...)
		}
	}
	for id := range items {
		propagate(edges, ranks, id)
	}
	return turns(roots, children, ranks)
}

// Every change strictly lowers a rank, so repeated paths terminate.
func propagate(edges map[string][]string, ranks map[string]int, id string) {
	for _, dep := range edges[id] {
		if old, ok := ranks[dep]; ok && ranks[id] < old {
			ranks[dep] = ranks[id]
			propagate(edges, ranks, dep)
		}
	}
}

func turns(roots []control.Item, children map[string][]string, ranks map[string]int) []turn {
	var out []turn
	for _, p := range roots {
		groups := map[int]map[string]bool{}
		for _, id := range children[p.ID] {
			r := ranks[id]
			if groups[r] == nil {
				groups[r] = map[string]bool{}
			}
			groups[r][id] = true
		}
		// The first turn runs plan lint. A fresh placement turn can then
		// dispatch the approved card in this same pass, at its task priority.
		if p.OneShot && p.State == "approved" && len(children[p.ID]) == 1 {
			id := children[p.ID][0]
			t := turn{plan: p.ID, rank: ranks[id], allowed: map[string]bool{id: true}}
			out = append(out, t, t)
			continue
		}
		if len(groups) == 0 || p.State != "planned" {
			groups = map[int]map[string]bool{ranks[p.ID]: nil}
		}
		for r, allowed := range groups {
			out = append(out, turn{plan: p.ID, rank: r, allowed: allowed})
		}
	}
	// Plan IDs are assigned on creation and survive edits and restarts.
	slices.SortFunc(out, func(a, b turn) int {
		return cmp.Or(cmp.Compare(a.rank, b.rank), cmp.Compare(control.Number(a.plan), control.Number(b.plan)))
	})
	seen := map[string]bool{}
	for i, t := range out {
		out[i].later = seen[t.plan]
		seen[t.plan] = true
	}
	return out
}

func (c *Coordinator) laterTurn(ctx context.Context, t turn, cfg *hosts.Config, local hosts.Host) error {
	fleet := c.fleet(cfg, local)
	if err := c.settleTurns(fleet); err != nil {
		return err
	}
	return read(c.Service.Store, func(tx *control.Tx) error {
		mergeCapacity(tx, &fleet)
		v := c.view(tx, t.plan, fleet)
		if tx.Err() != nil || !v.Root.Coordinating || v.Root.State != "planned" || len(v.Lint) > 0 {
			return tx.Err()
		}
		c.Board.Record(tx, fleet, c.Ready)
		v.Allowed = t.allowed
		c.sawWaits(tx, v, true)
		for _, a := range reconcile.Starts(v) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			a.Seen = fleet.Now
			if err := c.apply(tx, a, cfg); err != nil {
				c.log("%s %s: %v", a.Kind, a.Item, err)
			}
		}
		return nil
	})
}
