package reconcile

import "github.com/dinoderek/engine/internal/control"

// IntegrationView is one plan's integration branch and queue as a pass
// decides on them.
type IntegrationView struct {
	Plan        string
	Integration control.Integration
	// Entries are the plan's integration queue, in its order; each Request
	// is the entry's integration request.
	Entries []QueueItem
}

// IntegrationKind is the step a plan's integration pass takes next.
type IntegrationKind string

// The steps of a plan's integration pass.
const (
	// ReadBranch reads the branch's tip on origin: to start a creation, to
	// find a held branch again, or to settle a call whose outcome is
	// unknown.
	ReadBranch IntegrationKind = "read"
	// CreateBranch creates the branch at Base, again for a creation whose
	// outcome is unknown: the host op takes a branch already at its base
	// as created.
	CreateBranch IntegrationKind = "create"
	// IntegrateHead calls the integrate op for Entry on its task's host.
	IntegrateHead IntegrationKind = "integrate"
	// TurnEntry gives Entry an integrate turn without a call: its request
	// was built on a tip the branch has moved past.
	TurnEntry IntegrationKind = "turn"
)

// IntegrationStep is one step of a plan's integration pass.
type IntegrationStep struct {
	Kind  IntegrationKind
	Base  string
	Entry QueueItem
}

// DecideIntegration is the next step of v's plan, if any. A recorded call
// is settled before anything else, and a branch with no recorded tip, or
// held, is read before any entry is admitted. Then the first eligible
// waiting entry is integrated, or turned when it was built on another tip.
// Entries refreshing wait for their new request, outside the order.
func DecideIntegration(v IntegrationView) (IntegrationStep, bool) {
	in := v.Integration
	switch {
	case in.Call != nil && in.Call.Creation():
		return IntegrationStep{Kind: CreateBranch, Base: in.Call.Base}, true
	case in.Call != nil, !in.Usable():
		return IntegrationStep{Kind: ReadBranch}, true
	}
	for _, q := range v.Entries {
		if q.Dropping || !q.eligible() || q.Phase != control.QueueWaiting || q.Request.Evidence == nil {
			continue
		}
		if q.Request.Evidence.Base != in.Tip {
			return IntegrationStep{Kind: TurnEntry, Entry: q}, true
		}
		return IntegrationStep{Kind: IntegrateHead, Entry: q}, true
	}
	return IntegrationStep{}, false
}

// branchHeld reports whether v's root is in plan delivery and its
// integration branch is not usable: no task of it starts until it is.
func (v View) branchHeld() bool {
	return control.EffectiveDelivery(v.Root.Item) == control.DeliveryPlan && !v.Root.Integration.Usable()
}
