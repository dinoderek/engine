package controlrun

import (
	"path"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	gatepkg "github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
)

var incidentFiles = []string{"Dockerfile", "backend/Dockerfile", path.Join("docs", "plans", "progress-log.md"), "frontend/src/__guards__/dockerfile-frontend-sources.test.ts", "backend/src/test/kotlin/com/sophiakyc/rl/MigratedTemplateEquivalenceIT.kt"}

func relaxRepo(t *testing.T, c *Coordinator, id string) control.Item {
	t.Helper()
	repo := execute(t, c.Service, control.Request{Op: "get", ID: id})
	if repo.Gates == nil {
		repo = execute(t, c.Service, control.Request{Op: "gates", ID: id, Version: repo.Version, Item: control.Item{Gates: &control.GateContract{Focused: "test", Full: "all", Checks: []string{"test"}}}})
	}
	return execute(t, c.Service, control.Request{Op: "repo-behind", ID: id, Version: repo.Version, State: "relaxed", Item: control.Item{BehindRule: &control.BehindRule{Paths: map[string][]string{
		"scripts/gate/": {"gate"}, "Dockerfile": {"build"}, "backend/": {"backend"}, "docs/": {"docs"}, "frontend/": {"frontend"},
	}}}})
}

func TestIncidentMergesOnTheRuleAfterRestart(t *testing.T) {
	t.Parallel()
	b := newBehind(t)
	repo := relaxRepo(t, b.c, b.task.Repo)
	b.request()
	ssh := remote.SSH{Name: "devbox", Address: "devbox", Exec: inProcess(hostops.Deps{Home: t.TempDir(), Run: b.gh.run})}
	b.m.reply = func(r hostops.MergeRequest) (hostops.Merged, error) { return remote.ControlMerge(ssh, r) }
	b.restart()
	b.passes(2)
	u, _ := lastUpdate(t, b.c, b.task.ID, control.MergeMerged)
	want := control.MergedBehind{Head: b.tested, Base: b.base, Parent: b.base, Commits: 2, Rule: repo.Version}
	if u.Behind == nil || *u.Behind != want || !strings.Contains(u.Body, "relaxed rule") || b.count(control.MergeTurn) != 0 || len(b.gh.merges) != 1 {
		t.Fatalf("merged %+v, record %+v", u, u.Behind)
	}
}

func TestApprovalPrecedesRelaxedRule(t *testing.T) {
	t.Parallel()
	b := newBehind(t)
	relaxRepo(t, b.c, b.task.Repo)
	b.advance("unmapped")
	b.approve()
	b.request()
	b.passes(1)
	b.landed(b.base, 3)
}

func TestPolicyIsReadAgainBeforeCallingTheHost(t *testing.T) {
	t.Parallel()
	b := newBehind(t)
	repo := relaxRepo(t, b.c, b.task.Repo)
	b.request()
	decide := func() []reconcile.Action {
		v, err := b.c.queueView(repo.ID)
		if err != nil {
			t.Fatal(err)
		}
		return reconcile.DecideQueue(v)
	}
	if ok, err := b.c.steps(decide()); err != nil || !ok {
		t.Fatal(ok, err)
	}
	a := decide()[0]
	execute(t, b.c.Service, control.Request{Op: "repo-behind", ID: repo.ID, Version: repo.Version, State: "strict"})
	if err := b.c.call(repo.ID, a, b.c.Config); err != nil {
		t.Fatal(err)
	}
	b.turned()
}

func TestRefreshKeepsItsWindowAcrossRestartAndLaterRuns(t *testing.T) {
	t.Parallel()
	b := newBehind(t)
	record := func(id string, seconds float64) {
		mutate(t, b.c.Service.Store, func(tx *control.Tx) error {
			tx.PutGateRun(control.StoredGateRun{Task: b.task.ID, RepoID: b.task.Repo, Run: gatepkg.Run{Run: id, Result: "pass", Started: b.c.now(), Seconds: seconds}}, gatepkg.Record{}, time.Time{})
			return nil
		})
	}
	record("long", 5612)
	b.request()
	b.passes(1)
	b.turned()
	b.restart()
	record("longer", 20000)
	b.passes(1)
	q := b.as(control.Request{Op: "merge-extend", ID: b.task.ID, Body: "review"}).Queue
	if len(q) != 1 || q[0].TurnWindow() != 8815*time.Second+control.TurnWait {
		t.Fatal(q)
	}
}

func TestLostRelaxedReplyKeepsOriginalRule(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"strict", "replacement"} {
		t.Run(mode, func(t *testing.T) {
			b := newBehind(t)
			repo := relaxRepo(t, b.c, b.task.Repo)
			b.request()
			b.loseReply(t)
			r := control.Request{Op: "repo-behind", ID: repo.ID, Version: repo.Version, State: "strict"}
			if mode == "replacement" {
				r.State = "relaxed"
				r.Item.BehindRule = &control.BehindRule{Paths: map[string][]string{"else/": {"other"}}}
			}
			execute(t, b.c.Service, r)
			b.passes(2)
			u, _ := lastUpdate(t, b.c, b.task.ID, control.MergeMerged)
			if len(b.gh.merges) != 1 || b.count(control.MergeMerged) != 1 || u.Behind == nil || u.Behind.Rule != repo.Version || u.Behind.Base != b.base || u.Behind.Commits != 2 {
				t.Fatalf("merges %v record %+v", b.gh.merges, u.Behind)
			}
		})
	}
}

func TestUnansweredCallCannotMergeAnOpenPRAfterStrict(t *testing.T) {
	t.Parallel()
	b := newBehind(t)
	repo := relaxRepo(t, b.c, b.task.Repo)
	b.request()
	merge := b.m.reply
	b.m.reply = func(hostops.MergeRequest) (hostops.Merged, error) { return hostops.Merged{}, errGh }
	b.passes(1)
	b.m.reply = merge
	execute(t, b.c.Service, control.Request{Op: "repo-behind", ID: repo.ID, Version: repo.Version, State: "strict"})
	later(b.c, reconcile.CheckEvery)
	b.passes(2)
	b.turned()
}
