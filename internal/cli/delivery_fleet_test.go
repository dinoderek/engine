package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
)

// The end-to-end scenario of plan delivery, on the operations fleet in
// opsfleet_test.go: the real control server, coordinator and SQLite store,
// each host's real `engine host` ops on real git, the first host reached in
// process as engine serve reaches its own and the second over ssh, and the
// fake GitHub. Sessions run the engine commands, git and gates an executor
// would.

// The scenario repository's gate contract and its ./dev: the focused gate
// always passes, and the full gate fails while the tree holds gate.fail.
const (
	focusedCommand = "./dev test focused"
	fullCommand    = "./dev test"
	deliveryDev    = `#!/bin/sh
case "$1 $2" in
"test focused") echo "focused gate: green"; exit 0 ;;
"test for") echo "focused gate for $*: green"; exit 0 ;;
"test ") if [ -f gate.fail ]; then echo "full gate: gate.fail is present" >&2; exit 1; fi; echo "full gate: green"; exit 0 ;;
esac
case "$1" in
doctor) echo "doctor: every tool is installed"; exit 0 ;;
*) echo "usage: ./dev <verb>"; exit 0 ;;
esac
`
	// deliveryAgents lets a refreshed candidate keep its review, and run
	// the lanes of the paths both sides changed.
	deliveryAgents = "# App\n\nEngine refresh: retain review\nEngine refresh: ./dev test for\n"
)

// scenario is a plan in plan delivery, its two independent tasks a and b,
// c depending on a, and acc, its acceptance task, depending on b and c;
// beside it waiter, a task-delivery plan run --after it with one task,
// later, and the fleet's own task-delivery plan with dependant, a task
// depending on c directly.
type scenario struct {
	*opsFleet
	plan, waiter     control.Item
	a, b, c, acc     control.Item
	later, dependant control.Item
	// bug, when set, has c's candidate add gate.fail, which only the full
	// gate catches.
	bug bool
	// observe, when set, sees each stage the scenario reaches.
	observe func(stage string)
	// gates is when the next gate a session runs starts.
	gates time.Time
}

// newScenario sets the scenario up as the operator does: the repository
// opts in to plan delivery after the fleet's plan was created, the
// waiting plan overrides it, and the plan in plan delivery runs.
func newScenario(t *testing.T) *scenario {
	t.Helper()
	sc := &scenario{opsFleet: newOpsFleet(t, "mac", "box"), gates: time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)}
	f := sc.opsFleet
	f.localServerHost()
	f.oneSlotEach()
	f.seedMain(map[string]string{"AGENTS.md": deliveryAgents, "dev": deliveryDev})
	repo := f.get(f.repo.ID)
	f.mustOperator("repo", "gates", repo.ID, "--version", fmt.Sprint(repo.Version), "--focused", focusedCommand, "--full", fullCommand, "--check", "test")
	repo = f.get(f.repo.ID)
	f.mustOperator("repo", "delivery", repo.ID, "--version", fmt.Sprint(repo.Version), "--delivery", control.DeliveryPlan)
	sc.plan = f.create(control.Item{Kind: "plan", Repo: f.repo.ID, Title: "Ship the reader", Body: "## Outcome\n\nA reader.\n"})
	task := func(title string, depends ...string) control.Item {
		return f.create(control.Item{Kind: "task", Repo: f.repo.ID, Plan: sc.plan.ID, Title: title,
			Body: "## Outcome\n\n" + title + ".\n\n## Tests\n\n- Unit.\n", Depends: depends})
	}
	sc.a, sc.b = task("Add the schema"), task("Add the parser")
	sc.c = task("Add the reader", sc.a.ID)
	sc.acc = task("Accept the reader", sc.b.ID, sc.c.ID)
	body := filepath.Join(t.TempDir(), "body.md")
	writeFile(t, body, "## Outcome\n\nDocument the reader.\n")
	var created control.Response
	sc.decode(f.mustOperator("plan", "create", "--word", "demo", "--repo", f.repo.ID, "--title", "Document the reader", "--body-file", body, "--delivery", control.DeliveryTask), &created)
	sc.waiter = *created.Item
	sc.later = f.create(control.Item{Kind: "task", Repo: f.repo.ID, Plan: sc.waiter.ID, Title: "Document the reader", Body: "## Outcome\n\nDocs.\n\n## Tests\n\n- Docs.\n"})
	f.call(control.Request{Op: "approve", ID: sc.waiter.ID, Version: f.get(sc.waiter.ID).Version})
	f.mustOperator("run", sc.waiter.ID, "--after", sc.plan.ID)
	sc.dependant = f.task("Use the reader", sc.c.ID)
	f.call(control.Request{Op: "approve", ID: sc.plan.ID, Version: f.get(sc.plan.ID).Version})
	f.call(control.Request{Op: "state", ID: sc.plan.ID, Version: f.get(sc.plan.ID).Version, State: "planned"})
	f.mustOperator("run", sc.plan.ID)
	return sc
}

func (sc *scenario) decode(out string, v any) {
	sc.t.Helper()
	if err := json.Unmarshal([]byte(out), v); err != nil {
		sc.t.Fatalf("%v in %s", err, out)
	}
}

// localServerHost reaches the first host, which runs the control server, in
// process, as engine serve reaches its own host; the others stay over ssh.
func (f *opsFleet) localServerHost() {
	viaSSH := f.coord.Client
	client := func(h hosts.Host) remote.Client {
		if h.Name != f.names[0] {
			return viaSSH(h)
		}
		return remote.Local{Deps: hostDeps(f.hosts[h.Name].env(strings.NewReader(""), io.Discard, io.Discard))}
	}
	f.coord.Client, f.coord.Ready.Client, f.obs.Client = client, client, client
}

// oneSlotEach leaves each host room for one session, so two sessions at
// once run one on each host.
func (f *opsFleet) oneSlotEach() {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(hosts.ConfigDir(f.hosts[f.names[0]].home), "hosts.toml"))
	if err != nil {
		f.t.Fatal(err)
	}
	f.config = strings.ReplaceAll(string(data), "ram_gb = 24", "ram_gb = 16")
	f.writeConfig()
}

// seedMain commits files onto origin's main, as a merge outside engine
// would.
func (f *opsFleet) seedMain(files map[string]string) string {
	f.t.Helper()
	h := f.hosts[f.names[0]]
	dir := filepath.Join(f.t.TempDir(), "seed")
	h.git("", "clone", "--quiet", f.github.origin, dir)
	for name, content := range files {
		writeExec(f.t, filepath.Join(dir, name), content)
		h.git(dir, "add", name)
	}
	h.git(dir, "commit", "--quiet", "-m", "Seed main")
	h.git(dir, "push", "--quiet", "origin", "HEAD:main")
	return h.git(dir, "rev-parse", "HEAD")
}

// show is the item as the operator's engine plan show or task show prints it.
func (sc *scenario) show(item control.Item) control.Item {
	sc.t.Helper()
	var out control.Response
	sc.decode(sc.mustOperator(item.Kind, "show", item.ID), &out)
	return *out.Item
}

// progress is the plan's delivery progress, as engine plan show prints it.
func (sc *scenario) progress() control.DeliveryProgress {
	sc.t.Helper()
	p := sc.show(sc.plan).Progress
	if p == nil {
		sc.t.Fatal("plan show gives the plan in plan delivery no progress")
	}
	return *p
}

// tip is the plan's recorded integrated tip.
func (sc *scenario) tip() string {
	sc.t.Helper()
	return sc.get(sc.plan.ID).Integration.Tip
}

// branch is the plan's integration branch.
func (sc *scenario) branch() string {
	sc.t.Helper()
	return sc.get(sc.plan.ID).Integration.Branch
}

// originAt is the branch's commit on origin, "" when it has none.
func (sc *scenario) originAt(branch string) string {
	out, _ := sc.hosts[sc.names[0]].run(sc.github.origin, nil, "git", "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return strings.TrimSpace(out)
}

// planSession is a plan task's running session.
type planSession struct {
	*opsSession
	sc *scenario
}

func (sc *scenario) session(task control.Item) *planSession {
	sc.t.Helper()
	return &planSession{opsSession: runningSession(sc.opsFleet, task), sc: sc}
}

// gate runs the repository's focused or full gate in the worktree, as the
// session does, and returns its --ran and the times it attests.
func (s *planSession) gate(command string) (ran string, started, ended time.Time) {
	s.f.t.Helper()
	cmd := exec.Command("sh", "-c", command)
	cmd.Dir = s.worktree
	result := control.RunPassed
	if err := cmd.Run(); err != nil {
		result = control.RunFailed
	}
	took := 5 * time.Minute
	if command == fullCommand {
		took = 20 * time.Minute
	}
	started = s.sc.gates
	s.sc.gates = s.sc.gates.Add(time.Hour)
	return result + " " + command, started, started.Add(took)
}

// evidence is the evidence flags of head on base, gated by command.
func (s *planSession) evidence(base, head, scope, command string) []string {
	s.f.t.Helper()
	ran, started, ended := s.gate(command)
	return []string{"--base", base, "--tree", s.h.git(s.worktree, "rev-parse", head+"^{tree}"), "--scope", scope, "--ran", ran,
		"--started", started.Format(time.RFC3339), "--ended", ended.Format(time.RFC3339), "--verdict", "APPROVED",
		"--evidence", "reviewed: APPROVED; " + ran}
}

// inReview sets the task in review, with the PR when given.
func (s *planSession) inReview(pr ...string) {
	s.f.t.Helper()
	item := s.f.get(s.task)
	args := []string{"task", "state", s.task, "--version", fmt.Sprint(item.Version), "--state", "in-review"}
	if len(pr) > 0 {
		args = append(args, "--pr", pr[0])
	}
	s.must(args...)
}

// integrate requests the integration of head on base, gated by command at
// scope, from review; it returns engine's exit code and errors.
func (s *planSession) integrate(base, head, scope, command string, extra ...string) (int, string) {
	s.f.t.Helper()
	if s.f.get(s.task).State != "in-review" {
		s.inReview()
	}
	args := append([]string{"task", "integrate", s.task, "--head", head}, s.evidence(base, head, scope, command)...)
	code, _, errOut := s.engine(append(args, extra...)...)
	return code, errOut
}

// mustIntegrate is integrate of a candidate that must be accepted.
func (s *planSession) mustIntegrate(base, head, scope, command string) {
	s.f.t.Helper()
	if code, errOut := s.integrate(base, head, scope, command); code != 0 {
		s.f.t.Fatalf("%s: integrate %s on %s: exit %d: %s", s.task, head, base, code, errOut)
	}
}

// refresh rebuilds the session's candidate as one commit on tip, as an
// integrate-turn asks, and returns it.
func (s *planSession) refresh(tip string) string {
	s.f.t.Helper()
	s.h.git(s.worktree, "fetch", "--quiet", "origin", tip)
	s.h.git(s.worktree, "rebase", "--quiet", tip)
	s.h.git(s.worktree, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/"+s.branch)
	return s.headOf()
}

// revalidate runs engine revalidate in the worktree and returns its exit
// code and output.
func (s *planSession) revalidate(reviewed, tip string) (int, string) {
	var out, errOut strings.Builder
	env := s.h.env(strings.NewReader(""), &out, &errOut)
	env.Local = func(name string, args ...string) (string, error) { return s.h.run(s.worktree, nil, name, args...) }
	env.Stream = func(_ []string, streams Streams, name string, args ...string) (int, error) {
		cmd := exec.Command(name, args...)
		cmd.Dir, cmd.Stdout, cmd.Stderr = s.worktree, streams.Out, streams.Err
		err := cmd.Run()
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), nil
		}
		if err != nil {
			return 1, err
		}
		return 0, nil
	}
	code := Run([]string{"revalidate", reviewed, tip}, env)
	return code, out.String() + errOut.String()
}

// integrated reports the commit, has the session report its cleanup as
// an integrated task does, and leaves it idle for its release.
func (s *planSession) integrated() {
	s.f.t.Helper()
	s.must("tell", s.task, "Integrated "+s.f.get(s.task).Integrated.Commit+".")
	idleAfterCleanup(s.f, s.opsSession)
}

// candidate commits a file of the task's in the worktree, on the commit it
// has checked out, and pushes the private branch, rebuilt or not; it
// returns the head.
func (s *planSession) candidate(file, content string) string {
	s.f.t.Helper()
	path := filepath.Join(s.worktree, file)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		s.f.t.Fatal(err)
	}
	writeFile(s.f.t, path, content+"\n")
	s.h.git(s.worktree, "add", file)
	s.h.git(s.worktree, "commit", "--quiet", "-m", file)
	s.h.git(s.worktree, "push", "--quiet", "--force", "origin", "HEAD:refs/heads/"+s.branch)
	return s.headOf()
}

// finalTurn has the acceptance session request its repository's
// finalisation turn.
func (s *planSession) finalTurn() {
	s.f.t.Helper()
	s.must("task", "final-turn", s.task)
	if h := control.Final(s.f.get(s.f.repo.ID)).Holder; h == nil || h.Task != s.task {
		s.f.t.Fatalf("%s did not get the turn: %+v", s.task, h)
	}
}

// openFinal opens the plan's one PR from its integration branch, with the
// contract's check green, and sets the acceptance task in review on it.
func (s *planSession) openFinal() int {
	s.f.t.Helper()
	g := s.f.github
	n := g.open(s.sc.branch(), "", "Ship the reader", "Delivers the plan.")
	g.mu.Lock()
	g.prs[n].Track = true
	g.mu.Unlock()
	g.check(n, "test", "SUCCESS", s.f.clock.now())
	s.inReview(g.url(n))
	return n
}

// requestDelivery has the acceptance session, holding the turn and in
// review on PR n, run the full gate on the plan's tip in its worktree and
// request the final merge; it returns engine's exit code and errors.
func (s *planSession) requestDelivery(n int) (int, string) {
	s.f.t.Helper()
	tip := s.sc.tip()
	s.h.git(s.worktree, "fetch", "--quiet", "origin", tip)
	s.h.git(s.worktree, "reset", "--quiet", "--hard", tip)
	args := append([]string{"task", "merge-ready", s.task, "--pr", s.f.github.url(n), "--head", tip, "--method", "squash"},
		s.evidence(s.sc.originAt("main"), tip, control.ScopeFull, fullCommand)...)
	code, _, errOut := s.engine(args...)
	return code, errOut
}

// restart stops the control server and coordinator and starts them again
// on the store on disk, where sessions reach them.
func (sc *scenario) restart() {
	sc.t.Helper()
	sc.stop()
	sc.start()
	sc.localServerHost()
}

// hostOps logs each `engine host` op the hosts reached over ssh ran, as
// "<host> <op>"; an op named in lose runs, then loses its reply, once.
type hostOps struct {
	ran  []string
	lose map[string]bool
}

func (sc *scenario) observeHosts() *hostOps {
	ops := &hostOps{lose: map[string]bool{}}
	sc.hostReply = func(host string, args []string, env Env) int {
		op := host + " " + args[len(args)-1]
		if len(args) > 1 && args[0] == "host" {
			op = host + " " + args[1]
		}
		ops.ran = append(ops.ran, op)
		if !ops.lose[op] {
			return Run(args, env)
		}
		delete(ops.lose, op)
		env.Out = io.Discard
		Run(args, env)
		fmt.Fprintln(env.Err, "client_loop: send disconnect: Broken pipe")
		return 255
	}
	return ops
}

// count is how many times host ran op.
func (o *hostOps) count(op string) int {
	n := 0
	for _, r := range o.ran {
		if r == op {
			n++
		}
	}
	return n
}

// stage hands the stage the scenario reached to its observer.
func (sc *scenario) stage(name string) {
	if sc.observe != nil {
		sc.observe(name)
	}
}
