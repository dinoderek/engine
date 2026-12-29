package controlrun

import (
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
)

// checkpointWait only runs after the host positively identified the idle
// session. A yield is a pending wake from the instant it is acknowledged.
func (p *sleeper) checkpointWait(tx *control.Tx) (control.Update, bool) {
	at := p.at
	if at.Loan.Resume > at.Seen {
		p.parked = true
		return tx.Update(at.Loan.Resume)
	}
	c := at.CI
	if c.Request == 0 {
		return control.Update{}, false
	}
	if c.Queued && !tx.BoundCI(at) && p.message == 0 {
		return control.Update{}, false
	}
	p.parked = c.Borrower != ""
	p.wait = control.EngineWait{Reason: control.WaitCI, Request: c.Request}
	if c.Queued {
		p.wait.Reason = control.WaitMerge
	}
	return tx.Update(c.Request)
}

// A credit is not a free slot. Only an eligible fresh executor with an
// explicit checkpoint kickoff can replace this charge.
func credit(tx *control.Tx, f *reconcile.Fleet, h reconcile.HostLoad, p sleeper) {
	at := p.at
	if !h.Status.Checkpoints || !p.holds || p.blocked || p.message != 0 || at.CI.Request == 0 || at.CI.Borrower != "" || at.CI.Ready != 0 || at.CI.Checked.IsZero() || f.Now.Sub(at.CI.Checked) > 3*time.Minute || !tx.BoundCI(at) || subscriptionLimited(f, at) {
		return
	}
	f.Credits = append(f.Credits, reconcile.Credit{Host: at.Host, Harness: at.Harness, Heavy: p.heavy, Attempt: at.ID})
}

// A partial opening must not be consumed by a conflicting placement while
// the other dimension is full. Leave independent hosts and harnesses alone.
func protect(f *reconcile.Fleet, running map[string]int, p sleeper) {
	at := p.at
	for i := range f.Hosts {
		h := &f.Hosts[i]
		if h.Name == at.Host && h.FreeSlots > 0 {
			h.FreeSlots--
			if p.heavy {
				h.FreeHeavySlots = max(0, h.FreeHeavySlots-1)
			}
			h.FreeHeavySlots = min(h.FreeSlots, h.FreeHeavySlots)
		}
	}
	if cap := f.Caps[at.Harness]; cap > 0 && running[at.Harness] < cap {
		running[at.Harness]++
	}
}

func conflicts(c reconcile.Credit, p sleeper, f *reconcile.Fleet) bool {
	return c.Host == p.at.Host || c.Harness == p.at.Harness && f.Caps[c.Harness] > 0
}

func blockLoans(f *reconcile.Fleet, parked []sleeper, running map[string]int) {
	for _, p := range parked {
		if p.message == 0 || !f.Parked[p.at.ID] {
			continue
		}
		f.Credits = slices.DeleteFunc(f.Credits, func(c reconcile.Credit) bool { return conflicts(c, p, f) })
	}
	// Only placement sees the reduced cap. Session counts remain actual.
	actual := f.Running()
	for name, n := range running {
		if extra := n - actual[name]; extra > 0 {
			f.Caps[name] -= extra
		}
	}
}

// Reconcile both endpoints in the placement transaction. Never count an
// unobserved borrower as a successful yield.
func (s settling) loans() {
	for _, at := range s.tx.ActiveAttempts() {
		if at.Loan.From != "" {
			s.borrower(at)
		}
		if at.CI.Borrower != "" {
			s.owner(at)
		}
	}
}

func (s settling) owner(at control.Attempt) {
	now := s.fleet.Now
	h, ok := s.fleet.Host(at.Host)
	if !ok || !counted(h) {
		s.tx.InterruptRecall(at, now)
		return
	}
	p, sleeps := s.parked[at.ID]
	if !sleeps {
		if sess := s.session(at); sess.Working && !sess.Background {
			s.tx.ResumeCapacity(&at, at.CI.Request, now)
			s.tx.PutAttempt(at)
		} else {
			s.tx.InterruptRecall(at, now)
		}
		return
	}
	if p.offered || !p.holds {
		return
	}
	b, live := s.tx.Attempt(at.CI.Borrower)
	if p.message == 0 {
		if !live || b.State == "ended" || b.Loan.From != at.ID || s.fleet.Parked[b.ID] {
			at.CI.Borrower = ""
			s.tx.PutAttempt(at)
		}
		return
	}
	// An operator message can recall the slot while CI is still running.
	// Charge that time until the external wait actually ends.
	if p.blocked || subscriptionLimited(&s.fleet, at) || s.tx.BoundCI(at) && at.CI.Ready == 0 {
		s.tx.InterruptRecall(at, now)
		return
	}
	s.tx.PauseRecall(at, now)
	s.tx.ObserveRecall(at, !s.fleet.Parked[at.ID] || s.unresponsive(b), now)
}

func (s settling) session(at control.Attempt) reconcile.Session {
	item, _ := s.tx.Item(at.Item)
	repo, _ := s.tx.Item(item.Repo)
	return observe(at, s.fleet, repo.Slug, control.Number(item.ID))
}

func (s settling) unresponsive(b control.Attempt) bool {
	if b.State != "running" || b.Loan.Resume != 0 || b.Parked || subscriptionLimited(&s.fleet, b) {
		return false
	}
	sess := s.session(b)
	return sess.Idle() && !sess.Background && !sess.AtDialog() && !sess.SignedOut && sess.ResetsAt == 0 && !sess.Denied()
}

func (s settling) borrower(b control.Attempt) {
	if b.State == "dispatching" || b.Loan.Resume != 0 {
		return
	}
	owner, ok := s.tx.Attempt(b.Loan.From)
	before := b.Loan
	if !ok || owner.State != "running" || owner.CI.Borrower != b.ID || s.fleet.Parked[b.ID] {
		b.Loan = control.Loan{}
	} else if p, sleeps := s.parked[owner.ID]; sleeps {
		b.Loan.Recall = p.message != 0 && s.fleet.Parked[owner.ID]
		if !b.Loan.Recall {
			b.Loan.Prompt = 0
		} else if s.unresponsive(b) {
			s.tx.PromptCheckpoint(&b, s.fleet.Now)
		}
	}
	if before != b.Loan {
		s.tx.PutAttempt(b)
	}
}

// A yield can fund an older recall first. Transfer the remaining active
// loan to the still-blocked holder before delivering the older wake.
// The queued borrower keeps its own attempt and resume message.
func (s settling) matchRecalls(sleepers []sleeper) {
	for _, p := range sleepers {
		if p.message == 0 || !s.fleet.Parked[p.at.ID] || p.at.CI.Borrower == "" {
			continue
		}
		owner, _ := s.tx.Attempt(p.at.ID)
		b, _ := s.tx.Attempt(owner.CI.Borrower)
		if b.State != "ended" && !s.fleet.Parked[b.ID] {
			continue
		}
		for _, q := range sleepers {
			if q.message == 0 || s.fleet.Parked[q.at.ID] || q.at.CI.Borrower == "" {
				continue
			}
			if p.at.Host != q.at.Host && (p.at.Harness != q.at.Harness || s.running[p.at.Harness] < s.fleet.Caps[p.at.Harness]) {
				continue
			}
			if s.transfer(owner, q.at.ID, b) {
				break
			}
		}
	}
}

func (s settling) transfer(owner control.Attempt, from string, b control.Attempt) bool {
	donor, _ := s.tx.Attempt(from)
	active, ok := s.tx.Attempt(donor.CI.Borrower)
	if !ok || active.State != "running" || active.Loan.From != donor.ID || active.Loan.Resume != 0 || s.fleet.Parked[active.ID] {
		return false
	}
	owner.CI.Borrower, donor.CI.Borrower = active.ID, b.ID
	active.Loan.From = owner.ID
	if b.State == "running" && b.Loan.From == owner.ID {
		b.Loan.From = donor.ID
		s.tx.PutAttempt(b)
	}
	s.tx.PutAttempt(active)
	s.tx.PutAttempt(owner)
	s.tx.PutAttempt(donor)
	return true
}

// A borrower that has parked for its own turn or queue has returned
// its loan. Restore the holder's charge before deciding any offers.
// A checkpoint yield instead retains the pending resume until delivery.
func (s settling) returnWaitingLoans(sleepers []sleeper) bool {
	changed := false
	for _, p := range sleepers {
		b := p.at
		if b.Loan.From == "" || b.Loan.Resume != 0 || p.blocked {
			continue
		}
		if owner, ok := s.tx.Attempt(b.Loan.From); ok && owner.CI.Borrower == b.ID {
			owner.CI.Borrower = ""
			s.tx.PutAttempt(owner)
		}
		b.Loan = control.Loan{}
		s.tx.PutAttempt(b)
		changed = true
	}
	return changed
}

func subscriptionLimited(f *reconcile.Fleet, at control.Attempt) bool {
	return at.APIKeyName == "" && f.AtLimit(at.Host, at.Harness)
}
