package codex

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/session"
)

// The diagnosis runs codex exec in engine's Codex home on the read-only
// sandbox, with every command, browser, plugin, app and hook feature off, no
// user config or rules, no saved session, the schema from its file, and the
// prompt last.
func TestDiagnosisCommand(t *testing.T) {
	t.Parallel()
	a := New(harness.Env{Home: "/h"}, Options{})
	cmd := a.DiagnosisCommand(harness.Diagnosis{Prompt: "choose", Schema: `{"type":"object"}`, SchemaFile: "/s/schema.json",
		Model: "sol", Effort: "low", Dir: "/s/work"})
	want := []string{"exec", "--sandbox", "read-only", "--ephemeral", "--skip-git-repo-check", "--ignore-user-config", "--ignore-rules",
		"--disable", "shell_tool", "--disable", "unified_exec", "--disable", "browser_use", "--disable", "in_app_browser",
		"--disable", "computer_use", "--disable", "image_generation", "--disable", "multi_agent", "--disable", "plugins", "--disable", "apps", "--disable", "hooks",
		"-c", `web_search="disabled"`, "--output-schema", "/s/schema.json", "--json",
		"-m", "sol", "-c", `model_reasoning_effort="low"`, "-C", "/s/work", "--", "choose"}
	if !slices.Equal(cmd.Args, want) {
		t.Errorf("args %q", cmd.Args)
	}
	if home := filepath.Join("/h", HomeDir); len(cmd.Env) != 1 || cmd.Env["CODEX_HOME"] != home {
		t.Errorf("env %v, want CODEX_HOME=%s", cmd.Env, home)
	}
	for _, risky := range []string{"--dangerously-bypass-approvals-and-sandbox", "--dangerously-bypass-hook-trust", "--remote", "-p", "--oss"} {
		if slices.Contains(cmd.Args, risky) {
			t.Errorf("args hold %s", risky)
		}
	}
}

// The answer is the last agent message, the usage the completed turn's;
// recorded from a real codex exec --json run.
func TestDiagnosisAnswerReadsTheRecordedEvents(t *testing.T) {
	t.Parallel()
	got, err := New(harness.Env{}, Options{}).DiagnosisAnswer([]byte(readFile(filepath.Join("testdata", "diagnosis.jsonl"))))
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != `{"action":"escalate","reason":"The disk on host x is full and needs operator attention to restore free space."}` {
		t.Errorf("text %s", got.Text)
	}
	if u := got.Usage; u == nil || u.InputTokens != 12962 || u.OutputTokens != 36 || u.CostUSD != nil {
		t.Errorf("usage %+v", u)
	}
}

func TestDiagnosisAnswerCases(t *testing.T) {
	t.Parallel()
	msg := func(text string) string {
		return `{"type":"item.completed","item":{"type":"agent_message","text":"` + text + `"}}`
	}
	for _, c := range []struct {
		name, out, text, err string
	}{
		{"the last message wins", "noise\n" + msg("first") + "\n" + msg("second") + "\n", "second", ""},
		{"other items are not answers", `{"type":"item.completed","item":{"type":"reasoning","text":"hmm"}}`, "", "gave no answer"},
		{"a failed turn", msg("partial") + "\n" + `{"type":"turn.failed","error":{"message":"secret detail"}}`, "", "failed turn"},
		{"an error event", `{"type":"error","message":"secret detail"}`, "", "failed turn"},
	} {
		got, err := New(harness.Env{}, Options{}).DiagnosisAnswer([]byte(c.out))
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) || strings.Contains(err.Error(), "secret") {
				t.Errorf("%s: %+v, %v", c.name, got, err)
			}
			continue
		}
		if err != nil || got.Text != c.text || got.Usage != nil {
			t.Errorf("%s: %+v, %v", c.name, got, err)
		}
	}
}

// The sign-in check asks login status in engine's Codex home.
func TestDiagnosisSignedOut(t *testing.T) {
	t.Parallel()
	var asked []string
	run := func(out string, err error) session.Runner {
		return func(name string, args ...string) (string, error) {
			asked = append([]string{name}, args...)
			return out, err
		}
	}
	a := New(harness.Env{Home: "/h", Exec: run("Not logged in", &session.ExitError{Code: 1})}, Options{})
	if !a.DiagnosisSignedOut("/b/codex") {
		t.Error("a logged-out status reads signed in")
	}
	if want := []string{"env", "CODEX_HOME=" + filepath.Join("/h", HomeDir), "/b/codex", "login", "status"}; !slices.Equal(asked, want) {
		t.Errorf("asked %q", asked)
	}
	if New(harness.Env{Exec: run("Logged in using ChatGPT", nil)}, Options{}).DiagnosisSignedOut("/b/codex") ||
		New(harness.Env{Exec: run("", errors.New("exec failed"))}, Options{}).DiagnosisSignedOut("/b/codex") ||
		New(harness.Env{}, Options{}).DiagnosisSignedOut("/b/codex") {
		t.Error("a signed-in or unreadable status reads signed out")
	}
}
