package codex

import (
	"strings"
	"testing"
)

// The operator's own line, and lines that spell the workspace-write mode
// every way Codex reads it, lose the mode and keep the rest as written.
func TestKeyLineLiftsAWorkspaceWriteSandbox(t *testing.T) {
	const tail = "-a on-request -c approvals_reviewer=auto_review -m 'gpt x' -n 'it'\\''s'"
	for _, sandbox := range []string{"--sandbox workspace-write", "-s workspace-write", "--sandbox=workspace-write",
		"-sworkspace-write", "--sandbox 'workspace-write'", `-c sandbox_mode="workspace-write"`,
		`-c 'sandbox_mode="workspace-write"'`, `--config=sandbox_mode=workspace-write`, `-csandbox_mode="workspace-write"`} {
		line := "/home/me/bin/codex " + sandbox + " " + tail
		got, err := keyLine(line)
		if err != nil || got != "/home/me/bin/codex "+tail {
			t.Errorf("%s:\ngot  %q, %v\nwant %q", sandbox, got, err, "/home/me/bin/codex "+tail)
		}
	}
	plain := "codex -c sandbox_workspace_write.network_access=true -m sol"
	if got, err := keyLine(plain); err != nil || got != plain {
		t.Errorf("a line with no sandbox mode: %q, %v", got, err)
	}
}

// What would undo the key home's settings, or the sandbox that hides the
// key, refuses the keyed launch, naming the words.
func TestKeyLineRefusals(t *testing.T) {
	for _, c := range []struct{ line, want string }{
		{"codex --sandbox read-only", `has --sandbox read-only, which a session on an API key cannot run with: its sandbox mode is "read-only"`},
		{"codex -s danger-full-access", `sandbox mode is "danger-full-access"`},
		{`codex -c 'sandbox_mode="read-only"'`, `sandbox mode is "read-only"`},
		{"codex --dangerously-bypass-approvals-and-sandbox", "has --dangerously-bypass-approvals-and-sandbox"},
		{"codex --yolo", "turns the sandbox off"},
		{"codex --full-auto", "has --full-auto"},
		{"codex --oss", "has --oss"},
		{"codex -p work", "has -p, which"},
		{"codex -c model_provider=azure", "overrides model_provider"},
		{"codex --config model_providers.x.base_url=http://h", "overrides model_providers.x.base_url"},
		{"codex -c openai_base_url=http://h", "overrides openai_base_url"},
		{"codex -c chatgpt_base_url=http://h", "overrides chatgpt_base_url"},
		{`codex -c forced_login_method="chatgpt"`, "overrides forced_login_method"},
		{`codex -c cli_auth_credentials_store="keyring"`, "overrides cli_auth_credentials_store"},
		{`codex -c default_permissions=":workspace"`, "overrides default_permissions"},
		{`codex -c 'permissions.engine.filesystem={}'`, "overrides permissions.engine.filesystem"},
		{"codex -m 'sol", "unterminated ' quote"},
	} {
		if _, err := keyLine(c.line); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.line, err, c.want)
		}
	}
}

func TestShellWords(t *testing.T) {
	line := `a 'b c' "d \"e\" \$f \g" h\ i '' j`
	words, err := shellWords(line)
	if err != nil {
		t.Fatal(err)
	}
	var texts, raws []string
	for _, w := range words {
		texts = append(texts, w.text)
		raws = append(raws, line[w.start:w.end])
	}
	if got := strings.Join(texts, "|"); got != `a|b c|d "e" $f \g|h i||j` {
		t.Errorf("texts %q", got)
	}
	if got := strings.Join(raws, "|"); got != `a|'b c'|"d \"e\" \$f \g"|h\ i|''|j` {
		t.Errorf("spans %q", got)
	}
	if _, err := shellWords(`a "b`); err == nil {
		t.Error("an open double quote passed")
	}
}
