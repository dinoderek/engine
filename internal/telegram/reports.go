package telegram

import (
	"context"
	"errors"
	"fmt"
	"html"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

const (
	askStatus   = "status"
	askQueue    = "queue"
	askProgress = "progress"
)

// longest is the longest period a report is asked for: control.ProgressMax
// less its spare hour.
const longest = 31 * 24 * time.Hour

const (
	commandList  = "Commands: /status, /queue, /progress, /progress 12h"
	progressHelp = "Give a length of time up to 31 days, such as /progress 12h or /progress 7d"
)

// botCommands are what Telegram offers as the operator types a slash.
var botCommands = []map[string]string{
	{"command": askStatus, "description": "What is going on now"},
	{"command": askQueue, "description": "Host capacity, waiting work and finalisation turns"},
	{"command": askProgress, "description": "What happened in the last 24 hours, or 12h, 7d…"},
}

// reportAsk is one report the operator asked for, by a command or a button.
type reportAsk struct {
	// length is the progress period and page the requested queue page.
	// With neither, note is the answer.
	kind, note string
	length     time.Duration
	page       int
	// message is the one to edit, or 0 to send a new one, and callback the
	// tap to answer, if it was one.
	message  int64
	callback string
}

// reportAsked is what u asks a report for: a command or a report button's
// tap, from the paired chat alone. A redelivery asks for nothing more.
func (l *Loop) reportAsked(u Incoming, now time.Time) (reportAsk, bool) {
	var ask reportAsk
	var ok bool
	var id string
	switch m, c := u.Message, u.Callback; {
	case m != nil && m.Chat.ID == l.Chat:
		id = fmt.Sprintf("message %d", m.ID)
		ask, ok = parseCommand(m.Text, now)
	case c != nil && c.ID != "" && c.Message != nil && c.Message.Chat.ID == l.Chat:
		id = "tap " + c.ID
		ask, ok = parseReportTap(c.Data, c.Message.ID)
		ask.callback = c.ID
	}
	if !ok || slices.Contains(l.heard, id) {
		return reportAsk{}, false
	}
	l.heard = append(l.heard[max(0, len(l.heard)-99):], id)
	return ask, true
}

// enqueue hands ask to reportLoop, never waiting for it.
func (l *Loop) enqueue(ask reportAsk) {
	select {
	case l.asked <- ask:
	default:
		l.log(errors.New("too many reports asked for at once: one was dropped"))
	}
}

// parseCommand reads a message that starts with a slash. Other text asks for
// nothing.
func parseCommand(text string, now time.Time) (reportAsk, bool) {
	words := strings.Fields(strings.ToLower(text))
	if len(words) == 0 || !strings.HasPrefix(words[0], "/") {
		return reportAsk{}, false
	}
	name, _, _ := strings.Cut(words[0], "@")
	switch name {
	case "/" + askStatus:
		return reportAsk{kind: askStatus}, true
	case "/" + askQueue:
		return reportAsk{kind: askQueue, page: 1}, true
	case "/" + askProgress:
		if len(words) == 1 {
			return reportAsk{kind: askProgress, length: control.ProgressPeriod}, true
		}
		since, ok := control.PeriodTime(strings.Join(words[1:], ""), now)
		length := now.Sub(since)
		if !ok || length < time.Minute || length > longest {
			return reportAsk{note: progressHelp}, true
		}
		return reportAsk{kind: askProgress, length: length}, true
	}
	return reportAsk{note: commandList}, true
}

// A report button's data is "r:s", or "r:p:<minutes>" for progress over that
// long, ending at the tap. With "r:n:" the report is a new message, because
// the one tapped holds what the report would not: the decisions.
const (
	tapStatus   = "r:s"
	tapProgress = "r:p:"
	tapNew      = "r:n:"
)

func parseReportTap(data string, message int64) (reportAsk, bool) {
	if data == tapPinnedQueue {
		return reportAsk{kind: askQueue, page: 1}, true
	}
	if raw, ok := strings.CutPrefix(data, tapQueue); ok {
		n, err := strconv.Atoi(raw)
		return reportAsk{kind: askQueue, page: n, message: message}, err == nil && n > 0
	}
	if data == tapStatus {
		return reportAsk{kind: askStatus, message: message}, true
	}
	minutes, edits := strings.CutPrefix(data, tapProgress)
	if !edits {
		var ok bool
		if minutes, ok = strings.CutPrefix(data, tapNew); !ok {
			return reportAsk{}, false
		}
		message = 0
	}
	n, err := strconv.Atoi(minutes)
	length := time.Duration(n) * time.Minute
	if err != nil || n < 1 || n > int(longest/time.Minute) {
		return reportAsk{}, false
	}
	return reportAsk{kind: askProgress, length: length, message: message}, true
}

// page is the dashboard's page for a report, or "" with no dashboard.
func page(dashboard, hash string) string {
	if dashboard == "" {
		return ""
	}
	return strings.TrimSuffix(dashboard, "/") + "/#/" + hash
}

func dashboardRow(url string) [][]button {
	if url == "" {
		return [][]button{}
	}
	return [][]button{{{Text: "Open dashboard", URL: url}}}
}

func statusKeys(dashboard string) keyboard {
	return keyboard{Rows: append([][]button{{{Text: "Refresh", Data: tapStatus}, {Text: "Queue", Data: tapQueue + "1"}}}, dashboardRow(page(dashboard, "now"))...)}
}

// progressKeys are the buttons under r. tap is tapProgress or tapNew.
func progressKeys(r control.ProgressReport, dashboard, tap string) keyboard {
	key := func(text string, length time.Duration) button {
		minutes := min(max(1, int(length.Round(time.Minute)/time.Minute)), int(longest/time.Minute))
		return button{Text: text, Data: tap + strconv.Itoa(minutes)}
	}
	rows := [][]button{
		{key("Refresh", r.To.Sub(r.From))},
		{key("6 h", 6*time.Hour), key("24 h", 24*time.Hour), key("7 d", 7*24*time.Hour)},
	}
	return keyboard{Rows: append(rows, dashboardRow(progressPageLink(r, dashboard))...)}
}

// progressPageLink opens the dashboard's Progress page on r's period.
func progressPageLink(r control.ProgressReport, dashboard string) string {
	at := func(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }
	return page(dashboard, "progress?since="+at(r.From)+"&until="+at(r.To))
}

// reportLoop registers the commands, answers what is asked for, and between
// answers keeps the pinned status and the schedules. All of it is apart from
// Pass and tap: building a report never holds up an alert or an answer.
func (l *Loop) reportLoop(ctx context.Context) {
	l.log(l.Bot.call(ctx, "setMyCommands", map[string]any{"commands": botCommands, "scope": map[string]any{"type": "chat", "chat_id": l.Chat}}, nil))
	every := period(l.ScanEvery, 5*time.Second)
	delay := every
	next := time.NewTimer(0)
	defer next.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case ask := <-l.asked:
			l.log(l.answerReport(ctx, ask, l.now()))
		case <-next.C:
			if err := l.Reports(ctx, l.now()); err == nil {
				delay = every
			} else {
				l.log(err)
				delay = retryDelay(err, min(delay*2, time.Minute))
			}
			next.Reset(delay)
		}
	}
}

// answerReport sends, or puts in the message tapped, the report asked for as
// of now. One that fails is not tried again: the operator can ask again.
func (l *Loop) answerReport(ctx context.Context, ask reportAsk, now time.Time) error {
	out, err := l.buildReport(ctx, ask, now)
	said := ""
	if err != nil {
		said = "The report could not be read. Try again."
		if ask.callback == "" {
			_, sendErr := l.show(ctx, 0, html.EscapeString(said), noKeys)
			return errors.Join(err, sendErr)
		}
	} else if err = l.showAnswer(ctx, ask.message, out); err != nil {
		said = "Telegram did not take the report. Try again."
	}
	if ask.callback != "" {
		err = errors.Join(err, l.Bot.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": ask.callback, "text": said}, nil))
	}
	return err
}

// reportAnswer is a report asked for: its message, the one more that the decisions
// need when they do not fit in it, and those that the two tell.
type reportAnswer struct {
	text, more string
	keys       keyboard
	tells      unseen
}

// showAnswer sends out, and then records that its decisions were seen. Until
// both messages arrive the next report tells them again.
func (l *Loop) showAnswer(ctx context.Context, message int64, out reportAnswer) error {
	if _, err := l.show(ctx, message, out.text, out.keys); err != nil {
		return err
	}
	if out.more != "" {
		if _, err := l.show(ctx, 0, out.more, noKeys); err != nil {
			return err
		}
	}
	return l.seenDecisions(ctx, out.tells)
}

func (l *Loop) buildReport(ctx context.Context, ask reportAsk, now time.Time) (reportAnswer, error) {
	if ask.kind == "" {
		return reportAnswer{text: html.EscapeString(ask.note), keys: noKeys}, nil
	}
	if ask.kind == askQueue {
		q, err := l.readQueue()
		if err != nil {
			return reportAnswer{}, err
		}
		return queueAnswer(q, now.Location(), ask.page), nil
	}
	decisions, err := l.unseenDecisions(ctx, now)
	if err != nil {
		return reportAnswer{}, err
	}
	if ask.kind == askStatus {
		r, err := l.readStatus()
		if err != nil {
			return reportAnswer{}, err
		}
		return reportAnswer{text: statusMessage(r, l.Dashboard, now.Location()) + join(decisions.line()), keys: statusKeys(l.Dashboard)}, nil
	}
	r, err := l.readProgress(now.Add(-ask.length))
	if err != nil {
		return reportAnswer{}, err
	}
	return l.progressAnswer(r, decisions, now.Location()), nil
}

// progressAnswer is r with the decisions not seen yet, which it then leaves out
// of its events.
func (l *Loop) progressAnswer(r control.ProgressReport, decisions unseen, zone *time.Location) reportAnswer {
	told := map[int]bool{}
	for _, d := range decisions.taken {
		told[d.ID] = true
	}
	r.Events = slices.DeleteFunc(r.Events, func(e control.ProgressEvent) bool { return e.Kind == control.ProgressDecision && told[e.Update] })
	body := progressSections(r, l.Dashboard, zone)
	out := reportAnswer{text: join(body), keys: progressKeys(r, l.Dashboard, tapProgress), tells: decisions}
	if len(decisions.taken) == 0 {
		return out
	}
	list, whole := decisionSections(decisions.taken, l.Dashboard, decisions.last.Unconfirmed)
	if both := slices.Concat(body, []section{{text: "\n\n"}}, list); whole && size(both) <= MessageLimit {
		out.text, out.keys = join(both), progressKeys(r, l.Dashboard, tapNew)
		return out
	}
	out.more = join(list)
	return out
}

func (l *Loop) readStatus() (statusReport, error) {
	out, err := l.Service.Execute(operator, control.Request{Op: control.OpStatus})
	if err != nil {
		return statusReport{}, err
	}
	r := statusReport{StatusReport: *out.Status, queue: "Queue · unavailable"}
	if q, err := l.readQueue(); err == nil {
		r.queue = queueSummary(q)
	} else {
		l.log(err)
	}
	return r, nil
}

func (l *Loop) readProgress(since time.Time) (control.ProgressReport, error) {
	out, err := l.Service.Execute(operator, control.Request{Op: control.OpProgress, Since: since})
	if err != nil {
		return control.ProgressReport{}, err
	}
	return *out.Progress, nil
}

// show sends text silently, or puts it in message when that is not 0, and is
// the message's ID. When Telegram refuses the address a button opens, the
// button goes and the address ends the text.
func (l *Loop) show(ctx context.Context, message int64, text string, keys keyboard) (int64, error) {
	put := func(text string, keys keyboard) (int64, error) {
		if message != 0 {
			return message, l.editKeys(ctx, message, text, keys)
		}
		return l.send(ctx, text, keys, true)
	}
	id, err := put(text, keys)
	var refused *apiError
	if errors.As(err, &refused) && refused.BadLink {
		plainKeys := keyboard{Rows: slices.DeleteFunc(slices.Clone(keys.Rows), func(row []button) bool { return row[0].URL != "" })}
		return put(text+"\n\n"+html.EscapeString(l.Dashboard), plainKeys)
	}
	return id, err
}
