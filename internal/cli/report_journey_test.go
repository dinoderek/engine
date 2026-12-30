package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/codex"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/queueview"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/session"
	"github.com/dinoderek/engine/internal/telegram"
)

// journey drives the control server and coordinator one pass at a time.
// Only the Bot API, hosts and GitHub are fakes. The dashboard runs in its own process.
type journey struct {
	*opsFleet
	bot  *fakeTelegram
	loop *telegram.Loop
	b    *browser
	base string
	path string
}

func TestReportJourney(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"plan", "task", "off"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			f := newOpsFleet(t, "mac", "box")
			j := &journey{opsFleet: f, bot: newFakeTelegram(t)}
			j.loop = &telegram.Loop{Service: f.coord.Service, Chat: operatorChat, Bot: j.bot.bot(), Logf: t.Logf, PollEvery: 10 * time.Millisecond}
			j.configure()
			f.mustOperator("report", "settings", "notifications", "all")
			f.mustOperator("report", "settings", "plan_messages", mode)
			f.mustOperator("report", "settings", "progress_times", "10:00")
			if mode == "plan" {
				path, ok := findBrowser()
				if !ok {
					t.Skip("no Chromium-family browser is installed")
				}
				j.base = startDashboardOn(t, f.url, f.token).base
				j.path = path
			} else {
				f.mustOperator("report", "settings", "pinned_status", "off")
			}
			j.runJourney(mode)
		})
	}
}

func (j *journey) configure() {
	f := j.opsFleet
	f.extra["mac"] = "capabilities = [\"vm\"]\nmax_heavy_sessions = 1\n"
	f.writeConfig()
	data, err := os.ReadFile(filepath.Join(f.hosts["mac"].home, ".config", "engine", "hosts.toml"))
	if err != nil {
		f.t.Fatal(err)
	}
	f.config = strings.Replace(string(data), "reserve_gb = 8\n", "reserve_gb = 8\nheavy_capabilities = [\"vm\"]\n", 1)
	f.writeConfig()
	q := weeklyReading(f.t, f.clock.now())
	f.hostReply = func(host string, args []string, env Env) int {
		if host != "mac" || args[1] != "status" {
			return Run(args, env)
		}
		var buf bytes.Buffer
		out := env.Out
		env.Out = &buf
		code := Run(args, env)
		var st struct {
			hostops.Envelope
			hostops.Status
		}
		if err := json.Unmarshal(buf.Bytes(), &st); err != nil {
			f.t.Errorf("status: %v", err)
			return 1
		}
		st.Quota = map[string]session.Quota{codex.Name: q}
		if err := json.NewEncoder(out).Encode(st); err != nil {
			f.t.Error(err)
		}
		return code
	}
}

func weeklyReading(t *testing.T, now time.Time) session.Quota {
	home := t.TempDir()
	a := codex.New(harness.Env{Home: home, Now: func() time.Time { return now }}, codex.Options{Quota: func(context.Context, string, string) (json.RawMessage, error) {
		return json.RawMessage(fmt.Sprintf(`{"rateLimits":{"primary":{"usedPercent":92,"windowDurationMins":10080,"resetsAt":%d},"secondary":null}}`, now.Add(24*time.Hour).Unix())), nil
	}})
	h := hosts.Host{Name: "mac", Harnesses: []string{codex.Name}, Bin: map[string]string{codex.Name: "/bin/true"}}
	q := a.Observe(t.Context(), h, nil).Quota
	if q == nil || q.Windows["five_hour"].Minutes != 10080 {
		t.Fatalf("quota %+v", q)
	}
	// The single weekly reading still uses the primary threshold for placement.
	for limit, want := range map[int]string{90: "claude", 93: codex.Name} {
		f := reconcile.Fleet{Now: now, DefaultHarness: codex.Name, Caps: map[string]int{"claude": 3, codex.Name: 3}, HarnessRatio: map[string]int{codex.Name: 2, "claude": 1}, QuotaThresholds: map[string]int{"five_hour": limit, "seven_day": 95},
			Hosts: []reconcile.HostLoad{{Name: "mac", FreeSlots: 2, Harnesses: []string{"claude", codex.Name}, Status: hostops.Status{Quota: map[string]session.Quota{codex.Name: *q}}}}}
		got := f.Place([]reconcile.Want{{ID: "t1"}})
		if len(got) != 1 || got[0].Harness != want {
			t.Fatalf("threshold %d: %+v", limit, got)
		}
	}
	return *q
}

func (j *journey) scan() {
	j.t.Helper()
	if err := j.loop.Pass(j.t.Context(), j.clock.now()); err != nil {
		j.t.Fatal(err)
	}
}

func (j *journey) reports() {
	j.t.Helper()
	if err := j.loop.Reports(j.t.Context(), j.clock.now()); err != nil {
		j.t.Fatal(err)
	}
}

func (j *journey) runJourney(mode string) {
	heavy := func(title string) control.Item {
		return j.create(control.Item{Kind: "task", Repo: j.repo.ID, Plan: j.plan.ID, Title: title, Body: "## Outcome\n\nWorks.\n\n## Tests\n\nTest.", Requires: []string{"vm"}})
	}
	one, two := heavy("Build image"), heavy("Check image")
	three := j.task("Publish image", one.ID, two.ID)
	j.passes(3)
	s := runningSession(j.opsFleet, one)
	s.must("step", one.ID, "Building layers")
	j.scan()
	j.reports()
	s.h.setAgent(s.name, "idle")
	for _, m := range []int{1, 4, 4, 4} {
		j.clock.add(time.Duration(m) * time.Minute)
		j.pass()
		j.scan()
	}
	j.reports()
	j.status(one)
	s.h.setAgent(s.name, "busy")
	j.clock.add(time.Minute)
	j.pass()
	j.scan()
	j.cleared(one)
	j.reports()
	s.must("ask", one.ID, "Keep the image?", "--class", "product", "--choice", "Keep", "--choice", "Drop", "--recommend", "0", "--undo", "Remove image")
	j.scan()
	updates := j.updates(one.ID)
	j.mustOperator("resolve", fmt.Sprint(updates[len(updates)-1].ID), "Keep")
	j.scan()
	j.unattended(one.ID, "on", "--wait", "0")
	s.must("ask", one.ID, "Compress layers?", "--class", "product", "--choice", "Compress", "--choice", "Skip", "--recommend", "0", "--undo", "Rebuild image")
	j.scan()
	j.finish(s, "Built layers")
	for i, item := range []control.Item{two, three} {
		j.passes(2)
		j.scan()
		j.finish(runningSession(j.opsFleet, item), []string{"Verified layers", "Published layers"}[i])
	}
	shot := *j.call(control.Request{Op: "do", Item: control.Item{Kind: "task", Repo: j.repo.ID, Title: "Quick fix", Word: "quick", Body: "## Outcome\n\nWorks.\n\n## Tests\n\nProve it."}}).Item
	j.passes(2)
	j.scan()
	j.finish(runningSession(j.opsFleet, shot), "Fixed docs")
	j.call(control.Request{Op: "upgrade", State: control.UpgradeStart, Upgrade: &control.UpgradeRequest{Commit: "abcdef1", Changes: 1, Titles: []string{"Speed up builds"}}})
	j.clock.add(time.Minute)
	j.call(control.Request{Op: "upgrade", State: control.UpgradeEnd})
	j.clock.add(time.Minute)
	if err := j.store.EndPass(j.clock.now()); err != nil {
		j.t.Fatal(err)
	}
	j.clock.add(10 * time.Minute)
	j.pass()
	j.clock.add(time.Minute)
	j.scan()
	j.progress()
	j.clock.set(j.clock.now().Truncate(time.Hour).Add(time.Hour))
	j.reports()
	j.reports()
	j.messages(mode)
	j.queues()
}

// queues checks the CLI and Telegram against one snapshot. The CLI shows the
// machine's zone and the bot its clock's, which differ off UTC.
func (j *journey) queues() {
	j.t.Helper()
	var q control.FleetQueue
	if err := json.Unmarshal([]byte(j.mustOperator("queue", "--json")), &q); err != nil {
		j.t.Fatal(err)
	}
	if got, want := j.mustOperator("queue"), queueview.Text(q, time.Local); got != want {
		j.t.Errorf("engine queue\n%s\nwant\n%s", got, want)
	}
	want := strings.TrimSpace(queueview.Text(q, j.clock.now().Location()))
	if got := html.UnescapeString(j.command("/queue")); got != want {
		j.t.Errorf("/queue\n%s\nwant\n%s", got, want)
	}
}

func (j *journey) finish(s *opsSession, result string) {
	j.clock.add(time.Minute)
	head := s.commit(s.task+".txt", result)
	n := j.github.open(s.branch, head, result, result)
	j.github.check(n, "test", "SUCCESS", j.clock.now())
	s.inReview(n)
	s.must("task", "merge-ready", s.task, "--pr", j.github.url(n), "--head", head, "--method", "squash", "--verdict", "APPROVED", "--result", result)
	j.passes(3)
	idleAfterCleanup(j.opsFleet, s)
	j.scan()
}

// Run polling only while the clock is frozen. Joining the loop before the
// next pass leaves a deterministic boundary for sends and edits.
func (j *journey) command(cmd string) string {
	j.t.Helper()
	before := len(j.bot.sent("sendMessage"))
	j.bot.mu.Lock()
	j.bot.nextUpd++
	j.bot.queued = append(j.bot.queued, map[string]any{"update_id": j.bot.nextUpd, "message": map[string]any{"message_id": j.bot.nextUpd, "text": cmd, "chat": map[string]any{"id": operatorChat, "type": "private"}}})
	j.bot.mu.Unlock()
	ctx, cancel := context.WithCancel(j.t.Context())
	done := make(chan struct{})
	go func() { defer close(done); j.loop.Run(ctx) }()
	defer func() { cancel(); <-done }()
	eventually(j.t, cmd, func() bool { return len(j.bot.sent("sendMessage")) > before })
	return textOf(j.bot.sent("sendMessage")[before])
}

func reportContains(t *testing.T, got string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !strings.Contains(got, p) {
			t.Errorf("missing %q in %s", p, got)
		}
	}
}

func (j *journey) status(one control.Item) {
	cli, chat := j.mustOperator("report", "status"), j.command("/status")
	views := []string{cli, chat}
	reportContains(j.t, cli, "1 of 2 busy", "heavy 1 of 1 busy", "light work only")
	reportContains(j.t, chat, "mac  1/2", "heavy 1/1", "light work only")
	reportContains(j.t, j.mustOperator("host", "status", "--all"), "weekly", "92%")
	if j.path != "" {
		j.b = launchBrowser(j.t, j.path)
		b := j.b
		b.viewport(1280, 900, false)
		b.navigate(j.base + "/#/now")
		b.waitFor("Now", "document.getElementById('now-results').innerText.includes('Building layers')")
		now := text(b, "#now-results")
		views = append(views, now)
		reportContains(j.t, now, "1 of 2 busy", "Heavy 1 of 1 busy", "Light work only")
		b.navigate(j.base + "/#/inbox")
		b.waitFor("waiting card", fmt.Sprintf("document.querySelector('#card-%s-waiting') !== null", one.ID))
		reportContains(j.t, text(b, "#card-"+one.ID+"-waiting"), "waits for input", "engine attach")
		check(j.t, !strings.Contains(strings.ToLower(text(b, "body")), "acknowledge"), "inbox offers acknowledgement")
	}
	for _, v := range views {
		reportContains(j.t, v, "1 session running", "0 slots the next task can use", "1 stuck", "0 of 3", "Building layers (13 min ago)", "Check image", "no free heavy slot on mac", "codex weekly 92%", "box", "mac")
	}
}

func (j *journey) cleared(one control.Item) {
	reportContains(j.t, j.mustOperator("report", "status"), "0 stuck", "working")
	if j.b == nil {
		return
	}
	b := j.b
	b.do("Runtime.evaluate", map[string]any{"expression": "document.dispatchEvent(new Event('visibilitychange'))"})
	b.waitFor("cleared inbox", fmt.Sprintf("document.getElementById('inbox-head').innerText.includes('0 stuck') && !document.querySelector('#card-%s-waiting')", one.ID))
	b.navigate(j.base + "/#/now")
	tapUntil(b, "#report-settings summary", "settings", "document.getElementById('report-settings').open")
	b.waitFor("CLI schedule", "document.querySelector('[name=progress_times]').value === '10:00'")
	b.do("Runtime.evaluate", map[string]any{"expression": "document.querySelector('[name=pinned_status]').value='off'"})
	tap(b, "#settings-fields button")
	b.waitFor("saved", "document.getElementById('settings-status').innerText.includes('Settings saved.')")
	// Status and clearing share a live inbox. Progress loads independently
	// after four real merges, which can outlast an idle DevTools pipe.
	var marker string
	b.value("localStorage.setItem('report-journey', 'status'); localStorage.getItem('report-journey')", &marker)
	check(j.t, marker == "status", "status browser did not store the isolation marker")
	b.finish()
	if b.cmd.ProcessState == nil {
		j.t.Fatal("status browser still running before merges")
	}
	j.b = nil
}

func (j *journey) progress() {
	cli := j.mustOperator("report", "progress", "--since", j.clock.now().Add(-24*time.Hour).Format(time.RFC3339))
	day, half := j.command("/progress"), j.command("/progress 12h")
	reportContains(j.t, day, "Last 24 h")
	reportContains(j.t, half, "Last 12 h")
	views := []string{cli, day, half}
	if j.path != "" {
		b := launchBrowser(j.t, j.path)
		b.viewport(1280, 900, false)
		b.navigate(j.base + "/#/progress?since=" + j.clock.now().Add(-24*time.Hour).Format(time.RFC3339))
		b.waitFor("four sessions", "document.querySelectorAll('.slot-bar').length === 4")
		var fresh bool
		b.value("localStorage.getItem('report-journey') === null", &fresh)
		check(j.t, fresh, "progress browser inherited the status profile")
		views = append(views, text(b, "#progress-results"))
	}
	for _, v := range views {
		reportContains(j.t, v, "4 tasks finished: 4 on main", "1 plan and 1 one-shot completed", "Built layers", "Verified layers", "Published layers", "Fixed docs", "Speed up builds", "Server down", "10 min", "Keep the image?", "Compress layers?", "mac", "box")
	}
}

func (j *journey) messages(mode string) {
	// A plus denotes an audible message. Every other send must be silent.
	want := []string{}
	add := func(kind string, words ...string) {
		if kind == mode || kind == "" {
			want = append(want, words...)
		}
	}
	add("plan", "Plan app-p2", "Status")
	add("task", "Started</b> · app-t3")
	add("", "+Stuck: waiting", "Status", "+Keep the image?")
	add("task", "Finished</b> · app-t3", "Started</b> · app-t4", "Started</b> · app-t5", "Finished</b> · app-t4", "Finished</b> · app-t5")
	add("", "+Plan app-p2 complete")
	add("plan", "One-shot app-quick")
	add("task", "Started</b> · app-quick", "Finished</b> · app-quick")
	add("", "+One-shot app-quick", "Last 24 h", "Last 12 h", "1 decision taken for you")
	sends := j.bot.sent("sendMessage")
	if len(sends) != len(want) {
		j.t.Fatalf("want %v, got %v", want, sends)
	}
	for i, w := range want {
		c := sends[i]
		reportContains(j.t, textOf(c), strings.TrimPrefix(w, "+"))
		check(j.t, c.Body["disable_notification"] == !strings.HasPrefix(w, "+"), "sound for %s: %v", w, c)
		switch w {
		case "One-shot app-quick":
			j.edits(i, "Fixed docs")
		case "+Stuck: waiting":
			check(j.t, len(choiceButtons(j.t, c)) == 0, "unexpected stuck buttons: %v", c)
			j.edits(i, "No longer stuck")
		case "+Keep the image?":
			j.edits(i, "Answered: Keep")
		case "+Plan app-p2 complete":
			reportContains(j.t, textOf(c), "Built layers", "Verified layers", "Published layers")
		case "+One-shot app-quick":
			reportContains(j.t, textOf(c), "Fixed docs")
		case "1 decision taken for you":
			reportContains(j.t, textOf(c), "4 tasks finished", "Compress layers?", "Rebuild image", "engine overturn")
		}
	}
	if mode == "plan" {
		reportContains(j.t, textOf(sends[0]), "Build image · mac", "2 left")
		j.edits(0, "waits for you", "2 left", "Built layers", "Check image · mac", "Verified layers", "Published layers")
		edits := j.bot.edits(j.bot.message(0))
		check(j.t, edits[1] == textOf(sends[0]) && edits[5] == textOf(sends[5]), "plan edits: %v", edits)
		reportContains(j.t, edits[4], "Publish image", "2 of 3")
		pins := j.bot.sent("pinChatMessage")
		check(j.t, len(pins) == 1 && pins[0].Body["message_id"] == float64(j.bot.message(1)) && pins[0].Body["disable_notification"] == true, "pins %v", pins)
		reportContains(j.t, textOf(sends[1]), "0 stuck", "Building layers")
		j.edits(1, "1 stuck")
		check(j.t, len(j.bot.sent("unpinChatMessage")) == 1, "dashboard did not unpin")
	}
}

func (j *journey) edits(index int, want ...string) {
	j.t.Helper()
	edits := j.bot.edits(j.bot.message(index))
	if len(edits) != len(want) {
		j.t.Fatalf("edits %d: want %v, got %v", index, want, edits)
	}
	for i, w := range want {
		reportContains(j.t, edits[i], w)
	}
}

func TestReportJourneyLegacy(t *testing.T) {
	t.Parallel()
	db := filepath.Join(t.TempDir(), "control.db")
	loadSQL(t, db, filepath.Join("testdata", "records-preplan.sql"))
	// Include a closed plan in the old schema. It must not get a completion alert.
	extra := filepath.Join(t.TempDir(), "closed.sql")
	writeFile(t, extra, `INSERT INTO items VALUES('p90','plan','r1','','done',0,'','',2,'{"id":"p90","kind":"plan","version":2,"repo":"r1","title":"Old delivery","state":"done"}');`)
	loadSQL(t, db, extra)
	s := newControlStackAt(t, db, "devbox")
	s.clock.set(time.Date(2026, 12, 10, 11, 0, 0, 0, time.UTC))
	bot := newFakeTelegram(t)
	loop := telegram.Loop{Service: s.service, Bot: bot.bot(), Chat: operatorChat}
	passes := func() {
		t.Helper()
		for range 2 {
			if err := loop.Pass(t.Context(), s.clock.now()); err != nil {
				t.Fatal(err)
			}
		}
	}
	// A store from before the setting sends only what needs the operator.
	passes()
	if sent := bot.sent("sendMessage"); len(sent) != 0 {
		t.Fatalf("first scans by default: %v", sent)
	}
	if code, _, errOut := reportCLI(t, s, s.token)("settings", "notifications", "all"); code != 0 {
		t.Fatal(errOut)
	}
	passes()
	sent := bot.sent("sendMessage")
	if len(sent) != 1 || sent[0].Body["disable_notification"] != true || len(bot.sent("editMessageText")) != 0 {
		t.Fatalf("first scans: %v", sent)
	}
	reportContains(t, textOf(sent[0]), "Plan", "1 of 3")
	op := tokenVars(t, s, s.token, "")
	reportContains(t, string(legacyRun(t, s, op, "report", "status")), "1 session running", "t4")
	reportContains(t, string(legacyRun(t, s, op, "report", "progress")), "1 task finished: 1 on main", "t3")
}
