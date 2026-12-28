package control

import (
	"fmt"
	"slices"
	"time"
)

// RoundOfRestart is the kind of a KeptSession's Restart: no round of the
// initiative's, but the operator's ask for a new conversation, which goes
// through the steps of one that starts.
const RoundOfRestart = "restart"

// RoundStep records that engine did step of the open round of attempt's
// session, or of its restart, which was as in was when it did, and with change
// what else it now knows of it. The round's first step ends the invitation of
// the one before.
func (s Service) RoundStep(attempt string, was Round, step string, change func(*Round)) error {
	return s.changeKept(attempt, func(tx *Tx, item Item, at Attempt, k *KeptSession) error {
		if was.Kind == RoundOfRestart {
			if k.Restart == nil || !k.Restart.Due.Equal(was.Due) {
				return problem(409, "%s is not to start a new conversation", item.ID)
			}
			r := *k.Restart
			s.advance(tx, item, at, &r, step)
			if change != nil {
				change(&r)
			}
			if k.Restart = &r; step == RoundBegun {
				s.restarted(tx, k)
			}
			return nil
		}
		r := tx.OpenRound(item.ID)
		if r == nil || r.Number != was.Number {
			return problem(409, "round %d of %s is not open", was.Number, item.ID)
		}
		if !r.Started() {
			s.clearInvitations(tx, item.ID, "the next round started")
		}
		s.advance(tx, item, at, r, step)
		if step == RoundBegun {
			// What changed while the line was typed is told by another.
			r.Points, r.Again = r.Points+1, r.Kind != was.Kind || len(r.Plans) != len(was.Plans)
		}
		if change != nil {
			change(r)
		}
		tx.putRound(*r)
		return nil
	})
}

// advance has r at step, in the session at. A save from before it was asked
// for counts only when it was made just now, and, of a restart, the operator
// said nothing since.
func (s Service) advance(tx *Tx, item Item, at Attempt, r *Round, step string) {
	now := s.now()
	r.Step, r.StepAt, r.Attempt = step, now, at.ID
	if step == RoundSaving && (now.Sub(r.Saved) > savedEarly || r.Kind == RoundOfRestart && r.Again) {
		r.Saved, r.Brief = time.Time{}, briefVersion(tx, item)
		r.Again = r.Again && r.Kind != RoundOfRestart
	}
}

// restarted ends the restart of k, whose new conversation was told what it is.
// A round that the old one was preparing is pointed to again.
func (s Service) restarted(tx *Tx, k *KeptSession) {
	k.Restart, k.Fresh = nil, s.now()
	if r := tx.OpenRound(k.Initiative); r != nil && r.Step == RoundBegun {
		r.Again = true
		tx.putRound(*r)
	}
}

// RestartUnsaved gives up the restart of attempt's session, which never said
// that it had saved: it keeps its conversation, and the operator is told.
func (s Service) RestartUnsaved(attempt string) error {
	return s.changeKept(attempt, func(tx *Tx, item Item, _ Attempt, k *KeptSession) error {
		if k.Restart == nil {
			return nil
		}
		k.Restart = nil
		tx.AppendMessage(coordinatorActor, Request{ID: item.ID, Recipient: "operator"}, "say", NoticeOf(NoticeSession,
			fmt.Sprintf("The session of %s keeps its conversation.", k.Name), "Why: it did not say that it had saved, so nothing was cleared.",
			"engine initiative session restart "+item.ID), s.now())
		return nil
	})
}

// restartSession has the open session k of item save, and go on in a new
// conversation. A round that is starting does so by itself.
func (s Service) restartSession(tx *Tx, a Actor, item Item, k KeptSession) error {
	switch r := tx.OpenRound(item.ID); {
	case !k.Open || k.Halted || !active(tx, item) || k.OpenedAt.IsZero():
		return problem(409, "%s has no open conversation to restart: engine initiative session open %s starts a new one", item.ID, item.ID)
	case k.Restart != nil:
		return problem(409, "%s is about to start a new conversation already", item.ID)
	case r != nil && r.Step != RoundBegun:
		return problem(409, "round %d of %s is due, and starts in a new conversation by itself", r.Number, item.ID)
	}
	k.Restart = &Round{Initiative: item.ID, Kind: RoundOfRestart, Asked: true, Due: s.now(), Brief: briefVersion(tx, item)}
	tx.PutKeptSession(k)
	tx.AppendUpdate(a, Request{ID: item.ID}, "session", item.Attempt+": to go on in a new conversation, once it has saved", s.now())
	return nil
}

// RoundsWithoutSession are the open initiatives with a round to prepare and no
// session kept open to do it, but where the operator closed it since, or engine
// gave it up after its conversations kept ending.
func (t *Tx) RoundsWithoutSession() []string {
	var out []string
	for _, r := range fetchAll[Round](t, "SELECT data FROM initiative_rounds r WHERE number=(SELECT max(number) FROM initiative_rounds WHERE initiative=r.initiative)"+
		" AND json_extract(data,'$.called_off') IS NULL AND json_extract(data,'$.ready') IS NULL ORDER BY initiative") {
		if k, _ := t.KeptSession(r.Initiative); k.Open || k.Halted || r.Closed {
			continue
		}
		if in := t.item(r.Initiative); in.Deleted == nil && in.State == InitiativeOpen {
			out = append(out, r.Initiative)
		}
	}
	return out
}

// OpenForRound keeps a session of initiative open for its round, which has
// none (RoundsWithoutSession): a new conversation, that starts from the brief.
func (s Service) OpenForRound(initiative string) error {
	return s.write(func(tx *Tx) error {
		if !slices.Contains(tx.RoundsWithoutSession(), initiative) {
			return nil
		}
		k, _ := tx.KeptSession(initiative)
		k.Initiative = initiative
		keepOpen(tx, tx.item(initiative), k, tx.round(initiative).Number)
		return nil
	})
}

// closeUnopened closes the session that engine was to open for r, which is
// called off, unless its window is there already.
func (s Service) closeUnopened(tx *Tx, r Round) {
	if k, _ := tx.KeptSession(r.Initiative); k.Open && k.ForRound == r.Number && k.OpenedAt.IsZero() {
		s.closeKept(tx, coordinatorActor, k, "closed: its round is called off")
	}
}
