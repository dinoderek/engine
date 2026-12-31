package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/watch"
)

// message is one message the bot sent and what the chat shows of it now.
type message struct {
	id    int64
	text  string
	keys  map[string]string // each button's data or address, by its text
	rang  bool
	edits int
}

// chat is every message the bot sent, in order, as its last edit left it.
func (r *handoff) chat() []message {
	var out []message
	shown := func(c botCall) map[string]string {
		keys := map[string]string{}
		markup, _ := c.Body["reply_markup"].(map[string]any)
		rows, _ := markup["inline_keyboard"].([]any)
		for _, row := range rows {
			for _, b := range row.([]any) {
				key := b.(map[string]any)
				data, _ := key["callback_data"].(string)
				url, _ := key["url"].(string)
				keys[fmt.Sprint(key["text"])] = data + url
			}
		}
		return keys
	}
	for i, c := range r.bot.sent("sendMessage") {
		out = append(out, message{id: r.bot.message(i), text: textOf(c), keys: shown(c), rang: c.Body["disable_notification"] != true})
	}
	for _, c := range r.bot.sent("editMessageText") {
		id, _ := c.Body["message_id"].(float64)
		m := &out[int64(id)-r.bot.message(0)]
		m.text, m.keys, m.edits = textOf(c), shown(c), m.edits+1
	}
	return out
}

// only is the one message that holds text, beside the pinned status.
func (r *handoff) only(text string) message {
	r.t.Helper()
	all := slices.DeleteFunc(r.chat(), func(m message) bool {
		return !strings.Contains(m.text, text) || strings.Contains(m.text, "<b>Status</b>")
	})
	if len(all) != 1 {
		r.t.Fatalf("%d messages hold %q: %+v\n%s", len(all), text, r.chat(), r.logs)
	}
	return all[0]
}

// tap taps data on message m, twice over, and is what the phone shows beside
// the button.
func (r *handoff) tap(m message, data string) string {
	r.t.Helper()
	before := len(r.bot.sent("answerCallbackQuery"))
	for i := range 2 {
		r.bot.tap(fmt.Sprintf("tap-%d-%d", before, i), operatorChat, m.id, data)
	}
	ctx, cancel := context.WithCancel(r.t.Context())
	done := make(chan struct{})
	go func() { defer close(done); r.loop.Run(ctx) }()
	defer func() { cancel(); <-done }()
	// A tap whose answer was out before the loop last ended comes again: only
	// the answers to these count.
	toasts := func() (out []string) {
		for _, m := range r.bot.sent("answerCallbackQuery")[before:] {
			if id, _ := m.Body["callback_query_id"].(string); strings.HasPrefix(id, fmt.Sprintf("tap-%d-", before)) {
				text, _ := m.Body["text"].(string)
				out = append(out, text)
			}
		}
		return out
	}
	eventually(r.t, "both taps' answers", func() bool { return len(toasts()) >= 2 })
	return toasts()[0]
}

// helpers has the helpers' loop look, and the bot after it.
func (r *handoff) helpers() {
	r.t.Helper()
	if err := r.kept.Pass(); err != nil {
		r.t.Fatal(err)
	}
	r.kept.Settle()
	r.scan()
}

// windows are the live windows of helpers, by host.
func (r *handoff) windows() (out []string) {
	for _, name := range r.names {
		for _, w := range r.hosts[name].tmux.live() {
			if strings.HasPrefix(w, "assist-") {
				out = append(out, name+" "+w)
			}
		}
	}
	return out
}

// opensOne has the helpers' loop open what was tapped for, which must be one
// session that shares nothing with those beside it, and gives it its address in
// the harness's apps. It is where the session's window is.
func (r *handoff) opensOne(beside ...*finalist) []string {
	r.t.Helper()
	r.helpers()
	r.clock.add(10 * time.Second)
	opened := r.windows()
	if len(opened) != 1 {
		r.t.Fatalf("helpers' windows: %v\n%s", opened, r.logs)
	}
	host, name, _ := strings.Cut(opened[0], " ")
	h := r.hosts[host]
	w := h.tmux.window(name)
	_, rest, _ := strings.Cut(w.command, " --session-id ")
	conversation := strings.Trim(strings.Fields(rest)[0], "'")
	remote := filepath.Join(h.home, ".claude", "sessions")
	if err := os.MkdirAll(remote, 0o700); err != nil {
		r.t.Fatal(err)
	}
	writeFile(r.t, filepath.Join(remote, fmt.Sprint(opsAgentPID)+".json"),
		fmt.Sprintf(`{"sessionId":%q,"bridgeSessionId":"session_help1"}`, conversation))
	for _, s := range beside {
		if w.dir == s.worktree || w.runID == s.runID {
			r.t.Errorf("the helper shares with %s's session: %+v", s.task, w)
		}
	}
	return opened
}

// A turn that engine cannot give, for its wake fails, is told once, after ten
// minutes of it. The operator's session beside that one alert is one however
// often its button is tapped, and touches no other. The repair gives the turn
// its whole window and ends the alert, and then the session closes and the
// button opens nothing more.
func TestATurnThatCannotBeGivenIsToldOnceAndHelpedFromThePhone(t *testing.T) {
	t.Parallel()
	r := newHandoff(t)
	a, b := r.plan("Ship reader", control.DeliveryPlan, "vm"), r.plan("Ship writer", control.DeliveryPlan, "vm")
	r.after(time.Minute, 3)
	sa, sb := r.at(a), r.at(b)
	sa.must("task", "final-turn", sa.task)
	sb.must("task", "final-turn", sb.task)
	sb.idle()
	r.after(time.Minute, 3)
	r.wantTurn("while it waits", a.ID, b.ID)
	r.wantCalm("while it waits")

	r.deaf = true
	sa.must("task", "final-release", sa.task, "--body", "The gate failed: repairing.")
	r.after(time.Minute, 9)
	r.wantCalm("before ten minutes of failed wakes")
	r.after(time.Minute, 16)
	alert := r.only("Stuck")
	if got := r.rung(); len(got) != 1 || !strings.Contains(alert.text, b.ID[1:]) {
		t.Fatalf("rang %q, want the one alert: %+v", got, alert)
	}
	if q := r.queue(); len(q.Turns) != 1 || q.Turns[0].ID != b.ID {
		t.Fatalf("turns %+v", q.Turns)
	}

	// Two taps on the live alert open one session, in a window, a worktree and
	// a conversation of its own.
	start := alert.keys["Start remote session"]
	r.tap(alert, start)
	opened := r.opensOne(sa, sb)
	r.helpers()
	card := r.only("Remote session")
	if got := card.keys["Open session"]; got != "https://claude.ai/code/session_help1" {
		t.Errorf("the helper's message opens %q: %+v", got, card)
	}
	if again := r.only("Stuck"); again.keys["Start remote session"] != "" {
		r.tap(again, again.keys["Start remote session"])
		r.helpers()
	}
	if got := r.windows(); !slices.Equal(got, opened) {
		t.Errorf("a later tap opened %v beside %v", got, opened)
	}

	// The repair: the turn comes with all of its time, and the alert ends.
	r.deaf = false
	clear(r.woken)
	for range 12 {
		if r.after(time.Minute, 1); r.woken[b.ID] > 0 {
			sb.busy()
		}
	}
	r.wantTurn("after the repair", b.ID)
	turn, _ := r.turn("mac")
	if got := turn.Deadline.Sub(turn.Granted); got != control.FinalTurnWait || r.woken[b.ID] != 1 {
		t.Errorf("a turn of %s and %d wakes, want %s and one", got, r.woken[b.ID], control.FinalTurnWait)
	}
	r.helpers()
	over := r.only("No longer stuck")
	if over.id != alert.id || over.keys["Start remote session"] != "" {
		t.Errorf("the alert ended as %+v, from %+v", over, alert)
	}

	// Its session stays until the operator closes it, and only it is closed.
	if got := r.windows(); !slices.Equal(got, opened) {
		t.Errorf("the repair left the helpers %v, want %v", got, opened)
	}
	r.tap(card, r.only("Remote session").keys["Close session"])
	r.helpers()
	if got := r.windows(); len(got) != 0 {
		t.Errorf("closed, and still open: %v", got)
	}
	if live := r.hosts["mac"].tmux.live(); !slices.Contains(live, sa.name) || !slices.Contains(live, sb.name) {
		t.Errorf("the close ended a task's session: %v", live)
	}
	if got := r.tap(over, start); got != "This button is out of date." {
		t.Errorf("the old button said %q", got)
	}
	r.helpers()
	if got := r.windows(); len(got) != 0 {
		t.Errorf("the old button opened %v", got)
	}
	if got := r.rung(); len(got) != 1 {
		t.Errorf("rang %q, want the one alert", got)
	}
	if n := r.diagnoses(); n != 0 {
		t.Errorf("%d diagnoses of engine's own failure", n)
	}
}

// By default the phone hears only what it must act on: a cause that holds
// several tasks once, a real question with its answers, and a server that is
// down. The alert and the question are edited once they are over, and the
// server's return is a silent message of its own.
func TestThePhoneHearsOnlyWhatNeedsTheOperator(t *testing.T) {
	t.Parallel()
	r := newHandoff(t)
	mac := r.hosts["mac"]
	mac.mu.Lock()
	mac.signedOut = true
	mac.mu.Unlock()
	tasks := []control.Item{r.plan("Tidy logs", control.DeliveryTask, "vm"), r.plan("Tidy flags", control.DeliveryTask, "vm"), r.plan("Tidy tests", control.DeliveryTask, "vm")}
	r.after(5*time.Minute, 6)
	alert := r.only("signed out")
	if got := r.rung(); len(got) != 1 {
		t.Fatalf("one signed-out host rang %q", got)
	}
	for _, task := range tasks {
		if !strings.Contains(alert.text, strings.Replace(task.ID, "t", "app-t", 1)) {
			t.Errorf("the alert names no %s: %s", task.ID, alert.text)
		}
	}
	mac.mu.Lock()
	mac.signedOut = false
	mac.mu.Unlock()
	r.after(time.Minute, 4)
	if over := r.only("No longer stuck"); over.id != alert.id {
		t.Errorf("the alert %+v ended as %+v", alert, over)
	}

	s := r.at(tasks[0])
	s.must("ask", s.task, "Drop the old log format?", "--class", "product", "--choice", "Keep", "--choice", "Drop", "--recommend", "0", "--undo", "Restore it")
	r.after(time.Minute, 1)
	question := r.only("Drop the old log format?")
	if len(r.rung()) != 2 || question.keys["Drop"] == "" {
		t.Fatalf("the question: %+v, rang %q", question, r.rung())
	}
	r.tap(question, question.keys["Drop"])
	r.scan()
	if got := r.only("Drop the old log format?"); got.edits == 0 || len(got.keys) != 0 {
		t.Errorf("once answered: %+v", got)
	}
	if got := s.must("updates", s.task); !strings.Contains(got, `"Drop"`) {
		t.Errorf("the session reads no answer: %s", got)
	}

	// Delivered work is no news to the phone.
	g := r.github
	head := s.commit("logs.txt", "Tidy logs")
	n := g.open(s.branch, head, "Tidy logs", "Tidies them.")
	g.check(n, "test", "SUCCESS", r.clock.now())
	s.inReview(n)
	s.must("task", "merge-ready", s.task, "--pr", g.url(n), "--head", head, "--method", "squash", "--verdict", "APPROVED", "--result", "Tidied logs")
	r.after(time.Minute, 2)
	if state := r.get(s.task).State; state != "done" {
		t.Fatalf("%s is %s\n%s", s.task, state, r.logs)
	}
	if got := r.rung(); len(got) != 2 {
		t.Errorf("rang %q, want the cause and the question", got)
	}

	r.outage()
	got := r.rung()
	if len(got) != 3 || !strings.Contains(got[2], "Engine server down") {
		t.Errorf("rang %q, want the outage last and once", got)
	}
	if back := r.only("Engine server answers again"); back.rang {
		t.Errorf("the server's return rang: %+v", back)
	}
	reportContains(t, r.command("/progress"), "Tidied logs")
}

// outage has engine watch, on the first host, see the server gone for two
// passes and back.
func (r *handoff) outage() {
	r.t.Helper()
	home := r.t.TempDir()
	dir := hosts.ConfigDir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		r.t.Fatal(err)
	}
	writeFile(r.t, filepath.Join(dir, "hosts.toml"), watchHosts)
	writeFile(r.t, filepath.Join(dir, hosts.WatchTokenFile), "123456:"+strings.Repeat("b", 35)+"\n")
	passes := 0
	env := watch.Env{Home: home, Err: r.logs, TelegramURL: r.bot.server.URL, TelegramHTTP: r.bot.server.Client(),
		Connect: func() (watch.Caller, error) { return control.Client{URL: r.url, Token: r.token}, nil },
		Now:     r.clock.now, Context: r.t.Context(),
		Wait: func(context.Context, time.Duration) bool {
			passes++
			switch passes {
			case 1:
				r.stop()
			case 3:
				r.start()
				r.wire()
			}
			r.clock.add(watch.Interval)
			return passes < 4
		}}
	if code := watch.Main([]string{"--chat", fmt.Sprint(operatorChat)}, env); code != 0 || passes != 4 {
		r.t.Fatalf("engine watch: exit %d after %d passes: %s", code, passes, r.logs)
	}
}
