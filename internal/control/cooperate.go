package control

import "time"

const (
	WaitCI         = "external-ci"
	KindCIReady    = "final-recheck"
	KindResume     = "checkpoint-resume"
	KindCheckpoint = "checkpoint-needed"
)

// CIWait binds an external wait to one turn and one observation request.
// A queued merge uses its own request and wakes through the merge queue.
type CIWait struct {
	Turn     int       `json:"turn"`
	Request  int       `json:"request"`
	PR       string    `json:"pr"`
	Head     string    `json:"head"`
	Queued   bool      `json:"queued,omitempty"`
	Checked  time.Time `json:"checked,omitzero"`
	Since    time.Time `json:"since,omitzero"` // the first of an unbroken row of Checked at Head
	Borrower string    `json:"borrower,omitempty"`
	Ready    int       `json:"ready,omitempty"`
}

// Loan is recorded with dispatch. Only a checkpoint by this borrower
// acknowledges recall. Resume identifies the message awaiting delivery.
type Loan struct {
	From   string `json:"from,omitempty"`
	Recall bool   `json:"recall,omitempty"`
	Resume int    `json:"resume,omitempty"`
	Prompt int    `json:"prompt,omitempty"`
}

func (s Service) cooperate(tx *Tx, a Actor, r Request) (Response, error) {
	item, ok := tx.Item(r.ID)
	if !ok || item.Kind != "task" || a.Role != "worker" || item.Attempt != a.Attempt {
		return Response{}, problem(403, "only the current task execution can check in")
	}
	at := tx.attempt(a.Attempt)
	if at.State != "running" || !turnState(item) {
		return Response{}, problem(409, "the task must be running or in-review")
	}
	if r.Op == "checkpoint" {
		return tx.checkpoint(at, s.now()), nil
	}
	_, plan, err := acceptanceOf(tx, a, r.ID, "wait for checks")
	if err != nil {
		return Response{}, err
	}
	if err = turnReady(tx, item, plan); err != nil {
		return Response{}, err
	}
	repo := tx.item(item.Repo)
	h := tx.turnOf(repo, item.ID).Holder
	if h == nil || h.Task != item.ID || h.Attempt != at.ID || h.Pending() || !s.now().Before(h.Deadline) || !h.Paused.IsZero() {
		return Response{}, problem(409, "a live finalisation turn is required")
	}
	m := r.Merge
	if m == nil || !completionPR(m.PR, repo.Slug) || item.State != "in-review" || item.PR != m.PR || !headRe.MatchString(m.Head) || m.Head != plan.Integration.Tip {
		return Response{}, problem(409, "wait on the in-review PR and the recorded plan tip")
	}
	if e, queued := tx.QueueEntry(item.ID); queued && e.Phase != QueueRefresh || at.CI.Request != 0 {
		return Response{}, problem(409, "already waiting on a request")
	}
	u := tx.AppendUpdate(a, Request{ID: item.ID, ReplyTo: h.Asked}, WaitCI, "Waiting for checks on "+m.PR+" at "+m.Head, s.now())
	at.CI = CIWait{Turn: h.Asked, Request: u.ID, PR: m.PR, Head: m.Head}
	tx.PutAttempt(at)
	return Response{Updates: []Update{u}}, nil
}

func (t *Tx) checkpoint(at Attempt, now time.Time) Response {
	l := at.Loan
	if l.Resume > at.Seen {
		return Response{Checkpoint: "yield"}
	}
	if l.Recall {
		owner, ok := t.Attempt(l.From)
		if ok && owner.State == "running" && owner.CI.Borrower == at.ID && t.recalling(owner) {
			u := t.AppendUpdate(coordinatorActor, Request{ID: at.Item}, KindResume, "Resume at your recorded next step when woken. Keep every review and gate.", now)
			at.Loan.Resume = u.ID
			t.PutAttempt(at)
			return Response{Checkpoint: "yield"}
		}
	}
	return Response{Checkpoint: "continue"}
}

// BoundCI checks the saved identity again after an external read.
func (t *Tx) BoundCI(at Attempt) bool {
	item := t.item(at.Item)
	c := at.CI
	if item.Attempt != at.ID || item.State != "in-review" || item.PR != c.PR || at.State != "running" {
		return false
	}
	h := t.turnOf(t.item(item.Repo), item.ID).Holder
	p := Root(t, item)
	if h == nil || h.Attempt != at.ID || h.Asked != c.Turn || p.Integration == nil || p.Integration.Missing || p.Integration.Tip != c.Head {
		return false
	}
	e, ok := t.QueueEntry(item.ID)
	if c.Queued {
		return ok && e.Request == c.Request && e.Phase != QueueRefresh && e.Head == c.Head && e.PR == c.PR
	}
	return (!ok || e.Phase == QueueRefresh) && t.NewestBy(at.ID) <= c.Request
}

// ObserveCI never writes evidence or authorizes a merge.
func (t *Tx) ObserveCI(id string, request int, pending bool, now time.Time) {
	at, ok := t.Attempt(id)
	if !ok || at.State != "running" || at.CI.Request != request || at.CI.Ready != 0 {
		return
	}
	if pending && t.BoundCI(at) {
		at.CI.saw(now)
	} else {
		u := t.AppendUpdate(coordinatorActor, Request{ID: at.Item, ReplyTo: request}, KindCIReady, "Checks ended, changed or could not be confirmed. Recheck your turn, base, PR head and all required statuses before delivery.", now)
		at.CI.Ready = u.ID
	}
	t.PutAttempt(at)
}

// QueueCI uses only a positive observation of running checks on this
// final request. The queue alone decides when to wake its executor.
func (t *Tx) QueueCI(e QueueEntry, pending bool, now time.Time) {
	item := t.item(e.Task)
	h := t.turnOf(t.item(item.Repo), item.ID).Holder
	if h == nil || h.Request != e.Request || h.Attempt != item.Attempt {
		return
	}
	at := t.attempt(h.Attempt)
	if pending {
		if at.CI.Request != e.Request {
			at.CI = CIWait{Turn: h.Asked, Request: e.Request, PR: e.PR, Head: e.Head, Queued: true}
		}
		at.CI.saw(now)
	} else if at.CI.Request == e.Request {
		at.CI.Checked, at.CI.Since = time.Time{}, time.Time{}
	}
	t.PutAttempt(at)
}

// TrackRecall bounds every recall, including those during external CI.
// Only a runnable holder waiting on capacity receives deadline credit.
func (t *Tx) TrackRecall(at Attempt, now time.Time, credit bool) {
	item := t.item(at.Item)
	repo := t.item(item.Repo)
	f := t.turnOf(repo, item.ID)
	h := f.Holder
	if h == nil || h.Attempt != at.ID || h.Pending() || h.Paused.IsZero() && !now.Before(h.Deadline) {
		return
	}
	if !h.Recalled.IsZero() && credit == !h.Paused.IsZero() {
		return
	}
	if h.Recalled.IsZero() {
		h.Recalled = now
	}
	if credit {
		h.Paused = now
	} else {
		h.creditPause(now)
		h.Handoff.Unconfirmed()
	}
	putFinal(t, repo, f)
}

func (t *Tx) ResumeCapacity(at *Attempt, last int, now time.Time) {
	if at.Loan.Resume != 0 && at.Loan.Resume <= last {
		at.Loan = Loan{}
	}
	if at.CI.Request == 0 || at.CI.Request > last {
		return
	}
	item := t.item(at.Item)
	repo := t.item(item.Repo)
	f := t.turnOf(repo, item.ID)
	if h := f.Holder; h != nil && h.Attempt == at.ID && !h.Recalled.IsZero() {
		h.creditPause(now)
		h.Recalled = time.Time{}
		h.Handoff = Handoff{}
		putFinal(t, repo, f)
	}
	if b, ok := t.Attempt(at.CI.Borrower); ok && b.State == "running" && b.Loan.From == at.ID && b.Loan.Resume == 0 {
		b.Loan = Loan{}
		t.PutAttempt(b)
	}
	at.CI = CIWait{}
}

// returnRecall restores the same request at the front. A new offer
// reuses the bounded handoff and starts only the unspent window.
func returnRecall(tx *Tx, repo Item, f Finalisation, now time.Time) Item {
	h := *f.Holder
	h.creditPause(now)
	if !now.Before(h.Deadline) {
		released, _ := f.releaseTurn(tx, coordinatorActor, repo, "its deadline passed during recall", now)
		return released
	}
	h.Recalled = time.Time{}
	dropFinalEntry(tx, h.Task, h.Request)
	h.Remaining = h.Deadline.Sub(now)
	h.Request, h.Granted, h.Deadline, h.Paused = 0, time.Time{}, time.Time{}, time.Time{}
	f.Holder, f.Waiting = nil, append([]FinalTurn{h}, f.Waiting...)
	tx.AppendUpdate(coordinatorActor, Request{ID: h.Task, ReplyTo: h.Asked}, KindFinalReturned, "Capacity recall is still waiting. First place and remaining time retained. Revalidate the base after reacquiring the turn.", now)
	return putFinal(tx, repo, f)
}

// LaunchSlot carries the scheduler's choice into the claim transaction.
type LaunchSlot struct {
	Host, Harness, Rule, Lender string
	// Seen is when the fleet it was picked from was read.
	Seen time.Time
}

func (t *Tx) lend(at *Attempt, from string, now time.Time) error {
	owner, ok := t.Attempt(from)
	if !ok || owner.Host != at.Host || owner.Harness != at.Harness || !t.LoanAvailable(owner, "", now) {
		return problem(409, "the CI loan is no longer available")
	}
	owner.CI.Borrower = at.ID
	owner.Parked = true
	at.Loan.From = owner.ID
	t.PutAttempt(owner)
	return nil
}

func (t *Tx) recalling(owner Attempt) bool {
	item := t.item(owner.Item)
	if item.Attempt != owner.ID {
		return false
	}
	if u, ok := t.LatestUpdate(item.ID, KindFinalReleased); ok && u.ReplyTo == owner.CI.Turn && u.ID > owner.CI.Request && u.ID > owner.Seen && u.Author != owner.ID {
		return true
	}
	if owner.CI.Queued && t.pendingQueueResult(owner) {
		return true
	}
	f := t.turnOf(t.item(item.Repo), item.ID)
	if h := f.Holder; h != nil {
		return h.Asked == owner.CI.Turn
	}
	return len(f.Waiting) > 0 && f.Waiting[0].Asked == owner.CI.Turn && f.Waiting[0].Remaining > 0
}

// PromptCheckpoint asks once per recall, only at a verified idle prompt.
// Reading the message cannot itself surrender the slot.
func (t *Tx) PromptCheckpoint(b *Attempt, now time.Time) {
	if b.Loan.Prompt == 0 {
		b.Loan.Prompt = t.AppendUpdate(coordinatorActor, Request{ID: b.Item}, KindCheckpoint, "Run engine task checkpoint "+b.Item+" before starting more work. On yield record the next step and end this turn.", now).ID
	}
}

// ObserveRecall uses the same evidence and notice as a failed offer.
// An active command or a missing observation interrupts the failure clock.
func (t *Tx) ObserveRecall(at Attempt, failed bool, now time.Time) {
	t.EditHandoff(at.Item, func(h *Handoff) {
		if !failed {
			h.Unconfirmed()
			return
		}
		if h.Failing.IsZero() {
			h.Failing = now
		}
		h.Confirmed = now
		h.Failure = "the capacity handoff has not completed"
	})
}

func (h *FinalTurn) creditPause(now time.Time) {
	if !h.Paused.IsZero() {
		h.Deadline = h.Deadline.Add(now.Sub(h.Paused))
		h.Paused = time.Time{}
	}
}

// InterruptRecall charges external holds normally without resetting the
// elapsed ten-minute recall limit.
func (t *Tx) InterruptRecall(at Attempt, now time.Time) {
	item := t.item(at.Item)
	repo := t.item(item.Repo)
	f := t.turnOf(repo, item.ID)
	if h := f.Holder; h != nil && h.Attempt == at.ID && !h.Paused.IsZero() {
		h.creditPause(now)
		h.Handoff.Unconfirmed()
		putFinal(t, repo, f)
	}
}

// Queue results can outlive the hold. The wake must still answer this
// executor's latest request and must not already have been delivered.
func (t *Tx) pendingQueueResult(owner Attempt) bool {
	req, ok := t.LatestUpdate(owner.Item, "merge-request")
	if !ok || req.Author != owner.ID || req.ID != owner.CI.Request {
		return false
	}
	for _, kind := range []string{MergeRefused, MergeMerged, MergeTurn} {
		if u, ok := t.LatestUpdate(owner.Item, kind); ok && u.ReplyTo == req.ID && u.ID > owner.Seen {
			return true
		}
	}
	return false
}

// Pending reports whether a positive observation is still fresh.
func (c CIWait) Pending(now time.Time) bool {
	return c.Ready == 0 && !c.Checked.IsZero() && now.Sub(c.Checked) <= 3*time.Minute
}

// saw notes checks seen running at now. After a gap they count as new: they
// may have ended and started again in it.
func (c *CIWait) saw(now time.Time) {
	if !c.Pending(now) || c.Since.IsZero() {
		c.Since = now
	}
	c.Checked = now
}

// RecallingLoan includes an outstanding wake after the borrower has
// returned its slot by parking independently.
func (t *Tx) RecallingLoan(at Attempt) bool {
	if at.CI.Borrower != "" {
		return true
	}
	if at.CI.Request == 0 {
		return false
	}
	item := t.item(at.Item)
	h := t.turnOf(t.item(item.Repo), item.ID).Holder
	return h != nil && h.Attempt == at.ID && h.Asked == at.CI.Turn && !h.Recalled.IsZero()
}

// LoanAvailable repeats the holder checks at claim and before a known
// unsent launch. A task or plan wake can arrive between those writes.
func (t *Tx) LoanAvailable(owner Attempt, borrower string, now time.Time) bool {
	if owner.CI.Borrower != borrower || !owner.CI.Pending(now) || !t.BoundCI(owner) {
		return false
	}
	_, last := t.PendingRange(t.item(owner.Item), owner)
	return last == 0
}

func (s Service) checkLoanLaunch(tx *Tx, item Item, at Attempt) error {
	if at.Loan.From == "" {
		return nil
	}
	if !at.Launching && !at.Unresolved && !tx.LoanAvailable(tx.attempt(at.Loan.From), at.ID, s.now()) {
		return problem(409, "the CI loan is no longer available")
	}
	return s.dispatchTarget(tx, item, at.Host, at.Harness, at.APIKeyName)
}
