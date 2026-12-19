package controlrun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

type host struct {
	status    hostops.Status
	outage    bool
	loseReply bool
	branch    string // the host chose this branch for a first launch, if set
	calls     int
	launches  map[string]hostops.ControlRequest
	released  []string
	outcomes  []hostops.Outcome
	heads     []string
	// note is what each release replies with in its note, unpushed what a
	// moved one says origin lacks, and head the branch head it found.
	note, unpushed, head string
	// releaseErr fails every release.
	releaseErr error
	// refuse, when set, is the reason the host refuses a new dispatch, and
	// refuseCause its cause, none being an older host's.
	refuse, refuseCause string
	// unresolved makes a dispatch fail with no reply and no effect, with
	// the error unresolvedErr, or "connection closed" when it is empty.
	unresolved    bool
	unresolvedErr string
	// typed are the runs and hashes the typed op logged, as "<run> <hash>";
	// typedErr, when set, fails it.
	typed    []string
	typedErr error
}

func (h *host) Typed(runID, hash string) error {
	if h.typedErr != nil {
		return h.typedErr
	}
	h.typed = append(h.typed, runID+" "+hash)
	return nil
}

func (h *host) SyncRepo(string) (hostops.Synced, error)             { panic("legacy GitHub path used") }
func (h *host) Spawn(hostops.SpawnRequest) (hostops.Spawned, error) { panic("legacy GitHub path used") }
func (h *host) Collect(string) (hostops.Collected, error)           { return hostops.Collected{}, nil }
func (h *host) Check(string, io.Writer) (bool, error)               { return true, nil }
func (h *host) Diagnose(hostops.DiagnoseRequest) (hostops.Diagnosis, error) {
	return hostops.Diagnosis{}, errors.New("unused")
}
func (h *host) Release(name string, outcome hostops.Outcome, mergedHead string) (hostops.Released, error) {
	if h.releaseErr != nil {
		return hostops.Released{}, h.releaseErr
	}
	h.released = append(h.released, name)
	h.outcomes = append(h.outcomes, outcome)
	h.heads = append(h.heads, mergedHead)
	for i, w := range h.status.Windows {
		if w.Name == name {
			h.status.Windows = append(h.status.Windows[:i], h.status.Windows[i+1:]...)
			break
		}
	}
	return hostops.Released{Name: name, Note: h.note, Unpushed: h.unpushed, Head: h.head}, nil
}
func (h *host) Status() (hostops.Status, error) {
	if h.outage {
		return hostops.Status{}, errors.New("host unavailable")
	}
	return h.status, nil
}
func (h *host) ControlSpawn(r hostops.ControlRequest) (hostops.Spawned, error) {
	h.calls++
	if prev, ok := h.launches[r.Spawn.RunID]; ok {
		if prev.Credential != r.Credential {
			panic("retry changed credential")
		}
		return hostops.Spawned{Window: "@1", Branch: h.branchFor(prev)}, nil
	}
	name := fmt.Sprintf("demo-%d", r.Spawn.Task)
	if h.unresolved {
		if h.unresolvedErr != "" {
			return hostops.Spawned{}, errors.New(h.unresolvedErr)
		}
		return hostops.Spawned{}, errors.New("connection closed")
	}
	if h.refuse != "" {
		return hostops.Spawned{}, &hostops.RefusedError{Reason: h.refuse, Cause: h.refuseCause}
	}
	// As the host does, a window name in use, live or dead, is refused.
	for _, w := range h.status.Windows {
		if w.Name == name {
			return hostops.Spawned{}, &hostops.RefusedError{Reason: "the tmux session engine already has a window " + name}
		}
	}
	h.launches[r.Spawn.RunID] = r
	// As status does, only the newest run of each name is shown.
	h.status.Runs = slices.DeleteFunc(h.status.Runs, func(run hostops.Run) bool { return run.Name == name })
	h.status.Windows = append(h.status.Windows, hostops.Window{Name: name, ID: "@1", Alive: true, State: session.StateWorking, APIKeyName: r.Spawn.APIKeyName})
	branch := h.branchFor(r)
	h.status.Runs = append(h.status.Runs, hostops.Run{Name: name, Record: session.Record{RunID: r.Spawn.RunID, Name: name, Tmux: "engine:@1", Branch: branch, Harness: r.Spawn.Harness, APIKeyName: r.Spawn.APIKeyName, Spawned: time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)}})
	h.status.FreeSlots--
	if h.loseReply {
		h.loseReply = false
		return hostops.Spawned{}, errors.New("response lost")
	}
	return hostops.Spawned{Window: "@1", Branch: branch}, nil
}

func (h *host) branchFor(r hostops.ControlRequest) string {
	if r.Branch != "" {
		return r.Branch
	}
	if h.branch != "" {
		return h.branch
	}
	if r.TaskPlan > 0 {
		return session.TaskBranchName(r.TaskPlan, r.Spawn.Task)
	}
	return ""
}

func setup(t *testing.T) (*Coordinator, *host, control.Item, control.Item, control.Item) {
	t.Helper()
	return setupAt(t, filepath.Join(t.TempDir(), "db"))
}

// setupAt is setup, its database at path.
func setupAt(t *testing.T, path string) (*Coordinator, *host, control.Item, control.Item, control.Item) {
	t.Helper()
	store, err := control.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := control.Service{Store: store, Now: func() time.Time { return time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC) }}
	repo := execute(t, svc, control.Request{Op: "create", Item: control.Item{Kind: "repo", Title: "Demo", Slug: "owner/demo", Remote: "ssh://example.test/demo"}})
	plan := execute(t, svc, control.Request{Op: "create", Item: control.Item{Kind: "plan", Title: "Feature", Repo: repo.ID, Body: "Requirements"}})
	task := execute(t, svc, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "Task", Repo: repo.ID, Plan: plan.ID, Body: "## Outcome\nWorks\n## Tests\nProve it"}})
	plan = execute(t, svc, control.Request{Op: "approve", ID: plan.ID, Version: plan.Version})
	plan = execute(t, svc, control.Request{Op: "run", ID: plan.ID, Version: plan.Version})
	c, h := coordinatorOn(t, store)
	return c, h, repo, plan, task
}

// coordinatorOn is a coordinator of store, its time fixed, with one host,
// devbox, that has room for two sessions.
func coordinatorOn(t *testing.T, store *control.Store) (*Coordinator, *host) {
	t.Helper()
	svc := control.Service{Store: store, Now: func() time.Time { return time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC) }}
	h := &host{status: hostops.Status{FreeSlots: 2, FreeHeavySlots: 2, TmuxKnown: true, TmuxStart: 1000}, launches: map[string]hostops.ControlRequest{}}
	cfg := &hosts.Config{DefaultHarness: "claude", HarnessRatio: map[string]int{"claude": 1},
		Harnesses: map[string]hosts.Harness{"claude": {MaxSessions: 2, Tiers: map[hosts.Tier]hosts.TierModel{
			hosts.Standard: {Model: "executor", Effort: "high"}, hosts.Deep: {Model: "reviewer", Effort: "high"}}}},
		Hosts: map[string]hosts.Host{"devbox": {Name: "devbox", Harnesses: []string{"claude"}, MaxSessions: 2}}}
	c := &Coordinator{Service: svc, URL: "http://control.test", Config: cfg, Host: cfg.Hosts["devbox"], Client: func(hosts.Host) remote.Client { return h }, Logf: t.Logf}
	return c, h
}

func execute(t *testing.T, s control.Service, r control.Request) control.Item {
	t.Helper()
	r.Key = control.Secret()
	out, err := s.Execute(control.Actor{Name: "operator", Role: "operator"}, r)
	if err != nil {
		t.Fatal(r.Op, err)
	}
	if out.Item == nil {
		return control.Item{}
	}
	return *out.Item
}

// claim has the task's current session write to the server, as one that has
// started its work does.
func claim(t *testing.T, c *Coordinator, task control.Item) {
	t.Helper()
	st, _ := snapshotOf(c.Service.Store)
	at := st.Attempts[st.Items[task.ID].Attempt]
	_, err := c.Service.Execute(control.Actor{Name: at.ID, Role: "worker", Attempt: at.ID}, control.Request{Op: "say", ID: task.ID, Body: "started", Key: control.Secret()})
	if err != nil {
		t.Fatal(err)
	}
}

func pass(t *testing.T, c *Coordinator) {
	t.Helper()
	if err := c.Pass(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestCoordinatorDispatchesWithoutGitHubAndResumesAfterRestart(t *testing.T) {
	c, h, _, plan, task := setup(t)
	pass(t, c)
	pass(t, c)
	if len(h.launches) != 1 {
		t.Fatalf("launches: %v", h.launches)
	}
	st, _ := snapshotOf(c.Service.Store)
	at := st.Attempts[st.Items[task.ID].Attempt]
	if at.State != "running" || st.Items[task.ID].State != "running" {
		t.Fatal("claim not atomic")
	}
	// A fresh coordinator over the same durable state adopts the live session.
	resumed := *c
	pass(t, &resumed)
	if h.calls != 1 {
		t.Fatal("restart dispatched again")
	}
	if err := c.ConfirmEnded(at.ID); err == nil {
		t.Fatal("live execution considered ended")
	}
	h.outage = true
	pass(t, &resumed)
	st, _ = snapshotOf(c.Service.Store)
	if st.Items[task.ID].State != "running" || len(st.Attempts) != 1 {
		t.Fatal("outage changed ownership")
	}
	if err := c.ConfirmEnded(at.ID); err == nil {
		t.Fatal("outage considered dead")
	}
	h.outage = false
	current := st.Items[task.ID]
	execute(t, c.Service, control.Request{Op: "state", ID: task.ID, Version: current.Version, State: "done"})
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	if st.Items[plan.ID].State != "done" {
		t.Fatal(st.Items[plan.ID])
	}
}

func TestUncertainDispatchIsAdoptedWithoutDuplicatingIt(t *testing.T) {
	c, h, _, _, task := setup(t)
	h.loseReply = true
	h.branch = "engine/p2-t3-2"
	pass(t, c)
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	id := st.Items[task.ID].Attempt
	if st.Attempts[id].State != "dispatching" {
		t.Fatal("uncertain dispatch was cleared")
	}
	pass(t, c)
	st, _ = snapshotOf(c.Service.Store)
	if got := st.Attempts[id]; h.calls != 1 || len(h.launches) != 1 || got.State != "running" || got.Branch != h.branch {
		t.Fatalf("dispatch or its recorded branch not adopted: %+v", got)
	}
}

func TestInterruptedBeforeDispatchReusesPersistedIdentity(t *testing.T) {
	c, h, _, _, task := setup(t)
	pass(t, c)
	out, err := c.Service.Dispatch(task, "devbox", "claude", "", "interrupted")
	if err != nil {
		t.Fatal(err)
	}
	pass(t, c)
	st, _ := snapshotOf(c.Service.Store)
	if h.calls != 1 || len(st.Attempts) != 1 || st.Items[task.ID].Attempt != out.Attempt.ID {
		t.Fatal("interrupted dispatch duplicated")
	}
	if st.Items[task.ID].State != "running" || st.Attempts[out.Attempt.ID].State != "running" {
		t.Fatal("recovered dispatch was treated as dead")
	}
}

func TestPlannerDispatchAndInvalidPlanBlock(t *testing.T) {
	c, h, repo, plan, task := setup(t)
	mutate(t, c.Service.Store, func(tx *control.Tx) error { tx.DeleteItem(task.ID); return nil })
	// A repository's heavy requirement is its tasks', never its planner's.
	execute(t, c.Service, control.Request{Op: "edit", ID: repo.ID, Version: repo.Version, Item: control.Item{Requires: []string{"ios"}}})
	c.Config.HeavyCapabilities = []string{"ios"}
	pass(t, c)
	if len(h.launches) != 1 {
		t.Fatalf("planner launches: %d", len(h.launches))
	}
	for _, req := range h.launches {
		if req.Spawn.Heavy || req.Spawn.Tier != "deep" || req.Spawn.Task != control.Number(plan.ID) || req.Spawn.Title != plan.ID+" · Feature" {
			t.Fatal(req)
		}
	}
	// The planner's session remains the unique holder.
	pass(t, c)
	if h.calls != 1 {
		t.Fatal("planner duplicated")
	}
}

// The planner runs with the plan's harness, else the default, and a harness
// the server's host does not run is refused with a notice and no execution.
func TestPlannerHarnessIsThePlansElseTheDefault(t *testing.T) {
	for _, tt := range []struct {
		name, harness, want string
		hostRuns            []string
	}{
		{"default", "", "claude", []string{"claude", "codex"}},
		{"plan's", "codex", "codex", []string{"claude", "codex"}},
		{"undefined", "gemini", "", []string{"claude", "codex"}},
		{"not on the host", "codex", "", []string{"claude"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, h, _, plan, task := setup(t)
			c.Config.Harnesses["codex"] = c.Config.Harnesses["claude"]
			c.Config.Hosts["devbox"] = hosts.Host{Name: "devbox", Harnesses: tt.hostRuns, MaxSessions: 2}
			mutate(t, c.Service.Store, func(tx *control.Tx) error {
				tx.DeleteItem(task.ID)
				p, _ := tx.Item(plan.ID)
				p.Harness = tt.harness
				tx.PutItem(p)
				return nil
			})
			pass(t, c)
			st, _ := snapshotOf(c.Service.Store)
			if tt.want == "" {
				if h.calls != 0 || st.Items[plan.ID].Attempt != "" || len(st.Updates) == 0 ||
					!strings.Contains(st.Updates[len(st.Updates)-1].Body, "planner harness "+tt.harness+" is not one host devbox runs") {
					t.Fatalf("calls %d attempt %q updates %+v", h.calls, st.Items[plan.ID].Attempt, st.Updates)
				}
				return
			}
			if h.calls != 1 {
				t.Fatalf("calls %d", h.calls)
			}
			for _, req := range h.launches {
				if req.Spawn.Harness != tt.want || st.Attempts[st.Items[plan.ID].Attempt].Harness != tt.want {
					t.Fatal(req.Spawn.Harness)
				}
			}
		})
	}
}

func TestCoordinatorCancellationAndObservation(t *testing.T) {
	c, h, _, _, _ := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.Run(ctx)
	if err := c.Pass(ctx); err == nil {
		t.Fatal("pass ignored cancellation")
	}
	h.status.RunsError = "unreadable"
	s := observe(control.Attempt{Host: "devbox", State: "dispatching"}, reconcile.Fleet{Hosts: []reconcile.HostLoad{{Name: "devbox", Status: h.status}}}, "owner/demo", 1)
	if !s.Unknown {
		t.Fatal("unreadable records treated as dead")
	}
}

// The fleet carries the configured quota thresholds and each host's quota
// readings, so placement can prefer a harness with room.
func TestFleetCarriesQuota(t *testing.T) {
	c, h, _, _, _ := setup(t)
	c.Config.QuotaThresholds = map[string]int{"seven_day": 95}
	h.status.Quota = map[string]session.Quota{"claude": {Harness: "claude", ObservedAt: 1, Windows: map[string]session.QuotaWindow{"seven_day": {Used: 97, ResetsAt: 2}}}}
	f := c.fleet(c.Config, c.Host)
	if f.QuotaThresholds["seven_day"] != 95 || f.Hosts[0].Status.Quota["claude"].Windows["seven_day"].Used != 97 {
		t.Fatalf("fleet %+v", f)
	}
}
