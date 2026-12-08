package hosts

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// keyed is base with a second harness and an [api_keys] declaration.
var keyed = strings.Replace(base, "[host.mac]", `[harness.codex]
max_sessions = 2
launch = "{bin} -m {model}"
tiers.deep     = { model = "g", effort = "high" }
tiers.standard = { model = "g", effort = "medium" }
tiers.light    = { model = "g", effort = "low" }

[host.mac]`, 1) + `
[api_keys.codex-openai]
hosts = ["mac"]
harnesses = ["codex"]
`

func TestAPIKeyDeclaration(t *testing.T) {
	c, err := Parse(keyed)
	if err != nil {
		t.Fatal(err)
	}
	key, ok := c.APIKeys["codex-openai"]
	if !ok || !slices.Equal(key.Hosts, []string{"mac"}) || !slices.Equal(key.Harnesses, []string{"codex"}) {
		t.Errorf("api keys: %+v", c.APIKeys)
	}
	if c, err = Parse(base); err != nil || c.APIKeys != nil {
		t.Errorf("no declaration: %v, %+v", err, c.APIKeys)
	}
}

func TestAPIKeyViolations(t *testing.T) {
	// Each case replaces old with new (once) in keyed, and expects the
	// violation, naming its table and key.
	cases := []struct{ name, old, new, want string }{
		{"bad identifier", "[api_keys.codex-openai]", `[api_keys."codex/openai"]`, `key api_keys."codex/openai": use only letters, digits, - and _`},
		{"dotted identifier", "[api_keys.codex-openai]", `[api_keys."codex.openai"]`, `key api_keys."codex.openai": use only`},
		{"spaced identifier", "[api_keys.codex-openai]", `[api_keys."codex openai"]`, `key api_keys."codex openai": use only`},
		{"leading dash", "[api_keys.codex-openai]", `[api_keys.-codex]`, `api_keys.-codex: the name must be`},
		{"unknown host", `hosts = ["mac"]`, `hosts = ["mac", "devbox"]`, `api_keys.codex-openai: hosts lists "devbox", which is not defined under [host]`},
		{"unknown harness", `harnesses = ["codex"]`, `harnesses = ["other"]`, `api_keys.codex-openai: harnesses lists "other", which is not defined under [harness]`},
		{"empty hosts", `hosts = ["mac"]`, `hosts = []`, "api_keys.codex-openai: hosts must list at least one"},
		{"empty harnesses", `harnesses = ["codex"]`, `harnesses = []`, "api_keys.codex-openai: harnesses must list at least one"},
		{"missing hosts", "hosts = [\"mac\"]\nharnesses", "harnesses", "api_keys.codex-openai: missing hosts"},
		{"missing harnesses", "\nharnesses = [\"codex\"]\n", "\n", "api_keys.codex-openai: missing harnesses"},
		{"duplicate host", `hosts = ["mac"]`, `hosts = ["mac", "mac"]`, `hosts lists "mac" twice`},
		{"extra key", `harnesses = ["codex"]`, "harnesses = [\"codex\"]\npath = \"~/k\"", "api_keys.codex-openai: unknown key path"},
		{"a secret", `harnesses = ["codex"]`, "harnesses = [\"codex\"]\nkey = \"sk-x\"", "api_keys.codex-openai: unknown key key"},
		{"non-table value", "[api_keys.codex-openai]\nhosts = [\"mac\"]\nharnesses = [\"codex\"]\n", "[api_keys]\ncodex-openai = \"sk-x\"\n", "api_keys.codex-openai must be a table"},
		{"api_keys not a table", "[api_keys.codex-openai]\nhosts = [\"mac\"]\nharnesses = [\"codex\"]\n", "", ""},
		{"hosts not a list", `hosts = ["mac"]`, `hosts = "mac"`, "api_keys.codex-openai: hosts must be an array of strings"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(keyed, c.old) {
				t.Fatalf("keyed lacks %q", c.old)
			}
			src := strings.Replace(keyed, c.old, c.new, 1)
			if c.want == "" {
				src = strings.Replace(src, "reserve_gb = 8\n", "reserve_gb = 8\napi_keys = 1\n", 1)
				c.want = "top level: api_keys must be a table"
			}
			_, err := Parse(src)
			var e *Error
			if !errors.As(err, &e) || !strings.Contains(e.Msg, c.want) {
				t.Errorf("got %v\nwant %q\n%s", err, c.want, src)
			}
		})
	}
}

func TestValidAPIKeyName(t *testing.T) {
	for name, want := range map[string]bool{"codex-openai": true, "K_2": true, "7up": true, "": false, "-x": false, "_x": false, "a.b": false, "a/b": false, "a b": false, "../x": false} {
		if got := ValidAPIKeyName(name); got != want {
			t.Errorf("ValidAPIKeyName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestCheckAPIKey(t *testing.T) {
	c, err := Parse(keyed)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.CheckAPIKey("codex-openai", "codex"); err != nil {
		t.Errorf("compatible: %v", err)
	}
	cases := []struct{ name, harness, want string }{
		{"other", "codex", `api key "other" is not declared under [api_keys] in hosts.toml`},
		{"codex-openai", "", `api key "codex-openai" needs an explicit --harness: one of codex`},
		{"codex-openai", "claude", `api key "codex-openai" is not declared for harness "claude": its harnesses are codex`},
	}
	for _, tc := range cases {
		if err := c.CheckAPIKey(tc.name, tc.harness); err == nil || err.Error() != tc.want {
			t.Errorf("CheckAPIKey(%q, %q) = %v, want %q", tc.name, tc.harness, err, tc.want)
		}
	}
}
