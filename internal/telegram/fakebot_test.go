package telegram

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type botServer struct {
	mu       sync.Mutex
	calls    map[string][]map[string]any
	failures map[string]int
	updates  []Incoming
	next     int
	onCall   func(string, map[string]any)
	// code is the error a failure answers with: 500 when unset.
	code int
	// unparsed is how many HTML messages to refuse as unparsable; plain
	// counts the plain-text messages sent after a refusal.
	unparsed, plain int
	// gone are the messages the operator deleted.
	gone map[float64]bool
	// badLink refuses each message with a button that opens an address.
	badLink bool
	// lost is how many calls of a method take effect, though their replies fail.
	lost map[string]int
	// shows is what each message in the chat reads now.
	shows map[int64]shownMessage
}

// shownMessage is a message as the operator sees it.
type shownMessage struct {
	text   string
	silent bool
	keys   []button
}

// takes has the chat show what method did, and is the message it is about.
func (f *botServer) takes(method string, body map[string]any) int64 {
	id, _ := body["message_id"].(float64)
	if method == "sendMessage" {
		f.next++
		id = float64(f.next)
	}
	if method != "sendMessage" && method != "editMessageText" && method != "editMessageReplyMarkup" {
		return int64(id)
	}
	m := f.shows[int64(id)]
	if text, ok := body["text"].(string); ok {
		m.text = text
	}
	if silent, ok := body["disable_notification"].(bool); ok {
		m.silent = silent
	}
	var keys keyboard
	data, _ := json.Marshal(body["reply_markup"])
	_ = json.Unmarshal(data, &keys)
	m.keys = nil
	for _, row := range keys.Rows {
		m.keys = append(m.keys, row...)
	}
	f.shows[int64(id)] = m
	return int64(id)
}

func (f *botServer) setFailures(method string, count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failures[method] = count
}

// offset is the offset of the bot's ith poll. A cancelled poll's handler can
// outlive the loop that made it, so the calls are read under the lock.
func (f *botServer) offset(i int) float64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls["getUpdates"][i]["offset"].(float64)
}

func fakeBot(t *testing.T) (Bot, *botServer) {
	t.Helper()
	f := &botServer{calls: map[string][]map[string]any{}, failures: map[string]int{}, lost: map[string]int{}, shows: map[int64]shownMessage{}, next: 10}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		method := strings.TrimPrefix(r.URL.Path, "/bottoken/")
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		f.calls[method] = append(f.calls[method], body)
		if f.onCall != nil {
			f.onCall(method, body)
		}
		w.Header().Set("Content-Type", "application/json")
		if method == "sendMessage" || method == "editMessageText" {
			// Every send and edit turns previews off, and is HTML unless it
			// follows a refusal of its HTML.
			previews, _ := body["link_preview_options"].(map[string]any)
			if previews["is_disabled"] != true {
				t.Errorf("%s with previews on: %v", method, body)
			}
			switch {
			case body["parse_mode"] == "HTML" && f.unparsed > 0:
				f.unparsed--
				f.plain++
				_, _ = fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities: unexpected end tag"}`)
				return
			case body["parse_mode"] == "HTML":
			case f.plain > 0:
				f.plain--
			default:
				t.Errorf("%s is not HTML: %v", method, body)
			}
		}
		if id, _ := body["message_id"].(float64); f.gone[id] {
			_, _ = fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: message to edit not found"}`)
			return
		}
		if keys, _ := json.Marshal(body["reply_markup"]); f.badLink && strings.Contains(string(keys), `"url":`) {
			_, _ = fmt.Fprint(w, `{"ok":false,"error_code":400,"description":"Bad Request: inline keyboard button URL 'http://box:7332/#/now' is invalid: Wrong HTTP URL"}`)
			return
		}
		if f.failures[method] > 0 {
			f.failures[method]--
			_, _ = fmt.Fprintf(w, `{"ok":false,"error_code":%d}`, cmp.Or(f.code, 500))
			return
		}
		var result any = true
		message := f.takes(method, body)
		if f.lost[method] > 0 {
			f.lost[method]--
			_, _ = fmt.Fprint(w, `{"ok":false,"error_code":502}`)
			return
		}
		switch method {
		case "sendMessage":
			result = map[string]int64{"message_id": message}
		case "getUpdates":
			result = f.updates
			f.updates = nil
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	}))
	t.Cleanup(server.Close)
	return Bot{Token: "token", BaseURL: server.URL, HTTP: server.Client()}, f
}
