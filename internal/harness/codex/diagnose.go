package codex

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"

	"github.com/dinoderek/engine/internal/harness"
)

// diagnosisOff are the features a diagnosis turns off: every tool that runs
// a command (shell_tool, unified_exec), drives a browser or the desktop,
// writes an image or starts another agent, and every plugin, app and hook.
var diagnosisOff = []string{"shell_tool", "unified_exec", "browser_use", "in_app_browser", "computer_use",
	"image_generation", "multi_agent", "plugins", "apps", "hooks"}

// DiagnosisCommand runs `codex exec` (as of Codex 0.178.0) in engine's Codex
// home, whose sign-in setup and Observe check, on the read-only sandbox with
// the features above off. --ignore-user-config loads none of the home's
// config.toml (its MCP servers, profiles and providers) while keeping its
// sign-in, and --ignore-rules no execpolicy rules; --ephemeral keeps no
// session. --output-schema constrains the final message, and --json prints
// the events the answer and usage are read from. The prompt comes last,
// after --; Codex appends the evidence from standard input to it. No
// provider or key is named, so the run stays on the home's sign-in.
func (a Adapter) DiagnosisCommand(d harness.Diagnosis) harness.DiagnosisCommand {
	args := []string{"exec", "--sandbox", "read-only", "--ephemeral", "--skip-git-repo-check",
		"--ignore-user-config", "--ignore-rules"}
	for _, f := range diagnosisOff {
		args = append(args, "--disable", f)
	}
	args = append(args, "-c", "web_search="+TOMLString("disabled"),
		"--output-schema", d.SchemaFile, "--json",
		"-m", d.Model, "-c", "model_reasoning_effort="+TOMLString(d.Effort),
		"-C", d.Dir, "--", d.Prompt)
	return harness.DiagnosisCommand{Args: args, Env: map[string]string{"CODEX_HOME": a.engineHome()}}
}

// execEvent is the part of one `codex exec --json` event a diagnosis reads.
type execEvent struct {
	Type string `json:"type"`
	Item struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"item"`
	Usage *struct {
		Input  int64 `json:"input_tokens"`
		Cached int64 `json:"cached_input_tokens"`
		Output int64 `json:"output_tokens"`
	} `json:"usage"`
}

// DiagnosisAnswer reads the events: the answer is the last agent message,
// the usage the completed turn's. A failed turn or an error event is an
// error; Codex reports no cost.
func (Adapter) DiagnosisAnswer(stdout []byte) (harness.Answer, error) {
	var out harness.Answer
	lines := bufio.NewScanner(bytes.NewReader(stdout))
	lines.Buffer(make([]byte, 0, 64<<10), len(stdout)+1)
	for lines.Scan() {
		var ev execEvent
		if json.Unmarshal(lines.Bytes(), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "item.completed":
			if ev.Item.Type == "agent_message" {
				out.Text = ev.Item.Text
			}
		case "turn.completed":
			if ev.Usage != nil {
				out.Usage = &harness.Usage{InputTokens: ev.Usage.Input, CachedInputTokens: ev.Usage.Cached, OutputTokens: ev.Usage.Output}
			}
		case "turn.failed", "error":
			return harness.Answer{}, errors.New("the harness reported a failed turn")
		}
	}
	if out.Text == "" {
		return harness.Answer{}, errors.New("the harness gave no answer")
	}
	return out, nil
}

// DiagnosisSignedOut asks `codex login status` in engine's Codex home, as
// Observe does.
func (a Adapter) DiagnosisSignedOut(bin string) bool {
	if a.env.Exec == nil {
		return false
	}
	return signedOut(a.env.Exec("env", "CODEX_HOME="+a.engineHome(), bin, "login", "status"))
}

var _ harness.Diagnoser = Adapter{}
