package cli

import (
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/controlrun"
	"github.com/dinoderek/engine/internal/harness/claude"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/session"
	"github.com/dinoderek/engine/internal/telegram"
)

// handoff is one fleet, seen from its hosts, its command line and the
// operator's phone, for the scenarios that cross the scheduler, a host and
// Telegram: a journey whose coordinator has every recovery class, as engine
// serve's has. Its host mac has room for three sessions, each of them heavy,
// and box, for one. Its repository delivers plans through finalisation turns.
type handoff struct {
	*journey
	// ran counts the host ops, as "<host> <op>", and broken fails one, as a
	// lost connection does, before it runs. A pass reads its hosts at once.
	mu     sync.Mutex
	ran    map[string]int
	broken map[string]bool
	// deaf fails every key typed into a session's window.
	deaf bool
	// woken are the sessions typed into, by task.
	woken map[string]int
	// kept is the loop that opens and closes the operator's helpers.
	kept *controlrun.Sessions
}

func newHandoff(t *testing.T) *handoff {
	t.Helper()
	f := newOpsFleet(t, "mac", "box")
	r := &handoff{journey: &journey{opsFleet: f, bot: newFakeTelegram(t)}, ran: map[string]int{}, broken: map[string]bool{}, woken: map[string]int{}}
	f.extra["mac"] = "max_sessions = 3\nmax_heavy_sessions = 3\ncapabilities = [\"vm\"]\n"
	f.extra["box"] = "max_sessions = 1\ncapabilities = [\"linux\"]\n"
	f.writeConfig()
	data, err := os.ReadFile(filepath.Join(hosts.ConfigDir(f.hosts["mac"].home), "hosts.toml"))
	if err != nil {
		t.Fatal(err)
	}
	f.config = strings.Replace(string(data), "reserve_gb = 8\n", "reserve_gb = 8\nheavy_capabilities = [\"vm\"]\n", 1)
	f.writeConfig()
	f.hostReply = func(host string, args []string, env Env) int {
		op := host + " " + args[1]
		r.mu.Lock()
		r.ran[op]++
		broken := r.broken[op]
		r.mu.Unlock()
		if broken {
			fmt.Fprintln(env.Err, "client_loop: send disconnect: Broken pipe")
			return 255
		}
		return Run(args, env)
	}
	r.wire()
	f.seedMain(map[string]string{"AGENTS.md": deliveryAgents, "dev": deliveryDev})
	f.mustOperator("repo", "gates", f.repo.ID, "--version", fmt.Sprint(f.get(f.repo.ID).Version), "--focused", focusedCommand, "--full", fullCommand, "--check", "test")
	f.mustOperator("drop", f.plan.ID)
	return r
}

// wire adds to the fleet's coordinator what a server that has just started
// has beside it: the recovery classes, the helpers' loop and the bot.
func (r *handoff) wire() {
	c := r.coord
	c.Recovery = controlrun.RecoveryClasses()
	wake := c.Wake
	c.Wake = func(s reconcile.Session, text string) error {
		if r.deaf {
			return fmt.Errorf("the pane of %s is gone", s.Name)
		}
		err := wake(s, text)
		if err == nil {
			r.woken[strings.Replace(s.Name, "app-", "t", 1)]++
		}
		return err
	}
	r.kept = controlrun.NewSessions()
	r.kept.Service, r.kept.URL, r.kept.Client, r.kept.Now, r.kept.Logf = c.Service, r.url, c.Client, r.clock.now, c.Logf
	r.kept.Config = func() (*hosts.Config, hosts.Host, error) { return hosts.Open(hosts.ConfigDir(c.Home)) }
	r.kept.Harness = func(*hosts.Config, hosts.Host) string { return claude.Name }
	r.loop = &telegram.Loop{Service: c.Service, Chat: operatorChat, Bot: r.bot.bot(), Logf: r.t.Logf, PollEvery: 10 * time.Millisecond}
}

// breaks has the op, "<host> <op>", fail from now on, or work again.
func (r *handoff) breaks(op string, broken bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.broken[op] = broken
}

// restart stops the server and starts another on its store.
func (r *handoff) restart() {
	r.t.Helper()
	r.stop()
	r.start()
	r.wire()
}

// after lets d go by, then has the coordinator pass and the bot look, n times.
func (r *handoff) after(d time.Duration, n int) {
	r.t.Helper()
	for range n {
		r.clock.add(d)
		r.pass()
		r.scan()
		r.reports()
	}
}

// plan is the one task of a new running plan, on a host that has needs.
func (r *handoff) plan(title, delivery string, needs ...string) control.Item {
	r.t.Helper()
	plan := r.create(control.Item{Kind: "plan", Repo: r.repo.ID, Title: title, Body: "## Outcome\n\n" + title + ".\n", Delivery: delivery})
	task := r.create(control.Item{Kind: "task", Repo: r.repo.ID, Plan: plan.ID, Title: title, Requires: needs,
		Body: "## Outcome\n\n" + title + ".\n\n## Tests\n\n- Unit.\n"})
	r.call(control.Request{Op: "approve", ID: plan.ID, Version: r.get(plan.ID).Version})
	r.mustOperator("run", plan.ID)
	return task
}

// finalist is a plan's one session, its acceptance task's.
type finalist struct {
	*opsSession
	r *handoff
}

func (r *handoff) at(task control.Item) *finalist {
	r.t.Helper()
	return &finalist{opsSession: r.session(task), r: r}
}

func (s *finalist) idle() { s.h.setAgent(s.name, "idle") }
func (s *finalist) busy() { s.h.setAgent(s.name, "busy") }

func (s *finalist) attempt() control.Attempt {
	all := s.f.attempts(s.task)
	return all[len(all)-1]
}

// integration is the branch and tip of the session's plan.
func (s *finalist) integration() control.Integration {
	s.f.t.Helper()
	return *s.f.get(s.f.get(s.task).Plan).Integration
}

// review opens the plan's one PR, its check still running, and has the task
// in review on it.
func (s *finalist) review() int {
	s.f.t.Helper()
	g, in := s.f.github, s.integration()
	n := g.open(in.Branch, "", "Ship "+s.task, "Delivers the plan.")
	g.mu.Lock()
	g.prs[n].Track = true
	g.mu.Unlock()
	g.check(n, "test", "", s.f.clock.now())
	if item := s.f.get(s.task); item.State == "in-review" {
		s.must("task", "state", s.task, "--version", fmt.Sprint(item.Version), "--state", "running")
	}
	s.inReview(n)
	return n
}

// waitForCI has the holder wait for the checks of PR n at its plan's tip, and
// end its turn.
func (s *finalist) waitForCI(n int) {
	s.f.t.Helper()
	s.must("task", "final-wait", s.task, "--pr", s.f.github.url(n), "--head", s.integration().Tip)
	s.idle()
}

// checkpoint asks whether the session may go on, and is the answer.
func (s *finalist) checkpoint() string {
	s.f.t.Helper()
	var out control.Response
	if err := json.Unmarshal([]byte(s.must("task", "checkpoint", s.task)), &out); err != nil {
		s.f.t.Fatal(err)
	}
	return out.Checkpoint
}

// evidence is the gate flags of head on base, passed in full.
func (s *finalist) evidence(base, head string) []string {
	return []string{"--base", base, "--head", head, "--tree", s.h.git(s.worktree, "rev-parse", head+"^{tree}"), "--scope", control.ScopeFull,
		"--ran", "passed " + fullCommand, "--started", "2026-11-20T08:00:00Z", "--ended", "2026-11-20T08:20:00Z", "--verdict", "APPROVED", "--evidence", "reviewed and gated"}
}

// sync merges main into the plan's tip and asks for its integration, as an
// acceptance task that fell behind does, and ends its turn.
func (s *finalist) sync() {
	s.f.t.Helper()
	tip := s.integration().Tip
	s.h.git(s.worktree, "fetch", "--quiet", "origin")
	s.h.git(s.worktree, "reset", "--quiet", "--hard", tip)
	s.h.git(s.worktree, "merge", "--quiet", "--no-ff", "-m", "sync", "origin/main")
	s.h.git(s.worktree, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/"+s.branch)
	if item := s.f.get(s.task); item.State != "in-review" {
		s.must("task", "state", s.task, "--version", fmt.Sprint(item.Version), "--state", "in-review")
	}
	s.must(append([]string{"task", "integrate", s.task, "--form", "sync"}, s.evidence(tip, s.headOf())...)...)
	s.idle()
}

// change integrates a file of the task's own into its plan's branch.
func (s *finalist) change() {
	s.f.t.Helper()
	tip := s.integration().Tip
	s.h.git(s.worktree, "fetch", "--quiet", "origin", tip)
	s.h.git(s.worktree, "reset", "--quiet", "--hard", tip)
	head := s.commit(s.task+".txt", "Add "+s.task)
	s.must("task", "state", s.task, "--version", fmt.Sprint(s.f.get(s.task).Version), "--state", "in-review")
	s.must(append([]string{"task", "integrate", s.task}, s.evidence(tip, head)...)...)
}

// deliver opens the plan's one PR if there is none, with its check green, and
// asks for its merge at the plan's tip.
func (s *finalist) deliver(n int) {
	s.f.t.Helper()
	if n == 0 {
		n = s.review()
	}
	s.f.github.finish(n, "test", "SUCCESS")
	base := s.h.git(s.f.github.origin, "rev-parse", "refs/heads/main")
	s.must(append([]string{"task", "merge-ready", s.task, "--pr", s.f.github.url(n), "--method", "squash"}, s.evidence(base, s.integration().Tip)...)...)
	s.idle()
}

// wantDelivered fails unless the session's plan is done.
func (s *finalist) wantDelivered() {
	s.f.t.Helper()
	if item := s.f.get(s.f.get(s.task).Plan); item.State != "done" {
		s.f.t.Fatalf("%s's plan is %s: %v\n%s", s.task, item.State, updateKinds(s.f, s.task), s.f.logs)
	}
}

// cleansUp has the session, woken for its merge, clean up and end its turn.
func (s *finalist) cleansUp() {
	s.f.t.Helper()
	s.must("task", "cleaned", s.task)
	s.idle()
}

// turn is the repository's finalisation turn on host.
func (r *handoff) turn(host string) (holder *control.FinalTurn, waiting []string) {
	r.t.Helper()
	f := control.Final(r.get(r.repo.ID))
	if f.Holder != nil {
		f.Others = append(f.Others, *f.Holder)
	}
	for _, h := range f.Others {
		if h.Host == host {
			holder = &h
		}
	}
	for _, w := range f.Waiting {
		if w.Host == host {
			waiting = append(waiting, w.Task)
		}
	}
	return holder, waiting
}

// wantTurn fails unless holder has mac's turn, "" for nobody, and waiting wait
// for it in that order.
func (r *handoff) wantTurn(when, holder string, waiting ...string) {
	r.t.Helper()
	h, w := r.turn("mac")
	got := ""
	if h != nil {
		got = h.Task
	}
	if got != holder || !slices.Equal(w, waiting) {
		r.t.Fatalf("%s: %q has the turn and %v wait, want %q and %v\n%s", when, got, w, holder, waiting, r.logs)
	}
}

// queue is the fleet's queue as engine queue --json gives it, once its text,
// /queue and /status are seen to tell the same.
func (r *handoff) queue() control.FleetQueue {
	r.t.Helper()
	r.queues()
	var q control.FleetQueue
	if err := json.Unmarshal([]byte(r.mustOperator("queue", "--json")), &q); err != nil {
		r.t.Fatal(err)
	}
	waiting := len(slices.DeleteFunc(slices.Clone(q.Turns), func(t control.QueueTurn) bool { return t.Place == 0 }))
	want := fmt.Sprintf("Queue · %s · %d ready · %d blocked · %d waiting for turns", q.Pass.State, len(q.Ready), len(q.Blocked), waiting)
	if got := html.UnescapeString(r.command("/status")); !strings.Contains(got, want) {
		r.t.Errorf("/status says no %q in\n%s", want, got)
	}
	return q
}

// wantSlots fails unless every surface shows mac's three heavy slots split so,
// each counted once.
func (r *handoff) wantSlots(when string, running, lent, parked int) control.FleetQueue {
	r.t.Helper()
	q := r.queue()
	at := slices.IndexFunc(q.Hosts, func(h control.QueueHost) bool { return h.Name == "mac" })
	if at < 0 || q.Hosts[at].Capacity == nil {
		r.t.Fatalf("%s: hosts %+v", when, q.Hosts)
	}
	got, busy := *q.Hosts[at].Capacity, running+lent
	want := control.HostCapacity{Slots: 3, Running: running, Lent: lent, Free: 3 - busy, Parked: parked, HeavySlots: 3, HeavyBusy: busy, HeavyFree: 3 - busy}
	if got != want {
		r.t.Fatalf("%s: mac has %+v, want %+v\n%s", when, got, want, r.mustOperator("queue"))
	}
	return q
}

// rung are the texts of the messages the bot sent unasked with a sound.
func (r *handoff) rung() []string {
	var out []string
	for _, c := range r.bot.sent("sendMessage") {
		if c.Body["disable_notification"] != true {
			out = append(out, textOf(c))
		}
	}
	return out
}

// diagnoses is how many diagnoses the fleet's hosts have run.
func (r *handoff) diagnoses() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ran["mac diagnose"] + r.ran["box diagnose"]
}

// wantCalm fails if waiting on engine cost anything a stall, an incident, a
// diagnosis or an audible message.
func (r *handoff) wantCalm(when string) {
	r.t.Helper()
	var report control.RecoveryStatus
	if err := json.Unmarshal([]byte(r.mustOperator("recovery", "status", "--json")), &report); err != nil {
		r.t.Fatal(err)
	}
	for _, inc := range slices.Concat(report.Active, report.Recent) {
		if inc.Class == string(recovery.Session) {
			r.t.Fatalf("%s: incident %+v", when, inc)
		}
	}
	if n := r.diagnoses(); n != 0 {
		r.t.Fatalf("%s: %d diagnoses", when, n)
	}
	if got := r.rung(); len(got) != 0 {
		r.t.Fatalf("%s: rang %q", when, got)
	}
}

// gate writes what a runner in the session's worktree would have the host see
// of its gate now: running in lanes, or ended in state.
func (s *finalist) gate(started time.Time, state string, lanes ...string) {
	s.f.t.Helper()
	dir := filepath.Join(s.h.git(s.worktree, "rev-parse", "--absolute-git-dir"), session.StageDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		s.f.t.Fatal(err)
	}
	now := s.f.clock.now()
	seen := map[string]any{"format": 1, "run": s.runID, "id": strings.Repeat("a", 32), "source": "dev", "stage": "focused", "started": started, "state": state}
	name := strings.Repeat("a", 32) + ".json"
	if state == session.StageRunning {
		seen["lanes"] = lanes
	} else {
		seen["ended"] = now
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			s.f.t.Fatal(err)
		}
		name = "last.json"
	}
	data, err := json.Marshal(seen)
	if err != nil {
		s.f.t.Fatal(err)
	}
	writeFile(s.f.t, filepath.Join(dir, name), string(data))
	if err := os.Chtimes(filepath.Join(dir, name), now, now); err != nil {
		s.f.t.Fatal(err)
	}
}
