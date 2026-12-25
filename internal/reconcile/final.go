package reconcile

import (
	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

// A plan's final request merges through its repository's merge queue, as
// a task's PR does, with the host's binding of the final PR (QueueItem.Bind).
// Its outcomes differ only where it ends: a merge is a delivery to verify
// and record, and a refusal releases the finalisation turn.

// finalRefusal is the action for a refused final merge. A PR merged at
// another head is never delivered and the operator's to judge; a closed,
// blocked or misbound PR, or a missing check, is the operator's to know of
// too; a red check is the executor's alone.
func finalRefusal(q QueueItem, r hostops.Merged) Action {
	switch r.Code {
	case hostops.CodeMergedOutside:
		return Action{Kind: MergedOutside, Item: q.Task, Entry: q.QueueEntry, Request: q.Request, Text: r.Reason}
	case hostops.CodeRed:
		return finalRefused(q, r.Reason, control.Parts{})
	}
	a := finalRefused(q, r.Reason, leftQueue(q, r.Reason))
	if r.Code == hostops.CodeBlocked {
		a.Fix = "Ask the operator with engine ask, then request the finalisation turn and delivery again."
	}
	return a
}

// finalRefused ends q's final request with why, telling the operator p
// when it has a lead.
func finalRefused(q QueueItem, why string, p control.Parts) Action {
	return Action{Kind: FinalRefuse, Item: q.Task, Entry: q.QueueEntry, Request: q.Request, Text: why, Parts: p}
}
