package control

import (
	"cmp"
	"fmt"
	"slices"
	"time"
)

// How a waiting execution gets the finalisation turn. The coordinator offers
// the turn to the first task waiting on a host once its session can run, and
// wakes it. The turn's window starts when that wake is recorded, or the
// session acts on the offer, so no wait for a slot or a wake spends it.

// FinalOfferWait is how long an undelivered offer pauses other merges, how
// long they then run before it is made again, and how long engine may keep a
// waiter that can run from its turn before the operator is told.
const FinalOfferWait = 10 * time.Minute

// The updates of an offer: neither starts a window.
const (
	KindFinalOffer    = "final-offer"
	KindFinalReturned = "final-returned"
)

// Handoff is where engine stands with giving a waiting execution its turn.
type Handoff struct {
	// Offer is the update that offers the turn, the identity every try at
	// delivering it shares, and Offered when; zero without a standing offer.
	Offer   int       `json:"offer,omitempty"`
	Offered time.Time `json:"offered,omitzero"`
	// Tried is when engine last began to type the offer's wake. Until the wake
	// is recorded its outcome is unknown.
	Tried time.Time `json:"tried,omitzero"`
	// Again is when an undelivered offer may next be made.
	Again time.Time `json:"again,omitzero"`
	// Failing and Confirmed are the first and the latest of the unbroken reads
	// of its host that show a session that can run and still has no turn;
	// Failure is the last failed delivery.
	Failing   time.Time `json:"failing,omitzero"`
	Confirmed time.Time `json:"confirmed,omitzero"`
	Failure   string    `json:"failure,omitempty"`
}

// Overdue reports whether engine was seen to fail to give a turn for long
// enough that the operator must act. Only a read that shows it again makes it
// so, never time alone.
func (h Handoff) Overdue() bool {
	return !h.Failing.IsZero() && h.Confirmed.Sub(h.Failing) >= FinalOfferWait
}

// Unconfirmed ends the count of reads that show engine failing. One that the
// operator must know of stands until the turn is given.
func (h *Handoff) Unconfirmed() {
	if !h.Overdue() {
		h.Failing, h.Confirmed = time.Time{}, time.Time{}
	}
}

// Pending reports whether t is offered and not yet running: it has no
// deadline.
func (t FinalTurn) Pending() bool { return t.Handoff.Offer != 0 && t.Granted.IsZero() }

// waiterReady refuses the turn to t, a waiting or offered one, unless its
// task is ready for it and still runs the execution that asked, there.
func waiterReady(tx *Tx, t FinalTurn) error {
	item := tx.item(t.Task)
	if err := turnReady(tx, item, Root(tx, item)); err != nil {
		return err
	}
	if item.Attempt != t.Attempt || tx.attempt(t.Attempt).Host != t.Host {
		return problem(409, "its execution %s ended", t.Attempt)
	}
	return nil
}

// trimWaiting drops the tasks waiting for repo's free turn on host ahead of
// the first that is still ready for it, telling each why. It grants nothing:
// that one waits, first, until its session can run.
func trimWaiting(tx *Tx, repo Item, host string, now time.Time) Item {
	f := tx.FinalByHost(repo)[host]
	if f.Holder != nil {
		return repo
	}
	left := 0
	for _, next := range f.Waiting {
		err := waiterReady(tx, next)
		if err == nil {
			break
		}
		left++
		tx.AppendUpdate(coordinatorActor, Request{ID: next.Task, ReplyTo: next.Asked}, KindFinalReleased,
			"Not granted "+repo.ID+"'s finalisation turn on "+host+": "+messageOf(err)+". Request it again once ready.", now)
	}
	if left == 0 {
		return repo
	}
	f.host, f.Waiting = host, slices.Clone(f.Waiting[left:])
	return putFinal(tx, repo, f)
}

// startTurn starts next's turn, waiting for or offered repo's on its host,
// now. told is whether its session knows: its update then wakes no one.
func startTurn(tx *Tx, repo Item, next FinalTurn, told bool, now time.Time) (Item, Update) {
	f := tx.FinalByHost(repo)[next.Host]
	f.Waiting = slices.DeleteFunc(slices.Clone(f.Waiting), func(w FinalTurn) bool { return w.Task == next.Task })
	tried := next.Handoff.Tried
	next.Granted, next.Deadline, next.Handoff = now, now.Add(FinalTurnWait), Handoff{}
	if !told {
		next.Handoff.Tried = tried
	}
	f.Holder = &next
	u := tx.AppendUpdate(coordinatorActor, Request{ID: next.Task, ReplyTo: next.Asked}, KindFinalTurn, fmt.Sprintf(
		"Granted %s's finalisation turn on %s until %s: only other merges on this host wait. Another host, an in-flight merge or an outside push can still land and leave your PR behind. Bring %s current with the default branch, validate its tip under the acceptance gate contract and request delivery with engine task merge-ready.",
		repo.ID, f.host, next.Deadline.UTC().Format(time.RFC3339), next.Plan), now)
	u.Told = told
	tx.PutUpdate(u)
	return putFinal(tx, repo, f), u
}

// PendingTurn is the offered turn that at, item's execution, has yet to
// start.
func (t *Tx) PendingTurn(item Item, at Attempt) (FinalTurn, bool) {
	h := t.FinalByHost(t.item(item.Repo))[at.Host].Holder
	if h == nil || !h.Pending() || h.Task != item.ID || h.Attempt != at.ID {
		return FinalTurn{}, false
	}
	return *h, true
}

// HandTurn starts the turn offered to attempt's task, and reports whether it
// did: an offer whose task is no longer ready ends instead. told is as
// startTurn's.
func (t *Tx) HandTurn(task, attempt string, told bool, now time.Time) (Update, bool) {
	item := t.item(task)
	h, ok := t.PendingTurn(item, t.attempt(attempt))
	if !ok {
		return Update{}, false
	}
	repo := t.item(item.Repo)
	if err := waiterReady(t, h); err != nil {
		t.FinalByHost(repo)[h.Host].releaseTurn(t, coordinatorActor, repo, messageOf(err), now)
		return Update{}, false
	}
	_, u := startTurn(t, repo, h, told, now)
	return u, true
}

// TurnsDue are the turns engine has yet to give: on each host with waiters,
// the offered one, else the first of those still ready, in request order.
func (t *Tx) TurnsDue(now time.Time) []FinalTurn {
	var out []FinalTurn
	for _, repo := range t.ItemsByKindUnder("repo", "") {
		if repo.Final == nil {
			continue
		}
		for host := range t.FinalByHost(repo) {
			repo = trimWaiting(t, repo, host, now)
			switch f := t.FinalByHost(repo)[host]; {
			case f.Holder != nil && f.Holder.Pending():
				out = append(out, *f.Holder)
			case f.Holder == nil && len(f.Waiting) > 0:
				out = append(out, f.Waiting[0])
			}
		}
	}
	slices.SortFunc(out, func(a, b FinalTurn) int { return cmp.Compare(a.Asked, b.Asked) })
	return out
}

// OverdueTurns are the turns that plan's tasks wait for or are offered, and
// that engine has failed to give them for too long.
func (t *Tx) OverdueTurns(plan Item) []FinalTurn {
	var out []FinalTurn
	for _, f := range t.FinalByHost(t.item(plan.Repo)) {
		turns := f.Waiting
		if f.Holder != nil {
			turns = append([]FinalTurn{*f.Holder}, turns...)
		}
		for _, w := range turns {
			if w.Plan == plan.ID && w.Handoff.Overdue() {
				out = append(out, w)
			}
		}
	}
	return out
}

// OfferTurn offers its host's free turn to task, first in line and ready for
// it, whose session can run: the caller has kept a slot for it. Other merges
// there wait from now on. It reports whether it did.
func (t *Tx) OfferTurn(task string, now time.Time) bool {
	repo := t.item(t.item(task).Repo)
	f := t.turnOf(repo, task)
	if f.Holder != nil || len(f.Waiting) == 0 || f.Waiting[0].Task != task {
		return false
	}
	next := f.Waiting[0]
	if now.Before(next.Handoff.Again) || waiterReady(t, next) != nil {
		return false
	}
	u := t.AppendUpdate(coordinatorActor, Request{ID: task, ReplyTo: next.Asked}, KindFinalOffer, fmt.Sprintf(
		"Offers you %s's finalisation turn on %s. Its window starts once you are woken for it: the final-turn update that follows gives the deadline. If none does, run engine task final-turn %s.",
		repo.ID, f.host, task), now)
	next.Handoff.Offer, next.Handoff.Offered = u.ID, now
	next.Handoff.Tried = time.Time{}
	f.Waiting, f.Holder = slices.Clone(f.Waiting[1:]), &next
	putFinal(t, repo, f)
	return true
}

// ReturnTurn takes back the turn offered to task, for why: other merges on
// its host resume and it keeps its place. failed is whether engine could not
// deliver it, and so waits FinalOfferWait before it offers it again.
func (t *Tx) ReturnTurn(task, why string, failed bool, now time.Time) {
	repo := t.item(t.item(task).Repo)
	f := t.turnOf(repo, task)
	if f.Holder == nil || f.Holder.Task != task || !f.Holder.Pending() {
		return
	}
	next := *f.Holder
	h := Handoff{Failing: next.Handoff.Failing, Confirmed: next.Handoff.Confirmed, Failure: next.Handoff.Failure}
	when := "once its session can run"
	switch {
	case failed:
		h.Again = now.Add(FinalOfferWait)
		when = "from " + h.Again.UTC().Format(time.RFC3339)
	case !h.Overdue():
		h = Handoff{}
	}
	next.Handoff = h
	f.Holder, f.Waiting = nil, append([]FinalTurn{next}, f.Waiting...)
	putFinal(t, repo, f)
	t.AppendUpdate(coordinatorActor, Request{ID: task, ReplyTo: next.Asked}, KindFinalReturned, fmt.Sprintf(
		"Took back the offer of %s's finalisation turn on %s: %s. The task keeps its place and other merges on this host resume. Engine offers the turn again %s.",
		repo.ID, f.host, why, when), now)
}

// EditHandoff changes the handoff of the turn task waits for or is offered.
func (t *Tx) EditHandoff(task string, change func(*Handoff)) {
	repo := t.item(t.item(task).Repo)
	f := t.turnOf(repo, task)
	if f.Holder != nil && f.Holder.Task == task {
		h := *f.Holder
		if !h.Pending() {
			return
		}
		change(&h.Handoff)
		f.Holder = &h
	} else {
		f.Waiting = slices.Clone(f.Waiting)
		for i := range f.Waiting {
			if f.Waiting[i].Task == task {
				change(&f.Waiting[i].Handoff)
			}
		}
	}
	if f.host != "" {
		putFinal(t, repo, f)
	}
}

// Try is one try at typing an offer's wake, with what stood before it.
type Try struct {
	Task  string
	Offer int
	// Tried and Unsure are the handoff's and the attempt's before the try.
	Tried  time.Time
	Unsure bool
}

// BeginHandoff records, before a key is typed, that offer's wake is about to
// be. It reports false, and the wake is not typed, unless the offer still
// stands for a task ready for it.
func (s Service) BeginHandoff(task string, offer int) (try Try, begun bool, err error) {
	err = s.write(func(tx *Tx) error {
		item := tx.item(task)
		at := tx.attempt(item.Attempt)
		h, ok := tx.PendingTurn(item, at)
		if begun = ok && h.Handoff.Offer == offer && waiterReady(tx, h) == nil; begun {
			try = Try{Task: task, Offer: offer, Tried: h.Handoff.Tried, Unsure: at.Unsure}
			tx.EditHandoff(task, func(h *Handoff) { h.Tried = s.now() })
			at.Unsure = true
			tx.PutAttempt(at)
		}
		return nil
	})
	return try, begun, err
}

// FailHandoff records why try failed. sent is whether a key of it may have
// reached the session all the same; if none did, what stood before it stands
// again.
func (s Service) FailHandoff(try Try, why string, sent bool) error {
	return s.write(func(tx *Tx) error {
		item := tx.item(try.Task)
		at := tx.attempt(item.Attempt)
		if h, ok := tx.PendingTurn(item, at); !ok || h.Handoff.Offer != try.Offer {
			return nil
		}
		tx.EditHandoff(try.Task, func(h *Handoff) {
			h.Failure = why
			if !sent {
				h.Tried = try.Tried
			}
		})
		if !sent {
			at.Unsure = try.Unsure
			tx.PutAttempt(at)
		}
		return nil
	})
}

// sweepOffer settles h, the turn offered on f's host, without its host: it
// ends with its task's readiness, starts if its session has acted since its
// wake, and goes back once undelivered for FinalOfferWait.
func sweepOffer(tx *Tx, repo Item, f Finalisation, h FinalTurn, now time.Time) Item {
	err := waiterReady(tx, h)
	switch {
	case err != nil:
		repo, _ = f.releaseTurn(tx, coordinatorActor, repo, messageOf(err), now)
		return repo
	case !h.Handoff.Tried.IsZero() && tx.NewestBy(h.Attempt) > h.Handoff.Offer:
		tx.HandTurn(h.Task, h.Attempt, true, now)
	case now.Sub(h.Handoff.Offered) >= FinalOfferWait:
		why := "it could not be delivered within " + FinalOfferWait.String()
		if h.Handoff.Failure != "" {
			why += " (" + h.Handoff.Failure + ")"
		}
		tx.ReturnTurn(h.Task, why, true, now)
	}
	return tx.item(repo.ID)
}

// restartHandoffs starts repo's handoff clocks again after an outage: nobody
// tried a delivery or read a host meanwhile.
func restartHandoffs(tx *Tx, repo Item, now time.Time) {
	for _, f := range tx.FinalByHost(repo) {
		turns := f.Waiting
		if f.Holder != nil && f.Holder.Pending() {
			turns = append([]FinalTurn{*f.Holder}, turns...)
		}
		for _, t := range turns {
			if t.Handoff == (Handoff{}) {
				continue
			}
			tx.EditHandoff(t.Task, func(h *Handoff) {
				if h.Offer != 0 {
					h.Offered = now
				}
				h.Unconfirmed()
			})
		}
	}
}

// Wakes reports whether u, of a kind that wakes, is news to at, item's
// execution: not a turn it already knows of, nor an offer taken back.
func (t *Tx) Wakes(item Item, at Attempt, u Update) bool {
	switch u.Kind {
	case KindFinalOffer:
		h, ok := t.PendingTurn(item, at)
		return ok && h.Handoff.Offer == u.ID
	case KindFinalTurn:
		return !u.Told && !t.actedOn(item, at, u)
	}
	return true
}

// actedOn reports whether at has worked on since u started the turn it holds
// on evidence that its wake arrived.
func (t *Tx) actedOn(item Item, at Attempt, u Update) bool {
	h := t.FinalByHost(t.item(item.Repo))[at.Host].Holder
	return h != nil && h.Attempt == at.ID && u.ReplyTo == h.Asked && !h.Handoff.Tried.IsZero() && t.NewestBy(at.ID) > u.ID
}
