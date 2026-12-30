package telegram

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"

	"github.com/dinoderek/engine/internal/control"
)

// helper is a helper's record, and the title of the work it is about.
type helper struct {
	control.Assist
	title string
}

func (h helper) over() bool {
	return h.State() == control.AssistClosed || h.State() == control.AssistFailed
}

// readHelpers are the helpers on record, oldest first, and their messages.
func (l *Loop) readHelpers(ctx context.Context) ([]helper, map[string]control.AssistCard, error) {
	var out []helper
	cards := map[string]control.AssistCard{}
	err := l.Service.Store.Read(ctx, func(tx *control.Tx) error {
		for _, a := range tx.Assists() {
			h := helper{Assist: a}
			if it, _ := tx.Item(a.Item); it.Deleted == nil {
				h.title = it.Title
			} else {
				h.Name = "" // no message names deleted work
			}
			out = append(out, h)
		}
		for _, c := range tx.AssistCards() {
			cards[c.ID] = c
		}
		return tx.Err()
	})
	return out, cards, err
}

// assistCards keeps a message of its own on each helper, until it says that
// the helper ended. One that ended before anything told of it has none.
func (l *Loop) assistCards(ctx context.Context) error {
	helpers, cards, err := l.readHelpers(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, h := range helpers {
		c, known := cards[h.ID]
		delete(cards, h.ID)
		if c.Settled || !known && h.over() {
			continue
		}
		c.ID = h.ID
		failures = append(failures, l.tellHelper(ctx, c, h, false))
	}
	for id := range cards {
		failures = append(failures, l.Service.Store.Write(ctx, func(tx *control.Tx) error { tx.DropAssistCard(id); return nil }))
	}
	return errors.Join(failures...)
}

// recallHelpers sends again each open helper's message that the operator
// deleted, which only an edit finds out.
func (l *Loop) recallHelpers(ctx context.Context) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	helpers, cards, err := l.readHelpers(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, h := range helpers {
		if c, known := cards[h.ID]; known && !h.over() {
			failures = append(failures, l.tellHelper(ctx, c, h, true))
		}
	}
	return errors.Join(failures...)
}

// tellNow has the helper called id, which the operator just asked for or closed,
// told of in its message now. Its record comes first, so that a pass goes on
// with what Telegram does not take now.
func (l *Loop) tellNow(ctx context.Context, id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	helpers, cards, err := l.readHelpers(ctx)
	i := slices.IndexFunc(helpers, func(h helper) bool { return h.ID == id })
	if err != nil || i < 0 {
		return err
	}
	c, known := cards[id]
	if c.Settled {
		return nil
	}
	if !known {
		c.ID = id
		if err := l.saveCard(ctx, c); err != nil {
			return err
		}
	}
	l.log(l.tellHelper(ctx, c, helpers[i], true))
	return nil
}

func (l *Loop) saveCard(ctx context.Context, c control.AssistCard) error {
	return l.Service.Store.Write(ctx, func(tx *control.Tx) error { tx.SaveAssistCard(c); return nil })
}

// tellHelper sends c, or edits it when h reads otherwise now or when anew asks
// for it, as that shows whether the message is still there. When Telegram
// refuses the button's address, the address goes in the text.
func (l *Loop) tellHelper(ctx context.Context, c control.AssistCard, h helper, anew bool) error {
	if c.Chat != l.Chat {
		c.Chat, c.Message = l.Chat, 0 // another chat was paired since
	}
	text, keys := helperMessage(h, c.Plain)
	if c.Message != 0 && c.Text == text && c.Links == links(keys) && !anew {
		return nil
	}
	err := l.putCard(ctx, &c, text, keys, h.over())
	var refused *apiError
	if errors.As(err, &refused) && refused.BadLink && !c.Plain {
		c.Plain = true
		text, keys = helperMessage(h, true)
		err = l.putCard(ctx, &c, text, keys, h.over())
	}
	if err != nil {
		return err
	}
	c.Text, c.Links, c.Settled = text, links(keys), h.over()
	return l.saveCard(ctx, c)
}

// putCard sends c's message, without a sound as the operator asked for it, or
// edits the one it has. One that takes no edit, as when the operator deleted
// it, is sent again while the helper lives: it holds the only way to close it.
func (l *Loop) putCard(ctx context.Context, c *control.AssistCard, text string, keys keyboard, over bool) error {
	if c.Message != 0 {
		err := l.editKeys(ctx, c.Message, text, keys)
		var refused *apiError
		if err == nil || !errors.As(err, &refused) || refused.Code != 400 || refused.BadLink {
			return err
		}
		l.log(err)
		if over {
			return nil
		}
	}
	message, err := l.send(ctx, text, keys, true)
	if err == nil {
		c.Message = message
	}
	return err
}

// appLink is address when a button may open it: an HTTPS address, as adapters
// give, or "".
func appLink(address string) string {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ""
	}
	return address
}

// helperMessage is h's message and its buttons: into the session, once its host
// shows where its harness's apps open it, and to close it. With plain set the
// address is in the text.
func helperMessage(h helper, plain bool) (string, keyboard) {
	hd, icon := head{label: "Remote session", who: cmp.Or(h.Name, h.Affected), title: h.title}, iconRunning
	p := control.Parts{Detail: h.Waiting}
	keys := keyboard{Rows: [][]button{}}
	switch h.State() {
	case control.AssistWaiting:
		if p.Lead = "Starting: engine looks for a host."; h.Waiting != "" {
			p.Lead = "Waiting for capacity: no host can take it now. It opens once one can."
		}
	case control.AssistStarting:
		p.Lead = "Starting on " + h.Host + "."
	case control.AssistRunning:
		p = openParts(h.Assist, plain)
		if link := appLink(h.Address); link != "" && !plain {
			keys.Rows = append(keys.Rows, []button{{Text: "Open session", URL: link}})
		}
	case control.AssistClosing:
		p.Lead = "Closing it."
	case control.AssistFailed:
		icon, p.Lead = iconAttention, "Failed: "+h.Why+".\n\nWhile the problem stands, "+startText+" on its message tries again."
	default:
		icon, p.Lead = iconDone, "The session ended: "+h.Why+"."
		if h.Left != "" {
			p.Detail = fmt.Sprintf("Its worktree %s on %s still holds %s. engine never removes it.", h.Dir, h.Host, h.Left)
		}
	}
	if h.Closing.IsZero() && !h.over() {
		keys.Rows = append(keys.Rows, []button{{Text: "Close session", Data: tapClose + h.ID}})
	}
	return whole(append([]section{hd.section(icon)}, parts(p, "")...), control.Update{Item: h.Item}, ""), keys
}

// openParts say how a, which is open, stands, and always how to reach it: by its
// app link, or while there is none by the name it has in the harness's apps and
// by its window.
func openParts(a control.Assist, plain bool) control.Parts {
	link := appLink(a.Address)
	p := control.Parts{Lead: "Connected on " + a.Host + ".", Detail: a.Waiting}
	switch {
	case a.Waiting != "":
		p.Lead = "Open on " + a.Host + ", which engine cannot read now."
	case link == "":
		p.Lead = "Open on " + a.Host + ", with no app link yet."
	}
	if !a.Resolved.IsZero() {
		p.Lead += " The problem it was opened for has ended: close it when you are done."
	}
	if link == "" {
		p.Lead += fmt.Sprintf("\n\nIts name in the harness's apps is `%s`. In a terminal on %s, use the command below.", a.Session(), a.Host)
		p.Next = "tmux attach -t '=engine:" + a.Window + "'"
	} else if plain {
		p.Lead += "\n\nSession: " + link
	}
	return p
}
