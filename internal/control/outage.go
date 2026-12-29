package control

import (
	"context"
	"time"
)

// StartPass saves now as the start of a coordinator pass and returns the
// time the coordinator was last known to run, zero when there was none. When
// that is more than gap before now, the server was unavailable between them: the
// same transaction stores the outage and clears the wait and idle starts of every attempt not yet
// ended, so their stalls count from now, and the start of each host's
// unreachable stretch not yet asked about, and leaves the time between them out
// of the handoffs of finalisation turns.
func (s *Store) StartPass(now time.Time, gap time.Duration) (prev time.Time, outage bool, err error) {
	err = s.Write(context.Background(), func(tx *Tx) error {
		prev = tx.PassAt()
		outage = !prev.IsZero() && now.Sub(prev) > gap
		tx.SetPassAt(now)
		if !outage {
			return nil
		}
		tx.putOutage(prev, now)
		for _, at := range tx.UnendedAttempts() {
			cleared := at
			cleared.WaitingSince, cleared.IdleSince = time.Time{}, time.Time{}
			// An idle spell is known to have lasted until the last pass
			// that saw it.
			RecordEndedSpells(tx, at, cleared, prev)
			tx.PutAttempt(cleared)
		}
		for _, repo := range tx.ItemsByKindUnder("repo", "") {
			if repo.Final != nil {
				skipHandoffs(tx, repo, now.Sub(prev))
			}
		}
		// Nobody read the hosts meanwhile: an unreachable stretch not yet
		// asked about starts again at its next failed read.
		for name, rec := range tx.HostRecords() {
			if !rec.UnreachableSince.IsZero() && rec.Question == 0 {
				rec.UnreachableSince = time.Time{}
				tx.PutHost(name, rec)
			}
		}
		return nil
	})
	return prev, outage, err
}

// EndPass saves now as the end of a coordinator pass, so a pass that ran
// long, its host calls slow, does not leave a gap behind it.
func (s *Store) EndPass(now time.Time) error {
	return s.Write(context.Background(), func(tx *Tx) error {
		if now.After(tx.PassAt()) {
			tx.SetPassAt(now)
		}
		return nil
	})
}
