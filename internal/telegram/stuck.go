package telegram

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// realert is how long after an alert cleared the same item may alert again
// for the same reason: an item that flaps rings once.
const realert = 30 * time.Minute

// stuckAlerts sends one audible message when an item becomes stuck and edits
// it when it clears, or when what it says of the item changes. An entry an
// open question covers sends none: the question's own message tells it. Once
// the operator chose to wait, it comes without a sound. A send that failed is
// tried again by the next pass, for as long as the entry stands.
func (l *Loop) stuckAlerts(ctx context.Context, now time.Time) error {
	var stuck []control.Stuck
	sent := map[string]control.StuckAlert{}
	err := l.Service.Store.Read(ctx, func(tx *control.Tx) error {
		stuck = control.StuckItems(tx, now)
		for _, a := range tx.StuckAlerts() {
			sent[a.ID] = a
		}
		return nil
	})
	if err != nil {
		return err
	}
	stands := map[string]bool{}
	for _, s := range stuck {
		stands[s.ID] = true
	}
	var failures []error
	for id, a := range sent {
		if a, err = l.clearAlert(ctx, a, stands[id], now); err != nil {
			failures = append(failures, err)
		}
		sent[id] = a
	}
	for _, s := range stuck {
		a, told := sent[s.ID]
		text := stuckMessage(s, l.Dashboard)
		if told && a.Cleared.IsZero() && a.Text != text {
			if err := l.reword(ctx, a, text); err != nil {
				failures = append(failures, err)
			}
			continue
		}
		if s.Question != 0 || told && (!a.Settled || now.Sub(a.Cleared) < realert) {
			continue
		}
		message, err := l.send(ctx, text, keyboard{Rows: [][]button{}}, s.Answered)
		if err == nil {
			err = l.saveAlert(ctx, control.StuckAlert{ID: s.ID, Message: message, Text: text})
		}
		if err != nil {
			return errors.Join(append(failures, err)...)
		}
	}
	return errors.Join(failures...)
}

// reword edits a's message to text, without a sound, until an edit succeeds
// or Telegram refuses it for good.
func (l *Loop) reword(ctx context.Context, a control.StuckAlert, text string) error {
	if err := l.editOrLose(ctx, a.Message, text); err != nil {
		return err
	}
	a.Text = text
	return l.saveAlert(ctx, a)
}

// editOrLose is edit, taking a message Telegram will never edit as edited.
func (l *Loop) editOrLose(ctx context.Context, message int64, text string) error {
	err := l.edit(ctx, message, text)
	var refused *apiError
	if err != nil && (!errors.As(err, &refused) || refused.Code != 400) {
		return err
	}
	l.log(err)
	return nil
}

// clearAlert marks a's entry cleared once it no longer stands and edits its
// message to say so, until an edit succeeds or Telegram refuses it for good,
// as for a message the operator deleted. An alert too old to hold back
// another is forgotten.
func (l *Loop) clearAlert(ctx context.Context, a control.StuckAlert, stands bool, now time.Time) (control.StuckAlert, error) {
	switch {
	case a.Settled && !stands && now.Sub(a.Cleared) >= realert:
		return a, l.Service.Store.Write(ctx, func(tx *control.Tx) error {
			tx.DropStuckAlert(a.ID)
			return nil
		})
	case a.Settled || stands && a.Cleared.IsZero():
		return a, nil
	case a.Cleared.IsZero():
		a.Cleared = now
		if err := l.saveAlert(ctx, a); err != nil {
			return a, err
		}
	}
	if err := l.editOrLose(ctx, a.Message, answered(a.Text, "No longer stuck")); err != nil {
		return a, err
	}
	a.Settled = true
	return a, l.saveAlert(ctx, a)
}

func (l *Loop) saveAlert(ctx context.Context, a control.StuckAlert) error {
	return l.Service.Store.Write(ctx, func(tx *control.Tx) error {
		tx.SaveStuckAlert(a)
		return nil
	})
}

// stuckMessage is a stuck item's alert: what is stuck and why, and the
// command to run.
func stuckMessage(s control.Stuck, dashboard string) string {
	h := head{label: "Stuck: " + s.Reason, who: cmp.Or(s.Name, s.Item), title: s.Title}
	body := append([]section{h.section(iconAttention)}, parts(control.Parts{Lead: s.Text, Next: s.Next}, "")...)
	return whole(body, control.Update{Item: s.Item}, dashboard, MessageLimit, true)
}
