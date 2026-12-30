package telegram

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// From one tap to the end: each state shows in the helper's own message, which
// outlives the alert, and nothing else on the server moves.
func TestAHelperIsStartedReachedAndClosedFromItsMessages(t *testing.T) {
	t.Parallel()
	for _, notifications := range []string{control.NotifyActions, control.NotifyAll} {
		r := newAssistRig(t, notifications)
		alert, work := r.shown(theAlert), r.work()
		r.reads("the alert", theAlert, startText, "Stuck: blocked")
		if said := r.tap(theAlert, startText); !strings.HasPrefix(said, "Starting") {
			t.Errorf("said %q", said)
		}
		hs := r.helpers()
		if len(hs) != 1 || hs[0].Intervention != r.task+"/blocked" {
			t.Fatalf("helpers %+v", hs)
		}
		id, card := hs[0].ID, int64(12)
		r.reads("asked for", card, "Close session", "Remote session · b-"+r.task+" Task", "Starting")
		if !r.shown(card).silent {
			t.Error("the answer to a tap rang")
		}
		r.ok(r.l.Service.AssistWaits(id, "box has no <free> slot"))
		r.pass()
		r.reads("full", card, "Close session", "Waiting for capacity", "box has no <free> slot")
		_, err := r.l.Service.BeginAssist(id, control.AssistPlace{Host: "box", Harness: "h", Conversation: "c", Kickoff: "k", Seen: instant})
		r.ok(err)
		r.pass()
		r.reads("asked of its host", card, "Close session", "Starting on box.")
		r.sees(id, "")
		r.pass()
		r.reads("with no link", card, "Close session", "no app link yet", "assist-"+id, "Next: tmux attach -t '=engine:@7'")
		r.sees(id, appA)
		r.pass()
		r.reads("connected", card, "Open session, Close session", "Connected on box.")
		r.sees(id, appB)
		r.pass()
		if got := r.key(card, "Open session"); got != appB {
			t.Errorf("after the link changed the button opens %q", got)
		}
		if got := r.shown(theAlert); got.text != alert.text || !slices.Equal(got.keys, alert.keys) {
			t.Errorf("the alert reads %+v, not %+v", got, alert)
		}
		if got := r.work(); got != work {
			t.Errorf("the work changed:\n%s\nnot\n%s", got, work)
		}
		r.holds()
		r.pass()
		r.reads("the alert once it cleared", theAlert, "", "No longer stuck")
		r.reads("after its problem", card, "Open session, Close session", "Connected on box.", "has ended")
		if said := r.tap(card, "Close session"); said != "Closing the session." {
			t.Errorf("said %q", said)
		}
		r.reads("closing", card, "", "Closing it.")
		r.ok(r.l.Service.AssistClosed(id, "2 changed files"))
		r.pass()
		r.reads("closed", card, "", "The session ended: closed by the operator.", "/w/h on box still holds 2 changed files")
		r.f.mu.Lock()
		edits := len(r.f.calls["editMessageText"])
		r.f.mu.Unlock()
		r.pass()
		r.pass()
		r.f.calledWith(t, "once it is over", 2, edits)
	}
}

// However often taps come, and whatever was lost meanwhile, there is one helper
// and one message on it.
func TestRepeatedTapsReachOneHelper(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	c := tapOf(theAlert, r.key(theAlert, startText), "same")
	r.send(c)
	r.send(c)
	r.restart()
	r.send(c)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			if err := r.l.tap(context.Background(), tapOf(theAlert, c.Data, fmt.Sprint("at-once-", i))); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Go(func() {
		if err := r.l.Pass(context.Background(), instant); err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
	if said := r.tap(theAlert, startText); !strings.Contains(said, "already") {
		t.Errorf("said %q", said)
	}
	if hs := r.helpers(); len(hs) != 1 {
		t.Errorf("helpers %+v", hs)
	}
	r.f.calledWith(t, "the alert and one message", 2, len(r.f.calls["editMessageText"]))

	// The same tap delivered after the problem ended is still the first one.
	r.holds()
	r.pass()
	r.send(c)
	if hs := r.helpers(); len(hs) != 1 {
		t.Errorf("after the problem: helpers %+v", hs)
	}
}

// A tap counts only in the paired chat, on the message engine sent, with the
// data it holds now.
func TestATapThatIsNotOfACurrentMessageStartsAndClosesNothing(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	start := r.key(theAlert, startText)
	foreign := tapOf(theAlert, start, "foreign")
	foreign.Message.Chat.ID = 98
	if said := r.send(foreign); said != "" {
		t.Errorf("another chat was told %q", said)
	}
	nameless := tapOf(theAlert, start, "")
	r.send(nameless)
	crafted := []Callback{tapOf(99, start, "a"), tapOf(theAlert, "a:s:g999", "b"), tapOf(theAlert, "a:s:", "c"), tapOf(theAlert, "a:s:g1; engine merge", "d"),
		tapOf(theAlert, "a:c:h1", "e"), tapOf(theAlert, "a:c:", "f")}
	for _, c := range crafted {
		if said := r.send(c); said != staleTap {
			t.Errorf("%s on %d was told %q", c.Data, c.Message.ID, said)
		}
	}
	if hs := r.helpers(); len(hs) != 0 {
		t.Fatalf("helpers %+v", hs)
	}

	r.tap(theAlert, startText)
	id := r.helpers()[0].ID
	for _, c := range []Callback{tapOf(theAlert, tapClose+id, "g"), tapOf(12, tapClose+"h999", "h"), tapOf(12, start, "i")} {
		if said := r.send(c); said != staleTap {
			t.Errorf("%s on %d was told %q", c.Data, c.Message.ID, said)
		}
	}
	if got := r.helpers()[0]; got.State != control.AssistWaiting {
		t.Errorf("the helper is %s", got.State)
	}

	// The problem ended and is not told of yet, then it is, then it is another.
	r.tap(12, "Close session")
	r.holds()
	if said := r.send(tapOf(theAlert, start, "late")); !strings.Contains(said, "does not stand any more") {
		t.Errorf("on a problem that ended: %q", said)
	}
	r.pass()
	if said := r.send(tapOf(theAlert, start, "later")); said != staleTap {
		t.Errorf("on an alert that cleared: %q", said)
	}
	r.holds(blocked(r.task))
	pass(t, r.l, instant.Add(time.Hour))
	if again := r.key(13, startText); again == "" || again == start {
		t.Errorf("the next alert offers %q, the first %q", again, start)
	}
	if said := r.send(tapOf(13, start, "old generation")); said != staleTap {
		t.Errorf("with the first's generation: %q", said)
	}
	if hs := r.helpers(); len(hs) != 1 {
		t.Errorf("helpers %+v", hs)
	}
}

// A question keeps its choices beside the start button; its answer ends both,
// and leaves the helper and its message.
func TestAQuestionsAnswerLeavesItsHelper(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	r.holds()
	r.pass()
	q := ask(t, r.l, command(t, r.l.Service, control.Request{Op: "get", ID: r.task}).Item.Plan)
	r.pass()
	r.reads("the question", 12, "yes, no, "+startText)
	if got := r.key(12, "yes"); got != callbackData(q.ID, 0) {
		t.Errorf("its first choice sends %q", got)
	}

	// One sent before there was such a button gets it, and keeps its text.
	text := r.shown(12).text
	r.ok(r.l.Service.Store.Write(t.Context(), func(tx *control.Tx) error { tx.DropStartButton(12); return nil }))
	r.f.setFailures("editMessageReplyMarkup", 1)
	if err := r.l.Pass(t.Context(), instant); err == nil {
		t.Error("a failed edit was not reported")
	}
	r.pass()
	r.pass()
	if n := len(r.f.calls["editMessageReplyMarkup"]); n != 2 || r.shown(12).text != text {
		t.Errorf("%d edits of the buttons, and it reads %q", n, r.shown(12).text)
	}
	r.reads("offered later", 12, "yes, no, "+startText)

	r.tap(12, startText)
	if open := command(t, r.l.Service, control.Request{Op: "inbox"}).Updates; len(open) != 1 {
		t.Errorf("the start answered the question: %+v", open)
	}
	id := r.helpers()[0].ID
	r.opens(id, appA)
	r.pass()
	start := r.key(12, startText)
	if said := r.tap(12, "yes"); said != "Answered: yes" {
		t.Errorf("said %q", said)
	}
	r.pass()
	r.reads("answered", 12, "", "Answered: yes")
	r.reads("its helper", 13, "Open session, Close session", "Connected on box.", "has ended")
	if said := r.send(tapOf(12, start, "stale")); said != staleTap {
		t.Errorf("the start of an answered question: %q", said)
	}
	inStore(t, r.l, func(tx *control.Tx) {
		if left := tx.StartButtons(); len(left) != 0 {
			t.Errorf("buttons that still count: %+v", left)
		}
	})
	r.tap(13, "Close session")
	if got := r.helpers()[0]; got.State != control.AssistClosing {
		t.Errorf("the helper is %s", got.State)
	}
}

// A question about a host offers help with the starts it covers, or with what
// recovery gave up on there.
func TestAQuestionAboutAHostOffersHelp(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	r.holds()
	r.pass()
	r.ok(r.l.Service.Store.Write(t.Context(), func(tx *control.Tx) error {
		asked := func(host string) control.Update {
			u := tx.AppendUpdate(coordinatorActor, control.Request{Recipient: "operator", RequiresReply: true}, "ask", "Wait or stop?", instant)
			u.Host = host
			tx.PutUpdate(u)
			return u
		}
		covers := asked("devbox")
		asked("mac")
		asked("spare")
		tx.PutHost("devbox", control.HostRecord{Refusals: map[string]control.RefusedAsk{"h": {Question: covers.ID, Items: map[string]control.RefusedWait{r.task: {Since: instant.Add(-time.Hour), Question: covers.ID}}}}})
		tx.PutAttempt(control.Attempt{ID: "a90", Item: r.task, Host: "mac", State: "ended"})
		tx.PutIncident(control.Incident{ID: "i7", IncidentKey: control.IncidentKey{Class: "host", Cause: "unreachable", Host: "mac"}, Escalated: instant, Escalation: "no answer"})
		return nil
	}))
	r.pass()
	for i, want := range []string{"cause/refused/devbox/h", "incident/i7", ""} {
		message := int64(12 + i)
		if want == "" {
			r.reads("with nothing to help with", message, "")
			continue
		}
		r.tap(message, startText)
		if hs := r.helpers(); len(hs) != i+1 || hs[i].Intervention != want {
			t.Errorf("message %d started %+v, want %s", message, hs, want)
		}
	}
	r.reads("on a host", 16, "Close session", "Remote session · mac")
}

// With no host that can open one the message says why, and the alert starts
// another, in a message of its own.
func TestAHelperThatNoHostCanOpenSaysWhy(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	r.tap(theAlert, startText)
	r.ok(r.l.Service.FailAssist(r.helpers()[0].ID, "no host can open it: box has no harness whose sessions can be opened from its apps"))
	r.pass()
	r.reads("failed", 12, "", "Failed: no host can open it: box has no harness", "Start remote session on its message tries again")
	if said := r.tap(theAlert, startText); !strings.HasPrefix(said, "Starting") {
		t.Errorf("said %q", said)
	}
	r.reads("another", 13, "Close session", "Starting")
	r.reads("the first", 12, "", "Failed")

	// One that failed before its first message still says so to the tap.
	r.tap(13, "Close session")
	r.reads("closed before any host was asked", 13, "", "The session ended: closed by the operator.")
}

// Telegram's failures cost no helper and no control: the message is sent once
// it can be, by a restarted server too, and a tap is acknowledged regardless.
func TestAHelpersMessageSurvivesTelegramsFailures(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	r.f.setFailures("sendMessage", 1)
	if said := r.tap(theAlert, startText); !strings.HasPrefix(said, "Starting") {
		t.Errorf("said %q", said)
	}
	id := r.helpers()[0].ID
	r.restart()
	r.pass()
	r.reads("sent later", 12, "Close session", "Starting")
	r.restart()
	r.opens(id, appA)
	r.f.setFailures("editMessageText", 1)
	if err := r.l.Pass(t.Context(), instant); err == nil {
		t.Error("a failed edit was not reported")
	}
	r.pass()
	r.reads("after a restart", 12, "Open session, Close session", "Connected on box.")
	r.f.setFailures("answerCallbackQuery", 1)
	r.tap(12, "Close session")
	r.reads("closing", 12, "", "Closing it.")

	// A send whose reply was lost shows twice; only the recorded one counts.
	r = newAssistRig(t, control.NotifyActions)
	r.f.lost["sendMessage"] = 1
	r.tap(theAlert, startText)
	r.pass()
	if said := r.send(tapOf(12, r.key(12, "Close session"), "unrecorded")); said != staleTap {
		t.Errorf("a message never recorded: %q", said)
	}
	r.tap(13, "Close session")
	if hs := r.helpers(); len(hs) != 1 || hs[0].State != control.AssistClosed {
		t.Errorf("helpers %+v", hs)
	}
}

// The operator deleted the helper's message: asking again, or a change, sends
// it anew while the helper lives.
func TestADeletedMessageOfAHelperComesBack(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	r.tap(theAlert, startText)
	id := r.helpers()[0].ID
	r.f.mu.Lock()
	r.f.gone = map[float64]bool{12: true}
	r.f.mu.Unlock()
	r.pass()
	r.f.calledWith(t, "nothing changed", 2, 0)
	r.tap(theAlert, startText)
	r.reads("asked again", 13, "Close session", "Starting")
	r.f.mu.Lock()
	r.f.gone[13] = true
	r.f.mu.Unlock()
	r.opens(id, appA)
	r.pass()
	r.reads("changed", 14, "Open session, Close session", "Connected on box.")
	r.f.mu.Lock()
	r.f.gone[14] = true
	r.f.mu.Unlock()
	r.ok(r.l.Service.EndAssist(id, "its window ended"))
	r.ok(r.l.Service.AssistClosed(id, ""))
	r.pass()
	r.pass()
	r.f.mu.Lock()
	sent := len(r.f.calls["sendMessage"])
	r.f.mu.Unlock()
	if sent != 4 {
		t.Errorf("%d messages: one on a helper that ended came back", sent)
	}
}

// What gets stuck while a pass sends a question rings in that pass with its
// button, as an alert's sound comes only once.
func TestAnAlertRingsWithItsButton(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	r.holds()
	r.pass()
	ask(t, r.l, command(t, r.l.Service, control.Request{Op: "get", ID: r.task}).Item.Plan)
	r.f.mu.Lock()
	r.f.onCall = func(method string, body map[string]any) {
		if text, _ := body["text"].(string); method == "sendMessage" && strings.Contains(text, "❓") {
			r.holds(control.Cause{Item: r.task, Reason: control.StuckRecovery, Key: "r", Since: instant, Text: "Recovery gave up.", Next: "engine recovery status"})
		}
	}
	r.f.mu.Unlock()
	r.pass()
	r.reads("the question", 12, "yes, no, "+startText)
	r.reads("what got stuck meanwhile", 13, startText, "Stuck")
	r.f.calledWith(t, "in one pass", 3, 1)
}

// With its problem over no button asks for a helper again, so the status command
// brings a deleted message back; and a chat paired since gets its own.
func TestStatusAndAnotherChatBringAHelpersMessageBack(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	r.tap(theAlert, startText)
	r.opens(r.helpers()[0].ID, appA)
	r.holds()
	r.pass()
	asks := func() {
		t.Helper()
		r.ok(r.l.answerReport(t.Context(), reportAsk{kind: askStatus}, instant))
	}
	asks()
	r.f.calledWith(t, "with its message in place", 3, 3)
	r.f.mu.Lock()
	r.f.gone = map[float64]bool{12: true}
	r.f.mu.Unlock()
	asks()
	r.reads("asked for the status", 15, "Open session, Close session", "Connected on box.")

	r.l.Chat = 77
	r.pass()
	r.reads("in the new chat", 16, "Open session, Close session", "Connected on box.")
	r.pass()
	r.f.calledWith(t, "once", 6, 4)
	c := tapOf(16, r.key(16, "Close session"), "there")
	c.Message.Chat.ID = 77
	r.send(c)
	if got := r.helpers()[0]; got.State != control.AssistClosing {
		t.Errorf("the helper is %s", got.State)
	}
}

// Telegram may refuse a button to an address: it is then in the text, beside
// the button that closes the helper.
func TestAnAddressTelegramRefusesIsInTheText(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	r.f.badLink = true
	r.tap(theAlert, startText)
	r.opens(r.helpers()[0].ID, appA)
	r.pass()
	r.reads("refused", 12, "Close session", "Connected on box.", appA)
	r.ok(r.l.Service.AssistWaits(r.helpers()[0].ID, "cannot read box: timeout"))
	r.pass()
	r.reads("refused, on a host that is not read", 12, "Close session", "cannot read now", appA)
}

// Only an address that an adapter could have given is offered, and an unread
// host is not called connected.
func TestAHelpersMessageOffersNoDoubtfulLink(t *testing.T) {
	t.Parallel()
	open := control.Assist{ID: "h5", Host: "box", Affected: "mac", Window: "@7", Opened: instant}
	for _, address := range []string{"", "http://apps.example/s", "javascript:alert(1)", "https://me@apps.example/s", "https:///s", "tg://resolve?domain=x", "%"} {
		a := open
		a.Address = address
		text, keys := helperMessage(helper{Assist: a}, false)
		if links(keys) != "" || !strings.Contains(text, "assist-h5") || address != "" && strings.Contains(text, address) {
			t.Errorf("%q: %s %+v", address, text, keys)
		}
	}
	open.Waiting = "cannot read box: timeout"
	if text, _ := helperMessage(helper{Assist: open}, false); !strings.Contains(text, "cannot read now") || !strings.Contains(text, "assist-h5") || !strings.Contains(text, "=engine:@7") {
		t.Errorf("unread and with no link: %s", text)
	}
	open.Address = appA
	text, keys := helperMessage(helper{Assist: open}, false)
	if strings.Contains(text, "Connected") || !strings.Contains(text, "cannot read now") || !strings.HasPrefix(links(keys), appA) {
		t.Errorf("unread: %s %+v", text, keys)
	}
}

// The message of a helper that is no longer on record is forgotten.
func TestMessagesOfForgottenHelpersAreDropped(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	r.ok(r.l.saveCard(t.Context(), control.AssistCard{ID: "h999", Message: 5, Text: "x"}))
	r.pass()
	inStore(t, r.l, func(tx *control.Tx) {
		if left := tx.AssistCards(); len(left) != 0 {
			t.Errorf("kept %+v", left)
		}
	})
	r.f.calledWith(t, "the alert alone", 1, 0)
}
