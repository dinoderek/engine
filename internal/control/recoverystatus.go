package control

import (
	"slices"
	"time"
)

// RecentIncidents is how many closed incidents the recovery-status op
// returns, the most recently closed first.
const RecentIncidents = 10

// RecoveryStatus is the recovery-status op's reply: the policy the running
// coordinator holds, the incidents not closed, the most recently closed, and
// the budgets those incidents count against.
type RecoveryStatus struct {
	// Policy is nil when the server runs no coordinator.
	Policy  *RecoveryPolicyStatus `json:"policy,omitempty"`
	Active  []Incident            `json:"active"`
	Recent  []Incident            `json:"recent"`
	Budgets []RecoveryBudget      `json:"budgets"`
}

// RecoveryPolicyStatus is the effective recovery policy as the coordinator
// holds it, in the recovery policy's strings, and what its reads of the
// [recovery] table said.
type RecoveryPolicyStatus struct {
	// Read is set once a pass has read hosts.toml; until then the policy is
	// legacy everywhere.
	Read bool `json:"read"`
	// Error is the [recovery] table's current error, and ErrorSince when
	// the current run of errors began; both empty while the table is valid.
	Error      string    `json:"error,omitempty"`
	ErrorSince time.Time `json:"error_since,omitzero"`
	// LastGood is set while Error is: the policy is the last good one read.
	// Error without LastGood is legacy everywhere: no read was ever valid.
	LastGood bool                  `json:"last_good"`
	Revision string                `json:"revision"`
	Mode     string                `json:"mode"`
	Limits   []RecoveryLimit       `json:"limits"`
	Classes  []RecoveryClassPolicy `json:"classes"`
}

// RecoveryLimit is one numeric key of the policy and its effective value.
type RecoveryLimit struct {
	Key   string `json:"key"`
	Value int    `json:"value"`
}

// RecoveryClassPolicy is one class's effective mode and actions.
type RecoveryClassPolicy struct {
	Class   string   `json:"class"`
	Mode    string   `json:"mode"`
	Actions []string `json:"actions"`
}

// closedByTime is the expression the incidents_closed index orders closed
// incidents by: when each closed, as a number, since the text a time
// marshals to trims trailing zeros and so does not sort in time order.
const closedByTime = "julianday(json_extract(data,'$.closed'))"

// listedIncidents are the open incidents as a list shows them: none of a
// deleted item.
func (t *Tx) listedIncidents() []Incident {
	return slices.DeleteFunc(t.OpenIncidents(), func(i Incident) bool { return t.item(i.Target).Deleted != nil })
}

// ClosedIncidents are the newest limit closed incidents, the most recently
// closed first.
func (t *Tx) ClosedIncidents(limit int) []Incident {
	return fetchAll[Incident](t, "SELECT data FROM incidents WHERE state='closed' AND "+live("target")+" ORDER BY "+closedByTime+" DESC LIMIT ?", limit)
}

// recoveryStatus is the recovery-status op: an operator-only read, in one
// transaction, of the incidents and their budgets, beside the policy the
// coordinator holds in memory. It never contacts a host.
func (s Service) recoveryStatus(tx *Tx, a Actor) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	out := RecoveryStatus{Active: tx.listedIncidents(), Recent: tx.ClosedIncidents(RecentIncidents), Budgets: []RecoveryBudget{}}
	if out.Active == nil {
		out.Active = []Incident{}
	}
	if out.Recent == nil {
		out.Recent = []Incident{}
	}
	seen := map[[2]string]bool{}
	for _, inc := range append(append([]Incident{}, out.Active...), out.Recent...) {
		k := [2]string{inc.Class, inc.Subject()}
		if !seen[k] {
			seen[k] = true
			out.Budgets = append(out.Budgets, tx.RecoveryBudget(k[0], k[1]))
		}
	}
	if s.RecoveryPolicy != nil {
		p := s.RecoveryPolicy()
		out.Policy = &p
	}
	return Response{Recovery: &out}, nil
}
