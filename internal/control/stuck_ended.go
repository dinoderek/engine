package control

import (
	"fmt"
	"slices"
)

// followCauses is found, plan's causes as a pass found them, with what recovery
// that gave up on one still goes by until its incident closes, which is later
// in the pass: the cause that no longer stands (Cause.Ended), and that a wait
// outlasted its repair (Cause.Repaired).
func followCauses(tx *Tx, plan string, found []Cause) []Cause {
	out := slices.Clone(found)
	for _, had := range tx.Causes(plan) {
		same := func(c Cause) bool {
			return c.Item == had.Item && c.Reason == had.Reason && c.Attempt == had.Attempt && (c.Key == had.Key || c.Reason == StuckWaiting)
		}
		i := slices.IndexFunc(out, same)
		switch {
		case i >= 0:
			out[i].Repaired = len(out[i].Ways) == 0 && had.Reason == StuckWaiting && (had.Repaired || len(had.Ways) > 0)
		case tx.gaveUpOn(had):
			had.Ended = true
			out = append(out, had)
		}
	}
	return out
}

// gaveUpOn reports whether an open incident that recovery gave up on is about
// what c says.
func (t *Tx) gaveUpOn(c Cause) bool {
	return slices.ContainsFunc(t.OpenIncidents(), func(inc Incident) bool {
		return inc.Target == c.Item && !inc.Escalated.IsZero() && (c.Reason == StuckWaiting && inc.stalled() || c.Reason == StuckBlocked && len(c.Ways) > 0 && inc.refusedStart())
	})
}

// stalled reports whether inc is about a session's wait.
func (inc Incident) stalled() bool { return inc.Class == classSession && inc.Cause == causeStalled }

// follow has recovery that gave up on an item go by what it gave up on, as the
// last pass found it. A session's wait names its repair, or says what it waits
// for once it was repaired and still waits: the incident tells the first
// reason. What no longer stands leaves the incident nothing to tell.
func (r *stuckRead) follow() {
	for _, key := range r.order {
		s := r.found[key]
		if s == nil || s.Reason != StuckRecovery {
			continue
		}
		wait := r.found[s.Item+"/"+StuckWaiting]
		if wait != nil && r.queued(*wait) {
			wait = nil
		}
		for i := range s.causes {
			switch c := &s.causes[i]; {
			case c.start == startGivenUp:
				c.over = c.over || r.ended[s.Item+"/"+StuckBlocked]
			case c.wait == "":
			case wait == nil:
				c.over = c.over || r.ended[s.Item+"/"+StuckWaiting]
			case sharedBy(wait.causes) != "":
				c.ways, c.shared, c.next = wait.causes[0].ways, wait.causes[0].shared, wait.causes[0].next
			case wait.causes[0].repaired:
				c.text, c.next = sentence(fmt.Sprintf("%s Recovery gave up on it (%s)", wait.causes[0].text, c.wait)), wait.causes[0].next
				c.repaired = true
			}
		}
	}
}
