package telegram

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// sayAs has actor tell the operator body on item.
func sayAs(t *testing.T, l *Loop, actor control.Actor, item, body string) control.Update {
	t.Helper()
	out, err := l.Service.Execute(actor, control.Request{Op: "say", ID: item, Recipient: "operator", Body: body, Key: control.Secret()})
	if err != nil {
		t.Fatal(err)
	}
	return out.Updates[0]
}

var (
	coordinatorActor = control.Actor{Name: "coordinator", Role: "coordinator"}
	// agentActor writes as a session does: an author that is neither the
	// coordinator nor the operator.
	agentActor = control.Actor{Name: "a7", Role: "operator"}
)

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

func TestAnAgentsMessageIsSentAloneAndSilentWhileNoticesShareADigest(t *testing.T) {
	l, f, plan := testLoop(t)
	sayAs(t, l, coordinatorActor, plan, "First notice.")
	agent := sayAs(t, l, agentActor, plan, "Ruling (risk: review): Keep it.\nUser notices: nothing.\nAlternative: drop it.\nIf wrong: a PR.")
	sayAs(t, l, coordinatorActor, plan, "Second notice.")
	pass(t, l, instant)
	sent := f.calls["sendMessage"]
	if len(sent) != 2 {
		t.Fatalf("sent %v", sent)
	}
	alone, digest := sent[0], sent[1]
	if alone["disable_notification"] != true || !strings.HasPrefix(alone["text"].(string), "ℹ️ <b>Rulings</b> · b-p2 Plan · 1 ruling\n<b>Ruling (risk: review):</b> Keep it.") ||
		!strings.HasSuffix(alone["text"].(string), "\n\nhttps://dashboard.test") || strings.Contains(alone["text"].(string), "notice.") {
		t.Fatalf("alone %v", alone)
	}
	text := digest["text"].(string)
	if digest["disable_notification"] != true || !strings.HasPrefix(text, "ℹ️ <b>Engine notices</b>") ||
		!strings.Contains(text, "First notice.") || !strings.Contains(text, "Second notice.") || strings.Contains(text, "Ruling") {
		t.Fatalf("digest %v", digest)
	}
	command(t, l.Service, control.Request{Op: "ack", ReplyTo: agent.ID})
	pass(t, l, instant.Add(time.Minute))
	edits := f.calls["editMessageText"]
	if len(edits) != 1 || edits[0]["text"] != "✓ "+alone["text"].(string) || edits[0]["message_id"] != float64(11) {
		t.Fatalf("edits %v", edits)
	}
}

// Deliveries stored before messages were HTML hold plain text; an edit
// escapes it before adding the status.
func TestAnEditOfAStoredPlainDeliveryStaysValidHTML(t *testing.T) {
	l, f, plan := testLoop(t)
	q := ask(t, l, plan)
	note := sayAs(t, l, coordinatorActor, plan, "note")
	agent := sayAs(t, l, agentActor, plan, "agent")
	pass(t, l, instant)
	old := []control.TelegramDelivery{
		{Update: q.ID, Message: 11, Text: "p2 Plan\nClass: product\n\nQuestion <plain> & </blockquote>"},
		{Update: note.ID, Message: 12, Text: "p2 Plan\nnote <b>"},
		{Update: agent.ID, Message: 13, Text: "p2 Plan\nagent"},
	}
	if err := l.Service.Store.SaveTelegram(old, 0, time.Time{}); err != nil {
		t.Fatal(err)
	}
	command(t, l.Service, control.Request{Op: "resolve", ReplyTo: q.ID, Body: "a < b"})
	command(t, l.Service, control.Request{Op: "ack", ReplyTo: note.ID})
	command(t, l.Service, control.Request{Op: "ack", ReplyTo: agent.ID})
	pass(t, l, instant)
	edits := map[float64]string{}
	for _, e := range f.calls["editMessageText"] {
		edits[e["message_id"].(float64)] = e["text"].(string)
		balanced(t, e["text"].(string))
	}
	if edits[11] != "p2 Plan\nClass: product\n\nQuestion &lt;plain&gt; &amp; &lt;/blockquote&gt;\n\n✅ Answered: a &lt; b" {
		t.Errorf("question edit %q", edits[11])
	}
	if edits[12] != "ℹ️ <b>Engine notices</b>\n\n✓ p2 Plan\nnote &lt;b&gt;" {
		t.Errorf("digest edit %q", edits[12])
	}
	// An agent's message shared a digest before; it keeps the digest's title.
	if edits[13] != "ℹ️ <b>Engine notices</b>\n\n✓ p2 Plan\nagent" {
		t.Errorf("old agent digest edit %q", edits[13])
	}
}

func TestAMessageOverTheLimitEndsWithTheDashboardPointer(t *testing.T) {
	l, f, plan := testLoop(t)
	command(t, l.Service, control.Request{Op: "ask", ID: plan, Choices: []string{"yes"},
		Parts: control.Parts{Lead: "Ship it?", Detail: strings.Repeat("evidence ", 120)}})
	sayAs(t, l, coordinatorActor, plan, "Long notice.\n\n"+strings.Repeat("<tail> ", 1000))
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
