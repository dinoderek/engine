package control

import (
	"fmt"
	"slices"
	"time"
)

// The placement rules that pick a dispatch's harness, which its dispatch
// update names: the card's pinned harness, the operator's move, the
// harness ratio, or the default harness.
const (
	RuleCard    = "card"
	RuleMove    = "move"
	RuleRatio   = "ratio"
	RuleDefault = "default"
)

// DispatchRules are the placement rules a claim may name.
var DispatchRules = []string{RuleCard, RuleMove, RuleRatio, RuleDefault}

// ruleField refuses a placement rule on any operation but a claim, and an
// unknown one.
func ruleField(r Request) error {
	switch {
	case r.Rule == "":
		return nil
	case r.Op != "claim":
		return problem(400, "only claim takes a placement rule")
	case !slices.Contains(DispatchRules, r.Rule):
		return problem(400, "unknown placement rule %q", r.Rule)
	}
	return nil
}

// RefusedHold is how long placement avoids a host and harness after the
// host's own setup refused to launch it (EndRefused). The refusal may have a
// cause the host's status cannot see, so the pair is not tried again sooner;
// after it, the pair is placed again once status shows it launchable.
const RefusedHold = 10 * time.Minute

// Refusal is a host's refusal of a dispatching attempt's launch, which the
// host made no change for.
type Refusal struct {
	Attempt string
	// Version is the attempt's item's version when the launch was checked
	// (CheckDispatch): a refusal recorded against any other changes nothing.
	Version int
	// Reason and Cause are the host's: Cause is hostops.CauseConfig or
	// hostops.CauseTransient.
	Reason, Cause string
	// End is set when the host's own setup refused it: a task's attempt
	// then ends EndRefused. A planner's is retried, as a transient one is.
	End bool
	// Recovered is set while recovery handles the attempt's refusals: the
	// 30-minute notice waits until it no longer does.
	Recovered bool
}

// Refused records the first refusal's time, the count, and the latest reason
// and cause. In the same transaction it clears Launching and, after 30
// minutes of repeated refusals on the attempt, posts one notice, unless
// recovery handles them (Refusal.Recovered). A task
// whose refusal ends its dispatch goes back to placement, avoiding the pair
// for RefusedHold. That refusal tells the operator unless an earlier attempt
// ended refused on the same pair for the same reason. A stale attempt or
// item version is a 409 that writes nothing.
func (s Service) Refused(r Refusal) (Attempt, error) {
	var out Attempt
	err := s.write(func(tx *Tx) error {
		at, ok := tx.Attempt(r.Attempt)
		if !ok {
			return problem(404, "unknown execution")
		}
		item := tx.item(at.Item)
		if item.Attempt != at.ID || at.State != "dispatching" {
			return problem(409, "dispatch is no longer current")
		}
		if item.Version != r.Version {
			return problem(409, "version is %d", item.Version)
		}
		now := s.now()
		if at.Refusals == 0 {
			at.RefusedSince = now
		}
		at.Refusals++
		at.Refusal, at.RefusalCause, at.Launching = r.Reason, r.Cause, false
		if r.End && item.Kind == "task" {
			endRefused(tx, item, &at, now)
		} else if !at.RefusalNoticed && !r.Recovered && now.Sub(at.RefusedSince) >= RefusedWaitLimit {
			at.RefusalNoticed = true
			note := NoticeOf(NoticeStuck, fmt.Sprintf("Host %s has refused to start this execution for 30 minutes and the coordinator will keep retrying.", at.Host), at.Refusal, "")
			tx.AppendMessage(Actor{Name: "coordinator", Role: "coordinator"}, Request{ID: item.ID, Recipient: "operator"}, "say", note, now)
		}
		tx.PutAttempt(at)
		out = at
		return nil
	})
	return out, err
}

func endRefused(tx *Tx, item Item, at *Attempt, now time.Time) {
	at.State, at.Ended, at.Reason = "ended", now, EndRefused
	item.Version++
	if item.State == "running" {
		item.State = "todo"
	}
	tx.PutItem(item)
	told := Request{ID: item.ID}
	if !refusedBefore(tx, *at) {
		told.Recipient = "operator"
	}
	tx.AppendUpdate(Actor{Name: "coordinator", Role: "coordinator"}, told, "say", EndRefused+": "+refusedText(*at), now)
}

// WaitForReplay records a keyed dispatch's wait without changing its
// launch markers. A possible launch must stay reserved until resolved.
// unread is a wait only for its host to be read: one that stood before the
// host went unread goes on as it was.
func (s Service) WaitForReplay(id, reason string, unread bool) error {
	return s.write(func(tx *Tx) error {
		at, ok := tx.Attempt(id)
		if !ok || at.State != "dispatching" || at.APIKeyName == "" || at.ReplayWait == reason && at.ReplayUnread.IsZero() != unread {
			return nil
		}
		switch {
		case !unread:
			at.ReplayUnread = time.Time{}
		case at.ReplayWait == "":
			at.ReplayUnread = s.now()
		}
		at.ReplayWait = reason
		tx.PutAttempt(at)
		return nil
	})
}

// refusedBefore reports whether an earlier attempt of at's item ended
// refused on at's host and harness for at's reason: the operator was told.
func refusedBefore(tx *Tx, at Attempt) bool {
	return slices.ContainsFunc(tx.AttemptsFor(at.Item), func(o Attempt) bool {
		return o.ID != at.ID && o.Reason == EndRefused && o.Ending == "" && o.Host == at.Host && o.Harness == at.Harness && o.Refusal == at.Refusal
	})
}

// refusedText says that at's host cannot launch its harness, and that the
// task goes elsewhere.
func refusedText(at Attempt) string {
	return fmt.Sprintf("%s cannot launch %s: %s. Ended the dispatch; the task goes to the next eligible host and harness.", at.Host, at.Harness, at.Refusal)
}

// dispatchText is a dispatch update's body: the attempt first, then where it
// launches and, when known, the rule that picked its harness.
func dispatchText(at Attempt, rule string) string {
	text := fmt.Sprintf("%s on %s, %s", at.ID, at.Host, at.Harness)
	if at.APIKeyName != "" {
		text += fmt.Sprintf(" with api key %q", at.APIKeyName)
	}
	if rule != "" {
		text += " (" + rule + ")"
	}
	return text
}
