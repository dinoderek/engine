package codex

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/harnesstest"
)

type timedTarget struct {
	harnesstest.Target
	commands []harness.SetupCommand
}

func (t *timedTarget) Run(op harness.SetupCommand) (harness.Result, error) {
	t.commands = append(t.commands, op)
	if strings.HasSuffix(op.Line, "plugin list --json") {
		return harness.Result{Out: `{"plugins":[]}`}, nil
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
