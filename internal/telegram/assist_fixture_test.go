package telegram

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// assistRig is a stuckLoop whose task is blocked, told of in message 11, with
// what a host would report given by hand.
type assistRig struct {
	*testing.T
	l     *Loop
	f     *botServer
	task  string
	holds func(...control.Cause)
	taps  int
}

const theAlert = 11

func newAssistRig(t *testing.T, notifications string) *assistRig {
	t.Helper()
	l, f, task, holds := stuckLoop(t)
	notify(t, l, notifications)
	r := &assistRig{T: t, l: l, f: f, task: task, holds: holds}
	holds(blocked(task))
	r.pass()
	return r
}

func (r *assistRig) pass() { r.Helper(); pass(r.T, r.l, instant) }

func (r *assistRig) restart() {
	r.Helper()
	p := &followedPlan{T: r.T, l: r.l}
	p.restart()
	r.l.offers, r.l.heard = offers{}, nil
}

func (r *assistRig) shown(message int64) shownMessage {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	return r.f.shows[message]
}

// key is the data, or the address, of message's button that reads text.
func (r *assistRig) key(message int64, text string) string {
	r.Helper()
	for _, b := range r.shown(message).keys {
		if b.Text == text {
			return b.Data + b.URL
		}
	}
	return ""
}

func tapOf(message int64, data, id string) Callback {
	c := Callback{ID: id, Data: data, Message: &Message{ID: message}}
	c.Message.Chat.ID = 99
	return c
}

// tap taps message's button that reads text, and is what Telegram showed of it.
func (r *assistRig) tap(message int64, text string) string {
	r.Helper()
	data := r.key(message, text)
	if data == "" {
		r.Fatalf("message %d has no button %q: %+v", message, text, r.shown(message))
	}
	r.taps++
	return r.send(tapOf(message, data, fmt.Sprint("tap-", r.taps)))
}

func (r *assistRig) send(c Callback) string {
	r.Helper()
	tap(r.T, r.l, c)
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	said := r.f.calls["answerCallbackQuery"]
	if len(said) == 0 {
		return ""
	}
	return said[len(said)-1]["text"].(string)
}

func (r *assistRig) helpers() []control.AssistView {
	r.Helper()
	return command(r.T, r.l.Service, control.Request{Op: control.OpAssists}).Assists.Assists
}

func (r *assistRig) ok(err error) {
	r.Helper()
	if err != nil {
		r.Fatal(err)
	}
}

// opens has host box open helper id, at address.
func (r *assistRig) opens(id, address string) {
	r.Helper()
	_, err := r.l.Service.BeginAssist(id, control.AssistPlace{Host: "box", Harness: "h", Conversation: "c", Kickoff: "k", Seen: instant})
	r.ok(err)
	r.sees(id, address)
}

func (r *assistRig) sees(id, address string) {
	r.Helper()
	r.ok(r.l.Service.SawAssist(id, control.AssistSight{Window: "@7", Dir: "/w/h", Address: address, Unknown: true}))
}

// reads fails unless message's text holds each of want and has buttons keys.
func (r *assistRig) reads(when string, message int64, keys string, want ...string) {
	r.Helper()
	m := r.shown(message)
	balanced(r.T, m.text)
	var got []string
	for _, b := range m.keys {
		got = append(got, b.Text)
	}
	if strings.Join(got, ", ") != keys {
		r.Errorf("%s: buttons %q, want %q", when, got, keys)
	}
	for _, w := range want {
		if !strings.Contains(plain(m.text), w) {
			r.Errorf("%s: no %q in %q", when, w, plain(m.text))
		}
	}
}

// work is what the server holds but the helpers: items, updates, queues.
func (r *assistRig) work() string {
	r.Helper()
	var out []any
	for _, op := range []string{"list", "attempts", "inbox"} {
		out = append(out, command(r.T, r.l.Service, control.Request{Op: op, ID: map[string]string{"attempts": r.task}[op]}))
	}
	out = append(out, command(r.T, r.l.Service, control.Request{Op: "updates", ID: r.task}))
	data, err := json.Marshal(out)
	r.ok(err)
	return string(data)
}

const (
	appA = "https://apps.example/session_a"
	appB = "https://apps.example/session_b"
)
