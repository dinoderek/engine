package reconcile

import (
	"fmt"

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
	return finalRefused(q, r.Reason, leftQueue(q, r.Reason))
}

// finalRefused ends q's final request with why, telling the operator p
// when it has a lead.
func finalRefused(q QueueItem, why string, p control.Parts) Action {
	return Action{Kind: FinalRefuse, Item: q.Task, Entry: q.QueueEntry, Request: q.Request, Text: why, Parts: p}
}

// finalTurnText is the merge turn of a final request whose PR is behind,
// conflicts or moved: the plan's branch must take the default branch in,
// and the new tip needs validation and fresh review before delivery.
func finalTurnText(q QueueItem, r hostops.Merged) string {
	return fmt.Sprintf("Not delivered yet: %s. Others still cannot merge while you hold the finalisation turn. "+
		"Merge the default branch into the plan's branch at %s as a sync candidate, obtain fresh review and run the focused gate for an eligible clean sync or the full gate otherwise, "+
		"integrate it with engine task integrate, then request delivery again with engine task merge-ready for the new tip. "+
		"Your finalisation turn's deadline bounds this; extend it with engine task final-extend %s --body <reason>.",
		r.Reason, q.Bind.Tip, q.Task)
}
