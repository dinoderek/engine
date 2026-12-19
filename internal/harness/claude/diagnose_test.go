package claude

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/session"
)

func diagnosis() harness.Diagnosis {
	return harness.Diagnosis{Prompt: "choose", Schema: `{"type":"object"}`, SchemaFile: "/s/schema.json", Model: "sonnet", Effort: "low", Dir: "/s/work"}
}

// The diagnosis runs print mode with no customization, no tool and no saved
// session, constrained by the schema, the prompt last; CLAUDE_CONFIG_DIR
// follows the caller's, as a session's does.
func TestDiagnosisCommand(t *testing.T) {
	cmd := New(harness.Env{}).DiagnosisCommand(diagnosis())
	want := []string{"-p", "--safe-mode", "--strict-mcp-config", "--tools", "", "--permission-mode", "dontAsk",
		"--no-session-persistence", "--output-format", "json", "--json-schema", `{"type":"object"}`,
		"--model", "sonnet", "--effort", "low", "--", "choose"}
	if !slices.Equal(cmd.Args, want) || cmd.Env != nil {
		t.Errorf("command %q, env %v", cmd.Args, cmd.Env)
	}
	if slices.Contains(cmd.Args, "--fallback-model") || slices.Contains(cmd.Args, "--bare") {
		t.Errorf("a diagnosis that can leave the sign-in: %q", cmd.Args)
	}
	env := harness.Env{Getenv: func(name string) string {
		if name == "CLAUDE_CONFIG_DIR" {
			return "/cfg"
		}
		return ""
	}}
	if got := New(env).DiagnosisCommand(diagnosis()).Env; got["CLAUDE_CONFIG_DIR"] != "/cfg" || len(got) != 1 {
		t.Errorf("env %v", got)
	}
}

// The answer is the structured output, compacted, with the tokens across
// the caches and the cost; recorded from a real print-mode run.
func TestDiagnosisAnswerReadsTheRecordedResult(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "diagnosis.json"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := New(harness.Env{}).DiagnosisAnswer(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != `{"action":"escalate","reason":"Disk full on host x is a real fault that won't clear by waiting."}` {
		t.Errorf("text %s", got.Text)
	}
	u := got.Usage
	if u == nil || u.InputTokens != 2692 || u.CachedInputTokens != 0 || u.OutputTokens != 143 || u.CostUSD == nil || *u.CostUSD != 0.012194 {
		t.Errorf("usage %+v", u)
	}
}

func TestDiagnosisAnswerCases(t *testing.T) {
	for _, c := range []struct {
		name, out, text, err string
	}{
		{"result text without structured output", `{"result":"plain","structured_output":null}`, "plain", ""},
		{"cache reads", `{"structured_output":{"a":1},"usage":{"input_tokens":1,"cache_read_input_tokens":5,"output_tokens":2}}`, `{"a":1}`, ""},
		{"error", `{"is_error":true,"subtype":"error_max_turns","result":"secret detail"}`, "", "reported an error: error_max_turns"},
		{"error with an odd subtype", `{"is_error":true,"subtype":"Odd Thing!","result":"x"}`, "", "reported an error"},
		{"no answer", `{"result":"","structured_output":null}`, "", "gave no answer"},
		{"not JSON", "hello", "", "not print mode's JSON result"},
	} {
		got, err := New(harness.Env{}).DiagnosisAnswer([]byte(c.out))
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "Odd") {
				t.Errorf("%s: %+v, %v", c.name, got, err)
			}
			continue
		}
		if err != nil || got.Text != c.text {
			t.Errorf("%s: %+v, %v", c.name, got, err)
		}
	}
	got, _ := New(harness.Env{}).DiagnosisAnswer([]byte(`{"structured_output":{"a":1},"usage":{"input_tokens":1,"cache_read_input_tokens":5,"output_tokens":2}}`))
	if got.Usage == nil || got.Usage.InputTokens != 6 || got.Usage.CachedInputTokens != 5 || got.Usage.CostUSD != nil {
		t.Errorf("usage %+v", got.Usage)
	}
}

// The sign-in check asks auth status, and only its answer signs out.
func TestDiagnosisSignedOut(t *testing.T) {
	var asked []string
	run := func(out string, err error) session.Runner {
		return func(name string, args ...string) (string, error) {
			asked = append([]string{name}, args...)
			return out, err
		}
	}
	if !New(harness.Env{Exec: run(`{"loggedIn":false}`, &session.ExitError{Code: 1})}).DiagnosisSignedOut("/b/claude") {
		t.Error("a logged-out status reads signed in")
	}
	if !slices.Equal(asked, []string{"/b/claude", "auth", "status"}) {
		t.Errorf("asked %q", asked)
	}
	if New(harness.Env{Exec: run(`{"loggedIn":true}`, nil)}).DiagnosisSignedOut("/b/claude") {
		t.Error("a logged-in status reads signed out")
	}
	if New(harness.Env{Exec: run("", errors.New("exec failed"))}).DiagnosisSignedOut("/b/claude") || New(harness.Env{}).DiagnosisSignedOut("/b/claude") {
		t.Error("an unreadable status reads signed out")
	}
}
