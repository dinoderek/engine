package controlcmd

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestParseAStep(t *testing.T) {
	t.Parallel()
	env := Env{Getenv: func(string) string { return "" }}
	r, err := Parse([]string{"step", "t7", "Review round 2", "--request-key", "k"}, env)
	if err != nil || r.Op != control.KindStep || r.ID != "t7" || r.Body != "Review round 2" || r.Key != "k" {
		t.Fatalf("got %+v, %v", r, err)
	}
	if _, err := Parse([]string{"step"}, env); err == nil {
		t.Error("a step on nothing parsed")
	}
	if !strings.Contains(Usage, `engine step <id> <text>`) || !strings.Contains(Usage, "[--result <line>]") {
		t.Error("the usage lacks the step or the result line")
	}
}

func TestOnlyTheTasksEndTakesAResult(t *testing.T) {
	t.Parallel()
	env := Env{Getenv: func(string) string { return "" }}
	merge := []string{"task", "merge-ready", "t1", "--pr", "u", "--head", "h", "--method", "squash", "--verdict", "APPROVED", "--result", "Adds it"}
	integrate := []string{"task", "integrate", "t7", "--base", strings.Repeat("a", 40), "--head", strings.Repeat("b", 40), "--tree", strings.Repeat("c", 40),
		"--scope", "focused", "--ran", "passed make test", "--started", "2026-12-18T10:00:00Z", "--ended", "2026-12-18T10:06:00Z",
		"--verdict", "APPROVED", "--evidence", "green", "--result", "Adds it"}
	for _, args := range [][]string{merge, integrate} {
		if r, err := Parse(args, env); err != nil || r.Result != "Adds it" {
			t.Errorf("%q: result %q, %v", args[1], r.Result, err)
		}
	}
	for _, args := range [][]string{{"step", "t1", "Building", "--result", "x"}, {"tell", "t1", "Hi", "--result", "x"}, {"task", "state", "t1", "--version", "1", "--state", "running", "--result", "x"}} {
		if _, err := Parse(args, env); err == nil || !strings.Contains(err.Error(), "--result is only for task merge-ready, task integrate and task finish") {
			t.Errorf("%q: %v", args, err)
		}
	}
}
