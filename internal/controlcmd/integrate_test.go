package controlcmd

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func TestTaskIntegrateCarriesItsEvidence(t *testing.T) {
	base, head, tree := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	r, err := Parse([]string{"task", "integrate", "t7", "--base", base, "--head", head, "--tree", tree, "--scope", "focused",
		"--ran", "passed ./dev test unit coverage", "--ran", "passed  ./dev test lint", "--started", "2026-12-18T10:00:00Z",
		"--ended", "2026-12-18T10:06:00Z", "--verdict", "APPROVED", "--evidence", "focused gate green", "--request-key", "k"}, Env{Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	want := &control.Evidence{Base: base, Head: head, Tree: tree, Scope: "focused", Verdict: "APPROVED", Text: "focused gate green",
		Runs:    []control.GateRun{{Command: "./dev test unit coverage", Result: "passed"}, {Command: "./dev test lint", Result: "passed"}},
		Started: start, Ended: start.Add(6 * time.Minute)}
	if r.Op != "integrate-request" || r.ID != "t7" || r.Merge != nil || !reflect.DeepEqual(r.Evidence, want) {
		t.Fatalf("task integrate: %+v %+v", r, r.Evidence)
	}
	if !strings.Contains(Usage, "engine task integrate <task-id> --base <sha> --head <sha> --tree <sha> --scope focused|full") {
		t.Error("usage lacks task integrate")
	}
}

func TestIntegrateFlagsBelongToTaskIntegrate(t *testing.T) {
	e, _ := environment(t)
	for _, args := range [][]string{
		{"task", "merge-ready", "t1", "--pr", "u", "--head", "h", "--method", "squash", "--verdict", "APPROVED", "--tree", "x"},
		{"task", "state", "t1", "--version", "1", "--state", "done", "--ran", "passed x"},
		{"task", "integrate", "t1", "--started", "yesterday", "--ended", "2026-12-18T10:06:00Z"},
		{"task", "integrate", "t1", "--started", "2026-12-18T10:06:00Z", "--ended", "now"},
		{"plan", "integrate", "p1"},
	} {
		e.Err.(*bytes.Buffer).Reset()
		if code := Main(args, e); code != 2 || !strings.Contains(e.Err.(*bytes.Buffer).String(), "engine task integrate") {
			t.Errorf("%v: %d %s", args, code, e.Err)
		}
	}
}
