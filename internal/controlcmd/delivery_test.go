package controlcmd

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestDeliveryCommandsSetTheModeAndTheGateContract(t *testing.T) {
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "remote").Item
	repo = command(t, e, "repo", "gates", repo.ID, "--version", "1", "--focused", "make test-impacted", "--full", "make test",
		"--check", "ci/tier1", "--check", "test (ubuntu, go)", "--full-refresh").Item
	want := &control.GateContract{Focused: "make test-impacted", Full: "make test", FullRefresh: true, Checks: []string{"ci/tier1", "test (ubuntu, go)"}}
	if !reflect.DeepEqual(repo.Gates, want) {
		t.Fatalf("repo gates: %+v", repo.Gates)
	}
	repo = command(t, e, "repo", "delivery", repo.ID, "--version", "2", "--delivery", "plan").Item
	if repo.Delivery != control.DeliveryPlan {
		t.Fatalf("repo delivery: %+v", repo)
	}
	if both := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Urgent", "--priority", "P0", "--delivery", "plan").Item; both.Priority != "P0" || both.Delivery != control.DeliveryPlan {
		t.Fatalf("plan create --priority --delivery: %+v", both)
	}
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature", "--delivery", "task").Item
	if plan.Delivery != control.DeliveryTask || !reflect.DeepEqual(plan.Gates, want) {
		t.Fatalf("plan create --delivery: %+v", plan)
	}
	plan = command(t, e, "plan", "delivery", plan.ID, "--version", "1", "--delivery", "plan", "--request-key", "k").Item
	if plan.Delivery != control.DeliveryPlan || plan.Integration == nil {
		t.Fatalf("plan delivery: %+v", plan)
	}
	if again := command(t, e, "plan", "delivery", plan.ID, "--version", "1", "--delivery", "plan", "--request-key", "k").Item; again.Version != plan.Version {
		t.Fatalf("a repeated key: version %d then %d", plan.Version, again.Version)
	}
	e.Err.(*bytes.Buffer).Reset()
	if code := Main([]string{"plan", "delivery", plan.ID, "--version", "1", "--delivery", "task"}, e); code != 1 || !strings.Contains(e.Err.(*bytes.Buffer).String(), "version is 2") {
		t.Fatalf("a stale version: %d %s", code, e.Err)
	}
}

func TestDeliveryFlagsBelongToTheirCommands(t *testing.T) {
	e, _ := environment(t)
	for _, args := range [][]string{
		{"plan", "delivery", "p1", "--version", "1"},
		{"repo", "gates", "r1", "--version", "1", "--focused", "x"},
		{"repo", "gates", "r1", "--version", "1", "--full", "x"},
		{"repo", "delivery", "r1", "--version", "1", "--delivery", "plan", "--full", "x"},
		{"task", "create", "--word", "demo", "--repo", "r1", "--plan", "p1", "--title", "x", "--delivery", "plan"},
		{"repo", "add", "--title", "x", "--slug", "o/x", "--remote", "r", "--delivery", "plan"},
		{"plan", "edit", "p1", "--version", "1", "--title", "x", "--delivery", "plan"},
		{"plan", "create", "--word", "demo", "--repo", "r1", "--title", "x", "--check", "ci"},
		{"task", "delivery", "t1", "--version", "1", "--delivery", "plan"},
		{"plan", "create", "--word", "demo", "--repo", "r1", "--title", "x", "--full-refresh=false"},
		{"plan", "gates", "p1", "--version", "1", "--focused", "x", "--full", "y"},
	} {
		e.Err.(*bytes.Buffer).Reset()
		if code := Main(args, e); code != 2 || !strings.Contains(e.Err.(*bytes.Buffer).String(), "engine repo gates <id>") {
			t.Errorf("%v: %d %s", args, code, e.Err)
		}
	}
	for _, line := range []string{"[--delivery task|plan]", "engine plan delivery <id> --version <n> --delivery task|plan [--snapshot <hash>]   (any session of the repository, after preview)",
		"engine repo delivery <id> --version <n> --delivery task|plan   (operator only, sets the default)", "--check <name>]..."} {
		if !strings.Contains(Usage, line) {
			t.Errorf("usage lacks %q", line)
		}
	}
}

func TestLintNamesPlanDeliverysAcceptanceRule(t *testing.T) {
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "remote").Item
	command(t, e, "repo", "gates", repo.ID, "--version", "1", "--focused", "a", "--full", "b")
	for _, mode := range []string{"task", "plan"} {
		plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature", "--delivery", mode).Item
		for range 2 {
			command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", plan.ID, "--title", "Task", "--body", "## Outcome\nWorks\n## Tests\nProve it")
		}
		e.Out.(*bytes.Buffer).Reset()
		code := Main([]string{"lint", plan.ID}, e)
		out := e.Out.(*bytes.Buffer).String()
		if code != 1 || strings.Contains(out, "plan delivery:") != (mode == "plan") {
			t.Fatalf("%s delivery: %d %s", mode, code, out)
		}
	}
}

func TestConversionCLI(t *testing.T) {
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "remote").Item
	command(t, e, "repo", "gates", repo.ID, "--version", "1", "--focused", "fast", "--full", "all")
	p := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Demo").Item
	task := command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", p.ID, "--title", "Build").Item
	command(t, e, "plan", "edit", p.ID, "--version", itoa(p.Version), "--title", "Edited", "--body", "Changed")
	c := command(t, e, "plan", "preview", p.ID).Conversion
	if c.Acceptance != task.ID || c.Snapshot == "" || c.Branch == "" {
		t.Fatal(c)
	}
	args := []string{"plan", "delivery", p.ID, "--delivery", "plan", "--version", itoa(c.Version), "--snapshot"}
	if code := Main(append(args, "old"), e); code != 1 {
		t.Fatal(code)
	}
	applied := command(t, e, append(args, c.Snapshot)...)
	if len(applied.Updates) != 1 || !strings.Contains(applied.Updates[0].Body, "approval required") {
		t.Fatal(applied)
	}
	if applied.Item.Integration.Branch != c.Branch {
		t.Fatal("branch changed")
	}
	if code := Main([]string{"plan", "preview"}, e); code != 2 {
		t.Fatal(code)
	}
}
