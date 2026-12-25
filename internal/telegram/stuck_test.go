package telegram

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// stuckLoop is a paired loop with a coordinated plan and its one task, and
// a function that says what holds the task from now on. Plan messages are off.
func stuckLoop(t *testing.T) (*Loop, *botServer, string, func(...control.Cause)) {
	t.Helper()
	l, f, plan := testLoop(t)
	l.Service.Now = func() time.Time { return instant }
	p := command(t, l.Service, control.Request{Op: "get", ID: plan}).Item
	task := command(t, l.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Repo: p.Repo, Plan: plan, Title: "Task", Body: "## Outcome\nWorks"}}).Item
	p = command(t, l.Service, control.Request{Op: "approve", ID: plan, Version: p.Version}).Item
	command(t, l.Service, control.Request{Op: "run", ID: plan, Version: p.Version})
	command(t, l.Service, control.Request{Op: control.OpReportSettingsChange, ReportSettings: map[string]string{"plan_messages": "off"}})
	return l, f, task.ID, func(causes ...control.Cause) {
		t.Helper()
		if err := l.Service.SawCauses(plan, causes); err != nil {
			t.Fatal(err)
		}
	}
}

func blocked(task string) control.Cause {
	return control.Cause{Item: task, Reason: control.StuckBlocked, Key: "placement/1", Since: instant, Text: "No host is <able> to run it.", Next: "engine task move " + task}
}

// calls is how many messages were sent and edited.
func (f *botServer) calledWith(t *testing.T, when string, sends, edits int) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, e := len(f.calls["sendMessage"]), len(f.calls["editMessageText"]); s != sends || e != edits {
		t.Fatalf("%s: %d sends and %d edits, want %d and %d: %+v", when, s, e, sends, edits, f.calls)
	}
}

func TestAStuckItemAlertsOnceAndIsEditedWhenItClears(t *testing.T) {
	t.Parallel()
	l, f, task, holds := stuckLoop(t)
	pass(t, l, instant)
	f.calledWith(t, "nothing stuck", 0, 0)
	holds(blocked(task))
	pass(t, l, instant)
	pass(t, l, instant.Add(time.Hour))
	f.calledWith(t, "stuck", 1, 0)
	sent := f.calls["sendMessage"][0]
	want := "⚠️ <b>Stuck: blocked</b> · b-" + task + " Task\nNo host is &lt;able&gt; to run it.\n\nNext: <code>engine task move " + task + "</code>"
	if sent["disable_notification"] != false || sent["text"] != want+"\n\nhttps://dashboard.test" {
		t.Fatalf("alert %v", sent)
	}
	balanced(t, sent["text"].(string))
	holds()
	pass(t, l, instant.Add(2*time.Hour))
	pass(t, l, instant.Add(3*time.Hour))
	f.calledWith(t, "cleared", 1, 1)
	if edit := f.calls["editMessageText"][0]; edit["message_id"] != float64(11) || !strings.HasPrefix(edit["text"].(string), want) || !strings.HasSuffix(edit["text"].(string), "\n\n✅ No longer stuck") {
		t.Fatalf("edit %v", edit)
	}
}

// The same item and reason ring at most once in the 30 minutes after an
// alert cleared; another reason rings at once.
func TestAFlappingItemRingsOnce(t *testing.T) {
	t.Parallel()
	l, f, task, holds := stuckLoop(t)
	holds(blocked(task))
	pass(t, l, instant)
	holds()
	cleared := instant.Add(time.Minute)
	pass(t, l, cleared)
	holds(blocked(task))
	pass(t, l, cleared.Add(time.Minute))
	holds()
	pass(t, l, cleared.Add(2*time.Minute))
	holds(blocked(task))
	pass(t, l, cleared.Add(realert-time.Second))
	f.calledWith(t, "flapping", 1, 1)
	failed := blocked(task)
	failed.Reason, failed.Key = control.StuckFailed, "push/1"
	holds(blocked(task), failed)
	pass(t, l, cleared.Add(realert-time.Second))
	f.calledWith(t, "another reason", 2, 1)
	pass(t, l, cleared.Add(realert))
	f.calledWith(t, "still stuck after the damping", 3, 1)
	holds()
	pass(t, l, cleared.Add(realert+time.Minute))
	f.calledWith(t, "both cleared", 3, 3)
	pass(t, l, cleared.Add(3*realert))
	inStore(t, l, func(tx *control.Tx) {
		if left := tx.StuckAlerts(); len(left) != 0 {
			t.Errorf("alerts kept: %+v", left)
		}
	})
}

func inStore(t *testing.T, l *Loop, fn func(*control.Tx)) {
	t.Helper()
	if err := l.Service.Store.Read(t.Context(), func(tx *control.Tx) error { fn(tx); return nil }); err != nil {
		t.Fatal(err)
	}
}

// A failed send is tried again while the item is stuck, and a failed edit
// until it succeeds or the message is gone.
func TestAFailedAlertAndEditAreRetried(t *testing.T) {
	t.Parallel()
	l, f, task, holds := stuckLoop(t)
	holds(blocked(task))
	f.code = 429
	f.setFailures("sendMessage", 1)
	if err := l.Pass(t.Context(), instant); err == nil {
		t.Fatal("a failed send was not reported")
	}
	pass(t, l, instant)
	pass(t, l, instant)
	f.calledWith(t, "after a failed send", 2, 0)
	holds()
	f.setFailures("editMessageText", 1)
	if err := l.Pass(t.Context(), instant); err == nil {
		t.Fatal("a failed edit was not reported")
	}
	pass(t, l, instant)
	pass(t, l, instant)
	f.calledWith(t, "after a failed edit", 2, 2)

	holds(blocked(task))
	pass(t, l, instant.Add(time.Hour))
	holds()
	f.code = 400
	f.setFailures("editMessageText", 100)
	pass(t, l, instant.Add(time.Hour))
	pass(t, l, instant.Add(time.Hour))
	f.calledWith(t, "a message that is gone", 3, 3)
}

// An open question's own message tells of it; no alert joins it.
func TestAQuestionSendsNoStuckAlert(t *testing.T) {
	t.Parallel()
	l, f, task, _ := stuckLoop(t)
	plan := command(t, l.Service, control.Request{Op: "get", ID: task}).Item.Plan
	q := ask(t, l, plan)
	inStore(t, l, func(tx *control.Tx) {
		if stuck := control.StuckItems(tx, instant); len(stuck) != 1 || stuck[0].Question != q.ID {
			t.Errorf("stuck %+v, want the question", stuck)
		}
	})
	pass(t, l, instant)
	command(t, l.Service, control.Request{Op: "resolve", ReplyTo: q.ID, Body: "yes"})
	pass(t, l, instant)
	f.calledWith(t, "asked and answered", 1, 1)
}

// What recovery gave up on and its giving up ring once.
func TestOneConditionRingsOnce(t *testing.T) {
	t.Parallel()
	l, f, task, holds := stuckLoop(t)
	holds(blocked(task))
	if err := l.Service.Store.Write(t.Context(), func(tx *control.Tx) error {
		tx.PutIncident(control.Incident{ID: "i1", IncidentKey: control.IncidentKey{Class: "dispatch", Cause: "start-held", Target: task}, Escalated: instant, Escalation: "the budget is spent"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	pass(t, l, instant.Add(time.Minute))
	pass(t, l, instant.Add(time.Hour))
	f.calledWith(t, "given up", 1, 0)
	if text := f.calls["sendMessage"][0]["text"].(string); !strings.Contains(text, "to run it.") || !strings.Contains(text, "gave up") {
		t.Errorf("alert %q", text)
	}
}

// An alert whose item is stuck for something else now says so, without a
// sound; a message Telegram will not edit is left as it is.
func TestAnAlertFollowsItsItemsCause(t *testing.T) {
	t.Parallel()
	l, f, task, holds := stuckLoop(t)
	holds(blocked(task))
	pass(t, l, instant)
	other := blocked(task)
	other.Key, other.Text = "push/1", "Origin lacks its work."
	holds(other)
	f.setFailures("editMessageText", 1)
	f.code = 429
	if err := l.Pass(t.Context(), instant); err == nil {
		t.Fatal("a failed edit was not reported")
	}
	pass(t, l, instant)
	pass(t, l, instant)
	f.calledWith(t, "another cause", 1, 2)
	if text := f.calls["editMessageText"][1]["text"].(string); !strings.Contains(text, "Origin lacks its work.") || strings.Contains(text, "able") {
		t.Errorf("edited to %q", text)
	}
	holds(blocked(task))
	f.setFailures("editMessageText", 1)
	f.code = 400
	pass(t, l, instant)
	pass(t, l, instant)
	f.calledWith(t, "a message that is gone", 1, 3)
}

// A refusal the operator chose to wait on alerts without a sound.
func TestARefusalToWaitOnIsSilent(t *testing.T) {
	t.Parallel()
	l, f, task, holds := stuckLoop(t)
	q := ask(t, l, command(t, l.Service, control.Request{Op: "get", ID: task}).Item.Plan)
	command(t, l.Service, control.Request{Op: "resolve", ReplyTo: q.ID, Body: "Wait for the fix"})
	if err := l.Service.Store.Write(t.Context(), func(tx *control.Tx) error {
		tx.PutHost("devbox", control.HostRecord{Refusals: map[string]control.RefusedAsk{"h": {Items: map[string]control.RefusedWait{task: {Since: instant.Add(-time.Hour), Question: q.ID}}}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	pass(t, l, instant)
	sent := f.calls["sendMessage"]
	if len(sent) != 1 || sent[0]["disable_notification"] != true || !strings.Contains(sent[0]["text"].(string), "Stuck: refused") {
		t.Fatalf("messages %+v, want one silent alert", sent)
	}
	holds(blocked(task))
	pass(t, l, instant)
	if sent = f.calls["sendMessage"]; len(sent) != 2 || sent[1]["disable_notification"] != true || !strings.Contains(sent[1]["text"].(string), "Stuck: blocked") {
		t.Fatalf("messages %+v, want a silent one for the placement it leaves", sent)
	}
}

// A question about an item whose alert has rung comes without a sound.
func TestAQuestionAfterItsItemsAlertIsSilent(t *testing.T) {
	t.Parallel()
	l, f, task, holds := stuckLoop(t)
	holds(blocked(task))
	pass(t, l, instant)
	if err := l.Service.Store.Write(t.Context(), func(tx *control.Tx) error {
		u := tx.AppendUpdate(control.Actor{Name: "coordinator", Role: "coordinator"}, control.Request{Recipient: "operator", RequiresReply: true}, "ask", "Wait or stop?", instant)
		u.Host = "devbox"
		tx.PutUpdate(u)
		tx.PutHost("devbox", control.HostRecord{Refusals: map[string]control.RefusedAsk{"h": {Question: u.ID, Items: map[string]control.RefusedWait{task: {Since: instant, Question: u.ID}}}}})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ask(t, l, command(t, l.Service, control.Request{Op: "get", ID: task}).Item.Plan)
	pass(t, l, instant)
	f.calledWith(t, "the alert and both questions", 3, 0)
	for i, silent := range []bool{false, true, false} {
		if got := f.calls["sendMessage"][i]["disable_notification"]; got != silent {
			t.Errorf("message %d silent %v, want %v: %v", i, got, silent, f.calls["sendMessage"][i]["text"])
		}
	}
}
