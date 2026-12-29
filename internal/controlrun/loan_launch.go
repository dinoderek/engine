package controlrun

import (
	"slices"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
)

// A loan starts in the claim transaction. Charge the launch until its
// own live run enters the window count, including uncertain SSH replies.
func pendingLoans(tx *control.Tx, f *reconcile.Fleet, h *reconcile.HostLoad, attempts []control.Attempt) (all, heavy int) {
	for _, at := range attempts {
		if at.State != "dispatching" || at.Host != h.Name || at.Loan.From == "" || hasLiveRun(h, at) {
			continue
		}
		if h.Sessions == nil {
			h.Sessions = map[string]int{}
		}
		h.Sessions[at.Harness]++
		all++
		item, _ := tx.Item(at.Item)
		repo, _ := tx.Item(item.Repo)
		if hosts.IsHeavy(control.Requires(repo, item), f.Heavy) {
			heavy++
		}
	}
	return all, heavy
}

func hasLiveRun(h *reconcile.HostLoad, at control.Attempt) bool {
	for _, r := range h.Status.Runs {
		if r.Record.RunID == at.RunID && slices.Contains(h.Live, r.Name) {
			return true
		}
	}
	return false
}

// Adopt observed runs before this check. A refused or never-sent launch
// can safely go back to placement on recall. Unknown outcomes retain their
// reservation until resolved. Recount the entire fleet before replay.
func (c *Coordinator) retryLoan(tx *control.Tx, at control.Attempt, item control.Item, f reconcile.Fleet) (bool, error) {
	owner, ok := tx.Attempt(at.Loan.From)
	ownerItem, _ := tx.Item(owner.Item)
	if !at.Launching && !at.Unresolved && (!ok || owner.CI.Borrower != at.ID || !owner.CI.Pending(c.now()) || !tx.BoundCI(owner) || pendingMessage(tx, ownerItem, owner) != 0) {
		_, err := c.Service.Reassign(at.ID, at.RunID, item.Version, "the CI loan was recalled before launch")
		return false, err
	}
	f.Limits = control.HarnessLimits(tx)
	f.Hosts = pausedHosts(tx, copyLoads(f.Hosts), f.Now)
	mergeCapacity(tx, &f)
	h, ok := f.Host(at.Host)
	if !ok || !counted(h) || !h.Status.Checkpoints || h.Heavy > h.Status.HeavySlots || f.Running()[at.Harness] > f.Caps[at.Harness] {
		return false, tx.Err()
	}
	repo, _ := tx.Item(item.Repo)
	w := reconcile.Want{Repo: item.Repo, Host: at.Host, Harness: at.Harness, APIKeyName: at.APIKeyName, Requires: control.Requires(repo, item)}
	if !f.CanReplayLoan(w, h) {
		return false, tx.Err()
	}
	n := 0
	for _, count := range h.Sessions {
		n += count
	}
	return n <= h.Status.Slots, tx.Err()
}
