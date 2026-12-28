package controlrun

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
)

// The seeds of the origin, and of a delivery at each state tests start from.
// Each is built from a copy of the one before.
var originSeed, approvedSeed, startedSeed, integratedSeed seed

// The entries of a delivery's root. Its origin alone is mainFile, holding
// main's commit, bareDir and workDir.
const (
	mainFile  = "main"
	bareDir   = "demo.git"
	workDir   = "work"
	homeDir   = "home"
	dbFile    = "db"
	stateFile = "state.json"
)

// seedRemote is the repository's remote in a seed's database, which cannot
// hold a path: each copy records its own origin there (deliveryFrom).
const seedRemote = "ssh://example.test/demo"

// deliveryState is what a delivery holds in memory at rest.
type deliveryState struct {
	Plan, One, Two, Three, Acc control.Item

	Status   hostops.Status
	Calls    int
	Launches map[string]hostops.ControlRequest
	Released []string
	Outcomes []hostops.Outcome
	Heads    []string
	Typed    []string

	Reads, Creates int
	Integrates     []hostops.IntegrateRequest
	// Commits are what integrateAll returned.
	Commits map[string]string
}

// newDelivery is a delivery whose plan is approved and running, before any
// pass.
func newDelivery(t *testing.T, viaSSH bool) *delivery {
	t.Helper()
	d, _ := deliveryFrom(t, &approvedSeed, buildApproved, viaSSH)
	return d
}

// startedDelivery is a delivery that has started, as another coordinator
// left it. Over SSH its passes run here, on that transport.
func startedDelivery(t *testing.T, viaSSH bool) *delivery {
	t.Helper()
	if viaSSH {
		d := newDelivery(t, viaSSH)
		d.started()
		return d
	}
	d, _ := deliveryFrom(t, &startedSeed, buildStarted, false)
	return d
}

func buildStarted(t *testing.T) (tree, error) {
	d := newDelivery(t, false)
	d.started()
	return d.capture(nil)
}

// integratedDelivery is a delivery that has done integrateAll, whose results
// it returns too, as another coordinator left it. Over SSH its passes run
// here, on that transport.
func integratedDelivery(t *testing.T, viaSSH bool) (*delivery, string, map[string]string) {
	t.Helper()
	if viaSSH {
		d := newDelivery(t, viaSSH)
		tip, commits := d.integrateAll()
		return d, tip, commits
	}
	d, commits := deliveryFrom(t, &integratedSeed, buildIntegrated, false)
	d.c.Wake = func(reconcile.Session, string) error { return nil }
	return d, d.integration().Tip, commits
}

func buildIntegrated(t *testing.T) (tree, error) {
	d := startedDelivery(t, false)
	_, commits := d.integrateStarted()
	return d.capture(commits)
}

func buildApproved(t *testing.T) (tree, error) {
	d := deliveryAt(t, originRoot(t), false)
	d.approve(seedRemote)
	return d.capture(nil)
}

// approve creates the plan and its tasks through the service, in a repository
// at url, on a delivery with no records.
func (d *delivery) approve(url string) {
	t := d.t
	t.Helper()
	d.h.status.FreeSlots, d.h.status.FreeHeavySlots = 4, 4
	s := d.c.Service
	repo := execute(t, s, control.Request{Op: "create", Item: control.Item{Kind: "repo", Title: "Demo", Slug: "owner/demo", Remote: url}})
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
}

// deliveryAt is a delivery over root's origin, host home and database, which
// it makes if missing. Its host is as coordinatorOn makes it.
func deliveryAt(t *testing.T, root string, viaSSH bool) *delivery {
	t.Helper()
	d := &delivery{t: t, root: root, o: originAt(t, root), path: filepath.Join(root, dbFile)}
	store, err := control.Open(d.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	d.c, d.h = coordinatorOn(t, store)
	d.c.Config.Harnesses["claude"] = hosts.Harness{MaxSessions: 4, Tiers: d.c.Config.Harnesses["claude"].Tiers}
	d.c.Config.Hosts["devbox"] = hosts.Host{Name: "devbox", Harnesses: []string{"claude"}, MaxSessions: 4}
	d.g = gitHostAt(t, d.h, filepath.Join(root, homeDir), viaSSH)
	d.g.gh = newGitHub(t, d.o.bare)
	d.c.Client = func(hosts.Host) remote.Client { return d.g }
	return d
}

// capture closes the delivery and returns its files. The database is
// SQLite's own compact copy, whose repository has seedRemote.
func (d *delivery) capture(commits map[string]string) (tree, error) {
	d.t.Helper()
	store := d.c.Service.Store
	mutate(d.t, store, setRemote(d.plan.Repo, seedRemote))
	if err := store.Backup(d.t.Context(), filepath.Join(d.root, "backup")); err != nil {
		return tree{}, err
	}
	if err := store.Close(); err != nil {
		return tree{}, err
	}
	if err := os.Rename(filepath.Join(d.root, "backup"), d.path); err != nil {
		return tree{}, err
	}
	state, err := json.Marshal(deliveryState{Plan: d.plan, One: d.one, Two: d.two, Three: d.three, Acc: d.acc,
		Status: d.h.status, Calls: d.h.calls, Launches: d.h.launches, Released: d.h.released, Outcomes: d.h.outcomes, Heads: d.h.heads, Typed: d.h.typed,
		Reads: d.g.reads, Creates: d.g.creates, Integrates: d.g.integrates, Commits: commits})
	if err != nil {
		return tree{}, err
	}
	if err := os.WriteFile(filepath.Join(d.root, stateFile), state, 0o600); err != nil {
		return tree{}, err
	}
	return captureTree(d.root, mainFile, bareDir, workDir, homeDir, dbFile, stateFile)
}

// deliveryFrom is a private copy of s's delivery, with the commits its
// capture was given.
func deliveryFrom(t *testing.T, s *seed, build func(*testing.T) (tree, error), viaSSH bool) (*delivery, map[string]string) {
	t.Helper()
	needGit(t)
	root := s.copyTo(t, build)
	data, err := os.ReadFile(filepath.Join(root, stateFile))
	if err != nil {
		t.Fatal(err)
	}
	var st deliveryState
	if err := json.Unmarshal(data, &st); err != nil {
		t.Fatal(err)
	}
	d := deliveryAt(t, root, viaSSH)
	d.plan, d.one, d.two, d.three, d.acc = st.Plan, st.One, st.Two, st.Three, st.Acc
	d.h.status, d.h.calls, d.h.released, d.h.outcomes, d.h.heads, d.h.typed = st.Status, st.Calls, st.Released, st.Outcomes, st.Heads, st.Typed
	if st.Launches != nil {
		d.h.launches = st.Launches
	}
	d.g.reads, d.g.creates, d.g.integrates = st.Reads, st.Creates, st.Integrates
	mutate(t, d.c.Service.Store, setRemote(d.plan.Repo, d.o.bare))
	return d, st.Commits
}

func setRemote(repo, url string) func(*control.Tx) error {
	return func(tx *control.Tx) error {
		it, ok := tx.Item(repo)
		if !ok {
			return errors.New("the delivery's repository is missing")
		}
		it.Remote = url
		tx.PutItem(it)
		return nil
	}
}
