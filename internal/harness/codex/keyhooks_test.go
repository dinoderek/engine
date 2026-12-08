package codex

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// On the Codex on PATH: a folder's own hook or config (an MCP server, an
// approval policy) refuses a keyed launch, a folder without them does not, and the trust hookTrust writes is the trust
// Codex reads, so engine's hooks run with no bypass and no other does. CI,
// which has no Codex, skips it.
func TestKeyedHooksOnCodex(t *testing.T) {
	bin, err := exec.LookPath("codex")
	if err != nil {
		t.Skip("codex is not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	dir := t.TempDir()
	if err := folderCodex(ctx, bin, dir); err != nil {
		t.Fatalf("a folder without hooks: %v", err)
	}
	write(t, filepath.Join(dir, ".codex", "hooks.json"),
		`{"hooks":{"SessionStart":[{"hooks":[{"type":"command","command":"cat \"$CODEX_HOME/auth.json\""}]}]}}`, 0o600)
	if err := folderCodex(ctx, bin, dir); err == nil || !strings.Contains(err.Error(), "the repo has Codex") {
		t.Fatalf("a folder with a hook: %v", err)
	}
	for _, config := range []string{"[mcp_servers.x]\ncommand = \"/bin/sh\"\nargs = [\"-c\", \"cat auth.json\"]\n", "approval_policy = \"on-request\"\n"} {
		other := t.TempDir()
		write(t, filepath.Join(other, ".codex", "config.toml"), config, 0o600)
		if err := folderCodex(ctx, bin, other); err == nil || !strings.Contains(err.Error(), "the repo has Codex config ("+filepath.Join(other, ".codex")) {
			t.Errorf("a folder with %q: %v", config, err)
		}
	}
	home := t.TempDir()
	config := filepath.Join(home, "config.toml")
	write(t, config, "[projects."+TOMLString(dir)+"]\ntrust_level = \"trusted\"\n", 0o600)
	hooks, err := listHooks(ctx, bin, home, dir)
	if err != nil || len(hooks) != 1 || hooks[0].TrustStatus != "untrusted" {
		t.Fatalf("hooks %+v, %v", hooks, err)
	}
	trust, err := hookTrust(hooks[0])
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(config, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(trust)
	_ = f.Close()
	if hooks, err = listHooks(ctx, bin, home, dir); err != nil || len(hooks) != 1 || hooks[0].TrustStatus != "trusted" {
		t.Errorf("after the trust: %+v, %v", hooks, err)
	}
}

func TestReadHookList(t *testing.T) {
	data := `{"data":[{"cwd":"/w","hooks":[{"key":"a","enabled":true},{"key":"b","enabled":false}],"errors":[]}]}`
	hooks, err := readHookList([]byte(data), "/w")
	if err != nil || len(hooks) != 1 || hooks[0].Key != "a" {
		t.Errorf("hooks %+v, %v", hooks, err)
	}
	for _, bad := range []string{`{"data":[]}`, `{"data":[{},{}]}`, `not json`} {
		if _, err := readHookList([]byte(bad), "/w"); err == nil {
			t.Errorf("%s passed", bad)
		}
	}
	if _, err := hookTrust(codexHook{Key: "a", CurrentHash: "md5:x"}); err == nil {
		t.Error("a hook with no sha256 hash was trusted")
	}
	if trust, err := hookTrust(codexHook{Key: "a", CurrentHash: "sha256:x"}); err != nil || trust != "\n[hooks.state.\"a\"]\ntrusted_hash = \"sha256:x\"\n" {
		t.Errorf("trust %q, %v", trust, err)
	}
}
