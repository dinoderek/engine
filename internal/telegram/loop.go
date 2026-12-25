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

// Run keeps delivery scans independent of long polling. Both back off on error.
func (l *Loop) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Go(func() { l.poll(ctx) })
	every := period(l.ScanEvery, 5*time.Second)
	delay := every
	for ctx.Err() == nil {
		err := l.Pass(ctx, time.Now())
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

// post is what one pass reads: each open question, and the updates past the
// cursor or still pending that a delivery is owed for, by number.
type post struct {
	open  map[int]control.Update
	fresh []control.Update
	about map[int]control.Update
	// alerted are the open questions about an item whose stuck alert stands.
	alerted map[int]bool
}

// read is the open questions, the questions and plan-complete notices rows
// does not hold yet, and the updates of the rows still unsettled, all from
// one read: a later pass misses nothing the cursor has passed.
func (l *Loop) read(ctx context.Context, rows []control.TelegramDelivery, now time.Time) (post, error) {
	cursor := 0
	for _, d := range rows {
		cursor = max(cursor, d.Update)
	}
	p := post{open: map[int]control.Update{}, about: map[int]control.Update{}}
	err := l.Service.Store.Read(ctx, func(tx *control.Tx) error {
		for u := range tx.OpenQuestions(0, "") {
			p.open[u.ID], p.about[u.ID] = u, u
			if u.ID > cursor {
				p.fresh = append(p.fresh, u)
			}
		}
		for u := range tx.PlanCompletesAfter(cursor) {
			p.about[u.ID] = u
			p.fresh = append(p.fresh, u)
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
	slices.SortFunc(p.fresh, func(a, b control.Update) int { return a.ID - b.ID })
	return p, err
}

// alerted are the questions about an item whose stuck alert stands.
func alerted(tx *control.Tx, now time.Time) map[int]bool {
	standing, out := map[string]bool{}, map[int]bool{}
	for _, a := range tx.StuckAlerts() {
		standing[a.ID] = a.Cleared.IsZero()
	}
	if len(standing) == 0 {
		return out
	}
	for _, s := range control.StuckItems(tx, now) {
		if standing[s.ID] {
			out[s.Question] = true
		}
	}
	return out
}

// Pass delivers the questions and plan-complete notices, the alerts on
// stuck items and, once a day, the digest of decisions. It never holds the
// store across a network call.
func (l *Loop) Pass(ctx context.Context, now time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return errors.Join(l.deliver(ctx, now), l.stuckAlerts(ctx, now), l.decisionDigest(ctx, now))
}

// deliver stages new entries durably before sending, retries pending sends,
// and edits a question's message once it is answered.
func (l *Loop) deliver(ctx context.Context, now time.Time) error {
	rows, _, lastDigest, err := l.Service.Store.TelegramState()
	if err != nil {
		return err
	}
	p, err := l.read(ctx, rows, now)
	if err != nil {
		return err
	}
	if rows, err = l.stage(rows, p.fresh); err != nil {
		return err
	}
	settleErr := l.settle(ctx, rows, p)
	var done []control.TelegramDelivery
	for _, d := range rows {
		if d.Settled || d.Message != 0 {
			continue
		}
		if u, ok := p.open[d.Update]; ok {
			if err = l.ask(ctx, u, d, p.alerted[u.ID]); err != nil {
				return errors.Join(settleErr, err)
			}
		} else if u = p.about[d.Update]; planComplete(u) {
			d.Text, d.Settled = info(u, l.Dashboard), true
			if digestFits(append(done, d)) {
				done = append(done, d)
			}
		}
	}
	if len(done) == 0 || now.Sub(lastDigest) < time.Minute {
		return settleErr
	}
	message, err := l.send(ctx, digest(done), keyboard{Rows: [][]button{}}, true)
	if err != nil {
		return errors.Join(settleErr, err)
	}
	for i := range done {
		done[i].Message = message
	}
	return errors.Join(settleErr, l.Service.Store.SaveTelegram(done, 0, now))
}

// planComplete reports whether u says a plan is complete, the one notice
// Telegram sends.
func planComplete(u control.Update) bool {
	return !u.RequiresReply && u.Notice == control.NoticePlanComplete
}

func (l *Loop) send(ctx context.Context, text string, keys keyboard, silent bool) (int64, error) {
	var msg Message
	err := l.Bot.message(ctx, "sendMessage", map[string]any{"chat_id": l.Chat, "text": text, "reply_markup": keys, "disable_notification": silent}, &msg)
	if err == nil && msg.ID == 0 {
		err = errors.New("telegram send returned no message ID")
	}
	return msg.ID, err
}
func (l *Loop) edit(ctx context.Context, message int64, text string) error {
	err := l.Bot.message(ctx, "editMessageText", map[string]any{"chat_id": l.Chat, "message_id": message, "text": text, "reply_markup": keyboard{Rows: [][]button{}}}, nil)
	var api *apiError
	if errors.As(err, &api) && api.Unchanged {
		return nil
	}
	return err
}

// settle retires each delivery that is owed nothing more: an answered
// question once its message, if it has one, says so, and at once and with no
// edit any other entry but a plan-complete notice still to send.
func (l *Loop) settle(ctx context.Context, rows []control.TelegramDelivery, p post) error {
	var retired []control.TelegramDelivery
	var failures []error
	for _, d := range rows {
		u := p.about[d.Update]
		if _, open := p.open[d.Update]; open || d.Settled || planComplete(u) && d.Message == 0 {
			continue
		}
		if u.RequiresReply && d.Message != 0 {
			if err := l.settleQuestion(ctx, u, d); err != nil {
				failures = append(failures, err)
				continue
			}
		}
		d.Settled = true
		retired = append(retired, d)
	}
	if len(retired) > 0 {
		failures = append(failures, l.Service.Store.SaveTelegram(retired, 0, time.Time{}))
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
		if len(out.Updates) < 200 {
			return "Already answered", nil
		}
	}
}

func (l *Loop) poll(ctx context.Context) {
	every := period(l.PollEvery, time.Second)
	delay := every
	for ctx.Err() == nil {
		_, offset, _, err := l.Service.Store.TelegramState()
		if err == nil {
			var updates []Incoming
			updates, err = l.Bot.Updates(ctx, offset, 20)
			for _, u := range updates {
				if err != nil {
					break
				}
				if u.Callback != nil {
					err = l.tap(ctx, *u.Callback)
				}
				if err == nil {
					err = l.Service.Store.SaveTelegram(nil, u.ID+1, time.Time{})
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
	id, index, ok := parseCallback(c.Data)
	if !ok || c.ID == "" {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	rows, _, _, err := l.Service.Store.TelegramState()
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
	_, err = l.Service.Execute(operator, control.Request{Op: "resolve", ReplyTo: id, Body: q.Choices[index], Key: fmt.Sprintf("telegram:%x", sha256.Sum256([]byte(c.ID)))})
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
	if err = l.Service.Store.SaveTelegram([]control.TelegramDelivery{*delivery}, 0, time.Time{}); err != nil {
		return err
	}
	if err = l.edit(ctx, delivery.Message, answered(delivery.Text, status)); err == nil {
		delivery.Settled = true
		err = l.Service.Store.SaveTelegram([]control.TelegramDelivery{*delivery}, 0, time.Time{})
	}
	l.log(err)
	l.log(l.Bot.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": c.ID, "text": status}, nil))
	return nil
}

// stage records a pending delivery for each fresh entry. The first pass,
// with no deliveries yet, starts from pairing instead: it retires every
// notice already waiting, unsent, and keeps only open questions pending. Its
// settled row for update 0 marks that the first pass ran even when nothing
// waited.
func (l *Loop) stage(rows []control.TelegramDelivery, fresh []control.Update) ([]control.TelegramDelivery, error) {
	first := len(rows) == 0
	var staged []control.TelegramDelivery
	if first {
		staged = append(staged, control.TelegramDelivery{Settled: true})
	}
	for _, u := range fresh {
		staged = append(staged, control.TelegramDelivery{Update: u.ID, Settled: first && !u.RequiresReply})
	}
	if len(staged) > 0 {
		if err := l.Service.Store.SaveTelegram(staged, 0, time.Time{}); err != nil {
			return nil, err
		}
	}
	return append(rows, staged...), nil
}

// ask sends question u with its buttons, audible unless the alert on the item
// it is about has rung already.
func (l *Loop) ask(ctx context.Context, u control.Update, d control.TelegramDelivery, silent bool) error {
	text, keys := question(u, l.Dashboard)
	message, err := l.send(ctx, text, keys, silent)
	if err != nil {
		return err
	}
	d.Message, d.Text = message, text
	return l.Service.Store.SaveTelegram([]control.TelegramDelivery{d}, 0, time.Time{})
}
