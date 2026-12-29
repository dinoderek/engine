package control

// WaitCapacity is a parked session's wait for the capacity to be woken with
// what engine already has for it. The other reasons an EngineWait has are a
// plan's own (DeliveryWait): WaitFinalTurn, WaitMerge and WaitIntegration.
const WaitCapacity = "capacity"

// EngineWait is why an execution's idle session waits on engine, as the
// latest pass that read its host verified. It belongs to that attempt and
// stands only while the records still show it (Tx.WaitsOnEngine).
type EngineWait struct {
	// Reason is empty when the session waits on nothing of engine's.
	Reason string `json:"reason,omitempty"`
	// Request is the update the session waits on an answer to.
	Request int `json:"request,omitempty"`
	// Message is the oldest update not yet delivered: for WaitCapacity, for a
	// turn on offer, and, with no reason, once a slot is reserved to deliver
	// it.
	Message int `json:"message,omitempty"`
}

// WaitsOnEngine reports whether item's current execution still waits as its
// last pass verified: a request answered, or a message delivered, since then
// ends the wait before the next pass sees it.
func (t *Tx) WaitsOnEngine(item Item) bool {
	at, ok := t.Attempt(item.Attempt)
	if !ok || at.State == "ended" || !turnState(item) {
		return false
	}
	switch at.Wait.Reason {
	case WaitCI:
		return at.CI.Request == at.Wait.Request && at.CI.Ready == 0 && t.HoldsTurn(item, at)
	case WaitFinalTurn:
		ask, waits := t.AwaitsTurn(item, at)
		return waits && ask.ID == at.Wait.Request
	case WaitMerge, WaitIntegration:
		e, queued := t.QueueEntry(item.ID)
		return queued && e.Request == at.Wait.Request && e.Phase != QueueRefresh
	case WaitCapacity:
		return at.Seen < at.Wait.Message
	}
	return false
}

// AwaitsTurn is at's request for its repository's finalisation turn while at,
// item's current execution, waits on it: the request stands in its host's
// wait list or is offered the turn, or was answered after a wait and at has
// not learned of it.
func (t *Tx) AwaitsTurn(item Item, at Attempt) (Update, bool) {
	if item.Attempt != at.ID || !turnState(item) {
		return Update{}, false
	}
	if h, ok := t.PendingTurn(item, at); ok {
		return t.update(h.Asked), true
	}
	for _, w := range t.FinalByHost(t.item(item.Repo))[at.Host].Waiting {
		if w.Task == item.ID && w.Attempt == at.ID {
			return t.update(w.Asked), true
		}
	}
	ask, ok := t.LatestUpdate(item.ID, KindFinalAsk)
	if !ok || ask.Author != at.ID {
		return Update{}, false
	}
	for u := range t.UpdatesAfter(ask.ID, item.ID) {
		if u.ReplyTo != ask.ID || u.Kind != KindFinalTurn && u.Kind != KindFinalReleased {
			continue
		}
		// A turn granted in the request's own transaction was in its reply,
		// and an execution that wrote since the answer was at work.
		told := u.Told || u.ID <= at.Seen || u.At.Equal(ask.At) || t.NewestBy(at.ID) >= u.ID
		return ask, !told
	}
	return Update{}, false
}

// HoldsTurn reports whether at, item's execution, holds the finalisation
// turn on its host.
func (t *Tx) HoldsTurn(item Item, at Attempt) bool {
	h := t.FinalByHost(t.item(item.Repo))[at.Host].Holder
	return h != nil && h.Task == item.ID && h.Attempt == at.ID
}

// turnState reports whether item is in a state its executor works in.
func turnState(item Item) bool { return item.State == "running" || item.State == "in-review" }
