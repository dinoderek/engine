package control

import "slices"

// PendingRange prioritizes the first outstanding message while a single
// successful wake acknowledges everything through the most recent one.
func (tx *Tx) PendingRange(item Item, at Attempt) (first, last int) {
	include := func(id int) {
		if first == 0 || id < first {
			first = id
		}
		last = max(last, id)
	}
	for u := range tx.UpdatesAfter(at.Seen, item.ID) {
		if !wroteItself(u, at) && (slices.Contains(itemWakeKinds, u.Kind) && tx.Wakes(item, at, u) || editedSince(u, at)) {
			include(u.ID)
		}
	}
	if item.Kind != "task" || item.Plan == "" {
		return first, last
	}
	for u := range tx.UpdatesAfter(at.Seen, item.Plan) {
		if !wroteItself(u, at) && (planWake(item, u) || editedSince(u, at)) {
			include(u.ID)
		}
	}
	return first, last
}

// wroteItself reports whether at's session wrote u: as its author, or as the
// operator's decision it recorded with engine answered.
func wroteItself(u Update, at Attempt) bool {
	return u.Author == at.ID || u.Quote != nil && u.Quote.Attempt == at.ID
}

// editedSince reports whether u is an edit of a card made after at was
// dispatched. The session read every earlier one with the card.
func editedSince(u Update, at Attempt) bool {
	return u.Kind == "edited" && u.At.After(at.Started)
}

var itemWakeKinds = []string{"say", "decision", "overturned", "reply", "resolved", KindPaneAnswer, KindPaneRefused, KindMergeApproved, MergeMerged, MergeRefused,
	MergeTurn, MergeWithdrawn, LockRetired,
	KindIntegrated, KindIntegrateTurn, KindIntegrateRefused, KindIntegrateWithdrawn,
	KindCheckpoint, KindResume, KindCIReady, KindFinalOffer, KindFinalTurn, KindFinalReleased}
var planWakeKinds = []string{"say", "decision", "overturned", "resolved", KindPaneAnswer}

func planWake(item Item, u Update) bool {
	return item.Kind == "task" && u.Item == item.Plan &&
		u.Author != "coordinator" && u.Recipient != "operator" && slices.Contains(planWakeKinds, u.Kind)
}
