package control

import (
	"cmp"
	"context"
	"slices"
	"time"
)

// Alert is one problem that only the operator ends: the stuck entries that
// one cause is proven to explain.
type Alert struct {
	// ID is the entry's, or the shared cause's, and the same for as long as
	// the problem lasts.
	ID string
	// Entries are those the cause itself holds, each telling only that cause:
	// first those the operator does not know of (Covered), longest first. Held
	// are those that only wait on one of them.
	Entries, Held []Stuck
}

// Alerts groups stuck, as StuckItems gives it, by cause. Entries are one alert
// only where the records prove it: all that holds each is the same shared
// cause, or one waits on nothing but what others hold up. A cause of the whole
// fleet is an alert apart from what else holds the item. An open question tells
// its own, so a StuckQuestion entry is in none, nor is one that only recovery
// that gave up on what no longer stands makes.
func Alerts(stuck []Stuck) []Alert {
	var out []Alert
	at := map[string]int{}
	add := func(id string, s Stuck) {
		i, ok := at[id]
		if !ok {
			i, out = len(out), append(out, Alert{ID: id})
			at[id] = i
		}
		out[i].Entries = append(out[i].Entries, s)
	}
	var waiting []Stuck
	for _, s := range stuck {
		fleet, s, left := s.split()
		for _, f := range fleet {
			add("cause/"+f.causes[0].shared, f)
		}
		shared := sharedBy(s.causes)
		switch {
		case s.Reason == StuckQuestion || !left:
		case len(s.causes) == 1 && len(s.causes[0].on) > 0:
			waiting = append(waiting, s)
		case shared != "":
			s.Next = cmp.Or(lastWord(s.causes)[0].next, s.Next) // what ends it for all
			add("cause/"+shared, s)
		default:
			add(s.ID, s)
		}
	}
	roots := len(out)
	for _, s := range waiting {
		if on, all := stoppers(out[:roots], s.causes[0].on); all {
			for _, i := range on {
				out[i].Held = append(out[i].Held, s)
			}
			continue
		}
		add(s.ID, s)
	}
	for _, a := range out {
		slices.SortStableFunc(a.Entries, func(a, b Stuck) int { return covers(a) - covers(b) })
	}
	return out
}

// split is s for each of its causes of the whole fleet, which no question about
// the item covers, and s for the rest that still stands, if any is left.
func (s Stuck) split() (fleet []Stuck, rest Stuck, left bool) {
	own := slices.DeleteFunc(slices.Clone(s.causes), func(c stuckCause) bool { return c.fleet || c.over })
	for _, c := range s.causes {
		if !c.fleet {
			continue
		}
		f := s.only(c)
		f.Question, f.Answered, f.waited = 0, false, false
		if len(own) > 0 {
			f.ID += "/" + c.shared // it does not stand for s
		}
		fleet = append(fleet, f)
	}
	switch {
	case len(own) == 0:
		return fleet, s, len(s.causes) == 0
	case len(own) < len(s.causes) || slices.ContainsFunc(own, func(c stuckCause) bool { return c.retold }):
		return fleet, s.only(own...), true
	}
	return nil, s, true
}

// only is s for causes alone, some of its own.
func (s Stuck) only(causes ...stuckCause) Stuck {
	s.causes = nil
	for _, c := range causes {
		s.join(c)
	}
	if n := len(causes); s.Reason == StuckRecovery && n > 1 {
		s.Next = cmp.Or(causes[1].next, s.Next) // as fold has it
	}
	return s
}

// lastWord is causes, with only the last word on why the item does not start.
func lastWord(causes []stuckCause) []stuckCause {
	last := 0
	for _, c := range causes {
		last = max(last, c.start)
	}
	return slices.DeleteFunc(slices.Clone(causes), func(c stuckCause) bool { return c.start > 0 && c.start < last })
}

// sharedBy is the one cause that all of causes name, or empty.
func sharedBy(causes []stuckCause) string {
	causes = lastWord(causes)
	if len(causes) == 0 || slices.ContainsFunc(causes, func(c stuckCause) bool { return c.shared != causes[0].shared }) {
		return ""
	}
	return causes[0].shared
}

// onlyScheduler reports whether s is stuck only because the scheduler fails.
func (s Stuck) onlyScheduler() bool { return sharedBy(s.causes) == schedulerScope }

// Covered reports whether the operator was asked about all that holds s, or
// answered: such a question is about one host × harness's refusal to start it
// and nothing else.
func (s Stuck) Covered() bool {
	return (s.Question != 0 || s.Answered || s.waited) && !slices.ContainsFunc(lastWord(s.causes), func(c stuckCause) bool {
		return c.start == 0 || len(c.ways) > 0 && !slices.Contains(c.ways, s.asked)
	})
}

// Over reports whether s is only that recovery gave up on what no longer
// stands: its incident closes with the pass, and nothing is left to do.
func (s Stuck) Over() bool {
	return len(s.causes) > 0 && !slices.ContainsFunc(s.causes, func(c stuckCause) bool { return !c.over })
}

func covers(s Stuck) int {
	if s.Covered() {
		return 1
	}
	return 0
}

// stoppers are the alerts that tell why each of items goes no further, and
// whether every one of them has one.
func stoppers(alerts []Alert, items []string) (on []int, all bool) {
	for _, item := range items {
		i := slices.IndexFunc(alerts, func(a Alert) bool {
			return slices.ContainsFunc(a.Entries, func(s Stuck) bool {
				return s.Item == item && slices.Contains([]string{StuckFailed, StuckRecovery, StuckBlocked}, s.Reason)
			})
		})
		if i < 0 {
			return nil, false
		}
		if !slices.Contains(on, i) {
			on = append(on, i)
		}
	}
	return on, true
}

// Owed reports whether a holds an entry that the operator does not know of.
func (a Alert) Owed() bool {
	return slices.ContainsFunc(a.Entries, func(s Stuck) bool { return !s.Covered() })
}

// IDs are the entries a tells itself.
func (a Alert) IDs() []string {
	var out []string
	for _, s := range a.Entries {
		out = append(out, s.ID)
	}
	return out
}

// schedulerScope holds the cause of every coordinated plan while each pass of
// the coordinator fails.
const schedulerScope = "scheduler"

// PassFailed records that a coordinator pass failed for why: every plan it
// coordinates is stuck once passes have failed for SchedulerFailLimit. With gap
// none ran for a while before this one, as when the server was down: the time
// starts again, unless the plans are stuck by then.
func (s Service) PassFailed(why error, gap bool) error {
	return s.write(func(tx *Tx) error {
		now := s.now()
		since := now
		if had := tx.Causes(schedulerScope); len(had) > 0 && (!gap || had[0].Seen.Sub(had[0].Since) >= SchedulerFailLimit) {
			since = had[0].Since
		}
		var causes []Cause
		for _, plan := range tx.CoordinatedItems() {
			causes = append(causes, Cause{Item: plan.ID, Reason: StuckBlocked, Key: schedulerScope, Shared: schedulerScope, After: SchedulerFailLimit, Since: since, Seen: now,
				Text: sentence("Every pass of engine's scheduler fails, so work may not start, resume or merge: " + Summary(why.Error())), Next: "engine server status"})
		}
		tx.putCauses(schedulerScope, causes, now)
		return nil
	})
}

// PassSucceeded ends what PassFailed recorded, if anything.
func (s Service) PassSucceeded() error {
	failed := false
	if err := s.Store.Read(context.Background(), func(tx *Tx) error {
		failed = len(tx.Causes(schedulerScope)) > 0
		return nil
	}); err != nil || !failed {
		return err
	}
	return s.write(func(tx *Tx) error { tx.putCauses(schedulerScope, nil, time.Time{}); return nil })
}
