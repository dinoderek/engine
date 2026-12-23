package controlcmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// reviewSession is a running task and an environment holding only what its
// session's window exports: the server's URL, the credential file and the
// attempt.
func reviewSession(t *testing.T) (Env, *control.Item) {
	t.Helper()
	e, svc := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "x/y", "--remote", "remote").Item
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature").Item
	command(t, e, "plan", "approve", plan.ID, "--version", "1")
	command(t, e, "run", plan.ID)
	task := command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", plan.ID, "--title", "Build").Item
	at, err := svc.Dispatch(*task, "devbox", "claude", "", "dispatch")
	if err != nil {
		t.Fatal(err)
	}
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte(at.Credential+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"ENGINE_SERVER_URL": e.Client.URL, "ENGINE_SERVER_TOKEN_FILE": tokenFile, "ENGINE_ATTEMPT_ID": at.Attempt.ID}
	e.Getenv = func(k string) string { return env[k] }
	e.Client = nil
	e.Home = filepath.Join(t.TempDir(), "no-home")
	return e, task
}

// review runs an engine review command and returns its exit code, stdout
// and stderr.
func review(e Env, args ...string) (int, string, string) {
	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	e.Out, e.Err = out, errOut
	code := Main(append([]string{"review"}, args...), e)
	return code, out.String(), errOut.String()
}

const (
	cliBase = "1111111111111111111111111111111111111111"
	cliHead = "2222222222222222222222222222222222222222"
)

// submitArgs are a submit of round 1 of task, its report on stdin.
func submitArgs(task string) []string {
	return []string{"submit", task, "--round", "1", "--reason", "initial", "--base", cliBase, "--head", cliHead,
		"--harness", "harness-x", "--model", "model-y", "--effort", "high", "--started", "2026-11-07T08:30:00Z", "--report-file", "-"}
}

func TestCLIReviewSubmitDisposeAndList(t *testing.T) {
	e, task := reviewSession(t)
	e.In = strings.NewReader("Verdict: APPROVED\n\n```engine-findings\n" +
		`[{"classification": "optional", "file": "a.go", "line": 2, "explanation": "name", "fix": "rename"}]` + "\n```\n")
	code, out, errOut := review(e, submitArgs(task.ID)...)
	var round control.ReviewRound
	if err := json.Unmarshal([]byte(out), &round); code != 0 || err != nil {
		t.Fatalf("submit: %d %s %v", code, errOut, err)
	}
	if round.Verdict != control.VerdictApproved || round.Attempt == "" || len(round.Findings) != 1 || round.Effort != "high" {
		t.Fatalf("round %+v", round)
	}
	finding := round.Findings[0].ID
	file := filepath.Join(t.TempDir(), "disposition.json")
	d := `{"findings": [{"finding": "` + finding + `", "disposition": "implemented"}],
 "attestation": {"commits": [{"sha": "` + strings.Repeat("3", 40) + `", "covers": "optional-finding", "finding": "` + finding + `"}]}}`
	if err := os.WriteFile(file, []byte(d), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = review(e, "dispose", round.ID, "--file", file)
	if code != 0 || !strings.Contains(out, `"covers": "optional-finding"`) {
		t.Fatalf("dispose: %d %s %s", code, out, errOut)
	}
	code, out, errOut = review(e, "list", task.ID, "--json")
	var records reviewRecords
	if err := json.Unmarshal([]byte(out), &records); code != 0 || err != nil || len(records.Reviews) != 1 ||
		records.Reviews[0].Findings[0].Disposition == nil || records.Audits == nil {
		t.Fatalf("list: %d %s %s %v", code, out, errOut, err)
	}
	code, out, _ = review(e, "list", task.ID)
	for _, want := range []string{"Round 1 " + round.ID + " (initial): APPROVED", "reviewer  harness-x model-y high", "1111111..2222222",
		finding + " optional a.go:2: name", "fix: rename", "implemented", "attested  1 commits", "3333333 optional-finding " + finding, "No delivery audits."} {
		if code != 0 || !strings.Contains(out, want) {
			t.Fatalf("list text lacks %q: %d\n%s", want, code, out)
		}
	}
	// A different disposition is refused, showing the stored one.
	if err := os.WriteFile(file, []byte(`{"findings": [{"finding": "`+finding+`", "disposition": "deferred", "reason": "later"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = review(e, "dispose", round.ID, "--file", file)
	if code != 1 || !strings.Contains(errOut, "already has a different disposition") || !strings.Contains(errOut, `"disposition":"implemented"`) {
		t.Fatalf("a different dispose: %d %s", code, errOut)
	}
}

func TestCLIReviewSubmitOfAnUnparsedBlockStoresItAndExits1(t *testing.T) {
	e, task := reviewSession(t)
	e.In = strings.NewReader("Verdict: CHANGES_REQUESTED\n\nThe nil check is missing.\n")
	code, out, errOut := review(e, submitArgs(task.ID)...)
	var round control.ReviewRound
	if err := json.Unmarshal([]byte(out), &round); err != nil || code != 1 || round.FindingsState != control.FindingsUnparsed {
		t.Fatalf("unparsed submit: %d %s %v", code, out, err)
	}
	if !strings.Contains(errOut, "round "+round.ID+" is stored, but its findings are unparsed") || !strings.Contains(errOut, "submit the round again") {
		t.Fatalf("stderr %q", errOut)
	}
	// The server's refusal exits 1 with its reason.
	e.In = strings.NewReader("Looks fine.\n")
	if code, _, errOut = review(e, submitArgs(task.ID)...); code != 1 || !strings.Contains(errOut, "engine review:") || !strings.Contains(errOut, "first line") {
		t.Fatalf("no verdict: %d %s", code, errOut)
	}
}

func TestCLIReviewUsageErrorsExit2(t *testing.T) {
	e, task := reviewSession(t)
	missing := func(flag string) []string {
		var out []string
		args := submitArgs(task.ID)
		for i := 0; i < len(args); i++ {
			if args[i] == flag {
				i++
				continue
			}
			out = append(out, args[i])
		}
		return out
	}
	for name, args := range map[string][]string{
		"no subcommand":       nil,
		"unknown subcommand":  {"show", task.ID},
		"no task":             {"list"},
		"two tasks":           {"list", task.ID, "t99"},
		"json on a write":     {"dispose", "v1", "--file", "-", "--json"},
		"a metrics argument":  {"metrics", task.ID},
		"a bad period":        {"metrics", "--since", "last week"},
		"an empty period":     {"metrics", "--since", "2026-12-02", "--until", "2026-12-01"},
		"no report":           missing("--report-file"),
		"no start":            missing("--started"),
		"a bad start":         append(submitArgs(task.ID), "--started", "yesterday"),
		"an unknown flag":     append(submitArgs(task.ID), "--verdict", "APPROVED"),
		"a submit flag":       {"dispose", "v1", "--file", "-", "--round", "1"},
		"no disposition file": {"dispose", "v1"},
		"not a disposition":   {"dispose", "v1", "--file", "-"},
		"a missing report":    append(missing("--report-file"), "--report-file", filepath.Join(t.TempDir(), "absent")),
	} {
		e.In = strings.NewReader(`{"findings": [], "unknown": 1}`)
		code, out, errOut := review(e, args...)
		if code != 2 || out != "" || !strings.Contains(errOut, "usage: engine review submit <task-id>") {
			t.Errorf("%s: %d %q %q", name, code, out, errOut)
		}
	}
	if !strings.Contains(Usage, "engine review submit|dispose|list|metrics") {
		t.Fatal("the usage lacks engine review")
	}
}
