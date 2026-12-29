package controlrun

import (
	"cmp"
	"fmt"
	"maps"
	"slices"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
)

// settling is one settlement of the fleet's capacity: which sessions hold a
// slot, and which finalisation turns can be given on what is left.
type settling struct {
	tx      *control.Tx
	fleet   reconcile.Fleet
	running map[string]int
	parked  map[string]sleeper
}

// settleTurns offers each host's free finalisation turn to the first task
// waiting for it, once its session can run, and stores which sessions hold a
// slot. It runs before each placement turn, on that turn's own read of the
// hosts, and in one transaction: a request, a release and an offer each see
// the others' outcome. The wake that delivers an offer keeps its slot in every
// later turn (parkFleet), so nothing starts on it meanwhile.
func (c *Coordinator) settleTurns(seen reconcile.Fleet) error {
	return write(c.Service.Store, func(tx *control.Tx) error {
		s := settling{tx: tx, fleet: seen, parked: map[string]sleeper{}}
		s.fleet.Now, s.fleet.Limits, s.fleet.Hosts = c.now(), control.HarnessLimits(tx), copyLoads(seen.Hosts)
		sleepers := parkFleet(tx, &s.fleet)
		if s.returnWaitingLoans(sleepers) {
			s.fleet.Hosts = copyLoads(seen.Hosts)
			sleepers = parkFleet(tx, &s.fleet)
		}
		s.running = s.fleet.Running()
		for _, p := range sleepers {
			s.parked[p.at.ID] = p
			if (p.holds || p.at.CI.Borrower != "") && p.message > 0 {
				if !reserveWake(&s.fleet, s.running, p) && p.at.CI.Borrower != "" {
					protect(&s.fleet, s.running, p)
				}
			}
		}
		for _, turn := range tx.TurnsDue(s.fleet.Now) {
			s.settle(turn)
		}
		for _, p := range sleepers {
			if p = s.parked[p.at.ID]; s.fleet.Parked[p.at.ID] && p.message > 0 {
				reserveWake(&s.fleet, s.running, p)
			}
		}
		s.matchRecalls(sleepers)
		s.loans()
		s.keepParked()
		return tx.Err()
	})
}

// keepParked stores which sessions of the hosts read hold no slot.
func (s settling) keepParked() {
	for _, at := range s.tx.ActiveAttempts() {
		h, ok := s.fleet.Host(at.Host)
		if !ok || !counted(h) || at.Parked == s.fleet.Parked[at.ID] {
			continue
		}
		at.Parked = s.fleet.Parked[at.ID]
		s.tx.PutAttempt(at)
	}
}

// settle offers turn, the next its host owes, takes it back or leaves it, by
// what its session's host shows.
func (s settling) settle(turn control.FinalTurn) {
	tx, now := s.tx, s.fleet.Now
	at, _ := tx.Attempt(turn.Attempt)
	if h, ok := s.fleet.Host(turn.Host); !ok || !counted(h) {
		s.unconfirmed(turn) // silence says nothing of its session
		return
	}
	item, _ := tx.Item(turn.Task)
	repo, _ := tx.Item(item.Repo)
	sess := observe(at, s.fleet, repo.Slug, control.Number(item.ID))
	due := turn.Pending() || !now.Before(turn.Handoff.Again)
	why := s.unable(at, sess)
	p, sleeps := s.parked[at.ID]
	if why == "" && s.fleet.Parked[at.ID] {
		if roomFor(&s.fleet, s.running, p) == nil {
			why = "its host has no slot free for it"
		} else if due {
			reserveWake(&s.fleet, s.running, p)
		}
	}
	switch {
	case why != "" && turn.Pending():
		tx.ReturnTurn(turn.Task, why, false, now)
		if sleeps { // what is left to wake it for
			p.message, _ = pendingRange(tx, item, at)
			s.parked[at.ID] = p
		}
		return
	case why != "":
		if turn.Remaining > 0 && sleeps && !p.blocked {
			b, _ := tx.Attempt(at.CI.Borrower)
			if s.unresponsive(b) {
				tx.ObserveRecall(at, true, now)
				return
			}
		}
		s.unconfirmed(turn)
		return
	}
	tx.EditHandoff(turn.Task, func(h *control.Handoff) {
		if h.Failing.IsZero() {
			h.Failing = now
		}
		h.Confirmed = now
	})
	if !turn.Pending() && due {
		tx.OfferTurn(turn.Task, now)
	}
}

// unconfirmed ends the count of how long engine has failed to give turn, which
// only an unbroken run of reads makes.
func (s settling) unconfirmed(turn control.FinalTurn) {
	if !turn.Handoff.Failing.IsZero() {
		s.tx.EditHandoff(turn.Task, (*control.Handoff).Unconfirmed)
	}
}

// unable says why at's session cannot take its turn now, whatever slots are
// free, or is empty.
func (s settling) unable(at control.Attempt, sess reconcile.Session) string {
	p, sleeps := s.parked[at.ID]
	switch {
	case at.Loan.From != "":
		return "its borrowed slot has not been returned"
	case subscriptionLimited(&s.fleet, at):
		return at.Harness + " is at a usage limit there"
	case sleeps && p.blocked || sess.SignedOut:
		return "only the operator can move its session on"
	case sleeps:
		return ""
	case !sess.Idle() || !sess.Background || sess.ResetsAt > 0:
		// Its slot is its own, but typing would cut into its turn, or a wake
		// has only just reached it.
		return "its session is not at its prompt"
	}
	return ""
}

// wake is the text that points a session at its updates up to last.
type wake struct {
	text string
	last int
}

// handOver wakes t's session with turn, the finalisation turn it is offered,
// and starts the turn once the wake is recorded. Each try is recorded before a
// key is typed. After a crash or a failure its outcome is unknown, and nothing
// the session does settles it but its own turn command: once it is at its
// prompt, the next pass looks at the input box and sends the wake again.
func (c *Coordinator) handOver(v reconcile.View, t reconcile.Item, cfg *hosts.Config, w wake, turn control.FinalTurn) error {
	try, begun, err := c.Service.BeginHandoff(t.ID, turn.Handoff.Offer)
	if err != nil || !begun {
		return err
	}
	sent, err := c.send(cfg, t, w.text, try.Unsure)
	if err != nil {
		return cmp.Or(c.Service.FailHandoff(try, control.Summary(err.Error()), sent), err)
	}
	return c.recordWake(v, t, w.last)
}

// send logs text and types it into t's session. With look, an earlier try may
// have left text there, so it reads the input box first. sent is whether a key
// may have reached the session.
func (c *Coordinator) send(cfg *hosts.Config, t reconcile.Item, text string, look bool) (sent bool, err error) {
	logged := func(text string) error {
		err := c.typed(cfg, t.Current, text)
		sent = err == nil
		return err
	}
	if look && c.Rewake != nil {
		err = c.Rewake(*t.Session, text, logged)
		return sent, err
	}
	if err = logged(text); err == nil {
		err = c.Wake(*t.Session, text)
	}
	return sent, err
}

// raiseTurns raises each finalisation turn that engine has failed to give a
// task of plan although its session could run. It is engine's own accounting,
// so no recovery class diagnoses it. It reads the turns as this pass's wakes
// left them.
func (c *Coordinator) raiseTurns(plan control.Item) error {
	var overdue []control.FinalTurn
	if err := read(c.Service.Store, func(tx *control.Tx) error {
		overdue = tx.OverdueTurns(plan)
		return nil
	}); err != nil {
		return err
	}
	for _, t := range overdue {
		detail := fmt.Sprintf("Its session could run for %s without it. Other merges on the host carry on between tries.", control.FinalOfferWait)
		if t.Handoff.Failure != "" {
			detail = "The last wake failed: " + t.Handoff.Failure + ". " + detail
		}
		p := control.NoticeOf(control.NoticeStuck, fmt.Sprintf("Engine cannot give %s the finalisation turn on %s.", t.Task, t.Host), detail, "engine attach "+t.Task)
		cause := control.Cause{Item: t.Task, Reason: control.StuckBlocked, Key: fmt.Sprintf("turn/%d/%d", t.Asked, t.Handoff.Failing.Unix()),
			Attempt: t.Attempt, Since: t.Handoff.Failing}
		if err := c.raise(plan.ID, cause, p); err != nil && !keyUsed(err) {
			return err
		}
	}
	return nil
}

func copyLoads(in []reconcile.HostLoad) []reconcile.HostLoad {
	out := slices.Clone(in)
	for i := range out {
		out[i].Sessions = maps.Clone(in[i].Sessions)
	}
	return out
}
