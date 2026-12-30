package controlrun

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/telegram"
)

// phone is the operator's chat with the bot, behind a Bot API: what each
// message shows now, and the taps the bot has yet to be given.
type phone struct {
	mu    sync.Mutex
	next  int64
	texts map[int64]string
	// buttons are each message's, by their text: the data or address of each.
	buttons map[int64]map[string]string
	taps    []map[string]any
	toasts  []string
}

func (p *phone) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Message int64  `json:"message_id"`
		Text    string `json:"text"`
		Offset  int64  `json:"offset"`
		Keys    struct {
			Rows [][]struct {
				Text, URL string
				Data      string `json:"callback_data"`
			} `json:"inline_keyboard"`
		} `json:"reply_markup"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	p.mu.Lock()
	defer p.mu.Unlock()
	var result any = true
	switch path.Base(r.URL.Path) {
	case "sendMessage", "editMessageText":
		if body.Message == 0 {
			p.next++
			body.Message = p.next
		}
		p.texts[body.Message], p.buttons[body.Message] = body.Text, map[string]string{}
		for _, row := range body.Keys.Rows {
			for _, b := range row {
				p.buttons[body.Message][b.Text] = b.Data + b.URL
			}
		}
		result = map[string]int64{"message_id": body.Message}
	case "answerCallbackQuery":
		p.toasts = append(p.toasts, body.Text)
	case "getUpdates":
		// A tap stays until a later poll's offset has passed it.
		for len(p.taps) > 0 && p.taps[0]["update_id"].(int64) < body.Offset {
			p.taps = p.taps[1:]
		}
		result = append([]map[string]any{}, p.taps...)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
}

// tap taps the button of the message that holds text, twice over, as when the
// first delivery's confirmation is lost.
func (p *phone) tap(t *testing.T, text, button string) {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, shows := range p.texts {
		data := p.buttons[id][button]
		if !strings.Contains(shows, text) || data == "" {
			continue
		}
		for range 2 {
			p.next++
			p.taps = append(p.taps, map[string]any{"update_id": p.next, "callback_query": map[string]any{"id": fmt.Sprint("tap on ", id, " ", button), "data": data,
				"message": map[string]any{"message_id": id, "chat": map[string]any{"id": 99}}}})
		}
		return
	}
	t.Fatalf("no message holds %q and a button %q: %v %v", text, button, p.texts, p.buttons)
}

// shows waits for a message that holds text, and is its buttons.
func (p *phone) shows(t *testing.T, text string) map[string]string {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		p.mu.Lock()
		for id, shows := range p.texts {
			if strings.Contains(shows, text) {
				defer p.mu.Unlock()
				return p.buttons[id]
			}
		}
		texts := fmt.Sprint(p.texts, p.toasts)
		p.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatalf("no message holds %q: %s", text, texts)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// A tap on an alert opens a session on a host beside the task's own, its link
// comes to the phone, and it is closed from there once the problem is over.
func TestAHelperIsStartedAndClosedFromAPhone(t *testing.T) {
	t.Parallel()
	l := newAssistLoop(t)
	pass(t, l.c)
	pass(t, l.c) // the task's own session runs
	p := &phone{texts: map[int64]string{}, buttons: map[int64]map[string]string{}}
	server := httptest.NewServer(p)
	t.Cleanup(server.Close)
	bot := telegram.Loop{Service: l.c.Service, Bot: telegram.Bot{Token: "token", BaseURL: server.URL, HTTP: server.Client()}, Chat: 99,
		ScanEvery: 5 * time.Millisecond, PollEvery: 5 * time.Millisecond}
	ctx, cancel := context.WithCancel(t.Context())
	var running sync.WaitGroup
	running.Go(func() { bot.Run(ctx) })
	t.Cleanup(running.Wait)
	t.Cleanup(cancel)

	p.shows(t, "Stuck: recovery")
	p.tap(t, "Stuck: recovery", "Start remote session")
	p.shows(t, "Remote session")
	l.pass() // asks the host
	l.pass() // reads its address
	id := l.dev.opened[0].Name
	if got := p.shows(t, "Connected on devbox")["Open session"]; got != "https://apps.example/"+id {
		t.Errorf("the button opens %q", got)
	}
	l.settleIncident()
	p.shows(t, "No longer stuck")
	p.shows(t, "has ended")
	p.tap(t, "Remote session", "Close session")
	p.shows(t, "Closing it.")
	l.pass()
	if left := p.shows(t, "The session ended: closed by the operator."); len(left) != 0 {
		t.Errorf("a closed session keeps the buttons %v", left)
	}
	// The message shows the end before the record of it is kept.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		var kept []control.AssistCard
		inTx(t, l.c.Service.Store, func(tx *control.Tx) { kept = tx.AssistCards() })
		if len(kept) == 1 && kept[0].Settled {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("messages on helpers: %+v", kept)
		}
	}
	cancel()
	running.Wait()
	if len(l.dev.opened) != 1 || len(l.dev.closed) != 1 || l.dev.closed[0].Name != id || len(l.dev.typed) != 0 || len(l.dev.released) != 0 || l.dev.calls != 1 {
		t.Errorf("opened %d, closed %+v, typed %v, released %v, started the task %d times", len(l.dev.opened), l.dev.closed, l.dev.typed, l.dev.released, l.dev.calls)
	}
	st, err := snapshotOf(l.c.Service.Store)
	if err != nil || len(st.Attempts) != 1 || st.Items["t3"].State != "running" {
		t.Errorf("the task: %+v, %d attempts, %v", st.Items["t3"], len(st.Attempts), err)
	}
}
