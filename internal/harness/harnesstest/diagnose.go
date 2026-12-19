package harnesstest

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/harness"
)

// FakeDiagnosis is the fake's diagnosis. Its command is "--model <m>
// --effort <e> --schema-file <path> -- <prompt>", with Vars set; its answer
// is Canned, else CannedErr, else the output's trimmed text; SignedOut is
// DiagnosisSignedOut's answer.
type FakeDiagnosis struct {
	Vars      map[string]string
	Canned    *harness.Answer
	CannedErr error
	SignedOut bool
}

func (f *Fake) DiagnosisCommand(d harness.Diagnosis) harness.DiagnosisCommand {
	f.record("diagnose", d.Model, d.Effort, d.Dir)
	return harness.DiagnosisCommand{Args: []string{"--model", d.Model, "--effort", d.Effort,
		"--schema-file", d.SchemaFile, "--", d.Prompt}, Env: f.Diagnosis.Vars}
}

func (f *Fake) DiagnosisAnswer(stdout []byte) (harness.Answer, error) {
	switch {
	case f.Diagnosis.Canned != nil:
		return *f.Diagnosis.Canned, nil
	case f.Diagnosis.CannedErr != nil:
		return harness.Answer{}, f.Diagnosis.CannedErr
	}
	text := strings.TrimSpace(string(stdout))
	if text == "" {
		return harness.Answer{}, errors.New("fake: no answer")
	}
	return harness.Answer{Text: text}, nil
}

func (f *Fake) DiagnosisSignedOut(bin string) bool {
	f.record("diagnosis-signed-out", bin)
	return f.Diagnosis.SignedOut
}

var _ harness.Diagnoser = (*Fake)(nil)

// credentialWords are what no diagnosis variable's name holds: the core
// passes no credential to a diagnosis.
var credentialWords = []string{"KEY", "TOKEN", "SECRET", "PASSWORD", "CREDENTIAL", "ENGINE_", "TMUX"}

// checkDiagnosis: an adapter that runs a diagnosis puts the model, the
// effort and the prompt on its command line, after the binary, the prompt
// last, never the evidence's place; sets no credential variable; and reads
// output with no answer, or not its own, as an error.
func checkDiagnosis(t *testing.T, build New) {
	e := env(t, failing)
	d, ok := build(e).(harness.Diagnoser)
	if !ok {
		return
	}
	dir := filepath.Join(e.Home, "scratch", "work")
	q := harness.Diagnosis{Prompt: "choose an action", Schema: `{"type":"object"}`, SchemaFile: filepath.Join(e.Home, "scratch", "schema.json"),
		Model: "model-x", Effort: "low", Dir: dir}
	cmd := d.DiagnosisCommand(q)
	if len(cmd.Args) == 0 || cmd.Args[len(cmd.Args)-1] != q.Prompt {
		t.Errorf("args %q do not end in the prompt", cmd.Args)
	}
	for _, want := range []string{q.Model, q.Effort} {
		if !names(cmd.Args, want) {
			t.Errorf("args %q do not name %q", cmd.Args, want)
		}
	}
	if !names(cmd.Args, q.Schema) && !names(cmd.Args, q.SchemaFile) {
		t.Errorf("args %q pass no schema", cmd.Args)
	}
	for name := range cmd.Env {
		for _, w := range credentialWords {
			if strings.Contains(strings.ToUpper(name), w) {
				t.Errorf("the diagnosis sets %s, a credential's or a window's variable", name)
			}
		}
	}
	for _, out := range []string{"", "   \n", "zq-not-the-harness-output-zq"} {
		if a, err := d.DiagnosisAnswer([]byte(out)); err == nil {
			t.Errorf("output %q read as answer %+v", out, a)
		} else if strings.Contains(err.Error(), "zq-") {
			t.Errorf("the error %q holds the output", err)
		}
	}
	if d.DiagnosisSignedOut("/no/such/harness") {
		t.Error("a sign-in check that cannot run says signed out")
	}
}

// names reports whether args name value: as an argument of its own, or as
// an option's value, plain or quoted.
func names(args []string, value string) bool {
	for _, a := range args {
		if a == value || strings.HasSuffix(a, "="+value) || strings.HasSuffix(a, `="`+value+`"`) {
			return true
		}
	}
	return false
}
