package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"

	"github.com/dinoderek/engine/internal/harness"
)

// DiagnosisCommand runs Claude Code in print mode (as of Claude Code
// 2.1.353): --safe-mode loads no CLAUDE.md, skill, plugin, hook or MCP
// server of the user's while keeping the usual sign-in, and --strict-mcp-config
// keeps MCP configuration out too; --tools "" offers no tool at all, and
// dontAsk denies whatever would ask. --no-session-persistence keeps nothing
// to resume. The answer is the JSON result's structured output, which
// --json-schema constrains. The prompt comes last, after --; Claude Code
// reads the evidence from standard input after it. No --fallback-model is
// given, and the core passes no API key, so the run stays on the sign-in.
func (a Adapter) DiagnosisCommand(d harness.Diagnosis) harness.DiagnosisCommand {
	cmd := harness.DiagnosisCommand{Args: []string{
		"-p", "--safe-mode", "--strict-mcp-config", "--tools", "",
		"--permission-mode", "dontAsk", "--no-session-persistence",
		"--output-format", "json", "--json-schema", d.Schema,
		"--model", d.Model, "--effort", d.Effort, "--", d.Prompt,
	}}
	if dir := a.env.Var("CLAUDE_CONFIG_DIR"); dir != "" {
		cmd.Env = map[string]string{"CLAUDE_CONFIG_DIR": dir}
	}
	return cmd
}

// result is the part of print mode's JSON result a diagnosis reads.
type result struct {
	IsError    bool            `json:"is_error"`
	Subtype    string          `json:"subtype"`
	Result     string          `json:"result"`
	Structured json.RawMessage `json:"structured_output"`
	Cost       *float64        `json:"total_cost_usd"`
	Usage      *struct {
		Input         int64 `json:"input_tokens"`
		CacheCreation int64 `json:"cache_creation_input_tokens"`
		CacheRead     int64 `json:"cache_read_input_tokens"`
		Output        int64 `json:"output_tokens"`
	} `json:"usage"`
}

// word is a subtype safe to quote in an error.
var word = regexp.MustCompile(`^[a-z_]{1,40}$`)

// DiagnosisAnswer reads print mode's JSON result: the structured output, or
// the result text when there is none, with the tokens and Claude Code's
// cost estimate.
func (Adapter) DiagnosisAnswer(stdout []byte) (harness.Answer, error) {
	var r result
	if err := json.Unmarshal(bytes.TrimSpace(stdout), &r); err != nil {
		return harness.Answer{}, errors.New("the output is not print mode's JSON result")
	}
	if r.IsError {
		if word.MatchString(r.Subtype) {
			return harness.Answer{}, errors.New("the harness reported an error: " + r.Subtype)
		}
		return harness.Answer{}, errors.New("the harness reported an error")
	}
	var out harness.Answer
	if s := bytes.TrimSpace(r.Structured); len(s) > 0 && !bytes.Equal(s, []byte("null")) {
		var buf bytes.Buffer
		if err := json.Compact(&buf, s); err != nil {
			return harness.Answer{}, errors.New("the structured output is not JSON")
		}
		out.Text = buf.String()
	} else {
		out.Text = r.Result
	}
	if out.Text == "" {
		return harness.Answer{}, errors.New("the harness gave no answer")
	}
	if r.Usage != nil {
		in := r.Usage.Input + r.Usage.CacheCreation + r.Usage.CacheRead
		out.Usage = &harness.Usage{InputTokens: in, CachedInputTokens: r.Usage.CacheRead, OutputTokens: r.Usage.Output, CostUSD: r.Cost}
	}
	return out, nil
}

// DiagnosisSignedOut asks `claude auth status`, as Observe does.
func (a Adapter) DiagnosisSignedOut(bin string) bool {
	if a.env.Exec == nil {
		return false
	}
	return signedOut(a.env.Exec(bin, "auth", "status"))
}

var _ harness.Diagnoser = Adapter{}
