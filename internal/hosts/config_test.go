package hosts

import (
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// docExample is the hosts.toml, joined from its toml blocks in
// docs/hosts-and-sessions.md and docs/launch-lines.md, which holds the
// harness tables.
func docExample(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, doc := range []string{"hosts-and-sessions.md", "launch-lines.md"} {
		data, err := os.ReadFile("../../docs/" + doc)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile("(?s)```toml\n(.*?)```").FindAllSubmatch(data, -1) {
			b.Write(m[1])
		}
	}
	if b.Len() == 0 {
		t.Fatal("no toml block in docs")
	}
	return b.String()
}

func TestDocExample(t *testing.T) {
	c, err := Parse(docExample(t))
	if err != nil {
		t.Fatal(err)
	}
	if c.DefaultHarness != "claude" || c.GBPerSession != 8 || c.ReserveGB != 8 {
		t.Errorf("top level: %+v", c)
	}
	claude := c.Harnesses["claude"]
	if claude.MaxSessions != 8 || !strings.HasPrefix(claude.Launch, "{bin} --permission-mode auto") {
		t.Errorf("claude: %+v", claude)
	}
	if got := claude.Tiers[Light]; got != (TierModel{Model: "sonnet", Effort: "medium"}) {
		t.Errorf("claude light tier: %+v", got)
	}
	if got := claude.Tiers[Planner]; got != (TierModel{Model: "fable", Effort: "medium"}) {
		t.Errorf("claude planner role: %+v", got)
	}
	if codex := c.Harnesses["codex"]; codex.MaxSessions != 2 || codex.Tiers[Deep].Model != "gpt-6.3-astra" || codex.Tiers[Reviewer] != (TierModel{Model: "gpt-6.2-sol", Effort: "high"}) {
		t.Errorf("codex: %+v", codex)
	}
	if got := c.HostNames(); len(got) != 2 || got[0] != "devbox" || got[1] != "mac" {
		t.Errorf("hosts: %v", got)
	}
	mac := c.Hosts["mac"]
	if mac.RAMGB != 48 || mac.ReserveGB != 16 || mac.GBPerSession != 8 || !mac.Runs("codex") || !slices.Equal(mac.Capabilities, []string{"macos", "ios", "vm", "docker"}) {
		t.Errorf("mac: %+v", mac)
	}
	if mac.Bin["claude"] != "~/.local/bin/claude" || mac.Bin["codex"] != "~/.local/bin/codex" || mac.Address != "<user>@<tailscale name>" {
		t.Errorf("mac bin or address: %+v", mac)
	}
	devbox := c.Hosts["devbox"]
	if devbox.ReserveGB != 8 || devbox.RAMGB != 32 || len(devbox.Capabilities) != 3 {
		t.Errorf("devbox: %+v", devbox)
	}
	if key := c.APIKeys["codex-openai"]; !slices.Equal(key.Hosts, []string{"mac", "devbox"}) || !slices.Equal(key.Harnesses, []string{"codex"}) {
		t.Errorf("api keys: %+v", c.APIKeys)
	}
	if mac.Slots() != 4 || devbox.Slots() != 3 {
		t.Errorf("slots: mac %d, devbox %d; want 4 and 3", mac.Slots(), devbox.Slots())
	}
	if mac.HeavySlots() != 2 || devbox.HeavySlots() != 3 || !c.Heavy([]string{"vm"}) || c.Heavy([]string{"docker"}) {
		t.Errorf("heavy: mac %d, devbox %d slots; capabilities %v", mac.HeavySlots(), devbox.HeavySlots(), c.HeavyCapabilities)
	}
}

const base = `default_harness = "claude"
gb_per_session = 8
reserve_gb = 8

[harness.claude]
max_sessions = 8
launch = "{bin} --model {model} --effort {effort} -n {name}"
tiers.deep     = { model = "opus", effort = "high" }
tiers.standard = { model = "sonnet", effort = "high" }
tiers.light    = { model = "haiku", effort = "medium" }

[host.mac]
address = "me@mac"
harnesses = ["claude"]
ram_gb = 48
reserve_gb = 16
capabilities = ["macos"]
bin = { claude = "~/bin/claude" }
`

func TestBaseIsValid(t *testing.T) {
	c, err := Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	if c.Hosts["mac"].Slots() != 4 {
		t.Errorf("slots: %d", c.Hosts["mac"].Slots())
	}
}

func TestValidationRules(t *testing.T) {
	// Each case replaces old with new (once) in base, and expects the
	// violation, which names its table and key and carries no line.
	cases := []struct {
		name, old, new, want string
	}{
		{"missing default_harness", "default_harness = \"claude\"\n", "", "missing default_harness"},
		{"empty default_harness", `"claude"
gb`, `""
gb`, "top level: default_harness must not be empty"},
		{"undefined default_harness", `default_harness = "claude"`, `default_harness = "codex"`, `"codex" is not defined`},
		{"relative path entry", `bin = { claude = "~/bin/claude" }`, `bin = { claude = "~/bin/claude" }` + "\npath = [\"shims\"]", `host.mac: path entry "shims" must be an absolute directory or one under ~/`},
		{"path entry with a colon", `bin = { claude = "~/bin/claude" }`, `bin = { claude = "~/bin/claude" }` + "\npath = [\"/a:/b\"]", `path entry "/a:/b" must not contain a colon`},
		{"path entry twice", `bin = { claude = "~/bin/claude" }`, `bin = { claude = "~/bin/claude" }` + "\npath = [\"/a\", \"/a\"]", `host.mac: path lists "/a" twice`},
		{"path not a list", `bin = { claude = "~/bin/claude" }`, `bin = { claude = "~/bin/claude" }` + "\npath = \"/a\"", `host.mac: path must be`},
		{"missing gb_per_session", "gb_per_session = 8\n", "", "missing gb_per_session"},
		{"zero gb_per_session", "gb_per_session = 8", "gb_per_session = 0", "at least 1"},
		{"missing reserve_gb", "reserve_gb = 8\n", "", "missing reserve_gb"},
		{"negative reserve_gb", "reserve_gb = 8", "reserve_gb = -1", "at least 0"},
		{"unknown top-level key", "gb_per_session = 8", "gb_per_session = 8\nbogus = 1", "unknown key bogus"},
		{"wrong type", "gb_per_session = 8", `gb_per_session = "8"`, "must be an integer"},
		{"no harness", "[harness.claude]", "[harnes.claude]", "missing harness"},
		{"harness not a table", "[harness.claude]", "[harness]\nx = 1\n[harness.claude]", "harness.x must be a table"},
		{"harness missing max_sessions", "max_sessions = 8\n", "", "missing max_sessions"},
		{"harness zero max_sessions", "max_sessions = 8", "max_sessions = 0", "at least 1"},
		{"harness missing launch", `launch = "{bin} --model {model} --effort {effort} -n {name}"`, "", "missing launch"},
		{"launch without bin", `"{bin} --model`, `"claude --model`, "must start with {bin}"},
		{"launch bin elsewhere", `"{bin} --model {model}`, `"x {bin} --model {model}`, "must start with {bin}"},
		{"launch bin glued", `"{bin} --model`, `"{bin}x --model`, "must start with {bin}"},
		{"launch without model", "--model {model} ", "", "must contain {model}"},
		{"launch unknown placeholder", "-n {name}", "-n {bogus}", "unknown placeholder {bogus}"},
		{"harness unknown key", "max_sessions = 8", "max_sessions = 8\nextra = 1", "unknown key extra"},
		{"harness missing tiers", "tiers.deep     = { model = \"opus\", effort = \"high\" }\ntiers.standard = { model = \"sonnet\", effort = \"high\" }\ntiers.light    = { model = \"haiku\", effort = \"medium\" }\n", "", "missing tiers"},
		{"harness missing tier", "tiers.light    = { model = \"haiku\", effort = \"medium\" }\n", "", "harness.claude.tiers: missing light"},
		{"unknown tier", "tiers.light ", "tiers.huge = { model = \"m\", effort = \"e\" }\ntiers.light ", "unknown key huge"},
		{"tier missing effort", `{ model = "haiku", effort = "medium" }`, `{ model = "haiku" }`, "missing effort"},
		{"tier missing model", `{ model = "sonnet", effort = "high" }`, `{ effort = "high" }`, "missing model"},
		{"tier empty model", `{ model = "opus",`, `{ model = "",`, "must not be empty"},
		{"tier effort above high", `{ model = "opus", effort = "high" }`, `{ model = "opus", effort = "xhigh" }`, `harness.claude.tiers.deep: effort "xhigh" must be one of minimal, low, medium, high`},
		{"tier effort max", `{ model = "opus", effort = "high" }`, `{ model = "opus", effort = "max" }`, "nothing above high"},
		{"tier not a table", `tiers.deep     = { model = "opus", effort = "high" }`, `tiers.deep = "opus"`, "must be a table"},
		{"tier unknown key", `{ model = "haiku", effort = "medium" }`, `{ model = "haiku", effort = "medium", cost = "low" }`, "unknown key cost"},
		{"role effort above high", "tiers.light ", "tiers.reviewer = { model = \"opus\", effort = \"xhigh\" }\ntiers.light ", `harness.claude.tiers.reviewer: effort "xhigh" must be one of`},
		{"role missing model", "tiers.light ", "tiers.planner = { effort = \"high\" }\ntiers.light ", "harness.claude.tiers.planner: missing model"},
		{"role not a table", "tiers.light ", "tiers.planner = \"opus\"\ntiers.light ", "planner must be a table"},
		{"role unknown key", "tiers.light ", "tiers.reviewer = { model = \"opus\", effort = \"high\", cost = \"low\" }\ntiers.light ", "unknown key cost"},
		{"no host", "[host.mac]", "[hosting.mac]", "missing host"},
		{"host not a table", "[host.mac]", "[host]\nx = 1\n[host.mac]", "host.x must be a table"},
		{"missing address", "address = \"me@mac\"\n", "", "missing address"},
		{"address without @", `"me@mac"`, `"mac"`, "must be <user>@<tailscale name>"},
		{"address without user", `"me@mac"`, `"@mac"`, "must be <user>@<tailscale name>"},
		{"address without machine", `"me@mac"`, `"me@"`, "must be <user>@<tailscale name>"},
		{"address that looks like an ssh option", `"me@mac"`, `"-oProxyCommand=x@mac"`, "must be <user>@<tailscale name>"},
		{"bin skipped when harnesses is malformed", `harnesses = ["claude"]`, `harnesses = 5`, "must be an array of strings"},
		{"address with two @", `"me@mac"`, `"me@mac@x"`, "must be <user>@<tailscale name>"},
		{"missing harnesses", "harnesses = [\"claude\"]\n", "", "missing harnesses"},
		{"empty harnesses", `["claude"]`, `[]`, "at least one harness"},
		{"unknown host harness", `["claude"]`, `["claude", "codex"]`, `"codex", which is not defined`},
		{"duplicate host harness", `["claude"]`, `["claude", "claude"]`, `"claude" twice`},
		{"missing ram_gb", "ram_gb = 48\n", "", "missing ram_gb"},
		{"zero ram_gb", "ram_gb = 48", "ram_gb = 0", "at least 1"},
		{"negative host reserve_gb", "reserve_gb = 16", "reserve_gb = -2", "at least 0"},
		{"zero host gb_per_session", "reserve_gb = 16", "reserve_gb = 16\ngb_per_session = 0", "at least 1"},
		{"zero host max_sessions", "reserve_gb = 16", "reserve_gb = 16\nmax_sessions = 0", "at least 1"},
		{"unknown heavy capability", "reserve_gb = 8", "reserve_gb = 8\nheavy_capabilities = [\"ios\", \"gpu\"]", `top level: unknown capability "gpu"`},
		{"duplicate heavy capability", "reserve_gb = 8", "reserve_gb = 8\nheavy_capabilities = [\"vm\", \"vm\"]", `heavy_capabilities lists "vm" twice`},
		{"heavy capabilities not an array", "reserve_gb = 8", "reserve_gb = 8\nheavy_capabilities = \"ios\"", "must be an array of strings"},
		{"zero max_heavy_sessions", "ram_gb = 48", "ram_gb = 48\nmax_heavy_sessions = 0", "at least 1"},
		{"max_heavy_sessions above the derived slots", "ram_gb = 48", "ram_gb = 48\nmax_heavy_sessions = 5", "host.mac: max_heavy_sessions (5) must not exceed the host's 4 sessions"},
		{"max_heavy_sessions above max_sessions", "ram_gb = 48", "ram_gb = 48\nmax_sessions = 6\nmax_heavy_sessions = 7", "max_heavy_sessions (7) must not exceed the host's 6 sessions"},
		{"unknown capability", `["macos"]`, `["macos", "gpu"]`, `unknown capability "gpu"`},
		{"duplicate capability", `["macos"]`, `["macos", "macos"]`, `"macos" twice`},
		{"capabilities not an array", `["macos"]`, `"macos"`, "must be an array of strings"},
		{"missing bin", "bin = { claude = \"~/bin/claude\" }\n", "", "missing bin"},
		{"bin lacks a harness", `{ claude = "~/bin/claude" }`, `{}`, "host.mac.bin: missing claude"},
		{"bin names another harness", `{ claude = "~/bin/claude" }`, `{ claude = "~/bin/claude", codex = "x" }`, "unknown key codex"},
		{"empty bin path", `"~/bin/claude"`, `""`, "must not be empty"},
		{"unknown host key", "ram_gb = 48", "ram_gb = 48\ncolor = \"red\"", "unknown key color"},
		{"cloud host", "[host.mac]", "[host.cloud]\nkind = \"cloud\"\nharnesses = [\"claude\"]\nmax_sessions = 4\n[host.mac]", "host.cloud: missing address"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if !strings.Contains(base, c.old) {
				t.Fatalf("base lacks %q", c.old)
			}
			src := strings.Replace(base, c.old, c.new, 1)
			_, err := Parse(src)
			var e *Error
			if !errors.As(err, &e) {
				t.Fatalf("got %v, want an *Error\n%s", err, src)
			}
			if e.Line != 0 || !strings.Contains(e.Msg, c.want) {
				t.Errorf("got line %d: %s\nwant no line and %q\n%s", e.Line, e.Msg, c.want, src)
			}
		})
	}
}

func TestFirstViolationWins(t *testing.T) {
	// The host's bad ram_gb is found before the unknown top-level key, but the
	// key is earlier in the file.
	src := strings.Replace(base, "gb_per_session = 8", "gb_per_session = 8\nbogus = 1", 1)
	src = strings.Replace(src, "ram_gb = 48", "ram_gb = 0", 1)
	_, err := Parse(src)
	var e *Error
	if !errors.As(err, &e) || e.Msg != "top level: unknown key bogus" {
		t.Errorf("got %v, want the unknown key", err)
	}
}

func TestEmptyFileAndSections(t *testing.T) {
	cases := map[string]string{
		"": "missing default_harness",
		`default_harness = "claude"
gb_per_session = 8
reserve_gb = 8
harness = {}
host = {}
`: "no [harness.<name>] is defined",
	}
	for src, want := range cases {
		_, err := Parse(src)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Parse(%q) = %v, want %q", src, err, want)
		}
	}
	_, err := Parse(strings.Replace(base, "[host.mac]", "host = {}\n[x]", 1))
	if err == nil {
		t.Error("an empty host table and a header both define host")
	}
	noHosts := base[:strings.Index(base, "[host.mac]")] + "[host]\n"
	if _, err := Parse(noHosts); err == nil || !strings.Contains(err.Error(), "no [host.<name>] is defined") {
		t.Errorf("no hosts: %v", err)
	}
}

func TestSyntaxErrorsCarryTheirLine(t *testing.T) {
	_, err := Parse(base + "\n[host.devbox]\naddress = \"x\n")
	var e *Error
	if !errors.As(err, &e) || e.Line != strings.Count(base, "\n")+3 {
		t.Errorf("got %v", err)
	}
	_, err = Parse(base + "[host.mac]\n")
	if !errors.As(err, &e) || e.Line != strings.Count(base, "\n")+1 || !strings.Contains(e.Msg, "Key 'host.mac' has already been defined") {
		t.Errorf("duplicate host: %v", err)
	}
}

// Values TOML allows that host config never uses are type errors naming the key.
func TestOtherTypesAreTypeErrors(t *testing.T) {
	for old, repl := range map[string]string{
		"ram_gb = 48":            "ram_gb = 48.0",
		"gb_per_session = 8":     "gb_per_session = true",
		`harnesses = ["claude"]`: `harnesses = ["claude", 1]`,
		`["macos"]`:              `[["macos"]]`,
	} {
		_, err := Parse(strings.Replace(base, old, repl, 1))
		key, _, _ := strings.Cut(old, " ")
		if old == `["macos"]` {
			key = "capabilities"
		}
		if err == nil || !strings.Contains(err.Error(), key+" must be") {
			t.Errorf("%s: got %v", repl, err)
		}
	}
	_, err := Parse(strings.Replace(base, "[host.mac]", "[[host.mac]]", 1))
	if err == nil || !strings.Contains(err.Error(), "host.mac must be a table") {
		t.Errorf("array of tables: %v", err)
	}
}
