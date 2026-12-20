package codex

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/harnesstest"
)

type timedTarget struct {
	harnesstest.Target
	commands []harness.SetupCommand
	run      func(harness.SetupCommand) (harness.Result, error)
}

func (t *timedTarget) Run(op harness.SetupCommand) (harness.Result, error) {
	t.commands = append(t.commands, op)
	if t.run != nil {
		return t.run(op)
	}
	if strings.HasSuffix(op.Line, "plugin list --json --marketplace engine") {
		return harness.Result{Out: `{"installed":[]}`}, nil
	}
	return harness.Result{}, nil
}

func TestProfilePluginCommandsCarryDistinctSafeLabels(t *testing.T) {
	t.Parallel()
	target := &timedTarget{}
	run := setupRun{t: target, home: "/private/home", word: "/private/bin"}
	key := run.keyHomeForPlugin("private-key-name")
	if key.profile != run.keyHomeForPlugin("private-key-name").profile ||
		key.profile == run.keyHomeForPlugin("other").profile ||
		!strings.HasPrefix(key.profile, "key-") || strings.Contains(key.profile, "private") {
		t.Fatalf("profile label %q", key.profile)
	}
	_, _, _ = run.addPlugin(key, "")
	want := []string{"marketplace add", "marketplace upgrade", "plugin add", "plugin list"}
	if len(target.commands) != len(want) {
		t.Fatalf("commands %+v", target.commands)
	}
	for i, op := range target.commands {
		if op.Operation != Name+" "+want[i] || op.Profile != key.profile || op.Limit != harness.MarketplaceLimit ||
			!strings.Contains(op.Line, "private-key-name") {
			t.Errorf("command %d: %+v", i, op)
		}
	}
}

func TestInterruptedPluginAddRestoresTheVersionsUsedByLiveSessions(t *testing.T) {
	t.Parallel()
	c := settledCodex(boxHome)
	c.plugin, c.disk.now, c.disk.windows = "0.7.0", 200, []int64{100}
	fixture := newCodexRig(t, c)
	target := &timedTarget{Target: *fixture.tgt}
	target.run = func(op harness.SetupCommand) (harness.Result, error) {
		res, err := target.Sh(op.Line, "")
		if op.Operation == Name+" plugin add" {
			return res, context.Canceled
		}
		if strings.Contains(op.Operation, "restore") && (!op.Cleanup || op.Limit <= 0) {
			t.Fatal("restoration must run even after the setup context is canceled")
		}
		return res, err
	}
	r := setupRun{t: target, home: boxHome, word: boxCodex}
	_, err := r.installPlugin(r.engineHomeForPlugin())
	if !errors.Is(err, context.Canceled) || !slices.Equal(c.versions(boxEngineH), []string{callerPlugin, "0.7.0"}) ||
		len(c.disk.kept) != 0 {
		t.Fatalf("versions %v, kept %v, error %v", c.versions(boxEngineH), c.disk.kept, err)
	}
}

func TestAlreadyInstalledPluginRecoversVersionsLeftAside(t *testing.T) {
	t.Parallel()
	c := settledCodex(boxHome)
	c.disk.kept = map[string][]string{boxEngineH: {"0.7.0"}}
	c.disk.now, c.disk.windows = 200, []int64{100}
	fixture := newCodexRig(t, c)
	if !mustRun(t, fixture) || !slices.Equal(c.versions(boxEngineH), []string{callerPlugin, "0.7.0"}) ||
		len(c.disk.kept) != 0 {
		t.Fatalf("versions %v, kept %v, report %s", c.versions(boxEngineH), c.disk.kept, &fixture.out)
	}
}
