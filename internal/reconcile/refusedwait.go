package reconcile

import "github.com/dinoderek/engine/internal/control"

// RefusedWaits are the items of v that a host × harness keeps from
// starting this pass by refusing their launch, one read per item, for
// control.Service.SawRefusals:
//
//   - the planner, or a task, whose current dispatch its host has refused,
//     whatever the cause: the pair it was dispatched to, with the latest
//     refusal;
//   - a ready task that placement holds back for such a pair
//     (Placement.Refusing): the first.
//
// A held or stopped task is not read: the operator keeps it from starting.
func RefusedWaits(v View) []control.RefusedRead {
	var out []control.RefusedRead
	for _, t := range append([]Item{v.Root}, v.Tasks...) {
		if at := t.Current; t.open() && !t.Held && !t.Stopped && at.State == "dispatching" && at.Refusals > 0 {
			out = append(out, control.RefusedRead{Item: t.ID, Host: at.Host, Harness: at.Harness, Reason: at.Refusal, Since: t.RefusedSince})
		}
	}
	cands, placed := placements(v)
	for i, p := range placed {
		if p.Wait != "" && len(p.Refusing) > 0 {
			r := p.Refusing[0]
			out = append(out, control.RefusedRead{Item: p.ID, Host: r.Host, Harness: r.Harness, Reason: r.Reason, Since: cands[i].RefusedSince})
		}
	}
	return out
}
