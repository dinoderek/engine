package telegram

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// roundAlerts sends one message for each call of a round on the operator: the
// invitation to a round that is ready, a prompt that holds up its
// preparation, and a round that is late. It edits a message when what it says
// changes, and once the call is over. Without routine it sends only what waits
// on the operator. A send that failed is tried again by the next pass.
func (l *Loop) roundAlerts(ctx context.Context, now time.Time, routine bool) error {
	var calls []control.RoundCall
	sent, ended := map[string]control.RoundAlert{}, map[string]control.Round{}
	err := l.Service.Store.Read(ctx, func(tx *control.Tx) error {
		calls = tx.RoundCalls(now)
		for _, a := range tx.RoundAlerts() {
			sent[a.ID], ended[a.ID] = a, tx.RoundOf(a.Initiative, a.Number)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, c := range calls {
		delete(ended, c.ID)
	}
	var failures []error
	for id, r := range ended {
		failures = append(failures, l.endRoundAlert(ctx, sent[id], r))
	}
	for _, c := range calls {
		a, told := sent[c.ID]
		if !told && !routine && !c.Actionable() {
			continue
		}
		if !told {
			a = control.RoundAlert{ID: c.ID, Initiative: c.Round.Initiative, Number: c.Round.Number, Kind: c.Kind}
		}
		if err := l.tellRound(ctx, a, c); err != nil {
			failures = append(failures, err)
			if !told {
				break // Telegram takes nothing now
			}
		}
	}
	return errors.Join(failures...)
}

// tellRound sends a, or edits it when c reads otherwise now. When Telegram
// refuses a button's address, the message goes again with the addresses as
// text.
func (l *Loop) tellRound(ctx context.Context, a control.RoundAlert, c control.RoundCall) error {
	text, keys := roundMessage(c, l.Dashboard, a.Plain)
	if a.Message != 0 && a.Text == text && a.Links == links(keys) {
		return nil
	}
	err := l.putRound(ctx, &a, text, keys)
	var refused *apiError
	if errors.As(err, &refused) && refused.BadLink && !a.Plain {
		a.Plain = true
		text, keys = roundMessage(c, l.Dashboard, true)
		err = l.putRound(ctx, &a, text, keys)
	}
	if err != nil {
		return err
	}
	a.Text, a.Links = text, links(keys)
	return l.Service.Store.Write(ctx, func(tx *control.Tx) error {
		tx.SaveRoundAlert(a)
		return nil
	})
}

// links are the addresses that keys open, a line each.
func links(keys keyboard) string {
	var out []string
	for _, row := range keys.Rows {
		for _, b := range row {
			out = append(out, b.URL)
		}
	}
	return strings.Join(out, "\n")
}

// putRound sends a's message, or edits the one it has. An edit Telegram will
// never take counts as made.
func (l *Loop) putRound(ctx context.Context, a *control.RoundAlert, text string, keys keyboard) error {
	if a.Message == 0 {
		var err error
		a.Message, err = l.send(ctx, text, keys, false)
		return err
	}
	err := l.editKeys(ctx, a.Message, text, keys)
	var refused *apiError
	if errors.As(err, &refused) && refused.Code == 400 && !refused.BadLink {
		l.log(err)
		return nil
	}
	return err
}

// endRoundAlert says on a's message, without its buttons, that the call is
// over, and forgets it: r is its round, whose calls never come back.
func (l *Loop) endRoundAlert(ctx context.Context, a control.RoundAlert, r control.Round) error {
	status := "Over"
	switch {
	case !r.CalledOff.IsZero():
		status = "Called off"
	case a.Kind == control.RoundInvites && r.Why != "":
		status = "Over: " + r.Why
	case a.Kind == control.RoundAsks:
		status = "It no longer waits"
	case a.Kind == control.RoundIsLate && !r.Ready.IsZero():
		status = "The round is ready"
	}
	if err := l.editOrLose(ctx, a.Message, answered(a.Text, status), noKeys); err != nil {
		return err
	}
	return l.Service.Store.Write(ctx, func(tx *control.Tx) error {
		tx.DropRoundAlert(a.ID)
		return nil
	})
}

// roundMessage is c's message and its buttons: to the session and to the
// round's document. With plain set there are none, and the addresses are in
// the text.
func roundMessage(c control.RoundCall, dashboard string, plain bool) (string, keyboard) {
	r := c.Round
	h, icon, lead := head{who: c.Name, title: c.Title}, iconInfo, ""
	document := ""
	switch c.Kind {
	case control.PlanningInvites:
		h.label, lead = "Planning session", "The session is open."
	case control.RoundInvites:
		h.label, lead, document = "Next step", r.Summary, r.Document
		if r.Kind == control.RoundReview {
			h.label = "Re-evaluation"
		}
		if r.File != "" {
			lead += fmt.Sprintf("\n\nDocument: `%s`, a file on the initiative", r.File)
			document = page(dashboard, "initiatives/"+r.Initiative)
		}
	case control.RoundAsks:
		h.label, icon, lead = "Session waits", iconAttention, "While it prepares a round, it waits for "+r.Prompt+"."
	case control.RoundIsLate:
		h.label, icon = "Round late", iconAttention
		lead = fmt.Sprintf("Round %d was due %s and is not ready.", r.Number, r.Due.UTC().Format("02 Jan 15:04 UTC"))
	}
	body := []section{h.section(icon), {sep: "\n", text: lead}}
	keys := keyboard{Rows: [][]button{}}
	var addresses []string
	link := func(text, address string) {
		if address != "" {
			keys.Rows = append(keys.Rows, []button{{Text: "Open " + text, URL: address}})
			addresses = append(addresses, strings.ToUpper(text[:1])+text[1:]+": "+address)
		}
	}
	switch {
	case c.Session == "":
		body = append(body, section{sep: "\n\n", open: "Its session is not open: <code>", text: "engine initiative session open " + r.Initiative, close: "</code>", code: true})
	case r.Address == "":
		body = append(body, section{sep: "\n\n", text: "Its session is " + c.Session + ", in the harness's apps, or engine attach " + r.Initiative})
	default:
		link("session", r.Address)
	}
	link("document", document)
	if plain && len(addresses) > 0 {
		body = append(body, section{sep: "\n\n", text: strings.Join(addresses, "\n"), code: true})
		keys = noKeys
	}
	return whole(body, control.Update{Item: r.Initiative}, ""), keys
}
