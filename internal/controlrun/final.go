package controlrun

import (
	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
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
	return true, c.Service.RecordFinalRefused(a.Item, a.Entry.Request, why, fix, control.NoticeOf(control.NoticeGeneric,
		a.Entry.PR+" cannot deliver its plan.", why+".", "Decide how the plan is delivered: a gate contract's checks are set with engine repo gates, which a new plan snapshots."))
}
