package controlcmd

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func TestTaskIntegrateCarriesItsEvidence(t *testing.T) {
	base, head, tree := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	r, err := Parse([]string{"task", "integrate", "t7", "--base", base, "--head", head, "--tree", tree, "--scope", "focused",
		"--form", "sync", "--refresh-base", strings.Repeat("d", 40),
		"--ran", "passed ./dev test unit perf", "--ran", "passed  ./dev test lint", "--started", "2026-12-18T10:00:00Z",
		"--ended", "2026-12-18T10:06:00Z", "--verdict", "APPROVED", "--evidence", "focused gate green", "--request-key", "k"}, Env{Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	want := &control.Evidence{Base: base, Head: head, Tree: tree, Scope: "focused", Form: control.FormSync, RefreshBase: strings.Repeat("d", 40), Verdict: "APPROVED", Text: "focused gate green",
		Runs:    []control.GateRun{{Command: "./dev test unit perf", Result: "passed"}, {Command: "./dev test lint", Result: "passed"}},
		Started: start, Ended: start.Add(6 * time.Minute)}
	if r.Op != "integrate-request" || r.ID != "t7" || r.Merge != nil || !reflect.DeepEqual(r.Evidence, want) {
		t.Fatalf("task integrate: %+v %+v", r, r.Evidence)
	}
	if !strings.Contains(Usage, "engine task integrate <task-id> --base <sha> --head <sha> --tree <sha> --scope docs|focused|full") {
		t.Error("usage lacks task integrate")
	}
}

func TestIntegrateFlagsBelongToTaskIntegrate(t *testing.T) {
	e, _ := environment(t)
	for _, args := range [][]string{
		{"task", "merge-ready", "t1", "--pr", "u", "--head", "h", "--method", "squash", "--verdict", "APPROVED", "--form", "sync"},
		{"task", "merge-ready", "t1", "--pr", "u", "--head", "h", "--method", "squash", "--verdict", "APPROVED", "--tree", "x"},
		{"task", "final-release", "t1", "--body", "red", "--refresh-base", "d"},
		{"task", "final-release", "t1", "--body", "red", "--scope", "full", "--started", "2026-12-18T10:06:00Z"},
		{"task", "final-extend", "t1", "--body", "slow", "--scope", "full"},
		{"plan", "final-turn", "p1"},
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

func TestAPlansFinalRequestAndReleaseCarryTheirEvidence(t *testing.T) {
	base, head, tree := strings.Repeat("9", 40), strings.Repeat("c", 40), strings.Repeat("f", 40)
	env := Env{Getenv: func(string) string { return "" }}
	gate := []string{"--base", base, "--tree", tree, "--scope", "full", "--ran", "passed ./dev test", "--started", "2026-12-18T10:00:00Z",
		"--ended", "2026-12-18T10:20:00Z", "--evidence", "full gate green"}
	start := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	want := &control.Evidence{Base: base, Head: head, Tree: tree, Scope: "full", Verdict: "APPROVED", Text: "full gate green",
		Runs: []control.GateRun{{Command: "./dev test", Result: "passed"}}, Started: start, Ended: start.Add(20 * time.Minute)}
	r, err := Parse(append([]string{"task", "merge-ready", "t7", "--pr", fmt.Sprintf("https://github.com/o/r/pull/%d", 9), "--head", head, "--method", "squash",
		"--verdict", "APPROVED"}, gate...), env)
	if err != nil {
		t.Fatal(err)
	}
	if r.Op != "merge-request" || r.Merge == nil || r.Merge.Head != head || !reflect.DeepEqual(r.Evidence, want) {
		t.Fatalf("a final request: %+v %+v", r, r.Evidence)
	}
	if r, err = Parse([]string{"task", "merge-ready", "t7", "--pr", "u", "--head", head, "--method", "squash", "--verdict", "APPROVED"}, env); err != nil || r.Evidence != nil {
		t.Fatalf("a task's merge-ready carries evidence: %+v, %v", r.Evidence, err)
	}
	r, err = Parse(append([]string{"task", "final-release", "t7", "--body", "the full gate failed", "--head", head, "--verdict", "APPROVED"}, gate...), env)
	if err != nil || r.Op != "final-release" || r.Body != "the full gate failed" || !reflect.DeepEqual(r.Evidence, want) {
		t.Fatalf("a final release: %+v %+v, %v", r, r.Evidence, err)
	}
	for verb, op := range map[string]string{"final-turn": "final-turn", "final-extend": "final-extend", "final-release": "final-release"} {
		if r, err = Parse([]string{"task", verb, "t7", "--body", "why"}, env); err != nil || r.Op != op || r.ID != "t7" || r.Evidence != nil {
			t.Errorf("%s: %+v, %v", verb, r, err)
		}
		if !strings.Contains(Usage, verb) {
			t.Errorf("usage lacks %s", verb)
		}
	}
}
