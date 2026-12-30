package telegram

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// The buttons on helpers, each its prefix and an ID of the server's: a start
// the generation of the problem, a close the helper. Neither is trusted: a tap
// counts only on the message that engine recorded with that very ID.
const (
	tapStart = "a:s:"
	tapClose = "a:c:"
)

const (
	startText  = "Start remote session"
	staleTap   = "This button is out of date."
	toastRunes = 200 // the most that Telegram shows beside a tapped button
)

// noOffer is a message that offers no help.
var noOffer control.AssistRequest

// offers are the problems a helper can be asked for as of one pass, by the
// alert that tells them, in both its forms, and by the question; and what each
// message offers already.
type offers struct {
	alerts    map[string]control.AssistRequest
	questions map[int]control.AssistRequest
	hosts     map[string]control.AssistRequest
	shown     map[int64]control.AssistRequest
}

// look has read, what a part of the pass is to tell, and notes what can be
// offered for it, all from one read of the store: what begins or ends beside
// it is in both or in neither. The generations are recorded first, as a message
// is to offer the one it is about, and again for a problem that began since.
// read may run more than once. unsaved is a failure to record them, which
// leaves a message without its button and stops nothing else.
func (l *Loop) look(ctx context.Context, now time.Time, read func(*control.Tx) error) (unsaved, err error) {
	for range 3 {
		unsaved = l.Service.SawInterventions()
		began := false
		err = l.Service.Store.Read(ctx, func(tx *control.Tx) error {
			if err := read(tx); err != nil {
				return err
			}
			l.offers, began = readOffers(tx, now)
			return tx.Err()
		})
		if unsaved != nil || err != nil || !began {
			break
		}
	}
	return unsaved, err
}

// readOffers is what tx can offer, and whether a problem that could be offered
// has no generation yet.
func readOffers(tx *control.Tx, now time.Time) (o offers, began bool) {
	o = offers{alerts: map[string]control.AssistRequest{}, questions: map[int]control.AssistRequest{},
		hosts: map[string]control.AssistRequest{}, shown: map[int64]control.AssistRequest{}}
	for _, b := range tx.StartButtons() {
		o.shown[b.Message] = control.AssistRequest{Intervention: b.Intervention, Generation: b.Generation}
	}
	stands := map[string]control.AssistRequest{}
	for _, iv := range tx.Interventions(now) {
		repo, _ := tx.Item(iv.Repo)
		if repo.Slug == "" || repo.Remote == "" {
			continue // the server would refuse it
		}
		if iv.Generation == "" {
			began = true
			continue
		}
		stands[iv.ID] = control.AssistRequest{Intervention: iv.ID, Generation: iv.Generation}
		if iv.Item == "" {
			o.hosts[iv.Host] = stands[iv.ID]
		}
	}
	o.find(control.StuckItems(tx, now), stands)
	return o, began
}

// find has o offer what stands for each alert and question that tells it.
func (o offers) find(stuck []control.Stuck, stands map[string]control.AssistRequest) {
	for _, a := range control.Alerts(stuck) {
		start, ok := stands[a.ID]
		if !ok {
			continue
		}
		for _, s := range a.Entries {
			o.alerts[s.ID] = start
			if s.Question != 0 {
				o.questions[s.Question] = start
			}
		}
		o.alerts[a.ID] = start
	}
	for _, s := range stuck {
		if start, ok := stands[s.ID]; ok && s.Reason == control.StuckQuestion {
			o.questions[s.Question] = start
		}
	}
}

// question is what u's message offers help with: the question, or for one on a
// host the starts it covers, else the host's incident.
func (o offers) question(u control.Update) control.AssistRequest {
	if start, ok := o.questions[u.ID]; ok || u.Item != "" || u.Host == "" {
		return start
	}
	return o.hosts[u.Host]
}

// withStart is keys, and under them the button that starts a helper for start,
// if that is anything.
func withStart(keys keyboard, start control.AssistRequest) keyboard {
	if start == noOffer {
		return keys
	}
	return keyboard{Rows: append(slices.Clone(keys.Rows), []button{{Text: startText, Data: tapStart + start.Generation}})}
}

func saveOffer(tx *control.Tx, message int64, start control.AssistRequest) {
	if start == noOffer {
		tx.DropStartButton(message)
		return
	}
	tx.SaveStartButton(control.StartButton{Message: message, Intervention: start.Intervention, Generation: start.Generation})
}

// offer records what message offers, writing only a change.
func (l *Loop) offer(ctx context.Context, message int64, start control.AssistRequest) error {
	if l.offers.shown[message] == start {
		return nil
	}
	return l.Service.Store.Write(ctx, func(tx *control.Tx) error { saveOffer(tx, message, start); return nil })
}

// dropOffer has message offer nothing, whatever the last pass saw.
func (l *Loop) dropOffer(ctx context.Context, message int64) error {
	return l.Service.Store.Write(ctx, func(tx *control.Tx) error { tx.DropStartButton(message); return nil })
}

// reoffer gives the message of open question u the start button it should have
// now, under the choices, which stay. The text stays as it was sent.
func (l *Loop) reoffer(ctx context.Context, u control.Update, message int64) error {
	start := l.offers.question(u)
	if l.offers.shown[message] == start {
		return nil
	}
	_, keys := question(u, l.Dashboard)
	err := l.Bot.call(ctx, "editMessageReplyMarkup", map[string]any{"chat_id": l.Chat, "message_id": message, "reply_markup": withStart(keys, start)}, nil)
	if err = l.lost(err); err != nil {
		return err
	}
	return l.offer(ctx, message, start)
}

// assistTap handles c when it is on a button of this file's, from the paired
// chat. It answers the tap before it waits for the pass that may be running. A
// failure of the server's own has Telegram deliver the tap again, under the
// same request key.
func (l *Loop) assistTap(ctx context.Context, c Callback) (handled bool, err error) {
	generation, starts := strings.CutPrefix(c.Data, tapStart)
	helper, closes := strings.CutPrefix(c.Data, tapClose)
	if !starts && !closes {
		return false, nil
	}
	if c.ID == "" || c.Message.ID == 0 {
		return true, nil
	}
	r := control.Request{Op: control.OpAssistClose, Key: tapKey(c), Assist: &control.AssistRequest{ID: helper}}
	cards, current := map[string]control.AssistCard{}, false
	if err := l.Service.Store.Read(ctx, func(tx *control.Tx) error {
		for _, card := range tx.AssistCards() {
			cards[card.ID] = card
		}
		if closes {
			current = cards[helper].Message == c.Message.ID && cards[helper].Chat == l.Chat
			return nil
		}
		b, ok := tx.StartButton(c.Message.ID)
		current = ok && b.Generation == generation
		r.Op, r.Assist = control.OpAssistStart, &control.AssistRequest{Intervention: b.Intervention, Generation: b.Generation}
		return nil
	}); err != nil {
		return true, err
	}
	if !current {
		l.acknowledge(ctx, c, staleTap)
		return true, nil
	}
	out, err := l.Service.Execute(operator, r)
	if p := (*control.Problem)(nil); errors.As(err, &p) && p.Status < 500 {
		l.acknowledge(ctx, c, clip("Nothing done: "+p.Message, toastRunes))
		return true, nil
	}
	if err != nil {
		return true, err
	}
	_, known := cards[out.Assist.ID]
	l.acknowledge(ctx, c, tapToast(starts, known))
	return true, l.tellNow(ctx, out.Assist.ID)
}

func tapToast(starts, known bool) string {
	switch {
	case !starts:
		return "Closing the session."
	case known:
		return "It was started already: see its own message."
	}
	return "Starting a session: its own message follows."
}
