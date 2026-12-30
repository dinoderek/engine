package telegram

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// realert is how long after an alert cleared the same one may ring again: a
// problem that flaps rings once.
const realert = 30 * time.Minute

// heldNames is the most items an alert names of those its cause holds up.
const heldNames = 10

// alarm is an alert's message as it reads now.
type alarm struct {
	id, text string
	// covers are the entries it tells, when it groups them by cause, and own
	// those that the cause itself holds.
	covers, own []string
	// owed is whether it goes out when nothing told of it yet, and silent
	// whether that is without a sound.
	owed, silent bool
}

// alarms are the messages that stand for what is stuck, in both forms, by
// alert ID: one for each entry, and one for each cause (control.Alerts).
type alarms struct{ entries, causes map[string]alarm }

// readAlarms draws every message for stuck, and those routine owes, in order:
// one for each entry with every message on, and one for each cause without.
func readAlarms(stuck []control.Stuck, routine bool, dashboard string) (alarms, []alarm) {
	all := alarms{entries: map[string]alarm{}, causes: map[string]alarm{}}
	var entries, causes []alarm
	for _, s := range stuck {
		a := alarm{id: s.ID, text: stuckMessage(s, dashboard), owed: s.Question == 0 && !s.Over(), silent: s.Answered}
		all.entries[s.ID], entries = a, append(entries, a)
	}
	for _, c := range control.Alerts(stuck) {
		a := alarm{id: c.ID, text: alertMessage(c, dashboard), covers: c.IDs(), own: c.IDs(), owed: c.Owed()}
		for _, s := range c.Held {
			a.covers = append(a.covers, s.ID)
		}
		all.causes[c.ID], causes = a, append(causes, a)
	}
	if routine {
		return all, entries
	}
	return all, causes
}

// standing is what a's message should read now, and whether it still stands.
// A message that groups by cause goes on doing so when the setting changes.
func (all alarms) standing(a control.StuckAlert, routine bool) (alarm, bool) {
	entry, isEntry := all.entries[a.ID]
	cause, isCause := all.causes[a.ID]
	if isCause && (!isEntry || !routine || len(a.Covers) > 0) {
		return cause, true
	}
	return entry, isEntry
}

// stuckAlerts tells the operator of what is stuck, each with a sound once, and
// edits the message when what it says changes and when it clears. With routine
// each entry has a message, else each cause that the records prove. What an
// open question covers sends none: the question's own message tells it. What
// the operator chose to wait on comes without a sound, or not at all without
// routine. A send that failed is tried again by the next pass, for as long as
// the entry stands.
func (l *Loop) stuckAlerts(ctx context.Context, now time.Time, routine bool) error {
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
	failures := []error{l.readOffers(ctx, now)}
	all, due := readAlarms(stuck, routine, l.Dashboard)
	if !routine {
		if err := l.takeOver(ctx, sent, due); err != nil {
			return errors.Join(append(failures, err)...)
		}
	}
	told := map[string]bool{}
	for id, a := range sent {
		is, stands := all.standing(a, routine)
		a, err := l.keepAlert(ctx, a, is, stands, now)
		failures = append(failures, err)
		sent[id] = a
		for _, covered := range is.covers {
			told[covered] = told[covered] || stands && a.Cleared.IsZero()
		}
	}
	for _, d := range due {
		a, known := sent[d.id]
		if !d.owed || routine && told[d.id] || known && (a.Cleared.IsZero() || !a.Settled || now.Sub(a.Cleared) < realert) {
			continue
		}
		start := l.offers.alerts[d.id]
		message, err := l.send(ctx, d.text, withStart(noKeys, start), d.silent)
		if err == nil {
			err = l.saveAlert(ctx, control.StuckAlert{ID: d.id, Message: message, Text: d.text, Covers: d.covers}, start)
		}
		if err != nil {
			return errors.Join(append(failures, err)...)
		}
	}
	return errors.Join(failures...)
}

// keepAlert edits a's message to read as is does while it stands, and to say so
// once it does not.
func (l *Loop) keepAlert(ctx context.Context, a control.StuckAlert, is alarm, stands bool, now time.Time) (control.StuckAlert, error) {
	a, err := l.clearAlert(ctx, a, stands, now)
	if !stands || !a.Cleared.IsZero() {
		return a, err
	}
	return a, errors.Join(err, l.reword(ctx, a, is))
}

// takeOver has an alert that no message tells yet take the standing message of
// one of its entries, sent before the cause was known to be shared or while
// every entry had its own: what has rung does not ring again.
func (l *Loop) takeOver(ctx context.Context, sent map[string]control.StuckAlert, due []alarm) error {
	causes := map[string]bool{}
	for _, d := range due {
		causes[d.id] = true
	}
	for _, d := range due {
		if a, known := sent[d.id]; known && (a.Cleared.IsZero() || !a.Settled) {
			continue
		}
		for _, id := range d.own {
			a, known := sent[id]
			if !known || causes[id] || !a.Cleared.IsZero() {
				continue
			}
			a.ID, a.Covers = d.id, d.covers
			if err := l.Service.Store.Write(ctx, func(tx *control.Tx) error {
				tx.DropStuckAlert(id)
				tx.SaveStuckAlert(a)
				return nil
			}); err != nil {
				return err
			}
			delete(sent, id)
			sent[d.id] = a
			break
		}
	}
	return nil
}

// reword edits a's message to read as is does, and to offer the help there is
// for it, without a sound, until an edit succeeds or Telegram refuses it for good.
func (l *Loop) reword(ctx context.Context, a control.StuckAlert, is alarm) error {
	start := l.offers.alerts[is.id]
	same := a.Text == is.text && l.offers.shown[a.Message] == start
	if same && slices.Equal(a.Covers, is.covers) {
		return nil
	}
	if !same {
		if err := l.editOrLose(ctx, a.Message, is.text, withStart(noKeys, start)); err != nil {
			return err
		}
	}
	a.Text, a.Covers = is.text, is.covers
	return l.saveAlert(ctx, a, start)
}

// editOrLose is editKeys, taking a message Telegram will never edit as edited.
func (l *Loop) editOrLose(ctx context.Context, message int64, text string, keys keyboard) error {
	return l.lost(l.editKeys(ctx, message, text, keys))
}

// lost is err, an edit's, or nil once Telegram refused the edit for good.
func (l *Loop) lost(err error) error {
	var refused *apiError
	if err != nil && (!errors.As(err, &refused) || refused.Code != 400) {
		return err
	}
	l.log(err)
	return nil
}

// clearAlert marks a cleared once it no longer stands and edits its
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
		if err := l.saveAlert(ctx, a, noOffer); err != nil {
			return a, err
		}
	}
	if err := l.editOrLose(ctx, a.Message, answered(a.Text, "No longer stuck"), noKeys); err != nil {
		return a, err
	}
	a.Settled = true
	return a, l.saveAlert(ctx, a, noOffer)
}

// saveAlert records a, and that its message offers help with start.
func (l *Loop) saveAlert(ctx context.Context, a control.StuckAlert, start control.AssistRequest) error {
	return l.Service.Store.Write(ctx, func(tx *control.Tx) error {
		tx.SaveStuckAlert(a)
		saveOffer(tx, a.Message, start)
		return nil
	})
}

// stuckMessage is a stuck item's alert: what is stuck and why, and the
// command to run.
func stuckMessage(s control.Stuck, dashboard string) string {
	h := head{label: "Stuck: " + s.Reason, who: cmp.Or(s.Name, s.Item), title: s.Title}
	body := append([]section{h.section(iconAttention)}, parts(control.Parts{Lead: s.Text, Next: s.Next}, "")...)
	return whole(body, control.Update{Item: s.Item}, dashboard)
}

// alertMessage is the alert on one cause: what it holds and why, what it holds
// up, what recovery tried, and one command to run.
func alertMessage(a control.Alert, dashboard string) string {
	s := a.Entries[0]
	h := head{label: "Stuck: " + s.Reason, who: cmp.Or(s.Name, s.Item), title: s.Title}
	held, label := a.Held, "Also held up"
	if n := len(a.Entries); n > 1 {
		h.who, h.title = plural(n, "item")+", one cause", ""
		held, label = slices.Concat(a.Entries, a.Held), "Held up"
	}
	body := []section{h.section(iconAttention)}
	body = append(body, parts(control.Parts{Lead: s.Text}, "")...)
	if len(held) > 0 {
		body = append(body, section{sep: "\n\n", open: "<b>" + label + ":</b> ", text: itemNames(held)})
	}
	if s.Tried != "" {
		body = append(body, section{sep: "\n\n", open: "<b>Recovery tried:</b> ", text: s.Tried})
	}
	body = append(body, parts(control.Parts{Next: s.Next}, "")...)
	return whole(body, control.Update{Item: s.Item}, dashboard)
}

// itemNames are the items of held with their titles, heldNames at most.
func itemNames(held []control.Stuck) string {
	var names []string
	for _, s := range held {
		if name := strings.TrimSpace(cmp.Or(s.Name, s.Item) + " " + brief(s.Title)); !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if more := len(names) - heldNames; more > 0 {
		names = append(names[:heldNames], fmt.Sprintf("and %d more", more))
	}
	return strings.Join(names, ", ")
}
