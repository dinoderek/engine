package control

import (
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
	// Entries are those the cause itself holds, longest first, and Held those
	// that only wait on one of them.
	Entries, Held []Stuck
}

// Alerts groups stuck, as StuckItems gives it, by cause. Entries are one alert
// only where the records prove it: they name the same Shared cause, or one
// waits on nothing but what others hold up. An open question tells its own, so
// a StuckQuestion entry is in none.
func Alerts(stuck []Stuck) []Alert {
	var out []Alert
	at := map[string]int{}
	var waiting []Stuck
	for _, s := range stuck {
		switch {
		case s.Reason == StuckQuestion:
			continue
		case len(s.On) > 0:
			waiting = append(waiting, s)
			continue
		}
		id := s.ID
		if s.Shared != "" {
			id = "cause/" + s.Shared
		}
		i, ok := at[id]
		if !ok {
			i, out = len(out), append(out, Alert{ID: id})
			at[id] = i
		}
		out[i].Entries = append(out[i].Entries, s)
	}
	roots := len(out)
	for _, s := range waiting {
		if on, all := stoppers(out[:roots], s.On); all {
			for _, i := range on {
				out[i].Held = append(out[i].Held, s)
			}
			continue
		}
		out = append(out, Alert{ID: s.ID, Entries: []Stuck{s}})
	}
	return out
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

// Question is the open question that covers a's cause, or 0.
func (a Alert) Question() int {
	for _, s := range a.Entries {
		if s.Question != 0 {
			return s.Question
		}
	}
	return 0
}

// Answered reports whether the operator chose to wait on a's cause.
func (a Alert) Answered() bool {
	return slices.ContainsFunc(a.Entries, func(s Stuck) bool { return s.Answered })
}

// IDs are the entries a tells itself, with those they took in.
func (a Alert) IDs() []string {
	var out []string
	for _, s := range a.Entries {
		out = append(append(out, s.ID), s.Folded...)
	}
	return out
}

// schedulerScope holds the cause of every coordinated plan while each pass of
// the coordinator fails.
const schedulerScope = "scheduler"

// PassFailed records that a coordinator pass failed for why: every plan it
// coordinates is stuck once passes have failed for SchedulerFailLimit.
func (s Service) PassFailed(why error) error {
	return s.write(func(tx *Tx) error {
		now := s.now()
		since := now
		if had := tx.Causes(schedulerScope); len(had) > 0 {
			since = had[0].Since
		}
		var causes []Cause
		for _, plan := range tx.CoordinatedItems() {
			causes = append(causes, Cause{Item: plan.ID, Reason: StuckBlocked, Key: schedulerScope, Shared: schedulerScope, After: SchedulerFailLimit, Since: since,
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
