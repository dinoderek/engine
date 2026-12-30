package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/ui"
)

// approvals are the merge approvals recorded on the task, oldest first.
func (m *mail) approvals() []control.Update {
	m.t.Helper()
	var out []control.Update
	for _, u := range m.call(control.Request{Op: "updates", ID: m.task.ID}).Updates {
		if u.Kind == control.KindMergeApproved {
			out = append(out, u)
		}
	}
	return out
}

// A session offers to merge its tested head: Telegram and the dashboard show
// the server's choice and the line naming the PR and head, and picking the
// choice on either approves exactly that merge.
func TestTheOperatorApprovesAMergeFromTelegramAndTheDashboard(t *testing.T) {
	t.Parallel()
	m := newMail(t)
	pr := fmt.Sprintf("https://github.com/owner/alpha/pull/%d", 7)
	head := strings.Repeat("7f", 20)
	item := m.call(control.Request{Op: "get", ID: m.task.ID}).Item
	if _, err := m.worker.Call(context.Background(), control.Request{Op: "state", ID: item.ID, Version: item.Version, State: "in-review",
		Item: control.Item{PR: pr}, Key: control.Secret()}); err != nil {
		t.Fatal(err)
	}
	offer := func(lead string) control.Update {
		return m.must("ask", m.task.ID, lead, "--why", "The gate takes 94 minutes.", "--choice", "Refresh first", "--merge-head", head)[0]
	}
	code, out := m.engine("task", "merge-approve", m.task.ID, "--head", head, "--body", "I say so")
	check(t, code != 0 && len(m.approvals()) == 0, "the session approved its own merge: exit %d: %s", code, out)

	q := offer("Merge the tested head?")
	before := len(m.sends())
	m.pass()
	sends := m.sends()
	if len(sends) != before+1 {
		t.Fatalf("%d messages sent, want the question", len(sends)-before)
	}
	sent := sends[before]
	for _, want := range []string{"Merge the tested head?", pr, head} {
		check(t, strings.Contains(textOf(sent), want), "the Telegram question lacks %q: %q", want, textOf(sent))
	}
	pick := fmt.Sprintf("q:%d:1", q.ID)
	check(t, slices.Equal(choiceButtons(t, sent), []string{fmt.Sprintf("Refresh first=q:%d:0", q.ID), control.ChoiceMergeHead + "=" + pick}), "buttons %q", buttons(sent))
	stop := m.tg.loop(m.s.service, operatorChat, dashboardURL)
	m.tg.tap("tap-1", operatorChat, m.tg.message(before), pick)
	eventually(t, "the tap answered", func() bool { return len(m.tg.sent("answerCallbackQuery")) > 0 })
	stop()
	got := m.approvals()
	want := control.MergeApproval{PR: pr, Head: head, Question: q.ID}
	if len(got) != 1 || *got[0].Approval != want {
		t.Fatalf("approvals after the tap: %+v; answered %v", got, m.tg.sent("answerCallbackQuery"))
	}

	q = offer("Merge it, second try?")
	d := startDashboard(t, m.s)
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	var stderr strings.Builder
	cmd := exec.Command(nodePath, filepath.Join("testdata", "message_page.js"), d.base, m.task.ID, fmt.Sprint(q.ID))
	cmd.Stderr = &stderr
	page, err := cmd.Output()
	if err != nil {
		t.Fatalf("message_page.js: %v\n%s", err, stderr.String())
	}
	var shown struct{ Cards, Thread map[string]*node }
	if err = json.Unmarshal(page, &shown); err != nil {
		t.Fatal(err)
	}
	for surface, nodes := range map[string]map[string]*node{"card": shown.Cards, "thread": shown.Thread} {
		text := nodes[fmt.Sprint(q.ID)].Text
		check(t, strings.Contains(text, "second try?") && strings.Contains(text, pr) && strings.Contains(text, head), "the %s does not name the PR and head: %q", surface, text)
	}
	var inbox ui.InboxList
	d.get(t, "/api/inbox", &inbox)
	check(t, len(inbox.Cards) == 1 && slices.Equal(inbox.Cards[0].Choices, []string{"Refresh first", control.ChoiceMergeHead}), "inbox %+v", inbox)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, fmt.Sprintf("%s/api/updates/%d/resolve", d.base, q.ID),
		bytes.NewReader([]byte(`{"key":"pick","choice":1,"note":"Go."}`)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", d.base)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	got = m.approvals()
	want.Question = q.ID
	if res.StatusCode != http.StatusOK || len(got) != 2 || *got[1].Approval != want {
		t.Fatalf("the dashboard's pick: %d, approvals %+v", res.StatusCode, got)
	}
	var thread ui.Thread
	d.get(t, "/api/items/"+m.task.ID+"/thread", &thread)
	check(t, slices.ContainsFunc(thread.Messages, func(u ui.Message) bool { return u.ID == got[1].ID && u.Kind == control.KindMergeApproved }),
		"the thread lacks the approval: %+v", thread.Messages)
}
