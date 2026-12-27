package telegram

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// followedPlan is a paired loop with a running plan p2 of three tasks, t3 to
// t5, none started.
type followedPlan struct {
	*testing.T
	l     *Loop
	f     *botServer
	plan  string
	tasks []string
	at    time.Time
}

func newFollowed(t *testing.T) *followedPlan {
	t.Helper()
	l, f, plan := testLoop(t)
	p := &followedPlan{T: t, l: l, f: f, plan: plan, at: instant}
	repo := command(t, l.Service, control.Request{Op: "get", ID: plan}).Item.Repo
	for _, title := range []string{"One", "Two", "Three"} {
		p.tasks = append(p.tasks, command(t, l.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Repo: repo, Plan: plan, Title: title, Body: "## Outcome\nWorks"}}).Item.ID)
	}
	p.set(plan, func(it *control.Item) { it.State, it.Coordinating = "planned", true })
	return p
}

// set changes an item as the server does, with an update on it.
func (p *followedPlan) set(id string, change func(*control.Item)) {
	p.Helper()
	if err := p.l.Service.Store.Write(p.Context(), func(tx *control.Tx) error {
		it, _ := tx.Item(id)
		change(&it)
		tx.PutItem(it)
		p.at = p.at.Add(time.Second)
		tx.AppendUpdate(coordinatorActor, control.Request{ID: id}, "state", it.State, p.at)
		return nil
	}); err != nil {
		p.Fatal(err)
	}
}

func (p *followedPlan) start(task, host string) {
	p.Helper()
	if err := p.l.Service.Store.Write(p.Context(), func(tx *control.Tx) error {
		tx.PutAttempt(control.Attempt{ID: "a-" + task, Item: task, Host: host, State: "running"})
		return nil
	}); err != nil {
		p.Fatal(err)
	}
	p.set(task, func(it *control.Item) { it.State, it.Attempt = "running", "a-"+task })
}

func (p *followedPlan) finish(id, result string) {
	p.Helper()
	p.set(id, func(it *control.Item) { it.State, it.Result, it.Coordinating = "done", result, false })
}

func (p *followedPlan) settings(key, value string) {
	p.Helper()
	command(p.T, p.l.Service, control.Request{Op: control.OpReportSettingsChange, ReportSettings: map[string]string{key: value}})
}

func (p *followedPlan) pass() { p.Helper(); pass(p.T, p.l, instant) }

// restart reopens a copy of the store, as a server restart does.
func (p *followedPlan) restart() {
	p.Helper()
	path := filepath.Join(p.TempDir(), "restart.db")
	if err := p.l.Service.Store.Backup(p.Context(), path); err != nil {
		p.Fatal(err)
	}
	store, err := control.Open(path)
	if err != nil {
		p.Fatal(err)
	}
	p.Cleanup(func() { _ = store.Close() })
	p.l.Service.Store = store
}

// sent fails unless exactly these messages were sent, in order: each is its
// text without the dashboard link, after "♪ " when it rings.
func (p *followedPlan) sent(when string, want ...string) {
	p.Helper()
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	var got []string
	for _, c := range p.f.calls["sendMessage"] {
		text := strings.TrimSuffix(c["text"].(string), "\n\nhttps://dashboard.test")
		balanced(p.T, text)
		if c["disable_notification"] != true {
			text = "♪ " + text
		}
		got = append(got, text)
	}
	if strings.Join(got, "\n---\n") != strings.Join(want, "\n---\n") {
		p.Fatalf("%s: sent\n%s\nwant\n%s", when, strings.Join(got, "\n---\n"), strings.Join(want, "\n---\n"))
	}
}

// shows fails unless the nth edit, from 1, is the last and set message to
// text; the link that ends it is not compared.
func (p *followedPlan) shows(n int, message float64, text string) {
	p.Helper()
	p.f.mu.Lock()
	defer p.f.mu.Unlock()
	edits := p.f.calls["editMessageText"]
	if len(edits) != n {
		p.Fatalf("%d edits, want %d: %+v", len(edits), n, edits)
	}
	if last := edits[n-1]; last["message_id"] != message || last["text"] != text+"\n\nhttps://dashboard.test" {
		p.Fatalf("edit %d of message %v:\n%s\nwant message %v:\n%s", n, last["message_id"], last["text"], message, text)
	}
}

func (p *followedPlan) records() []control.PlanMessage {
	p.Helper()
	var out []control.PlanMessage
	inStore(p.T, p.l, func(tx *control.Tx) { out = tx.PlanMessages() })
	return out
}

const (
	unstarted = "▶️ <b>Plan b-p2</b> · Plan · 0 of 3 tasks finished\n3 left"
	completed = "✅ <b>Plan b-p2 complete</b> · Plan · 3 tasks\n✓ b-t4 Two\n✓ b-t3 One: It &lt;works&gt;\n✓ b-t5 Three"
)

func TestAPlanIsFollowedInOneMessage(t *testing.T) {
	t.Parallel()
	p := newFollowed(t)
	p.pass()
	p.pass()
	p.sent("started", unstarted)
	p.start("t3", "mac")
	p.start("t4", "devbox")
	p.pass()
	p.pass()
	p.shows(1, 11, "▶️ <b>Plan b-p2</b> · Plan · 0 of 3 tasks finished\n● b-t3 One · mac\n● b-t4 Two · devbox\n1 left")
	p.set("t3", func(it *control.Item) { it.State = "in-review" })
	p.finish("t4", "")
	p.pass()
	p.shows(2, 11, "▶️ <b>Plan b-p2</b> · Plan · 1 of 3 tasks finished\n✓ b-t4 Two\n● b-t3 One · mac · in review\n1 left")
	p.finish("t3", "It <works>")
	p.pass()
	p.shows(3, 11, "▶️ <b>Plan b-p2</b> · Plan · 2 of 3 tasks finished\n✓ b-t4 Two\n✓ b-t3 One: It &lt;works&gt;\n1 left")
	p.sent("while it runs", unstarted)
	p.finish("t5", "")
	p.finish("p2", "")
	p.pass()
	p.pass()
	p.sent("complete", unstarted, "♪ "+completed)
	p.shows(4, 11, completed)
	if left := p.records(); len(left) != 0 {
		t.Errorf("records kept: %+v", left)
	}
}

func TestTaskModeSendsEachStartAndFinish(t *testing.T) {
	t.Parallel()
	p := newFollowed(t)
	p.settings("plan_messages", "task")
	p.start("t3", "mac")
	p.pass()
	started := "▶️ <b>Started</b> · b-t3 One · mac"
	p.sent("a start", started)
	p.finish("t3", "It <works>")
	p.start("t4", "devbox")
	p.finish("t4", "")
	p.f.setFailures("sendMessage", 1)
	if err := p.l.Pass(t.Context(), instant); err == nil {
		t.Fatal("a failed send was not reported")
	}
	p.restart()
	p.pass()
	p.pass()
	second, finished := "▶️ <b>Started</b> · b-t4 Two · devbox", "✅ <b>Finished</b> · b-t3 One\nIt &lt;works&gt;"
	all := []string{started, second, second, finished, "✅ <b>Finished</b> · b-t4 Two"}
	p.sent("after a failed send and a restart", all...)
	p.finish("t5", "")
	p.finish("p2", "")
	p.pass()
	p.sent("complete", append(all, "✅ <b>Finished</b> · b-t5 Three", "♪ ✅ <b>Plan b-p2 complete</b> · Plan · 3 tasks\n✓ b-t3 One: It &lt;works&gt;\n✓ b-t4 Two\n✓ b-t5 Three")...)
	if n := len(p.f.calls["editMessageText"]); n != 0 {
		t.Errorf("%d edits", n)
	}
}

func TestOffSendsOnlyTheCompletion(t *testing.T) {
	t.Parallel()
	p := newFollowed(t)
	p.settings("plan_messages", "off")
	p.pass()
	p.start("t3", "mac")
	p.pass()
	for _, id := range []string{"t4", "t3", "t5", "p2"} {
		p.finish(id, map[string]string{"t3": "It <works>"}[id])
		p.pass()
	}
	p.sent("complete", "♪ "+completed)
}

// A live message is left as it is when the setting changes, and followed
// again when it changes back; what happened meanwhile is not told twice.
func TestAChangedSettingHoldsFromTheNextPass(t *testing.T) {
	t.Parallel()
	p := newFollowed(t)
	p.pass()
	p.settings("plan_messages", "off")
	p.start("t3", "mac")
	p.pass()
	p.settings("plan_messages", "task")
	p.pass()
	p.sent("nothing new", unstarted)
	p.finish("t3", "")
	p.pass()
	p.sent("task mode", unstarted, "✅ <b>Finished</b> · b-t3 One")
	if n := len(p.f.calls["editMessageText"]); n != 0 {
		t.Fatalf("%d edits while not following", n)
	}
	p.settings("plan_messages", "plan")
	p.pass()
	p.shows(1, 11, "▶️ <b>Plan b-p2</b> · Plan · 1 of 3 tasks finished\n✓ b-t3 One\n2 left")
}

// Every message in the quiet span is sent, silently.
func TestTheQuietSpanSilencesEveryMessage(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		span string
		hour int
		ring bool
	}{{"22:00-07:00", 23, false}, {"22:00-07:00", 3, false}, {"22:00-07:00", 7, true}, {"13:00-14:00", 13, false}, {"none", 3, true}} {
		p := newFollowed(t)
		p.settings("quiet", c.span)
		p.pass()
		if err := p.l.Service.SawCauses(p.plan, []control.Cause{blocked("t3")}); err != nil {
			t.Fatal(err)
		}
		ask(t, p.l, p.plan)
		for _, id := range []string{"t3", "t4", "t5", "p2"} {
			p.finish(id, "")
		}
		pass(t, p.l, instant.Add(time.Duration(c.hour)*time.Hour))
		sends := p.f.calls["sendMessage"]
		rings := 0
		for _, s := range sends[1:] {
			if s["disable_notification"] == false {
				rings++
			}
		}
		if len(sends) < 3 || rings != map[bool]int{true: len(sends) - 1}[c.ring] {
			t.Errorf("%s at %d: %d of %d messages rang", c.span, c.hour, rings, len(sends)-1)
		}
	}
}

// A pending send is made once the server is back, and a confirmed one never
// again.
func TestARestartNeitherRepeatsNorLosesAPlanMessage(t *testing.T) {
	t.Parallel()
	p := newFollowed(t)
	fail := func(method string) {
		t.Helper()
		p.f.setFailures(method, 1)
		if err := p.l.Pass(t.Context(), instant); err == nil {
			t.Fatal("a failure was not reported")
		}
		p.restart()
		p.pass()
		p.restart()
		p.pass()
	}
	fail("sendMessage")
	p.sent("the plan's message", unstarted, unstarted)
	for _, id := range []string{"t4", "t3", "t5", "p2"} {
		p.finish(id, map[string]string{"t3": "It <works>"}[id])
	}
	fail("sendMessage")
	p.sent("the completion", unstarted, unstarted, "♪ "+completed, "♪ "+completed)
	p.shows(1, 11, completed)
}

// A completion whose plan's message cannot be edited yet is sent once.
func TestAFailedLastEditDoesNotRepeatTheCompletion(t *testing.T) {
	t.Parallel()
	p := newFollowed(t)
	p.pass()
	for _, id := range []string{"t4", "t3", "t5", "p2"} {
		p.finish(id, map[string]string{"t3": "It <works>"}[id])
	}
	p.f.setFailures("editMessageText", 1)
	if err := p.l.Pass(t.Context(), instant); err == nil {
		t.Fatal("a failed edit was not reported")
	}
	p.pass()
	p.pass()
	p.sent("complete", unstarted, "♪ "+completed)
	p.shows(2, 11, completed)
}

// The first pass over a store sends a running plan's message as it stands,
// in any mode without its finished tasks' messages, and nothing on a plan
// that is over.
func TestTheFirstPassTellsOnlyWhatRuns(t *testing.T) {
	t.Parallel()
	for mode, want := range map[string]string{
		"plan": "▶️ <b>Plan b-p2</b> · Plan · 1 of 3 tasks finished\n✓ b-t3 One\n● b-t4 Two · devbox\n1 left",
		"task": "▶️ <b>Started</b> · b-t4 Two · devbox",
	} {
		p := newFollowed(t)
		p.settings("plan_messages", mode)
		p.start("t3", "mac")
		p.finish("t3", "")
		p.start("t4", "devbox")
		p.pass()
		p.pass()
		p.sent(mode, want)

		over := newFollowed(t)
		over.settings("plan_messages", mode)
		over.finish("t3", "")
		over.finish("p2", "")
		complete(t, over.l, "p2", "t3: One")
		over.pass()
		over.sent("a finished plan, " + mode)
	}
}

func TestADeletedPlanMessageIsSentAgainOnce(t *testing.T) {
	t.Parallel()
	p := newFollowed(t)
	p.pass()
	p.f.gone = map[float64]bool{11: true}
	p.pass()
	p.sent("no change", unstarted)
	p.start("t3", "mac")
	p.f.setFailures("sendMessage", 1)
	if err := p.l.Pass(t.Context(), instant); err == nil {
		t.Fatal("a failed send was not reported")
	}
	p.restart()
	p.pass()
	one := "▶️ <b>Plan b-p2</b> · Plan · 0 of 3 tasks finished\n● b-t3 One · mac\n2 left"
	p.sent("the next change", unstarted, one, one)
	p.finish("t3", "")
	p.pass()
	p.shows(2, 12, "▶️ <b>Plan b-p2</b> · Plan · 1 of 3 tasks finished\n✓ b-t3 One\n2 left")
	p.f.gone[12] = true
	p.start("t4", "mac")
	p.pass()
	p.sent("deleted again", unstarted, one, one)
}

func TestADroppedPlansMessageIsEditedToItsEnd(t *testing.T) {
	t.Parallel()
	p := newFollowed(t)
	p.pass()
	p.finish("t3", "")
	plan := command(t, p.l.Service, control.Request{Op: "get", ID: p.plan}).Item
	command(t, p.l.Service, control.Request{Op: "cancel", ID: p.plan, Version: plan.Version})
	p.pass()
	p.pass()
	p.sent("dropped", unstarted)
	p.shows(1, 11, "🚫 <b>Plan b-p2 dropped</b> · Plan · 1 of 3 tasks finished\n✓ b-t3 One")
	if left := p.records(); len(left) != 0 {
		t.Errorf("records kept: %+v", left)
	}
}

// A deleted plan's message ends as a dropped one's, and nothing follows it.
func TestADeletedPlansMessageEnds(t *testing.T) {
	t.Parallel()
	p := newFollowed(t)
	p.pass()
	command(t, p.l.Service, control.Request{Op: "delete", ID: p.plan})
	for range 3 {
		p.pass()
	}
	p.sent("deleted", unstarted)
	if left := p.records(); len(left) != 0 {
		t.Errorf("records kept: %+v", left)
	}
}

func TestAOneShotIsFollowedAsItsTask(t *testing.T) {
	t.Parallel()
	l, f, plan := testLoop(t)
	p := &followedPlan{T: t, l: l, f: f, at: instant}
	repo := command(t, l.Service, control.Request{Op: "get", ID: plan}).Item.Repo
	task := command(t, l.Service, control.Request{Op: "do", Item: control.Item{Repo: repo, Title: "Fix it", Body: "## Outcome\nWorks\n## Tests\nCheck it"}}).Item
	p.pass()
	head := "▶️ <b>One-shot b-" + task.ID + "</b> · Fix it\n"
	p.sent("started", head+"1 left")
	p.start(task.ID, "mac")
	p.pass()
	p.shows(1, 11, head+"● mac")
	p.finish(task.ID, "Fixed")
	p.finish(task.Plan, "")
	p.pass()
	p.sent("complete", head+"1 left", "♪ ✅ <b>One-shot b-"+task.ID+" complete</b> · Fix it\n✓ Fixed")
}

// A plan's long message drops its oldest finished tasks, as a count, and
// keeps what runs; a completion folds past twelve.
func TestALongPlanMessageDropsItsOldestFinishedTasks(t *testing.T) {
	t.Parallel()
	long := plan{id: "p2", name: "b-p2", title: "Plan", coordinated: true}
	for i := range 60 {
		id := "t" + string(rune('A'+i))
		long.tasks = append(long.tasks, task{id: id, name: id, title: strings.Repeat("<long> ", 30), state: "done", result: strings.Repeat("r", 120)})
	}
	long.tasks = append(long.tasks, task{name: "b-t99", title: "Last", state: "needs-human", host: "mac"}, task{state: "todo"})
	for _, dashboard := range []string{"", "https://dash.test"} {
		text := long.text(dashboard)
		balanced(t, text)
		if n := units(plain(text)); n > MessageLimit || n < MessageLimit-300 {
			t.Errorf("shows %d characters", n)
		}
		if !strings.Contains(text, " earlier finished tasks\n✓ t") || strings.Contains(text, "✓ tA ") || !strings.Contains(text, "● b-t99 Last · mac · waits for you\n1 left") || strings.Contains(text, "Cut at") {
			t.Errorf("rendered %q", text)
		}
	}
	long.tasks, long.state = long.tasks[:60], "done"
	text := long.text("https://dash.test")
	balanced(t, text)
	if n := units(plain(text)); n > MessageLimit || strings.Contains(text, "Cut at") || !strings.Contains(text, " earlier finished tasks\n✓ t") {
		t.Errorf("a completion shows %d characters: %q", n, text)
	}
	for i := range long.tasks {
		long.tasks[i].title, long.tasks[i].result = "Short", ""
	}
	long.tasks = long.tasks[:14]
	if text = long.text(""); !strings.HasSuffix(text, "\n✓ tL Short\n\n<blockquote expandable>✓ tM Short\n✓ tN Short</blockquote>") {
		t.Errorf("a completion of 14 tasks: %q", text)
	}
}

func TestAPlansMessageSaysWhatItsTasksWaitOn(t *testing.T) {
	t.Parallel()
	p := plan{name: "b-p2", title: "Plan", state: "planned", tasks: []task{{name: "b-t3", title: "One", state: "failed"}}}
	if got := p.text(""); got != "▶️ <b>Plan b-p2 stopped</b> · Plan · 0 of 1 task finished\n● b-t3 One · failed" {
		t.Errorf("a stopped plan: %q", got)
	}
	single := plan{oneShot: true, coordinated: true, title: "Fix", tasks: []task{{name: "b-t3", state: "running"}}}
	if got := single.text(""); got != "▶️ <b>One-shot b-t3</b> · Fix\n● Running" {
		t.Errorf("a one-shot between hosts: %q", got)
	}
	single.state, single.tasks[0].state = "done", "done"
	if got := single.text(""); got != "✅ <b>One-shot b-t3 complete</b> · Fix\n✓ Finished" {
		t.Errorf("a one-shot without a result: %q", got)
	}
	empty := plan{name: "b-p2", title: "Plan", coordinated: true, state: "approved"}
	if got := empty.text(""); got != "▶️ <b>Plan b-p2</b> · Plan" {
		t.Errorf("a plan without tasks yet: %q", got)
	}
}
