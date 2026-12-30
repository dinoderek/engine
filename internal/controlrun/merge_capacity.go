package controlrun

import (
	"cmp"
	"maps"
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
	// holds is whether it holds its host's finalisation turn, or is offered
	// it: it is woken before the rest, as other merges wait for it. offered
	// is the second alone, and blocked whether only the operator can move it
	// on.
	holds, offered, blocked bool
}

// mergeCapacity adjusts a fresh fleet snapshot once, before placement.
// Recount windows instead of adding credits to a clamped free-slot count:
// live windows can outnumber slots after several passes.
func mergeCapacity(tx *control.Tx, fleet *reconcile.Fleet) {
	fleet.Caps = maps.Clone(fleet.Caps)
	parked := parkFleet(tx, fleet)
	running := fleet.Running()
	for _, p := range parked {
		if p.message > 0 && !reserveWake(fleet, running, p) && p.at.CI.Borrower != "" {
			protect(fleet, running, p)
		}
	}
	blockLoans(fleet, parked, running)
	for i := range fleet.Hosts {
		h := &fleet.Hosts[i]
		h.Status.FreeSlots, h.Status.FreeHeavySlots = h.FreeSlots, h.FreeHeavySlots
	}
}

// parkFleet discounts every parked session from fleet and returns them in the
// order their wakes are given slots: finalisation turns' holders, then those
// offered one, then the rest, each by the oldest message.
func parkFleet(tx *control.Tx, fleet *reconcile.Fleet) []sleeper {
	fleet.Credits = nil
	var parked []sleeper
	fleet.Parked, fleet.Waits = map[string]bool{}, map[string]control.EngineWait{}
	attempts := tx.ActiveAttempts()
	for i := range fleet.Hosts {
		h := &fleet.Hosts[i]
		if !counted(*h) {
			pendingLoans(tx, fleet, h, attempts)
			h.FreeSlots = max(0, h.FreeSlots-chargeAssists(tx, h, fleet.Now))
			h.FreeHeavySlots = min(h.FreeSlots, h.FreeHeavySlots)
			continue
		}
		parked = append(parked, parkHost(tx, fleet, h, attempts)...)
	}
	rank := func(p sleeper) int {
		switch {
		case !p.holds:
			return 2
		case p.offered:
			return 1
		}
		return 0
	}
	slices.SortStableFunc(parked, func(a, b sleeper) int {
		return cmp.Or(rank(a)-rank(b), cmp.Compare(a.message, b.message))
	})
	return parked
}

// chargeAssists counts the helpers that hold a slot of h, whose status shows
// none, and returns how many do.
func chargeAssists(tx *control.Tx, h *reconcile.HostLoad, now time.Time) int {
	n := 0
	for _, a := range tx.ChargedAssists(now) {
		if a.Host == h.Name {
			h.Sessions[a.Harness]++
			n++
		}
	}
	return n
}

// parkHost records h's sleepers on fleet, and discounts and returns the
// parked ones.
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
	var parked []sleeper
	start := len(fleet.Credits)
	reserved, weighted := pendingLoans(tx, fleet, h, attempts)
	live += reserved + chargeAssists(tx, h, fleet.Now)
	heavy += weighted
	for _, at := range attempts {
		if at.Host != h.Name || at.State != "running" || at.Loan.Resume > fleet.BeforePoll || at.CI.Request > fleet.BeforePoll {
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
			credit(tx, fleet, *h, p)
			continue
		}
		fleet.Parked[at.ID] = true
		h.Sessions[at.Harness]--
		live--
		if p.heavy {
			heavy--
		}
		parked = append(parked, p)
	}
	// Replacing a charged holder cannot correct an existing overcommit.
	if live > h.Status.Slots || heavy > h.Status.HeavySlots {
		fleet.Credits = fleet.Credits[:start]
	}
	h.FreeSlots, h.Heavy = max(0, h.Status.Slots-live), heavy
	h.FreeHeavySlots = min(h.FreeSlots, max(0, h.Status.HeavySlots-heavy))
	return parked
}

// counted reports whether h's reply shows which sessions hold its slots.
func counted(h reconcile.HostLoad) bool {
	return h.Unreachable == "" && h.Status.RunsError == "" && h.Status.Slots > 0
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
	} else if ask, ok = p.checkpointWait(tx); !ok {
		if ask, ok = p.queue(tx, item, last); !ok {
			return sleeper{}, false
		}
	}
	_, p.offered = tx.PendingTurn(item, at)
	p.holds, p.blocked = tx.HoldsTurn(item, at), blocked(h, at, w, ask)
	switch {
	case p.blocked, p.message > 0 && !p.parked:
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
	holds := tx.HoldsTurn(item, p.at) && queued
	p.parked = !holds && req.ID > p.at.Seen && (queued || last > req.ID)
	return req, queued || p.parked
}

// blocked reports whether only the operator can move at's session on: its
// harness is signed out, or its wait follows a permission denial. A denial
// counts from request on, and only while it explains the wait.
func blocked(h reconcile.HostLoad, at control.Attempt, w hostops.Window, request control.Update) bool {
	if at.APIKeyName == "" && h.SignedOut(at.Harness) {
		return true
	}
	if w.Denial == nil || w.Denial.At.Before(request.At) {
		return false
	}
	var activity time.Time
	if w.LastActivity > 0 {
		activity = time.Unix(w.LastActivity, 0)
	}
	return reconcile.DenialExplains(w.Denial.At, at.IdleSince, activity)
}

// roomFor is p's host when it has a slot p can run on, its harness under its
// cap across the fleet, or nil.
func roomFor(f *reconcile.Fleet, running map[string]int, p sleeper) *reconcile.HostLoad {
	if cap := f.Caps[p.at.Harness]; cap > 0 && running[p.at.Harness] >= cap {
		return nil
	}
	i := slices.IndexFunc(f.Hosts, func(h reconcile.HostLoad) bool { return h.Name == p.at.Host })
	if i < 0 || f.Hosts[i].FreeSlots == 0 || p.heavy && f.Hosts[i].FreeHeavySlots == 0 {
		return nil
	}
	return &f.Hosts[i]
}

// reserveWake charges p again, for its wake on this pass, and reports whether
// it had the room.
func reserveWake(f *reconcile.Fleet, running map[string]int, p sleeper) bool {
	h, at := roomFor(f, running, p), p.at
	if h == nil {
		return false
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
		w := control.EngineWait{Request: p.wait.Request, Message: p.message}
		if p.offered || at.CI.Borrower != "" {
			// Until its turn is delivered it still waits for that, on engine.
			w.Reason = control.WaitCapacity
			if p.offered {
				w.Reason = control.WaitFinalTurn
			}
		}
		f.Waits[at.ID] = w
	}
	return true
}

// latestRequest is task's newest merge or integration request.
func latestRequest(tx *control.Tx, task string) (control.Update, bool) {
	merge, ok := tx.LatestUpdate(task, "merge-request")
	if integrate, found := tx.LatestUpdate(task, control.KindIntegrateRequest); found && integrate.ID > merge.ID {
		return integrate, true
	}
	return merge, ok
}
