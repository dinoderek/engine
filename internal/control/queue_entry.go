package control

import "time"

// QueueEntry is a task's place in its repository's merge queue, from its
// merge request until the merge, or in its plan's integration queue, from
// its integration request until the integration; or until it leaves the
// queue. It belongs to the task, not the attempt, so it outlives a vanished
// session.
type QueueEntry struct {
	// Host and HeldBy are derived only for merge-queue reads.
	Host   string `json:"host,omitempty"`
	HeldBy string `json:"held_by,omitempty"`
	Task   string `json:"task"`
	Repo   string `json:"repo"`
	// Plan is the plan whose integration queue holds the entry; empty in a
	// repository's merge queue. The queue is keyed by Plan, else Repo.
	Plan string `json:"plan,omitempty"`
	// Request is the task's newest merge or integration request; PR and
	// Head are its.
	Request int    `json:"request"`
	PR      string `json:"pr"`
	Head    string `json:"head"`
	// Seq orders the queue: the request that created the entry.
	Seq int `json:"seq"`
	// Phase is QueueWaiting, QueueCheck (the head, merged once current and
	// green) or QueueRefresh (refreshing outside the merge order).
	Phase  string    `json:"phase"`
	HeadAt time.Time `json:"head_at,omitzero"`
	TurnAt time.Time `json:"turn_at,omitzero"`
	// Initial window in seconds, zero uses TurnWait.
	TurnSeconds int `json:"turn_seconds,omitempty"`
	// Extensions counts grants for this refresh turn only.
	Extensions int `json:"extensions,omitempty"`
	// CheckedAt is the head's last host call; zero calls it at once.
	CheckedAt time.Time `json:"checked_at,omitzero"`
	// WaitSince is the head's first reading of unknown mergeability.
	WaitSince time.Time `json:"wait_since,omitzero"`
	// FailSince is the head's first unreachable host call; Failures counts
	// its host's gh failures in a row.
	FailSince time.Time `json:"fail_since,omitzero"`
	Failures  int       `json:"failures,omitempty"`
	// Reason is the last thing the queue said about the entry.
	Reason string `json:"reason,omitempty"`
	// Overdue is the bound the entry outstayed while recovery handles it
	// instead of refusing it: a merge incident's cause, with Reason saying
	// why. A new request, or an answer within every bound, clears it.
	Overdue string `json:"overdue,omitempty"`
	// A call with no known outcome keeps its permission for readback only.
	PendingRule     int `json:"pending_rule,omitempty"`
	PendingApproval int `json:"pending_approval,omitempty"`
	// Approval is, in a merge queue read, the update of the operator's
	// standing approval to merge Head while behind. It is never stored.
	Approval int `json:"approval,omitempty"`
}

// unanswered reports whether the host's last merge call for e ended with no
// known outcome. One still at its check while no call runs is so too.
func (e QueueEntry) unanswered() bool {
	return e.Phase == QueueCheck || e.Failures > 0 || !e.FailSince.IsZero() || e.PendingRule != 0 || e.PendingApproval != 0
}

// The merge queue's phases.
const (
	QueueWaiting = "queued"
	QueueCheck   = "check"
	QueueRefresh = "refresh"
)
