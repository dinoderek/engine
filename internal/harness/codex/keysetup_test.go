package codex

import (
	"strings"
	"testing"
)

// Setup puts engine's plugin in the home of every API key declared here for
// Codex, making the home private first, and reports each copy it changed.
func TestCodexInstallsThePluginInEachKeyHome(t *testing.T) {
	codex := settledCodex(boxHome)
	codex.keyPlugins = map[string]string{"a": "", "b": callerPlugin}
	r := newCodexRig(t, codex)
	r.tgt.Keys = []string{"a", "b"}
	if !mustRun(t, r) || !strings.Contains(r.out.String(), "10. codex plugin: changed (api key a's home 0.7.1, was none)") {
		t.Fatalf("key homes:\n%s", r.out.String())
	}
	want := "a: plugin marketplace add dinoderek/engine,a: plugin marketplace upgrade engine,a: plugin add engine@engine"
	if got := strings.Join(r.box.mutations, ","); got != want {
		t.Errorf("ran %q", got)
	}
	r = newCodexRig(t, codex)
	r.tgt.Keys = []string{"a", "b"}
	if !mustRun(t, r) || !strings.Contains(r.out.String(), "10. codex plugin: ok (0.7.1)") || len(r.box.mutations) != 0 {
		t.Errorf("again:\n%s\n%v", r.out.String(), r.box.mutations)
	}
}

// A key home whose install fails leaves the step open, with the command to
// rerun there.
func TestCodexKeyHomePluginFailureIsOpen(t *testing.T) {
	codex := settledCodex(boxHome)
	codex.keyPlugins, codex.keyMarketFail = map[string]string{"a": ""}, true
	r := newCodexRig(t, codex)
	r.tgt.Keys = []string{"a"}
	if mustRun(t, r) {
		t.Fatal("setup closed")
	}
	kh := boxHome + "/" + KeysDir + "/a"
	for _, want := range []string{"10. codex plugin: OPEN (codex plugin marketplace add dinoderek/engine failed in api key a's Codex home: marketplace unreachable)",
		"umask 077 && mkdir -p " + kh + " && CODEX_HOME=" + kh + " "} {
		if !strings.Contains(r.out.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, r.out.String())
		}
	}
}
