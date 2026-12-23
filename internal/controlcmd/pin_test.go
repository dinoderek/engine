package controlcmd

import (
	"strings"
	"testing"
)

func TestCLIPinReasonReachesOperatorDecision(t *testing.T) {
	t.Parallel()
	e, _ := environment(t)
	repo, plan := keyedPlan(t, e)
	args := []string{"task", "create", "--word", "demo", "--repo", repo, "--plan", plan, "--title", "Build", "--harness", "codex"}
	if msg := failing(t, e, args...); !strings.Contains(msg, "--pin-reason") {
		t.Fatalf("missing reason returned %q", msg)
	}
	out := command(t, e, append(args, "--pin-reason", "Explicit operator choice")...)
	if out.Item.Harness != "codex" || out.Item.PinReason != "Explicit operator choice" {
		t.Fatalf("created task = %+v", out.Item)
	}
	history := command(t, e, "updates", out.Item.ID).Updates
	if len(history) != 1 || history[0].Pin == nil || history[0].Pin.Reason != out.Item.PinReason {
		t.Fatalf("pin history = %+v", history)
	}
}
