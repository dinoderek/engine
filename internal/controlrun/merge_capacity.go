package controlrun

import (
	"cmp"
	"slices"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/session"
)

// A waiting executor keeps its window and credentials. Charge it again
// before waking it, including across plans that share a host or harness.
type mergeSleeper struct {
	at      control.Attempt
	heavy   bool
	message int
}

// mergeCapacity adjusts a fresh fleet snapshot once, before placement.
// Recount windows instead of adding credits to a clamped free-slot count:
// live windows can outnumber slots after several passes.
func mergeCapacity(tx *control.Tx, fleet *reconcile.Fleet) {
	var pending []mergeSleeper
	fleet.Parked = map[string]bool{}
	attempts := tx.ActiveAttempts()
	for i := range fleet.Hosts {
		h := &fleet.Hosts[i]
		if h.Unreachable != "" || h.Status.RunsError != "" || h.Status.Slots <= 0 {
			continue
		}
		pending = append(pending, parkHost(tx, h, attempts, fleet.Parked)...)
	}
	slices.SortStableFunc(pending, func(a, b mergeSleeper) int { return cmp.Compare(a.message, b.message) })
	running := fleet.Running()
	for _, p := range pending {
		reserveWake(fleet, running, p)
	}
	for i := range fleet.Hosts {
		h := &fleet.Hosts[i]
		h.Status.FreeSlots, h.Status.FreeHeavySlots = h.FreeSlots, h.FreeHeavySlots
	}
}

func parkHost(tx *control.Tx, h *reconcile.HostLoad, attempts []control.Attempt, parked map[string]bool) []mergeSleeper {
	runs := map[string]session.Record{}
	for _, r := range h.Status.Runs {
		runs[r.Name] = r.Record
	}
	live, heavy := 0, 0
	for _, w := range h.Status.Windows {
		if r, ok := runs[w.Name]; ok && w.Alive {
			live++
			if r.Heavy {
				heavy++
			}
		}
	}
	var wakes []mergeSleeper
	for _, at := range attempts {
		if at.Host != h.Name || at.State != "running" {
			continue
		}
		p, ok := sleeping(tx, *h, at, runs)
		if !ok {
			continue
		}
		parked[at.ID] = true
		h.Sessions[at.Harness]--
		live--
		if p.heavy {
			heavy--
		}
		if p.message > 0 {
			wakes = append(wakes, p)
		}
	}
	h.FreeSlots, h.Heavy = max(0, h.Status.Slots-live), heavy
	h.FreeHeavySlots = min(h.FreeSlots, max(0, h.Status.HeavySlots-heavy))
	return wakes
}

func sleeping(tx *control.Tx, h reconcile.HostLoad, at control.Attempt, runs map[string]session.Record) (mergeSleeper, bool) {
	item, _ := tx.Item(at.Item)
	if item.Kind != "task" || (item.State != "in-review" && item.State != "done") || !coordinating(tx, item) {
		return mergeSleeper{}, false
	}
	repo, _ := tx.Item(item.Repo)
	name := sessionName(repo.Slug, control.Number(item.ID))
	r, ok := runs[name]
	if !ok || r.RunID != at.RunID || r.Harness != at.Harness || at.RunID == "" || at.Window == "" {
		return mergeSleeper{}, false
	}
	w, ok := matchWindow(at, h.Status, name)
	if !ok || !w.Alive || w.State != session.StateWaiting || w.Dialog || w.Background || w.AtLimit() || at.ResetsAt > 0 || at.APIKeyRejected {
		return mergeSleeper{}, false
	}
	req, ok := latestRequest(tx, item.ID)
	if !ok || req.Author != at.ID || req.ID <= at.Seen {
		return mergeSleeper{}, false
	}
	entry, queued := tx.QueueEntry(item.ID)
	first, last := pendingRange(tx, item, at)
	if !queued || entry.Phase == control.QueueRefresh {
		if last <= req.ID {
			return mergeSleeper{}, false
		}
	}
	return mergeSleeper{at: at, heavy: r.Heavy, message: first}, true
}

func reserveWake(f *reconcile.Fleet, running map[string]int, p mergeSleeper) {
	at := p.at
	if cap := f.Caps[at.Harness]; cap > 0 && running[at.Harness] >= cap {
		return
	}
	for i := range f.Hosts {
		h := &f.Hosts[i]
		if h.Name != at.Host || h.FreeSlots == 0 || p.heavy && h.FreeHeavySlots == 0 {
			continue
		}
		h.FreeSlots--
		if p.heavy {
			h.FreeHeavySlots--
			h.Heavy++
		}
		h.FreeHeavySlots = min(h.FreeHeavySlots, h.FreeSlots)
		h.Sessions[at.Harness]++
		running[at.Harness]++
		f.Parked[at.ID] = false // reserved for delivery on this pass
		return
	}
}

// latestRequest is task's newest merge or integration request.
func latestRequest(tx *control.Tx, task string) (control.Update, bool) {
	merge, ok := tx.LatestUpdate(task, "merge-request")
	if integrate, found := tx.LatestUpdate(task, control.KindIntegrateRequest); found && integrate.ID > merge.ID {
		return integrate, true
	}
	return merge, ok
}
