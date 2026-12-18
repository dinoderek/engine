package hostops

import "fmt"

// remove deletes the plan's branch from origin, once its plan is delivered,
// with a lease from expected: a branch at any other tip is kept, as engine
// did not put it there. A branch already gone is missing, as after a
// deletion whose reply was lost. A failed push is settled by reading the
// branch again; still at expected, the outcome is unknown.
func (p planClone) remove(expected string) (Branched, error) {
	tip, err := p.tip()
	if err != nil {
		return Branched{}, err
	}
	if b, done := p.removed(expected, tip); done {
		return b, nil
	}
	if _, err := p.git("push", "--quiet", "--force-with-lease="+p.ref()+":"+expected, "origin", ":"+p.ref()); err != nil {
		pushErr := fmt.Errorf("delete %s on origin: %w", p.branch, err)
		if tip, err = p.tip(); err != nil {
			return Branched{}, pushErr
		}
		if b, done := p.removed(expected, tip); done {
			return b, nil
		}
		return Branched{}, pushErr
	}
	return Branched{Code: BranchDeleted, Tip: expected, Reason: "deleted " + p.branch + " at " + expected + " from origin"}, nil
}

// removed is the reply for a branch at tip that remove need not delete: one
// already gone, or one at another tip than expected.
func (p planClone) removed(expected, tip string) (Branched, bool) {
	switch {
	case tip == "":
		return Branched{Code: BranchMissing, Reason: "origin has no branch " + p.branch}, true
	case tip != expected:
		return Branched{Code: BranchKept, Tip: tip,
			Reason: fmt.Sprintf("origin's %s is at %s, not %s; it is never deleted", p.branch, tip, expected)}, true
	}
	return Branched{}, false
}
