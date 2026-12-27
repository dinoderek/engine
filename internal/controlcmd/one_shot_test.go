package controlcmd

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/controlrun"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

type singleHost struct {
	remote.Client
	launch hostops.ControlRequest
}

func (h *singleHost) Status() (hostops.Status, error) {
	return hostops.Status{FreeSlots: 2, TmuxKnown: true, TmuxStart: 1000}, nil
}
func (h *singleHost) ControlSpawn(r hostops.ControlRequest) (hostops.Spawned, error) {
	h.launch = r
	return hostops.Spawned{Window: "@1", Branch: session.TaskBranchName(r.TaskPlan, r.Spawn.Task)}, nil
}

func TestDoThroughFirstPass(t *testing.T) {
	t.Parallel()
	e, svc := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "remote").Item
	command(t, e, "repo", "gates", repo.ID, "--version", "1", "--focused", "test", "--full", "all", "--check", "ci")
	command(t, e, "repo", "delivery", repo.ID, "--version", "2", "--delivery", "plan")
	command(t, e, "repo", "short", repo.ID, "dm", "--version", "3")
	e.In = strings.NewReader("## Outcome\nIndex results\n## Tests\nCheck indexing")
	task := command(t, e, "do", "--repo", "DM", "--word", "index", "--title", "Index", "--body-file", "-", "--priority", "P0").Item
	p := command(t, e, "plan", "show", task.Plan).Item
	// O1. A single operator command authorizes coordination.
	if !p.OneShot || !p.Coordinating || p.ApprovedVersion == 0 || p.State != "approved" || task.Priority != "P0" {
		t.Fatal(p, task)
	}
	// O4 and O5. Display names identify both records, and input is checked.
	if task.Name != "dm-index-"+task.ID || p.Name != "dm-index-"+p.ID || command(t, e, "task", "show", strings.ToUpper(task.Name)).Item.ID != task.ID {
		t.Fatal(task)
	}
	if Main([]string{"task", "show", "bad-" + task.ID}, e) != 1 || !strings.Contains(e.Err.(*bytes.Buffer).String(), task.Name) {
		t.Fatal(e.Err)
	}
	host := &singleHost{}
	cfg := &hosts.Config{DefaultHarness: "claude", HarnessRatio: map[string]int{"claude": 1}, Harnesses: map[string]hosts.Harness{"claude": {MaxSessions: 2, Tiers: map[hosts.Tier]hosts.TierModel{hosts.Standard: {Model: "executor", Effort: "high"}, hosts.Deep: {Model: "reviewer", Effort: "high"}}}}, Hosts: map[string]hosts.Host{"local": {Name: "local", Harnesses: []string{"claude"}, MaxSessions: 2}}}
	c := controlrun.Coordinator{Service: svc, URL: e.Client.URL, Config: cfg, Host: cfg.Hosts["local"], Client: func(hosts.Host) remote.Client { return host }, Logf: t.Logf}
	if err := c.Pass(t.Context()); err != nil {
		t.Fatal(err)
	}
	// O2. Ordinary task delivery and the repository's gates survive plan defaults.
	got := command(t, e, "task", "show", task.Name).Item
	if got.State != "running" || p.Delivery != "task" || p.Gates == nil || p.Gates.Full != "all" || !strings.Contains(host.launch.Spawn.Kickoff, "Reviewer model: reviewer") {
		t.Fatal(got, host.launch.Spawn.Kickoff)
	}
	// O3. The session and summary present the child without a parent link.
	sessions := command(t, e, "ps")
	if len(sessions.Items) != 1 || sessions.Items[0].Name != task.Name {
		t.Fatal(sessions.Items)
	}
	view, err := svc.Execute(control.Actor{Name: "operator", Role: "operator"}, control.Request{Op: "session-view"})
	if err != nil || len(view.Sessions) != 1 || !view.Sessions[0].OneShot || view.Sessions[0].PlanName != "" {
		t.Fatal(err, view.Sessions)
	}
	out := e.Out.(*bytes.Buffer)
	out.Reset()
	if Main([]string{"summary"}, e) != 0 || strings.Count(out.String(), task.Name) != 1 || !strings.Contains(out.String(), "one-shot") || strings.Contains(out.String(), p.Name) {
		t.Fatal(out.String())
	}
	// O4 and O6. Only the human title carries the new name.
	at := command(t, e, "attempt", "list", task.ID).Attempts[0]
	slug, err := session.ParseRepo(host.launch.Spawn.Repo)
	if err != nil || session.TaskName(slug, host.launch.Spawn.Task) != "demo-"+task.ID[1:] {
		t.Fatal(host.launch.Spawn.Repo, host.launch.Spawn.Task, err)
	}
	if host.launch.Spawn.Title != task.Name+" · Index" || at.Branch != "engine/"+p.ID+"-"+task.ID || at.RunID != fmt.Sprintf("demo-%d-%s", control.Number(task.ID), at.ID) || at.Window != "@1" {
		t.Fatal(at, host.launch.Spawn.Title)
	}
}

func TestWorkUsage(t *testing.T) {
	t.Parallel()
	e, _ := environment(t)
	for _, args := range [][]string{{"do"}, {"plan", "create", "--repo", "r1"}, {"task", "create", "--repo", "r1"}, {"task", "cancel"}, {"drop"}, {"drop", "t1,,t2"}, {"reopen", "t1", "t2", "--version", "3"}, {"repo", "short", "r1", "dm"}} {
		if Main(args, e) != 2 {
			t.Fatal(args)
		}
	}
}
