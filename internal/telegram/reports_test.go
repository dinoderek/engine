package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// told is one sendMessage or editMessageText as a test reads it.
type told struct {
	message float64 // the message edited, 0 for a send
	text    string  // as the operator reads it
	keys    string  // the buttons' data and addresses
	silent  bool
}

// told lists the calls of method so far, checking each text's HTML and size.
func (f *botServer) told(t *testing.T, method string) []told {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []told
	for _, c := range f.calls[method] {
		text, _ := c["text"].(string)
		if c["parse_mode"] == "HTML" {
			balanced(t, text)
		}
		if n := units(plain(text)); n > MessageLimit {
			t.Errorf("a message of %d characters", n)
		}
		raw, _ := json.Marshal(c["reply_markup"])
		var keys keyboard
		_ = json.Unmarshal(raw, &keys)
		var said []string
		for _, row := range keys.Rows {
			for _, b := range row {
				said = append(said, b.Data+b.URL)
			}
		}
		id, _ := c["message_id"].(float64)
		out = append(out, told{id, plain(text), strings.Join(said, " "), c["disable_notification"] == true})
	}
	return out
}

func (f *botServer) count(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls[method])
}

func message(id int64, chat int64, text string) Incoming {
	m := &Message{ID: id, Text: text}
	m.Chat.ID = chat
	return Incoming{ID: id, Message: m}
}

func reportTap(id string, chat, on int64, data string) Incoming {
	m := &Message{ID: on}
	m.Chat.ID = chat
	return Incoming{ID: 1, Callback: &Callback{ID: id, Data: data, Message: m}}
}

// ask answers u as the loop does, and reports whether it asked for a report.
func (r *digestRig) ask(u Incoming) bool {
	r.t.Helper()
	ask, ok := r.l.reportAsked(u, r.now)
	if ok {
		if err := r.l.answerReport(r.t.Context(), ask, r.now); err != nil {
			r.t.Fatal(err)
		}
	}
	return ok
}

func TestEachCommandAnswersInThePairedChat(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	const dash = "https://dashboard.test/#/"
	periods := " r:p:360 r:p:1440 r:p:10080 "
	for i, c := range []struct{ text, says, keys string }{
		{"/status", "Status · 08:00", "r:s r:q:1 " + dash + "now"},
		{"/STATUS@engine_bot now", "Status · 08:00", "r:s r:q:1 "},
		{"/QUEUE@engine_bot", "Queue · 08:00:00", "r:q:1 r:s r:p:1440"},
		{"/progress", "Last 24 h · to 08:00", "r:p:1440" + periods + dash + "progress?since=2026-11-06T03:00:00Z&until=2026-11-07T03:00:00Z"},
		{"/progress 12h", "Last 12 h · to 08:00", "r:p:720" + periods},
		{"/progress 90 m", "Last 1 h 30 min", "r:p:90" + periods},
		{"/progress 7D", "Last 7 days · to 7 Nov 08:00", "r:p:10080" + periods},
		{"/progress 31d", "Last 31 days", "r:p:44640" + periods},
		{"/progress 32d", "Give a length of time up to 31 days", ""},
		{"/progress soon", "Give a length of time", ""},
		{"/progress 30s", "Give a length of time", ""},
		{"/start", "Commands: /status, /queue, /progress, /progress 12h", ""},
		{"/", "Commands: ", ""},
	} {
		if !r.ask(message(int64(100+i), 99, c.text)) {
			t.Errorf("%q asked for nothing", c.text)
			continue
		}
		sent := r.f.told(t, "sendMessage")
		if len(sent) != i+1 {
			t.Fatalf("%q sent %d messages", c.text, len(sent)-i)
		}
		if got := sent[i]; !strings.Contains(got.text, c.says) || !strings.HasPrefix(got.keys, c.keys) || !got.silent {
			t.Errorf("%q answered %+v", c.text, got)
		}
	}
	if got := r.f.told(t, "sendMessage")[11].text; strings.Contains(got, "\n") {
		t.Errorf("the list of commands is not one line: %q", got)
	}
}

func TestOnlyThePairedChatAsks(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	q := ask(t, r.l, r.plan)
	for name, u := range map[string]Incoming{
		"another chat's command": message(1, 98, "/status"),
		"another chat's queue":   message(2, 98, "/queue"),
		"another chat's page":    reportTap("q", 98, 11, "r:q:1"),
		"invalid page":           reportTap("bad", 99, 11, "r:q:0"),
		"another chat's unknown": message(2, 98, "/help"),
		"another chat's tap":     reportTap("a", 98, 11, "r:s"),
		"other text":             message(3, 99, "yes"),
		"no text":                message(4, 99, ""),
		"a tap on nothing":       {ID: 1, Callback: &Callback{ID: "b", Data: "r:s"}},
		"a tap without an ID":    reportTap("", 99, 11, "r:s"),
		"an unknown button":      reportTap("c", 99, 11, "r:x"),
		"no length":              reportTap("d", 99, 11, "r:p:"),
		"a length too long":      reportTap("e", 99, 11, "r:p:44641"),
		"a length of nothing":    reportTap("f", 99, 11, "r:p:0"),
	} {
		if r.ask(u) {
			t.Errorf("%s asked for a report", name)
		}
	}
	if len(r.f.calls) != 0 {
		t.Errorf("something was answered: %v", r.f.calls)
	}
	if open := command(t, r.l.Service, control.Request{Op: "inbox"}).Updates; len(open) != 1 || open[0].ID != q.ID {
		t.Errorf("text answered the question: %+v", open)
	}
}

// Each button edits the message it is on; a tap or command that Telegram
// delivers again asks for nothing more.
func TestAButtonRefreshesItsMessage(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	for i, c := range []struct{ data, says string }{{"r:s", "Status · 08:0"}, {"r:p:360", "Last 6 h · to 08:0"}, {"r:p:10080", "Last 7 days"}, {"r:p:720", "Last 12 h"}} {
		r.at(7, 8, i)
		tap := reportTap(c.data, 99, 41, c.data)
		if !r.ask(tap) || r.ask(tap) {
			t.Fatalf("%s: not answered exactly once", c.data)
		}
		edits := r.f.told(t, "editMessageText")
		if len(edits) != i+1 || edits[i].message != 41 || !strings.Contains(edits[i].text, c.says) || !strings.HasPrefix(edits[i].keys, c.data) {
			t.Errorf("%s: edits %+v", c.data, edits)
		}
	}
	if r.f.count("answerCallbackQuery") != 4 || r.f.count("sendMessage") != 0 {
		t.Errorf("calls %v", r.f.calls)
	}
	if !r.ask(message(7, 99, "/status")) || r.ask(message(7, 99, "/status")) {
		t.Error("a command delivered twice was not answered exactly once")
	}
	// Under a report that holds the decisions, a button leaves it as it is.
	r.ask(reportTap("new", 99, 41, "r:n:1440"))
	if r.f.count("editMessageText") != 4 || r.f.count("sendMessage") != 2 {
		t.Error("the report with the decisions was edited")
	}
}

func TestAReportThatFailsSaysSo(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	r.f.setFailures("editMessageText", 1)
	answer := func(u Incoming) error {
		ask, _ := r.l.reportAsked(u, r.now)
		return r.l.answerReport(t.Context(), ask, r.now)
	}
	if err := answer(reportTap("a", 99, 41, "r:s")); err == nil {
		t.Error("a failed edit passed")
	}
	if err := r.l.Service.Store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := answer(reportTap("b", 99, 41, "r:p:60")); err == nil {
		t.Error("a failed read passed")
	}
	if err := answer(message(5, 99, "/status")); err == nil {
		t.Error("a failed read passed")
	}
	said := r.f.told(t, "answerCallbackQuery")
	if len(said) != 2 || !strings.HasPrefix(said[0].text, "Telegram did not take") || !strings.HasPrefix(said[1].text, "The report could not be read") {
		t.Errorf("the taps were told %+v", said)
	}
	if sent := r.f.told(t, "sendMessage"); len(sent) != 1 || !strings.HasPrefix(sent[0].text, "The report could not be read") {
		t.Errorf("the command was told %+v", sent)
	}
}

// Telegram refuses a button that opens an address it cannot resolve, such as
// a bare host name: the report goes without it, naming the address.
func TestARefusedDashboardButtonBecomesText(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	r.f.badLink = true
	r.ask(message(1, 99, "/status"))
	sent := r.f.told(t, "sendMessage")
	if len(sent) != 2 || sent[1].keys != "r:s r:q:1" || !strings.HasSuffix(sent[1].text, "\n\nhttps://dashboard.test") {
		t.Fatalf("sent %+v", sent)
	}
	r.l.Dashboard = ""
	r.ask(message(2, 99, "/progress"))
	if sent = r.f.told(t, "sendMessage"); len(sent) != 3 || strings.Contains(sent[2].keys+sent[2].text, "http") {
		t.Fatalf("with no dashboard: %+v", sent[2:])
	}
}

// running starts the loop on r, handing it updates, and returns its stop.
func (r *digestRig) running(updates ...Incoming) (stop func()) {
	r.f.mu.Lock()
	r.f.updates = updates
	r.f.mu.Unlock()
	r.l.ScanEvery, r.l.PollEvery = 5*time.Millisecond, 5*time.Millisecond
	ctx, cancel := context.WithCancel(r.t.Context())
	done := make(chan struct{})
	go func() { defer close(done); r.l.Run(ctx) }()
	stop = sync.OnceFunc(func() { cancel(); <-done })
	r.t.Cleanup(stop)
	return stop
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no %s", what)
		}
	}
}

// While a report is being built, an answer is taken and an alert goes out.
func TestASlowReportHoldsUpNoAnswerAndNoAlert(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	q := ask(t, r.l, r.plan)
	pass(t, r.l, r.now)
	building, release := make(chan struct{}), make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	defer free()
	started := sync.OnceFunc(func() { close(building) })
	r.l.Service.StatusPass = func() control.StatusPass {
		started()
		<-release
		return control.StatusPass{}
	}
	stop := r.running(message(500, 99, "/queue"))
	<-building
	c := callback(q, 11, 99, "during")
	r.f.mu.Lock()
	r.f.updates = []Incoming{{ID: 501, Callback: &c}}
	r.f.mu.Unlock()
	eventually(t, "answer", func() bool { return r.f.count("answerCallbackQuery") == 1 })
	ask(t, r.l, r.plan)
	eventually(t, "alert", func() bool { return r.f.count("sendMessage") == 2 })
	for _, m := range r.f.told(t, "sendMessage") {
		if strings.Contains(m.text, "Queue") {
			t.Fatal("the report was not being built")
		}
	}
	free()
	eventually(t, "report", func() bool { return r.f.count("sendMessage") == 3 })
	stop()
	if _, offset, err := r.l.Service.Store.TelegramState(); err != nil || offset != 502 {
		t.Errorf("offset %d, %v", offset, err)
	}
}

func TestTheCommandsAreRegisteredAndAFailureStopsNothing(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	r.f.setFailures("setMyCommands", 1)
	var mu sync.Mutex
	var logged []string
	r.l.Logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		logged = append(logged, fmt.Sprintf(format, args...))
	}
	stop := r.running(message(500, 99, "/status"))
	eventually(t, "report", func() bool { return r.f.count("sendMessage") == 1 })
	stop()
	mu.Lock()
	defer mu.Unlock()
	if len(logged) == 0 || !strings.Contains(logged[0], "500") {
		t.Errorf("logged %q", logged)
	}
	r.f.mu.Lock()
	calls := r.f.calls["setMyCommands"]
	r.f.mu.Unlock()
	if raw, _ := json.Marshal(calls); len(calls) != 1 || !strings.Contains(string(raw), `"command":"status"`) || !strings.Contains(string(raw), `"command":"queue"`) || !strings.Contains(string(raw), `"command":"progress"`) || !strings.Contains(string(raw), `"chat_id":99`) {
		t.Errorf("registered %s", raw)
	}
}

func TestTooManyRequestsAreDroppedNotWaitedFor(t *testing.T) {
	t.Parallel()
	l := Loop{Chat: 99, asked: make(chan reportAsk, 1)}
	var logged []string
	l.Logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
	l.enqueue(reportAsk{kind: askStatus})
	l.enqueue(reportAsk{kind: askStatus})
	if len(l.asked) != 1 || len(logged) != 1 || !slices.ContainsFunc(logged, func(s string) bool { return strings.Contains(s, "dropped") }) {
		t.Errorf("%d kept, logged %q", len(l.asked), logged)
	}
}
