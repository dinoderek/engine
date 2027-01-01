package telegram

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

var operator = control.Actor{Name: "operator", Role: "operator"}

// answerRunes is the most of an answer a question's edit shows; answered
// cuts it further to fit Telegram's limit.
const answerRunes = 1000

// Loop runs beside the coordinator, sharing its command service and store.
// mu serializes delivery edits with callback edits, never with coordinator work.
type Loop struct {
	Service   control.Service
	Bot       Bot
	Chat      int64
	Dashboard string
	Logf      func(string, ...any)
	// ScanEvery and PollEvery are the delivery scan's and long poll's periods
	// after a clean pass: zero means 5 seconds and 1 second. Errors back off
	// from them, to a minute at most.
	ScanEvery, PollEvery time.Duration
	mu                   sync.Mutex
	// hushed is whether the pass now running is in the quiet span.
	hushed bool
	// offers are what the pass now running can offer a helper for, as of the
	// read that found what it is to tell.
	offers offers
	// asked are the reports the operator asked for, from poll to reportLoop,
	// and heard what poll last took for one, so a redelivery asks once.
	asked chan reportAsk
	heard []string
	// began is when Reports first ran, and seen when it last read the settings.
	began, seen time.Time
}

// period is set, or def when set is zero.
func period(set, def time.Duration) time.Duration {
	if set > 0 {
		return set
	}
	return def
}

func wait(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
func retryDelay(err error, delay time.Duration) time.Duration {
	var api *apiError
	if errors.As(err, &api) {
		delay = max(delay, api.Retry)
	}
	return delay
}
func (l *Loop) log(err error) {
	if err != nil && l.Logf != nil {
		l.Logf("telegram: %v", err)
	}
}

// Run keeps delivery scans, long polling and the reports independent of each
// other. Each backs off on error.
func (l *Loop) Run(ctx context.Context) {
	l.asked = make(chan reportAsk, 20)
	var wg sync.WaitGroup
	wg.Go(func() { l.poll(ctx) })
	wg.Go(func() { l.reportLoop(ctx) })
	every := period(l.ScanEvery, 5*time.Second)
	delay := every
	for ctx.Err() == nil {
		err := l.Pass(ctx, l.now())
		l.log(err)
		if err == nil {
			delay = every
		} else {
			delay = retryDelay(err, min(delay*2, time.Minute))
		}
		if !wait(ctx, delay) {
			break
		}
	}
	wg.Wait()
}

// post is what one pass reads: each open question, those past the cursor,
// and the updates of the rows still unsettled, by number.
type post struct {
	open  map[int]control.Update
	fresh []control.Update
	about map[int]control.Update
	// alerted are the open questions about an item whose stuck alert stands.
	alerted map[int]bool
}

// read is the open questions, those rows does not hold yet, and the updates
// of the rows still unsettled, all from one read: a later pass misses nothing
// the cursor has passed.
func (l *Loop) read(ctx context.Context, rows []control.TelegramDelivery, now time.Time) (p post, unsaved, err error) {
	cursor := 0
	for _, d := range rows {
		cursor = max(cursor, d.Update)
	}
	unsaved, err = l.look(ctx, now, func(tx *control.Tx) error {
		p = post{open: map[int]control.Update{}, about: map[int]control.Update{}}
		for u := range tx.OpenQuestions(0, "") {
			p.open[u.ID], p.about[u.ID] = u, u
			if u.ID > cursor {
				p.fresh = append(p.fresh, u)
			}
		}
		for _, d := range rows {
			if _, ok := p.about[d.Update]; !ok && !d.Settled {
				p.about[d.Update], _ = tx.Update(d.Update)
			}
		}
		if len(p.open) > 0 {
			p.alerted = alerted(tx, now)
		}
		tx.NameUpdates(slices.Collect(maps.Values(p.about)))
		return nil
	})
	return p, unsaved, err
}

// alerted are the questions about an item whose stuck alert stands, or about
// one whose cause has an alert that does.
func alerted(tx *control.Tx, now time.Time) map[int]bool {
	standing, out := map[string]bool{}, map[int]bool{}
	for _, a := range tx.StuckAlerts() {
		standing[a.ID] = a.Cleared.IsZero()
	}
	if len(standing) == 0 {
		return out
	}
	stuck := control.StuckItems(tx, now)
	for _, s := range stuck {
		out[s.Question] = out[s.Question] || standing[s.ID]
	}
	for _, a := range control.Alerts(stuck) {
		for _, s := range a.Entries {
			out[s.Question] = out[s.Question] || standing[a.ID]
		}
	}
	return out
}

// Pass delivers the questions, the alerts on stuck items and on rounds, and,
// with every message on, those on plans, all silent in the quiet span, and
// keeps those on helpers. It never holds the store across a network call.
func (l *Loop) Pass(ctx context.Context, now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	var settings control.ReportSettings
	if err := l.Service.Store.Read(ctx, func(tx *control.Tx) error {
		settings = tx.ReportSettings()
		return nil
	}); err != nil {
		return err
	}
	l.hushed = settings.QuietAt(now)
	return errors.Join(l.deliver(ctx, now), l.stuckAlerts(ctx, now, settings.Routine()),
		l.roundAlerts(ctx, now, settings.Routine()), l.planMessages(ctx, settings), l.assistCards(ctx))
}

// deliver stages new entries durably before sending, retries pending sends,
// and edits a question's message once it is answered.
func (l *Loop) deliver(ctx context.Context, now time.Time) error {
	rows, _, err := l.Service.Store.TelegramState()
	if err != nil {
		return err
	}
	p, unsaved, err := l.read(ctx, rows, now)
	if err != nil {
		return err
	}
	if rows, err = l.stage(rows, p.fresh); err != nil {
		return err
	}
	settleErr := errors.Join(unsaved, l.settle(ctx, rows, p))
	for _, d := range rows {
		u, open := p.open[d.Update]
		if d.Settled || !open {
			continue
		}
		if d.Message != 0 {
			settleErr = errors.Join(settleErr, l.reoffer(ctx, u, d.Message))
			continue
		}
		if err = l.ask(ctx, u, d, p.alerted[u.ID]); err != nil {
			return errors.Join(settleErr, err)
		}
	}
	return settleErr
}

// send sends text, without a sound when silent or in the quiet span. Only a
// pass, which holds the lock over hushed, may leave silent to it.
func (l *Loop) send(ctx context.Context, text string, keys keyboard, silent bool) (int64, error) {
	var msg Message
	err := l.Bot.message(ctx, "sendMessage", map[string]any{"chat_id": l.Chat, "text": text, "reply_markup": keys, "disable_notification": silent || l.hushed}, &msg)
	if err == nil && msg.ID == 0 {
		err = errors.New("telegram send returned no message ID")
	}
	return msg.ID, err
}
func (l *Loop) edit(ctx context.Context, message int64, text string) error {
	return l.editKeys(ctx, message, text, noKeys)
}

// editKeys is edit, leaving message with the buttons keys.
func (l *Loop) editKeys(ctx context.Context, message int64, text string, keys keyboard) error {
	err := l.Bot.message(ctx, "editMessageText", map[string]any{"chat_id": l.Chat, "message_id": message, "text": text, "reply_markup": keys}, nil)
	var api *apiError
	if errors.As(err, &api) && api.Unchanged {
		return nil
	}
	return err
}

// settle retires each delivery that is owed nothing more: an answered
// question once its message, if it has one, says so, and at once and with no
// edit any other entry, as an older server recorded for notices.
func (l *Loop) settle(ctx context.Context, rows []control.TelegramDelivery, p post) error {
	var retired []control.TelegramDelivery
	var failures []error
	for _, d := range rows {
		u := p.about[d.Update]
		if _, open := p.open[d.Update]; open || d.Settled {
			continue
		}
		if u.RequiresReply && d.Message != 0 {
			failures = append(failures, l.offer(ctx, d.Message, noOffer))
			if err := l.settleQuestion(ctx, u, d); err != nil {
				failures = append(failures, err)
				continue
			}
		}
		d.Settled = true
		retired = append(retired, d)
	}
	if len(retired) > 0 {
		failures = append(failures, l.Service.Store.SaveTelegram(retired, 0))
	}
	return errors.Join(failures...)
}

// settleQuestion edits question u's message to its answer.
func (l *Loop) settleQuestion(ctx context.Context, u control.Update, d control.TelegramDelivery) error {
	status := d.Status
	if status == "" {
		var err error
		if status, err = l.answer(u); err != nil {
			return err
		}
	}
	return l.edit(ctx, d.Message, answered(d.Text, status))
}

func (l *Loop) answer(question control.Update) (string, error) {
	after := question.ID
	for {
		out, err := l.Service.Execute(operator, control.Request{Op: "updates", ID: question.Item, After: after})
		if err != nil {
			return "", err
		}
		for _, u := range out.Updates {
			after = u.ID
			if u.ReplyTo == question.ID && (u.Kind == "decision" || u.Kind == "resolved" || u.Kind == "pane-answer") {
				if why, ok := u.Withdrawn(); ok {
					return "Withdrawn: " + why, nil
				}
				return "Answered: " + clip(strings.Join(strings.Fields(u.Body), " "), answerRunes), nil
			}
		}
		if len(out.Updates) < 200 && out.RecordNext == nil {
			return "Already answered", nil
		}
	}
}

func (l *Loop) poll(ctx context.Context) {
	every := period(l.PollEvery, time.Second)
	delay := every
	for ctx.Err() == nil {
		_, offset, err := l.Service.Store.TelegramState()
		if err == nil {
			var updates []Incoming
			updates, err = l.Bot.Updates(ctx, offset, 20)
			for _, u := range updates {
				if err != nil {
					break
				}
				if ask, ok := l.reportAsked(u, l.now()); ok {
					l.enqueue(ask)
				} else if u.Callback != nil {
					err = l.tap(ctx, *u.Callback)
				}
				if err == nil {
					err = l.Service.Store.SaveTelegram(nil, u.ID+1)
				}
			}
		}
		if err == nil {
			delay = every
		} else {
			l.log(err)
			delay = retryDelay(err, min(delay*2, time.Minute))
		}
		if !wait(ctx, delay) {
			return
		}
	}
}

func (l *Loop) tap(ctx context.Context, c Callback) error {
	if c.Message == nil || c.Message.Chat.ID != l.Chat {
		return nil
	}
	if handled, err := l.assistTap(ctx, c); handled {
		return err
	}
	id, index, ok := parseCallback(c.Data)
	if !ok || c.ID == "" {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	rows, _, err := l.Service.Store.TelegramState()
	if err != nil {
		return err
	}
	var delivery *control.TelegramDelivery
	for _, d := range rows {
		if d.Update == id && d.Message == c.Message.ID && d.Message != 0 {
			copy := d
			delivery = &copy
			break
		}
	}
	if delivery == nil {
		return nil
	}
	out, err := l.Service.Execute(operator, control.Request{Op: "updates", After: id - 1})
	if err != nil {
		return err
	}
	if len(out.Updates) == 0 || out.Updates[0].ID != id {
		return nil
	}
	q := out.Updates[0]
	if !q.RequiresReply || index >= len(q.Choices) {
		return nil
	}
	_, err = l.Service.Execute(operator, control.Request{Op: "resolve", ReplyTo: id, Body: q.Choices[index], Key: tapKey(c)})
	status := "Answered: " + q.Choices[index]
	if err != nil {
		var p *control.Problem
		if !errors.As(err, &p) || p.Status != 409 || p.Reason != "already-resolved" {
			return err
		}
		status = "Already answered"
		if settled, err := l.answer(q); err != nil {
			return err
		} else if strings.HasPrefix(settled, "Withdrawn: ") {
			status = settled
		}
	}
	delivery.Status = status
	delivery.Settled = false
	// Persist the presentation intent after the resolution, before a network
	// edit. A failed edit must not hold up acknowledgement of this callback.
	if err = l.Service.Store.SaveTelegram([]control.TelegramDelivery{*delivery}, 0); err != nil {
		return err
	}
	if err = l.edit(ctx, delivery.Message, answered(delivery.Text, status)); err == nil {
		delivery.Settled = true
		err = errors.Join(l.dropOffer(ctx, delivery.Message), l.Service.Store.SaveTelegram([]control.TelegramDelivery{*delivery}, 0))
	}
	l.log(err)
	l.acknowledge(ctx, c, status)
	return nil
}

// tapKey is the request key of what c asks for: the same however often
// Telegram delivers the tap.
func tapKey(c Callback) string { return fmt.Sprintf("telegram:%x", sha256.Sum256([]byte(c.ID))) }

// acknowledge ends the wait that c's button shows, with text beside it.
func (l *Loop) acknowledge(ctx context.Context, c Callback, text string) {
	l.log(l.Bot.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": c.ID, "text": text}, nil))
}

// stage records a pending delivery for each fresh question.
func (l *Loop) stage(rows []control.TelegramDelivery, fresh []control.Update) ([]control.TelegramDelivery, error) {
	var staged []control.TelegramDelivery
	for _, u := range fresh {
		staged = append(staged, control.TelegramDelivery{Update: u.ID})
	}
	if len(staged) > 0 {
		if err := l.Service.Store.SaveTelegram(staged, 0); err != nil {
			return nil, err
		}
	}
	return append(rows, staged...), nil
}

// ask sends question u with its buttons, audible unless the alert on the item
// it is about has rung already.
func (l *Loop) ask(ctx context.Context, u control.Update, d control.TelegramDelivery, silent bool) error {
	text, keys := question(u, l.Dashboard)
	start := l.offers.question(u)
	message, err := l.send(ctx, text, withStart(keys, start), silent)
	if err != nil {
		return err
	}
	d.Message, d.Text = message, text
	return errors.Join(l.Service.Store.SaveTelegram([]control.TelegramDelivery{d}, 0), l.offer(ctx, message, start))
}

// now keeps commands, schedules and the service reads on the same clock.
func (l *Loop) now() time.Time {
	if l.Service.Now != nil {
		return l.Service.Now()
	}
	return time.Now()
}
