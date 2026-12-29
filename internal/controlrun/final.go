package controlrun

import (
	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
)

// finals records how a plan's final request's merge ended, as
// reconcile.Answer decided: a landed merge delivers the plan; a refusal
// ends the request and releases the turn; a merge at another head is never
// a delivery.
func (c *Coordinator) finals(acts []reconcile.Action) error {
	for _, a := range acts {
		var err error
		switch a.Kind {
		case reconcile.Deliver:
			c.log("delivered %s for %s: %s", a.Entry.PR, a.Item, a.Text)
			err = c.Service.RecordDelivered(a.Item, a.Entry.Request, a.Head, a.Commit, reconcile.Behind(a.Entry.Head, a.Landed))
		case reconcile.FinalRefuse:
			err = c.Service.RecordFinalRefused(a.Item, a.Entry.Request, a.Text, a.Fix, a.Parts)
		case reconcile.MergedOutside:
			err = c.Service.RecordMergedOutside(a.Item, a.Entry.Request, a.Text)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// unchecked refuses a's final request, without a host call, when its plan's
// gate contract names no PR check: the final merge requires at least one,
// and the contract a plan froze changes only with a new plan.
func (c *Coordinator) unchecked(a reconcile.Action) (bool, error) {
	if a.Bind == nil || len(a.Bind.Checks) > 0 {
		return false, nil
	}
	why := "its plan's gate contract names no PR check, and a plan's final merge requires at least one green"
	fix := "The operator is told; wait for their decision."
	return true, c.Service.RecordFinalRefused(a.Item, a.Entry.Request, why, fix, control.NoticeOf(control.NoticeStuck,
		a.Entry.PR+" cannot deliver its plan.", why+".", "Decide how the plan is delivered: a gate contract's checks are set with engine repo gates, which a new plan snapshots."))
}

// checkFinalCI takes a snapshot, probes outside the transaction, and
// rechecks the exact attempt and wait before accepting the observation.
func (c *Coordinator) checkFinalCI(cfg *hosts.Config) error {
	type probe struct {
		at  control.Attempt
		req hostops.MergeRequest
	}
	var todo []probe
	err := read(c.Service.Store, func(tx *control.Tx) error {
		for _, at := range tx.ActiveAttempts() {
			w := at.CI
			if w.Request == 0 || w.Queued || w.Ready != 0 {
				continue
			}
			var req hostops.MergeRequest
			if tx.BoundCI(at) {
				item, _ := tx.Item(at.Item)
				plan := control.Root(tx, item)
				repo, _ := tx.Item(item.Repo)
				if plan.Gates != nil {
					req = hostops.MergeRequest{Repo: repo.Slug, PR: control.PRNumber(w.PR), Head: w.Head, Plan: &hostops.PlanMerge{Branch: plan.Integration.Branch, Tip: w.Head, Checks: plan.Gates.Checks}}
				}
			}
			todo = append(todo, probe{at, req})
		}
		return tx.Err()
	})
	if err != nil {
		return err
	}
	for _, p := range todo {
		pending := false
		if host, ok := cfg.Hosts[p.at.Host]; ok && p.req.Plan != nil {
			running, err := remote.FinalCI(c.Client(host), p.req)
			pending = err == nil && running
		}
		if err := write(c.Service.Store, func(tx *control.Tx) error {
			tx.ObserveCI(p.at.ID, p.at.CI.Request, pending, c.now())
			return tx.Err()
		}); err != nil {
			return err
		}
	}
	return nil
}
