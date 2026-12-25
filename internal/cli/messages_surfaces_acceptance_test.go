package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/telegram"
	"github.com/dinoderek/engine/internal/ui"
	"github.com/dinoderek/engine/internal/watch"
)

// The acceptance tests of operator messages on the other surfaces: a merged
// task's cleanup on a coordinating fleet, the dashboard's own scripts, the
// watcher, and every Telegram call in a run.

// A cleanup that left something on its host is on the task's thread, and
// reaches neither the operator's inbox nor Telegram, as the coordinator
// releases the merged task's session.
func TestACleanupLeftoverStaysOnTheTasksThread(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac")
	tg := newFakeTelegram(t)
	loop := &telegram.Loop{Service: f.coord.Service, Bot: tg.bot(), Chat: operatorChat, Dashboard: dashboardURL, Logf: t.Logf}
	at := time.Date(2026, 12, 11, 9, 0, 0, 0, time.UTC)
	pass := func() {
		t.Helper()
		at = at.Add(time.Minute)
		if err := loop.Pass(context.Background(), at); err != nil {
			t.Fatalf("telegram pass: %v", err)
		}
	}
	pass()
	task := f.task("Add a flag")
	f.passes(2)
	s := runningSession(f, task)
	s.review(s.commit("flag.txt", "Add a flag"), "Add a flag", "Adds the flag.")
	f.passes(2)
	const left = "the docker volume flag-db"
	s.must("tell", task.ID, "Merged; cleaning up.", "--operator")
	s.must("task", "cleaned", task.ID, "--left", left)
	s.h.setAgent(s.name, "idle")
	f.passes(2)
	pass()
	pass()

	var note control.Update
	for _, u := range f.updates(task.ID) {
		if u.Notice == control.NoticeCleanup && u.Author == "coordinator" {
			note = u
		}
	}
	check(t, note.ID > 0 && note.Recipient == "" && note.Detail == left &&
		strings.Contains(note.Lead, "cleaned up after "+task.ID+" merged, but left something on host mac."),
		"the task's thread holds no cleanup leftover from the coordinator: %+v\n%s", note, f.logs)
	for _, u := range f.call(control.Request{Op: "inbox"}).Updates {
		check(t, !strings.Contains(u.Body, "flag-db"), "the inbox holds update %d: %q", u.ID, u.Body)
	}
	for _, c := range tg.sent("sendMessage") {
		check(t, !strings.Contains(textOf(c), "flag-db") && !strings.Contains(textOf(c), "Merged; cleaning up."), "Telegram was sent %q", textOf(c))
	}
}

// A session that waits for input is stuck, and every surface says so from
// the one read, until it works again: engine summary, the dashboard's inbox
// and one Telegram message, edited then.
func TestAWaitingSessionIsStuckOnEverySurfaceUntilItWorks(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac")
	tg := newFakeTelegram(t)
	loop := &telegram.Loop{Service: f.coord.Service, Bot: tg.bot(), Chat: operatorChat, Dashboard: dashboardURL, Logf: t.Logf}
	if _, err := f.coord.Service.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: control.OpReportSettingsChange, Key: control.Secret(),
		ReportSettings: map[string]string{"plan_messages": "off"}}); err != nil {
		t.Fatal(err)
	}
	task := f.task("Add a flag")
	f.passes(2)
	s := runningSession(f, task)
	d := startDashboardOn(t, f.url, f.token)
	id := task.ID + "/" + control.StuckWaiting
	step := func(by time.Duration) {
		t.Helper()
		f.clock.add(by)
		f.pass()
		if err := loop.Pass(context.Background(), f.clock.now()); err != nil {
			t.Fatalf("telegram pass: %v", err)
		}
	}
	shown := func(want bool) {
		t.Helper()
		summary := f.mustOperator("summary")
		check(t, strings.Contains(summary, "(waiting since ") == want, "stuck %t, and the summary reads:\n%s", want, summary)
		var inbox ui.InboxList
		d.get(t, "/api/inbox", &inbox)
		if !want {
			check(t, len(inbox.Cards) == 0, "not stuck, and the inbox holds %+v", inbox.Cards)
			return
		}
		check(t, len(inbox.Cards) == 1 && inbox.Cards[0].ID == id && inbox.Cards[0].Next != "", "stuck, and the inbox holds %+v", inbox.Cards)
	}
	s.h.setAgent(s.name, "idle")
	step(time.Minute)
	step(4 * time.Minute)
	step(4 * time.Minute)
	shown(false)
	check(t, len(tg.sent("sendMessage")) == 0, "alerted early: %v", tg.sent("sendMessage"))
	step(4 * time.Minute)
	step(4 * time.Minute)
	shown(true)
	sent := tg.sent("sendMessage")
	if len(sent) != 1 || !strings.HasPrefix(textOf(sent[0]), "⚠️ <b>Stuck: waiting</b> · ") || sent[0].Body["disable_notification"] != false {
		t.Fatalf("alerts %v; want one, audible", sent)
	}
	s.h.setAgent(s.name, "busy")
	step(time.Minute)
	shown(false)
	edits := tg.edits(tg.message(0))
	check(t, len(edits) == 1 && strings.HasSuffix(edits[0], "\n\n✅ No longer stuck") && len(tg.sent("sendMessage")) == 1, "the alert's edits %q", edits)
}

// node is a rendered DOM node, as message_page.js prints it.
type node struct {
	Tag, Class, Text string
	Open             bool
	Children         []node
}

// tags are the tags of n's children.
func (n node) tags() string {
	var out []string
	for _, c := range n.Children {
		out = append(out, c.Tag)
	}
	return strings.Join(out, " ")
}

// The dashboard's thread panel and, for a question, its inbox card, its
// real scripts reading a real `engine ui`, show a message's lead first, the recommendation marked,
// the detail folded in a closed Details and the next step as code; a
// message written without parts renders as its body, as before.
func TestTheDashboardShowsAMessagesParts(t *testing.T) {
	t.Parallel()
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	m := newMail(t)
	parts := control.Parts{Lead: "Docs are green <b>now</b>.", Recommend: "Merge once the queue drains.",
		Detail: "The lint lane <script>alert(1)</script>\npassed twice.", Next: "engine task show " + m.task.ID}
	say, err := m.worker.Call(context.Background(), control.Request{Op: "say", ID: m.task.ID, Recipient: "operator", Key: control.Secret(), Parts: parts})
	if err != nil {
		t.Fatal(err)
	}
	why := "Main is red <at> 904b7af too."
	asked := m.must("ask", m.task.ID, "Fix lint here?", "--why", why, "--class", "gates", "--choice", "Fix it", "--choice", "Wait")
	old := "Docs are green.\n\nThe PR is <b>open</b>."
	plain, err := m.worker.Call(context.Background(), control.Request{Op: "ask", ID: m.task.ID, Key: control.Secret(), Body: old})
	if err != nil {
		t.Fatal(err)
	}
	d := startDashboard(t, m.s)
	ids := []int{say.Updates[0].ID, asked[0].ID, plain.Updates[0].ID}
	var list []string
	for _, id := range ids {
		list = append(list, fmt.Sprint(id))
	}
	cmd := exec.Command(nodePath, filepath.Join("testdata", "message_page.js"), d.base, m.task.ID, strings.Join(list, ","), strings.Join(list[1:], ","))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("message_page.js: %v\n%s", err, stderr.String())
	}
	var got struct{ Cards, Thread map[string]*node }
	if err = json.Unmarshal(out, &got); err != nil {
		t.Fatalf("message_page.js printed %s: %v", out, err)
	}
	for surface, rendered := range map[string]map[string]*node{"card": got.Cards, "thread": got.Thread} {
		structured, question, body := rendered[list[0]], rendered[list[1]], rendered[list[2]]
		if question == nil || body == nil || (structured != nil) != (surface == "thread") {
			t.Fatalf("%s: rendered %s", surface, out)
		}
		check(t, question.tags() == "div details" && question.Children[0].Text == "Fix lint here?" && question.Children[1].Children[1].Text == why,
			"%s: the question renders %+v", surface, *question)
		check(t, len(body.Children) == 0 && body.Text == old, "%s: the message without parts renders %+v", surface, *body)
		if structured == nil {
			continue
		}
		check(t, structured.tags() == "div div details div" && structured.Children[0].Text == parts.Lead &&
			structured.Children[1].Class == "recommended" && structured.Children[1].Text == "Recommend: "+parts.Recommend &&
			structured.Children[3].tags() == "code" && structured.Children[3].Text == parts.Next,
			"%s: the message with parts renders %+v", surface, *structured)
		folded := structured.Children[2]
		check(t, !folded.Open && folded.tags() == "summary div" && folded.Children[0].Text == "Details" && folded.Children[1].Text == parts.Detail,
			"%s: the detail is not folded in a closed Details: %+v", surface, folded)
	}
	check(t, got.Cards[list[2]].Tag == "p" && got.Thread[list[2]].Tag == "div", "a body renders as before: card %s, thread %s",
		got.Cards[list[2]].Tag, got.Thread[list[2]].Tag)
}

// watchHosts is the operator's hosts.toml as `engine watch` reads it: the
// server runs on devbox.
const watchHosts = `default_harness = "claude"
gb_per_session = 8
reserve_gb = 8

[harness.claude]
max_sessions = 8
launch = "{bin} --model {model}"
tiers.deep     = { model = "opus", effort = "high" }
tiers.standard = { model = "sonnet", effort = "high" }
tiers.light    = { model = "haiku", effort = "medium" }

[host.devbox]
address = "dev@devbox"
harnesses = ["claude"]
ram_gb = 24
bin = { claude = "~/bin/claude" }

[host.devbox.services]
manager = "systemd"
server = "engine-server.service"
`

// watchOutage runs `engine watch` against the control server through one
// outage: a pass that reaches it, the server stopped for two passes, then
// started again for a last pass.
func (m *mail) watchOutage() {
	m.t.Helper()
	home := m.t.TempDir()
	dir := hosts.ConfigDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		m.t.Fatal(err)
	}
	writeFile(m.t, filepath.Join(dir, "hosts.toml"), watchHosts)
	writeFile(m.t, filepath.Join(dir, hosts.WatchTokenFile), "123456:"+strings.Repeat("b", 35)+"\n")
	passes := 0
	var errOut strings.Builder
	env := watch.Env{Home: home, Err: &errOut, TelegramURL: m.tg.server.URL, TelegramHTTP: m.tg.server.Client(),
		Connect: func() (watch.Caller, error) { return m.s.operator(), nil },
		Now:     m.s.clock.now, Context: context.Background(),
		Wait: func(context.Context, time.Duration) bool {
			passes++
			switch passes {
			case 1:
				m.s.stop()
			case 3:
				m.s.start()
			}
			m.s.clock.add(watch.Interval)
			return passes < 4
		}}
	if code := watch.Main([]string{"--chat", fmt.Sprint(operatorChat)}, env); code != 0 || passes != 4 {
		m.t.Fatalf("engine watch: exit %d after %d passes: %s", code, passes, errOut.String())
	}
}

// The watcher's down and back messages open with the same HTML header as
// the server's own messages: icon, bold kind, host.
func TestTheWatchersMessagesUseTheHTMLHeader(t *testing.T) {
	t.Parallel()
	m := newMail(t)
	m.watchOutage()
	sends := m.sends()
	if len(sends) != 2 {
		t.Fatalf("the watcher sent %d messages; want down and back", len(sends))
	}
	down, back := textOf(sends[0]), textOf(sends[1])
	check(t, strings.HasPrefix(down, "🚨 <b>Engine server down</b> · devbox since ") &&
		strings.HasSuffix(down, "\nDiagnose it: <code>engine server status</code>\nRestart it: <code>engine server restart</code>"), "down: %q", down)
	check(t, strings.HasPrefix(back, "✅ <b>Engine server answers again</b> · devbox, down since "), "back: %q", back)
	for _, c := range sends {
		check(t, c.Body["parse_mode"] == "HTML" && c.Body["chat_id"] == float64(operatorChat), "the watcher's message is not HTML to the chat: %v", c.Body)
	}
}

// Every message the run sends and every edit it makes, by the server's
// Telegram loop and by the watcher, disables link previews.
func TestEveryTelegramSendAndEditDisablesLinkPreviews(t *testing.T) {
	t.Parallel()
	m := newMail(t)
	stop := m.tg.loop(m.s.service, operatorChat, dashboardURL)
	tapped := m.must("ask", m.task.ID, "Merge the docs pass?", "--choice", "Hold", "--choice", "Merge now", "--recommend", "1")[0]
	elsewhere := m.must("ask", m.task.ID, "Keep the old column? See https://example.test/pr/7", "--choice", "Keep", "--choice", "Drop")[0]
	m.s.planMessages("plan")
	m.s.holds(m.plan.ID, m.s.blockedPlan(m.plan.ID))
	eventually(t, "four sends", func() bool { return len(m.sends()) >= 4 })
	message := func(lead string) int64 {
		for i, c := range m.sends() {
			if strings.Contains(textOf(c), lead) {
				return m.tg.message(i)
			}
		}
		t.Fatalf("nothing sent holds %q", lead)
		return 0
	}
	m.tg.tap("tap-1", operatorChat, message("Merge the docs pass?"), fmt.Sprintf("q:%d:1", tapped.ID))
	m.call(control.Request{Op: "resolve", ReplyTo: elsewhere.ID, Body: "Keep"})
	m.s.holds(m.plan.ID)
	eventually(t, "three edits", func() bool { return len(m.tg.sent("editMessageText")) >= 3 })
	stop()
	m.watchOutage()

	calls := append(m.sends(), m.tg.sent("editMessageText")...)
	check(t, len(calls) >= 9, "the run made %d sends and edits; want at least 9", len(calls))
	for _, c := range calls {
		previews, _ := c.Body["link_preview_options"].(map[string]any)
		check(t, previews["is_disabled"] == true && c.Body["parse_mode"] == "HTML", "%s shows link previews: %v", c.Method, c.Body)
	}
}
