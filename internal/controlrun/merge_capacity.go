package controlrun

import (
	"cmp"
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/session"
)

// WakeSettle is how long a woken executor that still waits for its turn stays
// charged, idle or not: its host's next reads can predate the turn its wake
// starts.
const WakeSettle = 2 * time.Minute

// sleeper is an idle executor that waits on engine. A parked one keeps its
// window and credentials but no capacity: charge it again before waking it,
// including across plans that share a host or harness.
type sleeper struct {
	at     control.Attempt
	heavy  bool
	parked bool
	wait   control.EngineWait
	// message is the oldest update it must be woken for, or 0.
	message int
}

// mergeCapacity adjusts a fresh fleet snapshot once, before placement.
// Recount windows instead of adding credits to a clamped free-slot count:
// live windows can outnumber slots after several passes.
func mergeCapacity(tx *control.Tx, fleet *reconcile.Fleet) {
	var pending []sleeper
	fleet.Parked, fleet.Waits = map[string]bool{}, map[string]control.EngineWait{}
	attempts := tx.ActiveAttempts()
	for i := range fleet.Hosts {
		h := &fleet.Hosts[i]
		if h.Unreachable != "" || h.Status.RunsError != "" || h.Status.Slots <= 0 {
			continue
		}
		pending = append(pending, parkHost(tx, fleet, h, attempts)...)
	}
	slices.SortStableFunc(pending, func(a, b sleeper) int { return cmp.Compare(a.message, b.message) })
	running := fleet.Running()
	for _, p := range pending {
		reserveWake(fleet, running, p)
	}
	for i := range fleet.Hosts {
		h := &fleet.Hosts[i]
		h.Status.FreeSlots, h.Status.FreeHeavySlots = h.FreeSlots, h.FreeHeavySlots
	}
}

// parkHost records h's sleepers on fleet, discounts the parked ones, and
// returns those to wake.
func parkHost(tx *control.Tx, fleet *reconcile.Fleet, h *reconcile.HostLoad, attempts []control.Attempt) []sleeper {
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
	var wakes []sleeper
	for _, at := range attempts {
		if at.Host != h.Name || at.State != "running" {
			continue
		}
		p, ok := sleeping(tx, *h, at, runs, fleet.Now)
		if !ok {
			continue
		}
		if p.wait.Reason != "" {
			fleet.Waits[at.ID] = p.wait
		}
		if !p.parked {
			continue
		}
		fleet.Parked[at.ID] = true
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

// sleeping is at as a sleeper, when h shows its own window idle at the prompt
// and the records show that it waits on engine. Any doubt leaves it charged.
// One that only the operator can move on stays parked, so that a message still
// reserves its slot, but has no wait on engine: its stall shows.
func sleeping(tx *control.Tx, h reconcile.HostLoad, at control.Attempt, runs map[string]session.Record, now time.Time) (sleeper, bool) {
	item, _ := tx.Item(at.Item)
	if item.Kind != "task" || item.Attempt != at.ID || !coordinating(tx, item) {
		return sleeper{}, false
	}
	repo, _ := tx.Item(item.Repo)
	name := sessionName(repo.Slug, control.Number(item.ID))
	r, ok := runs[name]
	if !ok || r.RunID != at.RunID || r.Harness != at.Harness || at.RunID == "" || at.Window == "" {
		return sleeper{}, false
	}
	w, ok := matchWindow(at, h.Status, name)
	if !ok || !w.Alive || w.State != session.StateWaiting || w.Dialog || w.Background || w.AtLimit() || at.ResetsAt > 0 || at.APIKeyRejected {
		return sleeper{}, false
	}
	p := sleeper{at: at, heavy: r.Heavy}
	var last int
	p.message, last = pendingRange(tx, item, at)
	ask, turn := tx.AwaitsTurn(item, at)
	if turn {
		if now.Sub(at.Woke) < WakeSettle {
			return sleeper{}, false
		}
		p.parked, p.wait = true, control.EngineWait{Reason: control.WaitFinalTurn, Request: ask.ID}
	} else if ask, ok = p.queue(tx, item, last); !ok {
		return sleeper{}, false
	}
	switch {
	case blocked(h, at, w, ask), p.message > 0 && !p.parked:
		p.wait = control.EngineWait{}
	case p.message > 0:
		p.wait = control.EngineWait{Reason: control.WaitCapacity, Request: ask.ID, Message: p.message}
	}
	return p, true
}

// queue sets how p waits on its own merge or integration request, which it
// returns, with last its newest undelivered update. The holder of its host's
// finalisation turn stays charged while engine integrates its sync.
func (p *sleeper) queue(tx *control.Tx, item control.Item, last int) (control.Update, bool) {
	req, ok := latestRequest(tx, item.ID)
	if item.State != "in-review" && item.State != "done" || !ok || req.Author != p.at.ID {
		return control.Update{}, false
	}
	entry, queued := tx.QueueEntry(item.ID)
	queued = queued && entry.Phase != control.QueueRefresh
	if queued {
		p.wait = control.EngineWait{Reason: control.WaitMerge, Request: entry.Request}
		if entry.Plan != "" {
			p.wait.Reason = control.WaitIntegration
		}
	}
	holds := req.Kind == control.KindIntegrateRequest && tx.HoldsTurn(item, p.at)
	p.parked = !holds && req.ID > p.at.Seen && (queued || last > req.ID)
	return req, queued || p.parked
}

// blocked reports whether only the operator can move at's session on: its
// harness is signed out, or its wait follows a permission denial. A denial
// counts from request on, and only within reconcile.DenialLead of the end of
// the session's last turn: it has worked past an older one.
func blocked(h reconcile.HostLoad, at control.Attempt, w hostops.Window, request control.Update) bool {
	if at.APIKeyName == "" && h.SignedOut(at.Harness) {
		return true
	}
	if w.Denial == nil || w.Denial.At.Before(request.At) {
		return false
	}
	// The earlier of the two: an outage restarts IdleSince, and a pane log,
	// unlike a transcript, never goes quiet.
	ended := at.IdleSince
	if last := time.Unix(w.LastActivity, 0); w.LastActivity > 0 && (ended.IsZero() || last.Before(ended)) {
		ended = last
	}
	return ended.IsZero() || !w.Denial.At.Before(ended.Add(-reconcile.DenialLead))
}

func reserveWake(f *reconcile.Fleet, running map[string]int, p sleeper) {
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
		if p.wait.Reason != "" {
			f.Waits[at.ID] = control.EngineWait{Request: p.wait.Request, Message: p.message}
		}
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
