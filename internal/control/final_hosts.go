package control

import (
	"slices"
	"time"
)

// FinalByHost partitions a single stored wait list in request order. Records
// without host names inherit them from the requesting executions, even after
// a move. The next write or sweep persists those names.
func (tx *Tx) FinalByHost(repo Item) map[string]Finalisation {
	all := Final(repo)
	out := map[string]Finalisation{}
	add := func(t FinalTurn, held bool) {
		if t.Host == "" {
			t.Host = tx.attempt(t.Attempt).Host
		}
		f := out[t.Host]
		f.host = t.Host
		if held {
			f.Holder = &t
		} else {
			f.Waiting = append(f.Waiting, t)
		}
		out[t.Host] = f
	}
	if all.Holder != nil {
		add(*all.Holder, true)
	}
	for _, h := range all.Others {
		add(h, true)
	}
	for _, w := range all.Waiting {
		add(w, false)
	}
	return out
}

// turnOf finds even an execution's obsolete turn during teardown.
func (tx *Tx) turnOf(repo Item, task string) Finalisation {
	for _, f := range tx.FinalByHost(repo) {
		if f.Holder != nil && f.Holder.Task == task || slices.ContainsFunc(f.Waiting, func(w FinalTurn) bool { return w.Task == task }) {
			return f
		}
	}
	return Finalisation{}
}

// putFinal replaces one host's turn. Keep the earliest request in holder
// for readers that know only that field. Never move the operator's version.
func putFinal(tx *Tx, repo Item, f Finalisation) Item {
	turns := tx.FinalByHost(repo)
	turns[f.host] = f
	repo.Final = combinedTurns(turns)
	tx.PutItem(repo)
	return repo
}

func combinedTurns(turns map[string]Finalisation) *Finalisation {
	var all Finalisation
	for _, turn := range turns {
		if turn.Holder != nil {
			all.Others = append(all.Others, *turn.Holder)
		}
		all.Waiting = append(all.Waiting, turn.Waiting...)
	}
	order := func(a, b FinalTurn) int { return a.Asked - b.Asked }
	slices.SortStableFunc(all.Waiting, order)
	slices.SortFunc(all.Others, order)
	if len(all.Others) > 0 {
		all.Holder, all.Others = &all.Others[0], all.Others[1:]
	}
	if all.Holder != nil || len(all.Waiting) > 0 {
		return &all
	}
	return nil
}

func (s Service) sweepRepo(tx *Tx, repo Item, now time.Time, keep KeepTurn) {
	turns := tx.FinalByHost(repo)
	for host, f := range turns {
		h := f.Holder
		if h != nil && s.merging(h.Task) {
			continue
		}
		if h != nil && !h.Recalled.IsZero() && now.Sub(h.Recalled) >= FinalOfferWait {
			if err := waiterReady(tx, *h); err != nil {
				repo, _ = f.releaseTurn(tx, coordinatorActor, repo, messageOf(err), now)
			} else {
				repo = returnRecall(tx, repo, f, now)
			}
			continue
		}
		if h != nil && h.Pending() {
			repo = sweepOffer(tx, repo, f, *h, now)
		} else if h != nil {
			why, overdue := lapsed(tx, *h, now)
			kept := overdue && keep != nil && keep(tx, *h)
			if why != "" && !kept {
				repo, _ = f.releaseTurn(tx, coordinatorActor, repo, why, now)
			} else if h.Kept != overdue || repo.Final.Holder != nil && repo.Final.Holder.Host == "" {
				h.Kept = overdue
				repo = putFinal(tx, repo, f)
			}
		} else {
			repo = trimWaiting(tx, repo, host, now)
		}
	}
}

// turnSummary describes a holder on the plan pane.
func (f Finalisation) turnSummary() string {
	if f.Holder == nil {
		return ""
	}
	if f.Holder.Kept {
		return f.host + " holds " + f.Holder.Task + " for recovery. No merges paused there."
	}
	if f.Holder.Pending() {
		return f.Holder.Task + " on " + f.host + " is being given the turn. Other merges on this host wait up to " + FinalOfferWait.String() + "."
	}
	return f.Holder.Task + " on " + f.host + " pauses other merges on this host only."
}

// A replacement execution can arrive on another host before the sweep.
// Drop the old request even if it was still waiting behind another task.
func discardOldTurn(tx *Tx, repo, item Item, now time.Time) Item {
	old := tx.turnOf(repo, item.ID)
	for _, t := range old.Waiting {
		if t.Task == item.ID && t.Attempt != item.Attempt {
			leaveFinal(tx, coordinatorActor, item, "its execution "+t.Attempt+" ended", now)
			return tx.item(repo.ID)
		}
	}
	if h := old.Holder; h != nil && h.Task == item.ID && h.Attempt != item.Attempt {
		repo, _ = old.releaseTurn(tx, coordinatorActor, repo, "its execution "+h.Attempt+" ended", now)
	}
	return repo
}
