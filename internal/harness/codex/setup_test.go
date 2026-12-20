package codex

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/harnesstest"
)

const (
	boxHome    = "/home/dev"
	boxCodex   = boxHome + "/.local/bin/codex"
	boxEngineH = boxHome + "/.local/share/engine/codex"
)

// A running daemon with remote control on is judged by its own log: one the
// apps cannot see is reported not connected, with why, one whose log cannot
// be read is unknown, and setup stays done either way.
func TestCodexDaemonReportsItsConnection(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, etime, log string
		logFail          bool
		want             string
	}{
		{"never connected", "00:30", "", false, "not connected (no connection logged since the daemon started)"},
		{"lost", "00:30", `[{"body":"remote control websocket reader disconnected, err: websocket disconnected"}]`, false, "not connected (its last remote-control log line: remote control websocket reader disconnected"},
		{"log unreadable", "00:30", "", true, "connection unknown (its log cannot be read: Error: unable to open database)"},
		{"log reply unreadable", "00:30", "Error: oops", false, "connection unknown (its log reply cannot be read)"},
		{"start unreadable", "later", "", false, "connection unknown (its start cannot be read)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := settledCodex(boxHome)
			c.etime, c.log, c.logFail = tt.etime, tt.log, tt.logFail
			r := newCodexRig(t, c)
			if !mustRun(t, r) {
				t.Fatalf("items left open:\n%s", r.out.String())
			}
			if want := "11. codex daemon: ok (running; remote control on, " + tt.want; !strings.Contains(r.out.String(), want) {
				t.Errorf("want %q in:\n%s", want, r.out.String())
			}
		})
	}
}

func TestCodexStepsOnASettledHost(t *testing.T) {
	t.Parallel()
	r := newCodexRig(t, settledCodex(boxHome))
	if !mustRun(t, r) {
		t.Fatalf("items left open:\n%s", r.out.String())
	}
	out := r.out.String()
	for _, want := range []string{
		"7. codex: ok (codex-cli 0.164.0)", "8. codex sign-in: ok (Logged in using ChatGPT)", "9. codex home: ok (" + boxEngineH + ")",
		"10. codex plugin: ok (0.7.1)", "11. codex daemon: ok (running; remote control on, connected)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
	if len(r.box.mutations) != 0 {
		t.Errorf("a settled host changed: %q", r.box.mutations)
	}
}

func TestCodexSetsUpAFreshHostAndStaysSafeToRerun(t *testing.T) {
	t.Parallel()
	c := freshCodex(boxHome)
	r := newCodexRig(t, c)
	if !mustRun(t, r) {
		t.Fatalf("items left open:\n%s", r.out.String())
	}
	out := r.out.String()
	for _, want := range []string{
		"9. codex home: changed (wrote config.toml, linked the login)", "10. codex plugin: changed (0.7.1, was none)",
		"11. codex daemon: changed (started; remote control on, connected)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
	if c.config == nil || !strings.HasPrefix(*c.config, engineBlock(boxHome)) ||
		!strings.Contains(*c.config, `writable_roots = ["/home/dev/.local/share/engine/repos"]`) {
		t.Errorf("config.toml: %v", c.config)
	}
	for _, cmd := range r.box.commands {
		if strings.Contains(cmd, secret) {
			t.Errorf("the token is on a command line: %q", cmd)
		}
	}
	start := lastWith(r.box.mutations, "remote-control start")
	// A daemon started from inside a session must not keep its run's variables.
	if !strings.Contains(start, `unset ENGINE_RUN_DIR ENGINE_HARNESS ENGINE_UNATTENDED TMUX TMUX_PANE && CODEX_HOME=`+boxEngineH+" "+boxCodex+" remote-control start") ||
		strings.Contains(start, "GH_TOKEN") {
		t.Errorf("start %q", start)
	}

	changes := len(r.box.mutations)
	if !mustRun(t, r) || len(r.box.mutations) != changes || c.started != 1 {
		t.Errorf("a rerun changed %q (started %d times):\n%s", r.box.mutations[changes:], c.started, r.out.String())
	}
}

func lastWith(cmds []string, sub string) string {
	for i := len(cmds) - 1; i >= 0; i-- {
		if strings.Contains(cmds[i], sub) {
			return cmds[i]
		}
	}
	return ""
}

func TestACodexStepThatFailsStaysOpen(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, step, detail, command string
		break_                      func(c *codexState)
	}{
		{"no binary anywhere", "7. codex: OPEN", "codex does not run at " + boxCodex, "install Codex there",
			func(c *codexState) { c.bin = "" }},
		{"the binary is elsewhere", "7. codex: OPEN", "codex is at /usr/bin/codex, not at " + boxCodex,
			"ssh dev@box 'mkdir -p /home/dev/.local/bin && ln -sf /usr/bin/codex " + boxCodex + "'",
			func(c *codexState) { c.bin, c.onPath = "", "/usr/bin/codex" }},
		{"signed out", "8. codex sign-in: OPEN (not signed in to Codex)", "", "ssh -t dev@box '" + boxCodex + " login --device-auth'",
			func(c *codexState) { c.signedIn = false }},
		{"config cannot be written", "9. codex home: OPEN", "write config.toml failed: cat: No space left on device", "engine setup --host box",
			func(c *codexState) { c.config, c.writeFail = nil, true }},
		{"the operator's login is not a file", "9. codex home: OPEN", "the operator's login is not a file at /home/dev/.codex/auth.json",
			"ssh -t dev@box 'CODEX_HOME=" + boxEngineH + " " + boxCodex + " login'",
			func(c *codexState) { c.authLink, c.userAuth = "", false }},
		{"engine's home rejects the login", "9. codex home: OPEN (engine's Codex home is not signed in)", "", "login'",
			func(c *codexState) { c.loginBroken = true }},
		{"the marketplace is unreachable", "10. codex plugin: OPEN", "codex plugin marketplace add dinoderek/engine failed in engine's Codex home: marketplace unreachable",
			"ssh dev@box 'CODEX_HOME=" + boxEngineH + " " + boxCodex + " plugin marketplace add dinoderek/engine'",
			func(c *codexState) { c.plugin, c.marketFail = "", true }},
		{"the plugin is not enabled after the install", "10. codex plugin: OPEN", "is not enabled in engine's Codex home after the install", "engine setup --host box",
			func(c *codexState) { c.plugin, c.leavesNothing = "", true }},
		{"the marketplace is older than the caller", "10. codex plugin: OPEN", "gives Codex plugin 0.6.0 in engine's Codex home, older than this host's 0.7.1", "engine setup --host box",
			func(c *codexState) { c.plugin, c.pluginLeaves = "0.2.0", "0.6.0" }},
		{"the operator's marketplace is unreachable", "10. codex plugin: OPEN", "codex plugin marketplace add dinoderek/engine failed in the operator's Codex home: marketplace unreachable",
			"ssh dev@box '" + boxCodex + " plugin marketplace add dinoderek/engine'",
			func(c *codexState) { c.userPlugin, c.userMarketFail = "", true }},
		{"the operator's copy is not enabled after the install", "10. codex plugin: OPEN", "is not enabled in the operator's Codex home after the install", "engine setup --host box",
			func(c *codexState) { c.userPlugin, c.leavesNothing = "", true }},
		{"the marketplace leaves the operator's copy older than the caller", "10. codex plugin: OPEN", "gives Codex plugin 0.6.0 in the operator's Codex home, older than this host's 0.7.1", "engine setup --host box",
			func(c *codexState) { c.userPlugin, c.pluginLeaves = "0.2.0", "0.6.0" }},
		{"the daemon cannot start", "11. codex daemon: OPEN", "engine's daemon is not running after the start: remote control failed",
			"ssh dev@box 'unset ENGINE_RUN_DIR",
			func(c *codexState) { c.daemonUp, c.rcOn, c.startFail = false, false, true }},
		{"remote control stays off", "11. codex daemon: OPEN", "remote control is off after the start", "remote-control start",
			func(c *codexState) { c.daemonUp, c.rcOn, c.startNoRC = false, false, true }},
	}
	for _, c := range cases {
		codex := settledCodex(boxHome)
		c.break_(codex)
		r := newCodexRig(t, codex)
		if mustRun(t, r) {
			t.Errorf("%s: closed", c.name)
		}
		out := r.out.String()
		if !strings.Contains(out, c.step) || !strings.Contains(out, c.detail) || !strings.Contains(out, c.command) {
			t.Errorf("%s: want %q, %q and %q in:\n%s", c.name, c.step, c.detail, c.command, out)
		}
	}
}

func TestWithoutTheBinaryTheOtherCodexStepsWait(t *testing.T) {
	t.Parallel()
	codex := settledCodex(boxHome)
	codex.bin = ""
	r := newCodexRig(t, codex)
	mustRun(t, r)
	out := r.out.String()
	for _, want := range []string{"8. codex sign-in: OPEN (codex is not usable (step 7))", "9. codex home: OPEN (codex is not usable", "10. codex plugin: OPEN (codex is not usable", "11. codex daemon: OPEN (codex is not usable"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
	if len(r.box.mutations) != 0 {
		t.Errorf("changed with Codex missing: %q", r.box.mutations)
	}
}

func TestBadHomeOrBinConfigStopsTheCodexSteps(t *testing.T) {
	t.Parallel()
	codex := settledCodex("")
	r := newCodexRig(t, codex)
	mustRun(t, r)
	if out := r.out.String(); !strings.Contains(out, "7. codex: OPEN (could not read the home directory") {
		t.Errorf("an empty home:\n%s", out)
	}
	codex = settledCodex(boxHome)
	r = newCodexRig(t, codex)
	r.tgt.Entry.Bin[Name] = "bin/codex"
	mustRun(t, r)
	if out := r.out.String(); !strings.Contains(out, `7. codex: OPEN (host box: bin for codex is "bin/codex"`) {
		t.Errorf("a relative bin:\n%s", out)
	}
}

func TestCodexSetupKeepsWhatIsAlreadyRight(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		break_ func(c *codexState)
		did    string
	}{
		{"an own login stays", func(c *codexState) { c.authLink = "FILE" }, ""},
		{"a link elsewhere is repointed", func(c *codexState) { c.authLink = "/old/auth.json" }, "linked the login"},
		{"the daemon runs with remote control off", func(c *codexState) { c.rcOn = false }, ""},
	}
	for _, c := range cases {
		codex := settledCodex(boxHome)
		c.break_(codex)
		r := newCodexRig(t, codex)
		if !mustRun(t, r) {
			t.Errorf("%s: left items open:\n%s", c.name, r.out.String())
		}
		linked := strings.Contains(strings.Join(r.box.mutations, "\n"), "ln -sfn")
		if linked != (c.did != "") {
			t.Errorf("%s: linked %v, mutations %q", c.name, linked, r.box.mutations)
		}
	}
}

func TestAStartThatExitsOnAnErroredConnectionStillStartedTheDaemon(t *testing.T) {
	t.Parallel()
	codex := settledCodex(boxHome)
	codex.daemonUp, codex.rcOn, codex.startExit1 = false, false, true
	r := newCodexRig(t, codex)
	if !mustRun(t, r) || !strings.Contains(r.out.String(), "11. codex daemon: changed (started; remote control on, connected)") {
		t.Errorf("errored start:\n%s", r.out.String())
	}
}

func TestCodexReportsTheOperatorsOwnState(t *testing.T) {
	t.Parallel()
	codex := settledCodex(boxHome)
	codex.operatorRC = harness.Result{ErrOut: "\x1b[2m2026-10-26T10:01:27Z\x1b[0m \x1b[31mERROR\x1b[0m Codex is ignoring 1 unrecognized configuration setting.\n" +
		"  user (/home/dev/.codex/config.toml): `features.rcmp_client` is ignored.\n" +
		"Error: Remote control is enabled on box but the connection is errored.\n", Code: 1}
	r := newCodexRig(t, codex)
	if !mustRun(t, r) {
		t.Fatalf("reporting is not an open item:\n%s", r.out.String())
	}
	want := "7. codex: ok (codex-cli 0.164.0; the operator's remote control is errored; features.rcmp_client is ignored in /home/dev/.codex/config.toml)"
	if !strings.Contains(r.out.String(), want) {
		t.Errorf("want %q in:\n%s", want, r.out.String())
	}
}

func TestWithoutAnOperatorDaemonNothingIsRead(t *testing.T) {
	t.Parallel()
	codex := settledCodex(boxHome)
	codex.operatorDaemon = false
	r := newCodexRig(t, codex)
	if !mustRun(t, r) || !strings.Contains(r.out.String(), "7. codex: ok (codex-cli 0.164.0)\n") {
		t.Fatalf("open or noisy:\n%s", r.out.String())
	}
	for _, cmd := range r.box.commands {
		if cmd == boxCodex+" remote-control --json" {
			t.Errorf("ran %q, which starts a foreground server when no daemon runs", cmd)
		}
	}
}

// Setup installs the operator's own copy of the plugin, and the only commands
// it runs there are Codex's plugin commands.
func TestCodexInstallsAndUpdatesTheOperatorsPlugin(t *testing.T) {
	t.Parallel()
	operatorInstall := []string{"operator: plugin marketplace add dinoderek/engine", "operator: plugin marketplace upgrade engine", "operator: plugin add engine@engine"}
	for _, c := range []struct {
		name, have, want string
		changed          bool
	}{
		{"absent", "", "10. codex plugin: changed (the operator's home 0.7.1, was none)", true},
		{"older than the caller", "0.2.0", "10. codex plugin: changed (the operator's home 0.7.1, was 0.2.0)", true},
		{"up to date", callerPlugin, "10. codex plugin: ok (0.7.1)", false},
		{"newer than the caller", "0.9.0", "10. codex plugin: ok (0.7.1)", false},
	} {
		codex := settledCodex(boxHome)
		codex.userPlugin = c.have
		r := newCodexRig(t, codex)
		if !mustRun(t, r) || !strings.Contains(r.out.String(), c.want) {
			t.Errorf("%s: want %q:\n%s", c.name, c.want, r.out.String())
		}
		if got := strings.Join(r.box.mutations, ","); c.changed != (got == strings.Join(operatorInstall, ",")) || (!c.changed && got != "") {
			t.Errorf("%s: ran %q", c.name, r.box.mutations)
		}
		for _, cmd := range r.box.commands {
			if strings.Contains(cmd, " plugin ") && strings.Contains(cmd, "CODEX_HOME") && !strings.HasPrefix(cmd, "CODEX_HOME="+boxEngineH+" ") {
				t.Errorf("%s: a plugin command points at another Codex home: %q", c.name, cmd)
			}
		}
	}
}

// Both copies are reported when both change; only Codex's own commands touch
// ~/.codex.
func TestCodexInstallsBothCopiesAndTouchesTheOperatorsHomeOnlyThroughCodex(t *testing.T) {
	t.Parallel()
	codex := freshCodex(boxHome)
	codex.userPlugin = ""
	r := newCodexRig(t, codex)
	if !mustRun(t, r) || !strings.Contains(r.out.String(), "10. codex plugin: changed (0.7.1, was none; the operator's home 0.7.1, was none)") {
		t.Fatalf("both copies:\n%s", r.out.String())
	}
	for _, cmd := range r.box.mutations {
		// The login link only reads the operator's auth.json.
		if strings.Contains(cmd, boxHome+"/.codex") && !strings.HasPrefix(cmd, "umask 077 && mkdir -p "+boxEngineH+" && ln -sfn ") {
			t.Errorf("a change names the operator's home directly: %q", cmd)
		}
	}
	if codex.userPlugin != callerPlugin {
		t.Errorf("operator's plugin %q", codex.userPlugin)
	}
}

func TestACodexHostCheckingItselfAlsoActs(t *testing.T) {
	t.Parallel()
	codex := freshCodex("/Users/me")
	codex.plugin = ""
	r := newCodexRig(t, codex)
	r.local()
	if !mustRun(t, r) {
		t.Fatalf("items left open:\n%s", r.out.String())
	}
	out := r.out.String()
	for _, want := range []string{"6. codex: ok", "8. codex home: changed (wrote config.toml, linked the login)",
		"9. codex plugin: changed (0.7.1, was none)", "10. codex daemon: changed"} {
		if !strings.Contains(out, want) {
			t.Errorf("want %q in:\n%s", want, out)
		}
	}
	for _, cmd := range r.box.commands {
		if strings.HasPrefix(cmd, "ssh ") {
			t.Errorf("reached out: %q", cmd)
		}
	}
	codex.plugin = "0.1.0"
	if !mustRun(t, r) || !strings.Contains(r.out.String(), "9. codex plugin: ok (0.1.0)") {
		t.Errorf("a local host holds any installed version:\n%s", r.out.String())
	}
	// With the user's plugin as the wanted version, an older operator copy is
	// updated; with none wanted, an absent copy is installed.
	r.tgt.Version, codex.userPlugin = "0.7.1", "0.1.0"
	if !mustRun(t, r) || !strings.Contains(r.out.String(), "9. codex plugin: changed") || codex.userPlugin != callerPlugin || codex.plugin != callerPlugin {
		t.Errorf("a local host brings both copies to the user's plugin:\n%s", r.out.String())
	}
	r.tgt.Version, codex.userPlugin = "", ""
	if !mustRun(t, r) || codex.userPlugin != callerPlugin {
		t.Errorf("an absent operator copy is installed with no wanted version:\n%s", r.out.String())
	}
	codex.userPlugin = "0.1.0"
	before := len(r.box.mutations)
	if !mustRun(t, r) || len(r.box.mutations) != before || codex.userPlugin != "0.1.0" {
		t.Errorf("a present operator copy is left alone with no wanted version:\n%s", r.out.String())
	}
	acting := 0
	for _, s := range New(harness.Env{}, Options{}).Setup().Steps(r.tgt) {
		if s.Acts {
			acting++
		}
	}
	if acting != 3 {
		t.Errorf("%d steps act on this host, want the home, plugin and daemon", acting)
	}
}

// A failed Codex check names Codex's own remedy: the check again, on the
// host, whose report says what stopped it.
func TestACodexCheckThatFailsNamesTheCodexRemedy(t *testing.T) {
	t.Parallel()
	r := newCodexRig(t, settledCodex(boxHome))
	detail, command := New(harness.Env{}, Options{}).Setup().CheckFailed(r.tgt)
	if !strings.Contains(detail, "an unattended Codex session there would stop") || command != "engine start --check --harness codex --host box" {
		t.Errorf("remote: %q, %q", detail, command)
	}
	r.local()
	if _, command := New(harness.Env{}, Options{}).Setup().CheckFailed(r.tgt); command != "engine start --check --harness codex" {
		t.Errorf("local: %q", command)
	}
}

// Codex needs no tool on the PATH: hosts.toml pins its binary. It reads no
// plugin version for the caller either.
func TestCodexSetupNeedsNoToolAndReadsNoPlugin(t *testing.T) {
	t.Parallel()
	s := New(harness.Env{}, Options{}).Setup()
	if tools := s.Tools(); len(tools) != 0 {
		t.Errorf("tools %q", tools)
	}
	if v, found, err := s.Plugin(&harnesstest.Target{}); v != "" || found || err != nil {
		t.Errorf("plugin %q %v %v", v, found, err)
	}
}
func TestTheDaemonWaitsForTheLoginAndTheHome(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		break_ func(*codexState)
	}{
		{"signed out", func(c *codexState) { c.signedIn = false }},
		{"the home cannot be written", func(c *codexState) { c.config, c.writeFail = nil, true }},
	} {
		codex := freshCodex(boxHome)
		c.break_(codex)
		r := newCodexRig(t, codex)
		mustRun(t, r)
		if !strings.Contains(r.out.String(), "11. codex daemon: OPEN (engine's Codex home is not ready (steps 8 and 9))") || codex.started != 0 {
			t.Errorf("%s: started %d:\n%s", c.name, codex.started, r.out.String())
		}
	}
}
