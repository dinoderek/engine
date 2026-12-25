package telegram

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

var coordinatorActor = control.Actor{Name: "coordinator", Role: "coordinator"}

func TestAParseRefusalIsResentAsPlainText(t *testing.T) {
	l, f, plan := testLoop(t)
	ask(t, l, plan)
	f.mu.Lock()
	f.unparsed = 1
	f.mu.Unlock()
	pass(t, l, instant)
	sent := f.calls["sendMessage"]
	if len(sent) != 2 || sent[1]["parse_mode"] != nil || sent[1]["text"] != plain(sent[0]["text"].(string)) {
		t.Fatalf("sent %v", sent)
	}
	if !strings.Contains(sent[1]["text"].(string), "Question <plain>") || sent[1]["reply_markup"] == nil {
		t.Fatalf("plain text %q", sent[1]["text"])
	}
	rows, _, _, _ := deliveries(l.Service.Store)
	if len(rows) != 1 || rows[0].Message == 0 {
		t.Fatalf("rows %+v", rows)
	}
}

// Commentary stays on its thread: the coordinator's notices of every kind
// but a plan's completion, and an agent's messages to the operator.
func TestCommentaryIsNeverSent(t *testing.T) {
	l, f, plan := testLoop(t)
	if err := l.Service.Store.Write(t.Context(), func(tx *control.Tx) error {
		for _, kind := range control.NoticeKinds {
			if kind != control.NoticePlanComplete {
				tx.AppendUpdate(coordinatorActor, control.Request{ID: plan, Recipient: "operator", Parts: control.Parts{Notice: kind}}, "say", "Note.", instant)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	say(t, l, plan, "Ruling (risk: review): Keep it.")
	pass(t, l, instant)
	if rows, _, _, _ := deliveries(l.Service.Store); len(f.calls) != 0 || len(rows) != 0 {
		t.Fatalf("calls %+v, deliveries %+v", f.calls, rows)
	}
}

// A question stored before messages were HTML holds plain text; an edit
// escapes it before adding the status.
func TestAnEditOfAStoredPlainDeliveryStaysValidHTML(t *testing.T) {
	l, f, plan := testLoop(t)
	q := ask(t, l, plan)
	pass(t, l, instant)
	old := []control.TelegramDelivery{{Update: q.ID, Message: 11, Text: "p2 Plan\nClass: product\n\nQuestion <plain> & </blockquote>"}}
	if err := l.Service.Store.SaveTelegram(old, 0, time.Time{}); err != nil {
		t.Fatal(err)
	}
	command(t, l.Service, control.Request{Op: "resolve", ReplyTo: q.ID, Body: "a < b"})
	pass(t, l, instant)
	edits := f.calls["editMessageText"]
	if len(edits) != 1 || edits[0]["text"] != "p2 Plan\nClass: product\n\nQuestion &lt;plain&gt; &amp; &lt;/blockquote&gt;\n\n✅ Answered: a &lt; b" {
		t.Fatalf("edits %+v", edits)
	}
	balanced(t, edits[0]["text"].(string))
}

// The first pass over a store whose notices were delivered, or were waiting
// to be, retires them: it edits no message and sends none of them.
func TestDeliveredNoticesAreRetiredWithoutAnEdit(t *testing.T) {
	l, f, plan := testLoop(t)
	var old []control.TelegramDelivery
	for i := range 30 {
		u := say(t, l, plan, "note "+strconv.Itoa(i))
		d := control.TelegramDelivery{Update: u.ID, Message: int64(5 + i/10), Text: "note"}
		if i >= 20 {
			d.Message, d.Text = 0, ""
		}
		old = append(old, d)
	}
	sent, waiting := complete(t, l, plan, "t1: sent"), complete(t, l, plan, "t2: waiting")
	old = append(old, control.TelegramDelivery{Update: sent.ID, Message: 8, Text: "t1: sent"}, control.TelegramDelivery{Update: waiting.ID})
	if err := l.Service.Store.SaveTelegram(old, 0, time.Time{}); err != nil {
		t.Fatal(err)
	}
	pass(t, l, instant)
	pass(t, l, instant.Add(time.Hour))
	sends := f.calls["sendMessage"]
	if len(f.calls["editMessageText"]) != 0 || len(sends) != 1 || !strings.Contains(sends[0]["text"].(string), "t2: waiting") || strings.Contains(sends[0]["text"].(string), "note") {
		t.Fatalf("calls %+v", f.calls)
	}
	rows, _, _, _ := deliveries(l.Service.Store)
	for _, d := range rows {
		if !d.Settled {
			t.Errorf("left unsettled: %+v", d)
		}
	}
	if len(rows) != len(old) {
		t.Errorf("%d rows, want %d", len(rows), len(old))
	}
}

func TestAMessageOverTheLimitEndsWithTheDashboardPointer(t *testing.T) {
	l, f, plan := testLoop(t)
	command(t, l.Service, control.Request{Op: "ask", ID: plan, Choices: []string{"yes"},
		Parts: control.Parts{Lead: "Ship it?", Detail: strings.Repeat("evidence ", 120)}})
	complete(t, l, plan, strings.Repeat("t1: <tail>\n", 1000))
	pass(t, l, instant)
	sent := f.calls["sendMessage"]
	if len(sent) != 2 {
		t.Fatalf("sent %v", sent)
	}
	if text := sent[0]["text"].(string); strings.Contains(text, "Cut at") || !strings.HasSuffix(text, "</blockquote>\n\nhttps://dashboard.test") {
		t.Errorf("a question under the limit was cut: %q", text)
	}
	text := sent[1]["text"].(string)
	balanced(t, text)
	if !strings.HasSuffix(text, "…</blockquote>\n\nCut at "+strconv.Itoa(entryLimit)+" characters; the whole message is on the dashboard: https://dashboard.test") ||
		units(plain(text)) > MessageLimit {
		t.Errorf("cut digest ends %q", text[len(text)-200:])
	}
}

func TestPlanCompletionsShareASilentRateLimitedDigest(t *testing.T) {
	l, f, plan := testLoop(t)
	complete(t, l, plan, "t1: one")
	complete(t, l, plan, "t2: two")
	pass(t, l, instant)
	complete(t, l, plan, "t3: three")
	pass(t, l, instant.Add(59*time.Second))
	if len(f.calls["sendMessage"]) != 1 {
		t.Fatal("digest sent too early")
	}
	body := f.calls["sendMessage"][0]
	entry := "\n\n✅ <b>Plan b-p2 complete</b> · Plan · 1 task\n"
	if body["disable_notification"] != true || body["text"] != "ℹ️ <b>Engine notices</b>"+entry+"t1: one"+entry+"t2: two" {
		t.Fatal(body)
	}
	pass(t, l, instant.Add(time.Minute))
	pass(t, l, instant.Add(2*time.Minute))
	if len(f.calls["sendMessage"]) != 2 || len(f.calls["editMessageText"]) != 0 {
		t.Fatalf("calls %+v", f.calls)
	}
}
