package controlrun

import (
	"fmt"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
)

// wakeMessages points each idle session at the updates it has not been
// woken for: one waiting for input, or one only a background job keeps
// busy. A session busy in a turn, limited, or at a hard stop is left alone,
// but for one whose operator typed an answer in its pane that cannot count.
func (c *Coordinator) wakeMessages(tx *control.Tx, v reconcile.View, cfg *hosts.Config) error {
	if c.Wake == nil {
		return nil
	}
	for _, t := range v.Sessions() {
		if !t.Listening() || v.Fleet.Parked[t.Current.ID] {
			continue
		}
		at := t.Current
		if !canSend(tx, v, t) {
			continue
		}
		if t.AtHardStop() && !paneRefused(tx, t.Item, at) {
			continue
		}
		last := pendingMessage(tx, t.Item, at)
		if last == 0 {
			continue
		}
		text := fmt.Sprintf("Read the new task updates: engine updates %s --after %d", t.ID, at.Seen)
		if t.Kind == "task" {
			text = fmt.Sprintf("Read the new task and plan updates: engine updates %s --after %d; engine updates %s --after %d",
				t.ID, at.Seen, t.Plan, at.Seen)
		}
		if turn, ok := tx.PendingTurn(t.Item, at); ok {
			// One turn that cannot be delivered keeps no other session waiting.
			if err := c.handOver(v, t, cfg, wake{text: text, last: last}, turn); err != nil {
				c.log("finalisation turn of %s: %v", t.ID, err)
			}
			continue
		}
		if err := c.sendMessage(cfg, t, text); err != nil {
			c.log("wake of %s: %v", t.ID, err) // nor does one that cannot be woken
			continue
		}
		if err := c.recordWake(v, t, last); err != nil {
			return err
		}
	}
	return nil
}

// paneRefused reports whether the session has not yet been told that text
// typed in its pane answered nothing.
func paneRefused(tx *control.Tx, item control.Item, at control.Attempt) bool {
	u, ok := tx.LatestUpdate(item.ID, control.KindPaneRefused)
	return ok && u.ID > at.Seen
}

// pendingMessage is the newest update a session has not been woken for: a
// message on its own item, or a message or resolution on its task's plan
// that is addressed to the plan's sessions rather than the operator, or an
// edit of either card since the session was dispatched. A session's
// own updates, a resolution it recorded from its operator's words, and the
// coordinator's notices never wake it.
func pendingMessage(tx *control.Tx, item control.Item, at control.Attempt) int {
	_, last := pendingRange(tx, item, at)
	return last
}

func pendingRange(tx *control.Tx, item control.Item, at control.Attempt) (int, int) {
	return tx.PendingRange(item, at)
}

// typed logs text in the typed-text log of at's run, on its host, before it
// is typed into the session: unlogged, the run's prompt hook would take it
// for the operator's pane input. A text that cannot be logged is not typed.
func (c *Coordinator) typed(cfg *hosts.Config, at control.Attempt, text string) error {
	if err := remote.Typed(c.Client(cfg.Hosts[at.Host]), at.RunID, text); err != nil {
		return fmt.Errorf("log the text typed into %s's session on %s: %w", at.Item, at.Host, err)
	}
	return nil
}

// recordWake starts deferred clocks in the same transaction that marks
// delivery: a refresh's, and an offered finalisation turn's.
func (c *Coordinator) recordWake(v reconcile.View, t reconcile.Item, last int) error {
	return write(c.Service.Store, func(tx *control.Tx) error {
		current, _ := tx.Attempt(t.Current.ID)
		if current.Seen < last {
			if _, reserved := v.Fleet.Parked[t.Current.ID]; reserved && t.State == "done" && current.CleanupWake.IsZero() {
				current.CleanupWake = v.Now
			}
			if current.DeferredRefresh != 0 {
				if e, ok := tx.QueueEntry(t.ID); ok && e.Phase == control.QueueRefresh && e.Request == current.DeferredRefresh {
					e.TurnAt = c.now()
					tx.PutQueueEntry(e)
				}
				current.DeferredRefresh = 0
			}
			tx.ResumeCapacity(&current, last, c.now())
			current.Seen, current.Woke, current.Parked, current.Unsure = last, c.now(), false, false
			if h, ok := tx.PendingTurn(t.Item, current); ok && h.Handoff.Offer <= last {
				if _, handed := tx.HandTurn(t.ID, current.ID, c.now()); handed {
					current.Wait, current.WaitingSince = control.EngineWait{}, c.now()
				}
			}
			tx.PutAttempt(current)
		}
		return nil
	})
}

// For a yield or recall, a background job is never an idle prompt.
func canSend(tx *control.Tx, v reconcile.View, t reconcile.Item) bool {
	at := t.Current
	_, observed := v.Fleet.Parked[at.ID]
	if at.Loan.Resume > at.Seen || tx.RecallingLoan(at) {
		return observed && !t.Session.SignedOut && !subscriptionLimited(&v.Fleet, at)
	}
	if at.Loan.Recall {
		return !t.Session.Background && !t.Session.AtDialog() && !t.Session.SignedOut
	}
	return true
}

// Remember uncertain delivery across a restart, so a retry checks prompt
// input before typing. A checkpoint may arrive after the pass's read.
func (c *Coordinator) sendMessage(cfg *hosts.Config, t reconcile.Item, text string) error {
	at := t.Current
	if at.Loan.From != "" || at.CI.Request != 0 {
		err := write(c.Service.Store, func(tx *control.Tx) error {
			current, _ := tx.Attempt(at.ID)
			if current.State != "running" || current.Loan != at.Loan || current.CI != at.CI || current.Parked {
				return fmt.Errorf("session changed during capacity handoff")
			}
			current.Unsure = true
			tx.PutAttempt(current)
			return tx.Err()
		})
		if err != nil {
			return err
		}
	}
	_, err := c.send(cfg, t, text, at.Unsure)
	return err
}
