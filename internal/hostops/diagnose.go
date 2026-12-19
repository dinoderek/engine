package hostops

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
)

// The diagnose op's bounds. A prompt or schema travels as one argument of
// the harness's command line, which the OS caps; the evidence is the
// process's standard input; the output is what the op reads back.
const (
	MaxDiagnosisPrompt   = 64 << 10
	MaxDiagnosisSchema   = 64 << 10
	MaxDiagnosisEvidence = 1 << 20
	MaxDiagnosisOutput   = 1 << 20
	// MaxDiagnosisSeconds is the recovery policy's diagnosis_seconds
	// ceiling, which a controlrun test keeps it equal to.
	MaxDiagnosisSeconds = 1800
)

// DiagnoseRequest is the diagnose op's request, sent as one JSON object on
// its standard input.
type DiagnoseRequest struct {
	// Harness names the adapter that runs the diagnosis.
	Harness string `json:"harness"`
	// Prompt is the instruction, Schema the JSON Schema of the answer, an
	// object, and Evidence any JSON, given to the process on its standard
	// input.
	Prompt   string          `json:"prompt"`
	Schema   json.RawMessage `json:"schema"`
	Evidence json.RawMessage `json:"evidence"`
	// TimeoutSeconds is when the process and its children are killed.
	TimeoutSeconds int `json:"timeout_seconds"`
	// Model and Effort, both or neither: without them, the harness's
	// diagnostician role in hosts.toml.
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

// Diagnosis is the diagnose op's reply: the process ran. Failed says why
// there is no answer: it timed out, did not start, exited non-zero, printed
// nothing, printed more than MaxDiagnosisOutput, or printed no answer the
// adapter could read. Otherwise Answer is the harness's answer, as given:
// the caller checks it against the schema.
type Diagnosis struct {
	Harness string `json:"harness"`
	Model   string `json:"model"`
	Effort  string `json:"effort"`
	Answer  string `json:"answer,omitempty"`
	Failed  string `json:"failed,omitempty"`
	// Exit is the process's exit code, -1 when a signal ended it or it
	// never started.
	Exit       int   `json:"exit"`
	TimedOut   bool  `json:"timed_out,omitempty"`
	DurationMS int64 `json:"duration_ms"`
	// Usage is nil when the harness reports none.
	Usage *harness.Usage `json:"usage,omitempty"`
}

// readDiagnose reads the request from the op's standard input.
func readDiagnose(in io.Reader) (DiagnoseRequest, error) {
	var r DiagnoseRequest
	dec := json.NewDecoder(io.LimitReader(in, MaxDiagnosisPrompt+MaxDiagnosisSchema+MaxDiagnosisEvidence+(64<<10)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return r, refuse("diagnose JSON: %v", err)
	}
	return r, nil
}

// modelWord is a model or effort as the harness's command line takes it:
// one word that no option parser reads as an option.
var modelWord = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/\[\]-]{0,99}$`)

// checkDiagnose refuses a request the op cannot run as given.
func checkDiagnose(r DiagnoseRequest) error {
	var schema map[string]json.RawMessage
	switch {
	case r.Harness == "":
		return refuse("diagnose: no harness")
	case r.Prompt == "" || len(r.Prompt) > MaxDiagnosisPrompt:
		return refuse("diagnose: the prompt must hold 1 to %d bytes", MaxDiagnosisPrompt)
	case len(r.Schema) > MaxDiagnosisSchema || json.Unmarshal(r.Schema, &schema) != nil || schema == nil:
		return refuse("diagnose: the schema must be a JSON object of at most %d bytes", MaxDiagnosisSchema)
	case len(r.Evidence) == 0 || len(r.Evidence) > MaxDiagnosisEvidence || !json.Valid(r.Evidence):
		return refuse("diagnose: the evidence must be JSON of at most %d bytes", MaxDiagnosisEvidence)
	case r.TimeoutSeconds < 1 || r.TimeoutSeconds > MaxDiagnosisSeconds:
		return refuse("diagnose: the timeout must be 1 to %d seconds", MaxDiagnosisSeconds)
	case (r.Model == "") != (r.Effort == ""):
		return refuse("diagnose: give both a model and an effort, or neither")
	case r.Model != "" && (!modelWord.MatchString(r.Model) || !modelWord.MatchString(r.Effort)):
		return refuse("diagnose: the model and effort must each be one plain word")
	}
	return nil
}

// diagnoser is a diagnosis ready to run: its adapter, binary and model.
type diagnoser struct {
	d     harness.Diagnoser
	name  string
	bin   string
	host  hosts.Host
	model hosts.TierModel
}

// prepareDiagnose refuses, with cause config, a host that does not run the
// harness, whose adapter runs no diagnosis, whose binary cannot launch, or
// whose harness says it is signed out; else it is the diagnosis to run.
func prepareDiagnose(d Deps, r DiagnoseRequest) (diagnoser, error) {
	cfg, host, err := openHost(d.Home)
	if err != nil {
		return diagnoser{}, err
	}
	a, err := adapterFor(d, r.Harness)
	if err != nil {
		return diagnoser{}, err
	}
	diag, ok := a.(harness.Diagnoser)
	if !ok {
		return diagnoser{}, refuseConfig("harness %s runs no diagnosis", a.Name())
	}
	bin, err := checkHarness(host, a.Name(), d.Home)
	if err != nil {
		return diagnoser{}, err
	}
	model := hosts.TierModel{Model: r.Model, Effort: r.Effort}
	if model.Model == "" {
		if model, err = cfg.Model(a.Name(), hosts.Diagnostician); err != nil {
			return diagnoser{}, refuseConfig("%v", err)
		}
	}
	if diag.DiagnosisSignedOut(bin) {
		return diagnoser{}, refuseConfig("%s is signed out on host %s", a.Name(), host.Name)
	}
	return diagnoser{d: diag, name: a.Name(), bin: bin, host: host, model: model}, nil
}

// Diagnose runs one diagnosis on this host: a short-lived harness process,
// in a fresh scratch directory it removes afterwards, on an environment that
// carries no credential, with no window and no worker slot.
func Diagnose(d Deps, r DiagnoseRequest) (Diagnosis, error) {
	if err := checkDiagnose(r); err != nil {
		return Diagnosis{}, err
	}
	g, err := prepareDiagnose(d, r)
	if err != nil {
		return Diagnosis{}, err
	}
	root, err := os.MkdirTemp(scratchBase(d), "engine-diagnose-")
	if err != nil {
		return Diagnosis{}, fmt.Errorf("make the diagnosis's scratch directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(root) }()
	work, schema := filepath.Join(root, "work"), filepath.Join(root, "schema.json")
	if err := os.Mkdir(work, 0o700); err != nil {
		return Diagnosis{}, fmt.Errorf("make the diagnosis's scratch directory: %w", err)
	}
	if err := os.WriteFile(schema, r.Schema, 0o600); err != nil {
		return Diagnosis{}, fmt.Errorf("write the diagnosis's schema: %w", err)
	}
	cmd := g.d.DiagnosisCommand(harness.Diagnosis{Prompt: r.Prompt, Schema: string(r.Schema), SchemaFile: schema,
		Model: g.model.Model, Effort: g.model.Effort, Dir: work})
	env, err := diagnosisEnv(d, g.host, cmd.Env)
	if err != nil {
		return Diagnosis{}, refuseConfig("%v", err)
	}
	now := d.Now
	if now == nil {
		now = time.Now
	}
	start := now()
	result := runDiagnosis(process{bin: g.bin, args: cmd.Args, env: env, dir: work,
		stdin: append(bytes.Clone(r.Evidence), '\n'), timeout: time.Duration(r.TimeoutSeconds) * time.Second})
	out := Diagnosis{Harness: g.name, Model: g.model.Model, Effort: g.model.Effort, Exit: result.exit,
		TimedOut: result.timedOut, DurationMS: now().Sub(start).Milliseconds()}
	out.Failed = result.failed(r.TimeoutSeconds)
	if out.Failed == "" {
		answer, err := g.d.DiagnosisAnswer(result.stdout)
		if err != nil {
			out.Failed = err.Error()
		} else {
			out.Answer, out.Usage = answer.Text, answer.Usage
		}
	}
	return out, nil
}

// scratchBase is the caller's TMPDIR, else /tmp: never a worktree.
func scratchBase(d Deps) string {
	if d.Getenv != nil {
		if dir := d.Getenv("TMPDIR"); dir != "" {
			return dir
		}
	}
	return "/tmp"
}

// keptVars are the caller's variables a diagnosis keeps: who and where the
// user is, and the locale. Everything else, such as an engine credential, an
// API key or a tmux socket, stays out.
var keptVars = []string{"USER", "LOGNAME", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "TMPDIR", "SHELL"}

// diagnosisEnv is the diagnosis's whole environment: HOME, PATH with the
// host's directories first, keptVars, and the adapter's own variables.
func diagnosisEnv(d Deps, host hosts.Host, own map[string]string) ([]string, error) {
	getenv := d.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	prefix, err := host.PathPrefix(d.Home)
	if err != nil {
		return nil, err
	}
	if path := getenv("PATH"); path != "" {
		prefix = append(prefix, path)
	}
	env := []string{"HOME=" + d.Home, "PATH=" + strings.Join(prefix, string(os.PathListSeparator))}
	for _, name := range keptVars {
		if v := getenv(name); v != "" {
			env = append(env, name+"="+v)
		}
	}
	for name, v := range own {
		env = append(env, name+"="+v)
	}
	return env, nil
}
