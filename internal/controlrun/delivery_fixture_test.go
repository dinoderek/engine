package controlrun

import (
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
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

var isolatedGit = []string{
	"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
	"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
	"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
}

func realGit(dir string, env []string, name string, args ...string) (string, error) {
	return session.RunCommand(dir, append(append([]string{}, env...), isolatedGit...), name, args...)
}

// origin is a bare repository with one commit on main, and a work clone that
// makes and publishes commits, as executors do.
type origin struct {
	t                *testing.T
	bare, work, main string
}

func newOrigin(t *testing.T) *origin {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	o := &origin{t: t, bare: filepath.Join(t.TempDir(), "demo.git"), work: t.TempDir()}
	o.git("", "init", "--bare", "--quiet", "--initial-branch=main", o.bare)
	o.git(o.work, "init", "--quiet", "--initial-branch=main")
	o.git(o.work, "commit", "--quiet", "--allow-empty", "-m", "init")
	o.git(o.work, "push", "--quiet", o.bare, "HEAD:refs/heads/main")
	o.main = o.git(o.work, "rev-parse", "HEAD")
	return o
}

func (o *origin) git(dir string, args ...string) string {
	o.t.Helper()
	return o.gitWith(dir, nil, args...)
}

func (o *origin) gitWith(dir string, env []string, args ...string) string {
	o.t.Helper()
	out, err := realGit(dir, env, "git", args...)
	if err != nil {
		o.t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// tip is branch's commit on origin, "" when origin has none.
func (o *origin) tip(branch string) string {
	out, err := realGit(o.bare, nil, "git", "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// change is one commit on parent that writes content to file, published to
// origin as branch.
func (o *origin) change(parent, file, content, branch string) string {
	o.t.Helper()
	return o.changeFiles(parent, branch, []string{file}, content)
}

func (o *origin) changeFiles(parent, branch string, files []string, content string) string {
	o.t.Helper()
	o.git(o.work, "fetch", "--quiet", o.bare, "+refs/heads/*:refs/remotes/origin/*")
	index := []string{"GIT_INDEX_FILE=" + filepath.Join(o.t.TempDir(), "index")}
	o.gitWith(o.work, index, "read-tree", parent)
	for _, file := range files {
		path := filepath.Join(o.work, file)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			o.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			o.t.Fatal(err)
		}
		blob := o.git(o.work, "hash-object", "-w", path)
		o.gitWith(o.work, index, "update-index", "--add", "--cacheinfo", "100644,"+blob+","+file)
	}
	tree := o.gitWith(o.work, index, "write-tree")
	commit := o.git(o.work, "commit-tree", tree, "-p", parent, "-m", files[0])
	o.git(o.work, "push", "--quiet", o.bare, "+"+commit+":refs/heads/"+branch)
	return commit
}

// set points branch on origin at commit, as another writer might.
func (o *origin) set(branch, commit string) {
	o.t.Helper()
	o.git(o.bare, "update-ref", "refs/heads/"+branch, commit)
}

// gitHost is a host whose plan-branch and integrate ops run engine's real
// host ops on its own home and clone, in process or through an SSH that
// runs `engine host` here; its other ops are host's fakes.
type gitHost struct {
	*host
	inner      remote.Client
	reads      int
	creates    int
	integrates []hostops.IntegrateRequest
	// loseNext makes the next integrate run, then lose its reply; failNext
	// makes it fail before it runs.
	loseNext, failNext bool
	// failing fails every integrate before it runs, and unread every
	// plan-branch op; refusing refuses every integrate.
	// unreachable fails every integrate as an unreachable host; reply
	// answers every integrate with that code and nothing done.
	failing, unread, unreachable bool
	refusing, reply              string
	// gh is the fake GitHub its merges run against; mergeUnreachable
	// fails every merge as an unreachable host.
	t                *testing.T
	gh               *github
	mergeRequests    []hostops.MergeRequest
	mergeUnreachable bool
	// duringMerge runs while a merge call is out; mergeReply, when set,
	// answers it instead. deleting runs before a branch deletion, and
	// deleteErr fails it before it runs.
	duringMerge func()
	// duringIntegrate runs once, while the next integrate call is out.
	duringIntegrate func()
	mergeReply      *hostops.Merged
	deleting        func()
	deleteErr       error
}

func newGitHost(t *testing.T, h *host, viaSSH bool) *gitHost {
	t.Helper()
	d := hostops.Deps{Home: t.TempDir(), Run: realGit}
	if err := os.MkdirAll(filepath.Join(d.Home, ".config", "engine"), 0o700); err != nil {
		t.Fatal(err)
	}
	g := &gitHost{host: h, inner: remote.Local{Deps: d}, t: t}
	if viaSSH {
		g.inner = remote.SSH{Name: "devbox", Address: "devbox", Exec: inProcess(d)}
	}
	return g
}

func (g *gitHost) PlanBranch(r hostops.PlanBranchRequest) (hostops.Branched, error) {
	if r.Delete && g.deleting != nil {
		g.deleting()
	}
	if r.Delete && g.deleteErr != nil {
		return hostops.Branched{}, g.deleteErr
	}
	if r.Base == "" {
		g.reads++
	} else {
		g.creates++
	}
	if g.unread {
		return hostops.Branched{}, errors.New("fatal: could not read from remote repository")
	}
	return remote.PlanBranch(g.inner, r)
}

func (g *gitHost) Integrate(r hostops.IntegrateRequest) (hostops.Integrated, error) {
	g.integrates = append(g.integrates, r)
	if during := g.duringIntegrate; during != nil {
		g.duringIntegrate = nil
		during()
	}
	if g.refusing != "" {
		return hostops.Integrated{}, &hostops.RefusedError{Reason: g.refusing, Cause: hostops.CauseTransient}
	}
	if g.unreachable {
		return hostops.Integrated{}, &remote.UnreachableError{Host: "devbox", Address: "devbox", Detail: "no route to host"}
	}
	if g.reply != "" {
		return hostops.Integrated{Code: g.reply, Reason: "a newer engine's reply"}, nil
	}
	if g.failNext || g.failing {
		g.failNext = false
		return hostops.Integrated{}, errors.New("connection reset before the op ran")
	}
	got, err := remote.Integrate(g.inner, r)
	if g.loseNext {
		g.loseNext = false
		return hostops.Integrated{}, errors.New("connection lost after the op ran")
	}
	return got, err
}

// inProcess is an ssh that runs `engine host` in this process, on d.
func inProcess(d hostops.Deps) remote.Exec {
	return func(in io.Reader, out, errOut io.Writer, _ string, args ...string) (int, error) {
		var words []string
		for _, w := range strings.Split(args[len(args)-1], "' '") {
			words = append(words, strings.ReplaceAll(strings.Trim(w, "'"), `'\''`, "'"))
		}
		if len(words) < 2 || words[0] != "engine" || words[1] != "host" {
			return 127, fmt.Errorf("unexpected command %q", words)
		}
		return hostops.Main(words[2:], d, in, out, errOut), nil
	}
}

// delivery is a running plan in plan delivery over a real origin: tasks
// one, two and three are independent, and acc, its acceptance task,
// depends on all three. Its one host, devbox, has room for four sessions.
type delivery struct {
	t               *testing.T
	c               *Coordinator
	h               *host
	g               *gitHost
	o               *origin
	path            string
	plan            control.Item
	one, two, three control.Item
	acc             control.Item
	// others are hosts besides devbox whose launches a worker may hold.
	others []*host
}

func newDelivery(t *testing.T, viaSSH bool) *delivery {
	t.Helper()
	d := &delivery{t: t, o: newOrigin(t), path: filepath.Join(t.TempDir(), "db")}
	store, err := control.Open(d.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	d.c, d.h = coordinatorOn(t, store)
	d.h.status.FreeSlots, d.h.status.FreeHeavySlots = 4, 4
	d.c.Config.Harnesses["claude"] = hosts.Harness{MaxSessions: 4, Tiers: d.c.Config.Harnesses["claude"].Tiers}
	d.c.Config.Hosts["devbox"] = hosts.Host{Name: "devbox", Harnesses: []string{"claude"}, MaxSessions: 4}
	d.g = newGitHost(t, d.h, viaSSH)
	d.g.gh = newGitHub(t, d.o.bare)
	d.c.Client = func(hosts.Host) remote.Client { return d.g }
	s := d.c.Service
	repo := execute(t, s, control.Request{Op: "create", Item: control.Item{Kind: "repo", Title: "Demo", Slug: "owner/demo", Remote: d.o.bare}})
	execute(t, s, control.Request{Op: "gates", ID: repo.ID, Version: repo.Version,
		Item: control.Item{Gates: &control.GateContract{Focused: "make focused", Full: "make test", Checks: []string{"test"}}}})
	d.plan = execute(t, s, control.Request{Op: "create", Item: control.Item{Kind: "plan", Title: "Feature", Repo: repo.ID, Body: "Requirements", Delivery: control.DeliveryPlan}})
	task := func(depends ...string) control.Item {
		return execute(t, s, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "Task", Repo: repo.ID, Plan: d.plan.ID,
			Body: "## Outcome\nWorks\n## Tests\nProve it", Depends: depends}})
	}
	d.one, d.two, d.three = task(), task(), task()
	d.acc = task(d.one.ID, d.two.ID, d.three.ID)
	d.plan = execute(t, s, control.Request{Op: "approve", ID: d.plan.ID, Version: d.plan.Version})
	d.plan = execute(t, s, control.Request{Op: "run", ID: d.plan.ID, Version: d.plan.Version})
	return d
}

// started passes until the plan is planned, its branch created and its
// independent tasks started.
func (d *delivery) started() {
	d.t.Helper()
	pass(d.t, d.c)
	pass(d.t, d.c)
	for _, task := range []control.Item{d.one, d.two, d.three} {
		if d.item(task.ID).State != "running" {
			d.t.Fatalf("%s did not start: %+v", task.ID, d.item(task.ID))
		}
	}
}

func (d *delivery) item(id string) control.Item {
	d.t.Helper()
	st, err := snapshotOf(d.c.Service.Store)
	if err != nil {
		d.t.Fatal(err)
	}
	return st.Items[id]
}

// integration is the plan's integration record.
func (d *delivery) integration() control.Integration {
	d.t.Helper()
	in := d.item(d.plan.ID).Integration
	if in == nil {
		d.t.Fatal("the plan has no integration branch")
	}
	return *in
}

// worker is the credential of task's current session.
func (d *delivery) worker(task control.Item) control.Actor {
	d.t.Helper()
	st, _ := snapshotOf(d.c.Service.Store)
	at := st.Attempts[st.Items[task.ID].Attempt]
	for _, h := range append([]*host{d.h}, d.others...) {
		if r, ok := h.launches[at.RunID]; ok {
			a, err := d.c.Service.Authenticate(r.Credential, "operator")
			if err != nil {
				d.t.Fatal(err)
			}
			return a
		}
	}
	d.t.Fatalf("no launch of %s", at.ID)
	return control.Actor{}
}

// request has task's executor make its change on the plan's recorded tip,
// publish it on its task branch, and request its integration, in-review,
// as worker. It returns the candidate.
func (d *delivery) request(worker control.Actor, task control.Item, file, content string) string {
	d.t.Helper()
	tip := d.integration().Tip
	head := d.o.change(tip, file, content, session.TaskBranchName(control.Number(d.plan.ID), control.Number(task.ID)))
	if item := d.item(task.ID); item.State != "in-review" {
		if _, err := d.c.Service.Execute(worker, control.Request{Op: "state", ID: task.ID, Version: item.Version, State: "in-review", Key: control.Secret()}); err != nil {
			d.t.Fatal(err)
		}
	}
	start := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
	ev := control.Evidence{Base: tip, Head: head, Tree: d.o.git(d.o.work, "rev-parse", head+"^{tree}"), Scope: control.ScopeFocused,
		Runs: []control.GateRun{{Command: "make focused", Result: control.RunPassed}}, Verdict: "APPROVED", Text: "focused gate green",
		Started: start, Ended: start.Add(time.Minute)}
	if _, err := d.c.Service.Execute(worker, control.Request{Op: control.KindIntegrateRequest, ID: task.ID, Evidence: &ev, Key: control.Secret()}); err != nil {
		d.t.Fatal(err)
	}
	return head
}

// requestSync has task's executor merge main's commit into the plan's
// recorded tip, publish it on its task branch and request its integration on
// the full gate, in-review, as worker. It returns the sync.
func (d *delivery) requestSync(worker control.Actor, task control.Item, main string) string {
	d.t.Helper()
	tip := d.integration().Tip
	tree := d.o.git(d.o.work, "merge-tree", "--write-tree", tip, main)
	sync := d.o.git(d.o.work, "commit-tree", tree, "-p", tip, "-p", main, "-m", "sync")
	d.o.git(d.o.work, "push", "--quiet", d.o.bare, "+"+sync+":refs/heads/"+session.TaskBranchName(control.Number(d.plan.ID), control.Number(task.ID)))
	d.execute(worker, control.Request{Op: "state", ID: task.ID, Version: d.item(task.ID).Version, State: "in-review"})
	ev := control.Evidence{Base: tip, Head: sync, Tree: tree, Scope: control.ScopeFull, Form: control.FormSync,
		Runs: []control.GateRun{{Command: "make test", Result: control.RunPassed}}, Verdict: "APPROVED", Text: "blocked on " + main,
		Started: gate, Ended: gate.Add(time.Hour)}
	d.execute(worker, control.Request{Op: control.KindIntegrateRequest, ID: task.ID, Evidence: &ev})
	return sync
}

// kinds are the kinds of id's updates the coordinator wrote, in order.
func (d *delivery) kinds(id string) []string {
	d.t.Helper()
	st, _ := snapshotOf(d.c.Service.Store)
	var out []string
	for _, u := range st.Updates {
		if u.Item == id && u.Author == "coordinator" {
			out = append(out, u.Kind)
		}
	}
	return out
}
