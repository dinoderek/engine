package codex

import (
	"slices"
	"strings"
	"testing"
)

// The operator's own line, and lines that spell the workspace-write mode
// every way Codex reads it, lose the mode and keep the rest as written; any
// approval policy goes too, since the key's profile sets it.
func TestKeyLineLiftsAWorkspaceWriteSandbox(t *testing.T) {
	const tail = "-c approvals_reviewer=auto_review -c sandbox_workspace_write.network_access=true -m 'gpt x' " +
		"-c model_reasoning_effort=high --search --no-alt-screen -c=notice.x=true --model=y"
	for _, sandbox := range []string{"--sandbox workspace-write", "-s workspace-write", "--sandbox=workspace-write",
		"-sworkspace-write", "-s=workspace-write", "--sandbox 'workspace-write'", `-c sandbox_mode="workspace-write"`,
		`-c 'sandbox_mode="workspace-write"'`, `--config=sandbox_mode=workspace-write`, `-csandbox_mode="workspace-write"`,
		`-c=sandbox_mode=workspace-write`} {
		line := "/home/me/bin/codex " + sandbox + " " + tail
		got, err := keyLine(line)
		if want := "/home/me/bin/codex " + tail; err != nil || got != want {
			t.Errorf("%s:\ngot  %q, %v\nwant %q", sandbox, got, err, want)
		}
	}
	plain := "codex -c sandbox_workspace_write.network_access=true -m sol"
	if got, err := keyLine(plain); err != nil || got != plain {
		t.Errorf("a line with no sandbox mode: %q, %v", got, err)
	}
	for _, approval := range []string{"-a on-request", "-a never", "--ask-for-approval=on-request", "-anever",
		`-c approval_policy="on-request"`, `-c 'approval_policy={granular={sandbox_approval=true}}'`} {
		if got, err := keyLine("codex " + approval + " -m sol"); err != nil || got != "codex -m sol" {
			t.Errorf("%s: %q, %v", approval, got, err)
		}
	}
	line := "codex --sandbox workspace-write -a on-request -c approvals_reviewer=auto_review -c sandbox_workspace_write.network_access=true -m gpt -c model_reasoning_effort=high"
	config, err := keyLineConfig(line)
	if want := []string{"approvals_reviewer=auto_review", "sandbox_workspace_write.network_access=true", "model_reasoning_effort=high"}; err != nil || !slices.Equal(config, want) {
		t.Errorf("the probe's config %q, %v", config, err)
	}
}

// Anything not known to leave the key home's settings and the sandbox as
// they are refuses the keyed launch, naming the words, in every spelling.
func TestKeyLineRefusals(t *testing.T) {
	for _, c := range []struct{ line, want string }{
		{"codex --sandbox read-only", `has --sandbox read-only, which a session on an API key cannot run with: its sandbox mode is "read-only"`},
		{"codex -s danger-full-access", `sandbox mode is "danger-full-access"`},
		{"codex -s=danger-full-access", `sandbox mode is "danger-full-access"`},
		{`codex -c 'sandbox_mode="read-only"'`, `sandbox mode is "read-only"`},
		{`codex -c=sandbox_mode="danger-full-access"`, `sandbox mode is "danger-full-access"`},
		{`codex '-c=sandbox_mode="danger-full-access"'`, `sandbox mode is "danger-full-access"`},
		{"codex --dangerously-bypass-approvals-and-sandbox", "has --dangerously-bypass-approvals-and-sandbox"},
		{"codex --yolo", "--yolo is not an option a keyed session keeps"},
		{"codex --full-auto", "has --full-auto"},
		{"codex --approve-for-me", "has --approve-for-me"},
		{"codex --oss", "has --oss"},
		{"codex --local-provider=ollama", "has --local-provider=ollama"},
		{"codex -p work", "has -p"},
		{"codex -pwork", "has -pwork"},
		{"codex --profile=work", "has --profile=work"},
		{"codex --enable x", "has --enable"},
		{"codex --disable=x", "has --disable=x"},
		{"codex --add-dir /x", "has --add-dir"},
		{"codex -C /x", "has -C"},
		{"codex prompt", "has prompt, which a session on an API key cannot run with: it is not an option"},
		{"codex -m", "-m has no value"},
		{"codex --search=yes", "--search takes no value"},
		{"codex -c model_provider=azure", "it sets model_provider, which a keyed session does not"},
		{"codex --config model_providers.x.base_url=http://h", "it sets model_providers.x.base_url"},
		{"codex -c openai_base_url=http://h", "it sets openai_base_url"},
		{"codex -c chatgpt_base_url=http://h", "it sets chatgpt_base_url"},
		{`codex -c forced_login_method="chatgpt"`, "it sets forced_login_method"},
		{`codex -c cli_auth_credentials_store="keyring"`, "it sets cli_auth_credentials_store"},
		{`codex -c default_permissions=":workspace"`, "it sets default_permissions"},
		{`codex -c 'permissions.engine.filesystem={}'`, "it sets permissions.engine.filesystem"},
		{`codex -c 'sandbox_workspace_write.writable_roots=["/"]'`, "it sets sandbox_workspace_write.writable_roots"},
		{`codex -c '"model_provider"="x"'`, `-c key "\"model_provider\"" is not spelled plainly`},
		{`codex -c 'model_provider .x=1'`, "is not spelled plainly"},
		{"codex -c hooks.state={}", "it sets hooks.state"},
		{"codex -m 'sol", "unterminated ' quote"},
	} {
		if _, err := keyLine(c.line); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", c.line, err, c.want)
		}
		if _, err := keyLineConfig(c.line); err == nil {
			t.Errorf("%s: the probe's config passed", c.line)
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
