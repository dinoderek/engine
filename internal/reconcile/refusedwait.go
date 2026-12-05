package reconcile

import "github.com/dinoderek/engine/internal/control"

// RefusedWaits are the items of v that a host × harness keeps from
// starting this pass by refusing their launch, one read per item, for
// control.Service.SawRefusals:
//
//   - the planner, or a task, whose current dispatch its host has refused,
//     whatever the cause, with no launch in flight or unresolved since
//     (control.RefusedDispatch) and no stop or move of the operator's to
//     end it: the pair it was dispatched to, with the latest refusal, since
//     the dispatch's first;
//   - a ready task that placement holds back for such a pair
//     (Placement.Refusing): the first, since its refusal, if any.
//
// Each plan is placed against the pass's fleet on its own, as its decision
// will be, so two plans may each count one free slot.
//
// A held or stopped task is not read: the operator keeps it from starting.
func RefusedWaits(v View) []control.RefusedRead {
	var out []control.RefusedRead
	for _, t := range append([]Item{v.Root}, v.Tasks...) {
		if at := t.Current; t.open() && !t.Held && !t.Stopped && control.RefusedDispatch(at) && at.Ending == "" {
			out = append(out, control.RefusedRead{Item: t.ID, Host: at.Host, Harness: at.Harness, Reason: at.Refusal, Since: at.RefusedSince})
		}
	}
	_, placed := placements(v)
	for _, p := range placed {
		if p.Wait != "" && len(p.Refusing) > 0 {
			r := p.Refusing[0]
			out = append(out, control.RefusedRead{Item: p.ID, Host: r.Host, Harness: r.Harness, Reason: r.Reason, Since: r.Since})
		}
	}
	return out
}
