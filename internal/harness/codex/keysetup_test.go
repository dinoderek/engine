package codex

import (
	"github.com/dinoderek/engine/internal/hosts"
	"slices"
	"strings"
	"testing"
)

// Setup puts engine's plugin in the home of every API key declared here for
// Codex, making the home private first, keeping the versions the add
// removes as in engine's home, and reports each copy it changed.
func TestCodexInstallsThePluginInEachKeyHome(t *testing.T) {
	t.Parallel()
	codex := settledCodex(boxHome)
	codex.keyPlugins = map[string]string{"a": "", "b": callerPlugin}
	r := newCodexRig(t, codex)
	r.tgt.Keys = []string{"a", "b"}
	if !mustRun(t, r) || !strings.Contains(r.out.String(), "10. codex plugin: changed (api key a's home 0.7.1, was none)") {
		t.Fatalf("key homes:\n%s", r.out.String())
	}
	kh := hosts.ShellWord(boxHome + "/" + KeysDir + "/a")
	want := []string{keepCommand(kh), "a: plugin marketplace add dinoderek/engine", "a: plugin marketplace upgrade engine",
		"a: plugin add engine@engine", restoreCommand(kh), pruneCommand(kh, callerPlugin)}
	if !slices.Equal(r.box.mutations, want) {
		t.Errorf("ran %q", r.box.mutations)
	}
	r = newCodexRig(t, codex)
	r.tgt.Keys = []string{"a", "b"}
	if !mustRun(t, r) || !strings.Contains(r.out.String(), "10. codex plugin: ok (0.7.1)") || len(r.box.mutations) != 0 {
		t.Errorf("again:\n%s\n%v", r.out.String(), r.box.mutations)
	}
}

// A key home's earlier version stays while a window that may read it
// lives: a keyed session reads its skills there.
func TestCodexKeyHomeKeepsAnOlderVersionForALiveWindow(t *testing.T) {
	t.Parallel()
	codex := settledCodex(boxHome)
	codex.keyPlugins = map[string]string{"a": "0.2.0"}
	codex.setVersions(boxHome+"/"+KeysDir+"/a", []string{"0.2.0"})
	codex.disk.now, codex.disk.windows = 1000, []int64{900}
	r := newCodexRig(t, codex)
	r.tgt.Keys = []string{"a"}
	if !mustRun(t, r) {
		t.Fatalf("setup:\n%s", r.out.String())
	}
	if got := codex.versions(boxHome + "/" + KeysDir + "/a"); !slices.Equal(got, []string{callerPlugin, "0.2.0"}) {
		t.Errorf("the key home holds %v", got)
	}
}

// A key home whose install fails leaves the step open, with the command to
// rerun there.
func TestCodexKeyHomePluginFailureIsOpen(t *testing.T) {
	t.Parallel()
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
