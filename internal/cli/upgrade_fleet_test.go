package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/controlcmd"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// The fleet's commits and versions: every host starts on oldCommit built
// with oldGo and the plugin at oldPlugin; main's head is headCommit, whose
// go.mod names headGo, and the marketplace serves marketPlugin.
const (
	oldCommit    = "d8c1744aa2b3c4d5e6f708192a3b4c5d6e7f8091"
	headCommit   = "2a08a0c1f2a2b3c4d5e6f708192a3b4c5d6e7f80"
	oldGo        = "go1.27.2"
	headGo       = "go1.27.3"
	oldPlugin    = "0.15.0"
	marketPlugin = "0.16.0"
	serverUnit   = "engine-server.service"
)

// fleetServices is the server host's services table.
const fleetServices = "manager = \"systemd\"\nserver = \"" + serverUnit + "\"\n"

// engineBuild is an engine binary: its commit and the Go that built it.
type engineBuild struct{ commit, goVersion string }

// fleetHost is one machine of the fake fleet, with its own home.
type fleetHost struct {
	name      string
	harnesses []string
	// services is its services table's body; "" writes no table.
	services string
	home     string
	// engine is ~/.local/bin/engine, the engine its PATH finds, and staged
	// the engine its staging holds, zero when none.
	engine, staged engineBuild
	// The operator's plugin copies, and the version each harness's
	// marketplace catalogue knows until it is refreshed.
	claude, codex, claudeMarket, codexMarket string
	// down is ssh failing to connect; setupOpen is a setup that ends open;
	// stageFail a staging whose go install fails.
	down, setupOpen, stageFail bool
}

func (h *fleetHost) runs(harness string) bool { return slices.Contains(h.harnesses, harness) }

// upgradeFleet is the outside world of `engine upgrade` and `engine serve`:
// the hosts, reached through Env.SSH as sh, ssh and systemctl; gh, which
// knows main's head; and the control server, stopped and started by its
// unit. The setup a run starts as the new engine's subprocess is faked here:
// it brings its host to the commit and toolchain of the engine that runs it
// and to the caller's Claude plugin, as engine setup does (its own tests
// prove that). Everything else is the real command.
type upgradeFleet struct {
	t     *testing.T
	hosts map[string]*fleetHost
	names []string
	// caller is the host the command runs on; server is the server's host.
	caller, server string
	// stack is the control server; up is whether it serves.
	stack *controlStack
	up    bool
	// log is every command that changes a host, in order, as "host: what".
	log []string
	// execs counts every program started; tmux every tmux call.
	execs, tmux int
	// backup is the backup's path on the server's host, once written.
	backup string
	// marked is whether the maintenance mark was set at each stop and
	// start of the server's unit, in order.
	marked []bool
	// downSetups are the setups and plugin updates run while the server
	// was down.
	downSetups []string
	// clock is every command's clock; each scripted change moves it on by
	// its delay, so the report's intervals are fixed values.
	clock *stackClock
	delay map[string]time.Duration
}

// newUpgradeFleet is the fleet of names, the caller first and the server's
// host second, every one on the old engine and plugins. Each host lists
// Claude; the caller and the server's host list Codex too.
func newUpgradeFleet(t *testing.T, names ...string) *upgradeFleet {
	t.Helper()
	f := &upgradeFleet{t: t, hosts: map[string]*fleetHost{}, names: names, caller: names[0], server: names[1], up: true,
		clock: &stackClock{at: time.Date(2026, 11, 10, 19, 0, 0, 0, time.UTC)}, delay: map[string]time.Duration{}}
	for i, name := range names {
		h := &fleetHost{name: name, harnesses: []string{"claude"}, home: t.TempDir(), engine: engineBuild{oldCommit, oldGo},
			claude: oldPlugin, codex: oldPlugin, claudeMarket: oldPlugin, codexMarket: oldPlugin}
		if i < 2 {
			h.harnesses = append(h.harnesses, "codex")
		}
		f.hosts[name] = h
	}
	f.hosts[f.server].services = fleetServices
	return f
}

// withServer runs the real control server on the server host's database,
// with the operator's credential where engine serve reads it.
func (f *upgradeFleet) withServer() *controlStack {
	f.t.Helper()
	home := f.hosts[f.server].home
	db := filepath.Join(home, controlcmd.ServerDBPath)
	for _, dir := range []string{filepath.Dir(db), hosts.ConfigDir(home)} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			f.t.Fatal(err)
		}
	}
	f.stack = newControlStackAt(f.t, db)
	writeFile(f.t, filepath.Join(hosts.ConfigDir(home), controlcmd.ServerTokenFile), f.stack.token+"\n")
	return f.stack
}

// hostsTOML is the fleet's hosts.toml, the same file on every host.
func (f *upgradeFleet) hostsTOML() string {
	var b strings.Builder
	b.WriteString("default_harness = \"claude\"\ngb_per_session = 8\nreserve_gb = 8\n\n" +
		"[harness.claude]\nmax_sessions = 8\nlaunch = \"{bin} --model {model} --effort {effort} -n {name} --remote-control {name}\"\n" +
		"tiers.deep     = { model = \"o\", effort = \"high\" }\ntiers.standard = { model = \"s\", effort = \"high\" }\ntiers.light    = { model = \"h\", effort = \"medium\" }\n\n" +
		"[harness.codex]\nmax_sessions = 2\nlaunch = \"{bin} -m {model} -c model_reasoning_effort={effort}\"\n" +
		"tiers.deep     = { model = \"x\", effort = \"high\" }\ntiers.standard = { model = \"x\", effort = \"medium\" }\ntiers.light    = { model = \"y\", effort = \"medium\" }\n")
	for _, name := range f.names {
		h := f.hosts[name]
		bins := make([]string, len(h.harnesses))
		for i, harness := range h.harnesses {
			bins[i] = fmt.Sprintf("%[1]s = \"~/bin/%[1]s\"", harness)
		}
		fmt.Fprintf(&b, "\n[host.%s]\naddress = \"dev@%s\"\nharnesses = [\"%s\"]\nram_gb = 24\nbin = { %s }\n",
			name, name, strings.Join(h.harnesses, `", "`), strings.Join(bins, ", "))
		if h.services != "" {
			fmt.Fprintf(&b, "\n[host.%s.services]\n%s", name, h.services)
		}
	}
	return b.String()
}

// env is the Env of an engine command run on the host called on: its config
// written under its home, and every runner reaching the fake fleet.
func (f *upgradeFleet) env(on string) (Env, *bytes.Buffer, *bytes.Buffer) {
	f.t.Helper()
	h := f.hosts[on]
	dir := hosts.ConfigDir(h.home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		f.t.Fatal(err)
	}
	writeFile(f.t, filepath.Join(dir, "hosts.toml"), f.hostsTOML())
	writeFile(f.t, filepath.Join(dir, "host"), on+"\n")
	writeFile(f.t, filepath.Join(dir, "config.toml"), "[server]\nhost = \""+f.server+"\"\n")
	vars := map[string]string{}
	if f.stack != nil {
		vars["ENGINE_SERVER_URL"] = f.stack.url()
		vars["ENGINE_SERVER_TOKEN_FILE"] = filepath.Join(hosts.ConfigDir(f.hosts[f.server].home), controlcmd.ServerTokenFile)
	}
	var out, errOut bytes.Buffer
	env := Env{
		In: strings.NewReader(""), Out: &out, Err: &errOut, Home: h.home, Getenv: func(k string) string { return vars[k] },
		Now:   f.clock.now,
		Sleep: func(time.Duration) {}, SSH: f.execOn(on), Run: f.gh,
		Local: func(name string, args ...string) (string, error) {
			f.t.Errorf("ran %s %q on this host outside the fake fleet", name, args)
			return "", errors.New("not in this test")
		},
		ServerTmux: &session.Tmux{Bin: "tmux", Socket: controlcmd.ServerSocket, Run: func(string, ...string) (string, error) {
			f.tmux++
			return "", errors.New("no tmux in this test")
		}},
	}
	return env, &out, &errOut
}

// gh knows main's head, its go.mod and what it changes, and nothing else.
func (f *upgradeFleet) gh(_ string, _ []string, _ string, args ...string) (string, error) {
	joined := strings.Join(args, " ")
	if strings.HasPrefix(joined, "api repos/dinoderek/engine/compare/") && strings.Contains(joined, "..."+headCommit+" --jq ") {
		return `{"before":"` + strings.Repeat("d8", 20) + `","total":2,"titles":["Newer change","Older change"]}`, nil
	}
	switch joined {
	case "api repos/dinoderek/engine/commits/main --jq .sha":
		return headCommit + "\n", nil
	case "api -H Accept: application/vnd.github.raw repos/dinoderek/engine/contents/go.mod?ref=" + headCommit:
		return "module github.com/dinoderek/engine\n\ngo 1.27.0\n\ntoolchain " + headGo + "\n", nil
	default:
		f.t.Errorf("unexpected gh %s", joined)
		return "", errors.New("unexpected gh call")
	}
}

// record logs one change, and moves the clock on by the delay scripted for
// its first word.
func (f *upgradeFleet) record(host, format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	f.log = append(f.log, host+": "+line)
	f.clock.add(f.delay[strings.Fields(line)[0]])
}

// execOn is Env.SSH for an engine run on the host called on: its own sh and
// systemctl, ssh to the others, and the new engine it installed.
func (f *upgradeFleet) execOn(on string) func(io.Reader, io.Writer, io.Writer, string, ...string) (int, error) {
	return func(_ io.Reader, out, errOut io.Writer, name string, args ...string) (int, error) {
		f.execs++
		switch name {
		case "sh":
			return f.answer(f.hosts[on], args[len(args)-1], out, errOut), nil
		case "systemctl":
			return f.answer(f.hosts[on], name+" "+strings.Join(args, " "), out, errOut), nil
		case "ssh":
			h := f.byAddress(args[len(args)-2])
			if h.down {
				fmt.Fprintf(errOut, "ssh: connect to host %s port 22: No route to host\n", h.name)
				return 255, nil
			}
			return f.answer(h, args[len(args)-1], out, errOut), nil
		case filepath.Join(f.hosts[on].home, ".local", "bin", "engine"):
			return f.newEngine(on, out, args), nil
		}
		f.t.Errorf("ran an unexpected program %s %q", name, args)
		return -1, errors.New("unexpected program")
	}
}

func (f *upgradeFleet) byAddress(address string) *fleetHost {
	h, ok := f.hosts[strings.TrimPrefix(address, "dev@")]
	if !ok {
		f.t.Fatalf("no host at %s", address)
	}
	return h
}

// versionLine is what `engine version` prints for b.
func versionLine(b engineBuild) string {
	return fmt.Sprintf("engine v0.0.0-20261110131219-%[1]s (%[1]s, %[2]s)\n", b.commit[:12], b.goVersion)
}

// answer is h's reply to one command line: the reads first, then what
// changes it.
func (f *upgradeFleet) answer(h *fleetHost, cmd string, out, errOut io.Writer) int {
	if strings.HasPrefix(cmd, "set -e\ncd \"$HOME/.local/share/engine/server") {
		c := exec.Command("sh", "-c", cmd)
		c.Env, c.Stdout, c.Stderr = []string{"HOME=" + h.home, "PATH=/usr/bin:/bin"}, out, errOut
		if err := c.Run(); err != nil {
			return 1
		}
		return 0
	}
	switch cmd {
	case "engine version", `"$HOME/.local/bin/engine" version`:
		fmt.Fprint(out, versionLine(h.engine))
		return 0
	case `"$HOME/.local/bin/.engine-stage/engine" version`:
		if h.staged.commit == "" {
			return 127
		}
		fmt.Fprint(out, versionLine(h.staged))
		return 0
	case "claude plugin list --json":
		fmt.Fprintf(out, `[{"id":"engine@engine","version":%q,"scope":"user"}]`, h.claude)
		return 0
	case "systemctl --user is-active " + serverUnit:
		if f.up {
			fmt.Fprintln(out, "active")
			return 0
		}
		fmt.Fprintln(out, "inactive")
		return 3
	}
	return f.change(h, cmd, out, errOut)
}

var (
	stageLine    = regexp.MustCompile(`^rm -rf "\$HOME/\.local/bin/\.engine-stage" && GOBIN="\$HOME/\.local/bin/\.engine-stage" GOTOOLCHAIN=(go[0-9.]+) go install github\.com/dinoderek/engine/cmd/engine@([0-9a-f]{40})$`)
	activateLine = `mv -f "$HOME/.local/bin/.engine-stage/engine" "$HOME/.local/bin/engine" && { rm -rf "$HOME/.local/bin/.engine-stage" || :; }`
	backupLine   = regexp.MustCompile(`^mkdir -p "\$HOME/[^"]+" && (?:\{\ntimeout -k 30s [0-9]+s )?"\$HOME/\.local/bin/engine" serve --backup "\$HOME/([^"]+)"(?: &\n[\s\S]+)?$`)
	holdLine     = regexp.MustCompile(`^"\$HOME/\.local/bin/engine" serve --upgrade-hold (\S+) --commit ([0-9a-f]{40}) --hosts (\S+)$`)
)

// change is h's reply to a command that changes it, logged.
func (f *upgradeFleet) change(h *fleetHost, cmd string, out, errOut io.Writer) int {
	codex := hosts.ShellWord(filepath.Join(h.home, "bin", "codex"))
	switch {
	case cmd == "systemctl --user stop "+serverUnit, cmd == "systemctl --user start "+serverUnit:
		f.record(h.name, "%s", cmd)
		f.marked = append(f.marked, h.marked())
		f.serve(strings.Fields(cmd)[2] == "start")
	case cmd == hosts.MarkMaintenanceLine(), cmd == hosts.ClearMaintenanceLine():
		return h.sh(cmd, errOut)
	case stageLine.MatchString(cmd):
		m := stageLine.FindStringSubmatch(cmd)
		f.record(h.name, "stage %s with %s", m[2][:7], m[1])
		if h.stageFail {
			return 1
		}
		h.staged = engineBuild{m[2], m[1]}
	case cmd == activateLine:
		f.record(h.name, "activate %s", h.staged.commit[:7])
		h.engine, h.staged = h.staged, engineBuild{}
	case backupLine.MatchString(cmd):
		return f.writeBackup(h, backupLine.FindStringSubmatch(cmd)[1], errOut)
	case holdLine.MatchString(cmd):
		return f.writeHold(h, holdLine.FindStringSubmatch(cmd)[1:], errOut)
	case strings.HasPrefix(cmd, "claude plugin") && !f.up, strings.HasPrefix(cmd, codex+" plugin") && !f.up:
		f.downSetups = append(f.downSetups, cmd)
		return 1
	case cmd == "claude plugin marketplace update engine":
		f.record(h.name, "%s", cmd)
		h.claudeMarket = marketPlugin
	case cmd == "claude plugin update engine@engine --scope user":
		f.record(h.name, "%s", cmd)
		h.claude = h.claudeMarket
	case cmd == codex+" plugin marketplace upgrade engine":
		f.record(h.name, "codex plugin marketplace upgrade engine")
		h.codexMarket = marketPlugin
	case cmd == codex+" plugin add engine@engine":
		f.record(h.name, "codex plugin add engine@engine")
		h.codex = h.codexMarket
	case cmd == remote.ShellJoin([]string{"engine", "serve", "--on-host", h.name}):
		f.record(h.name, "engine serve --on-host %s", h.name)
		env, _, _ := f.env(h.name)
		env.Out, env.Err = out, errOut
		return Run([]string{"serve", "--on-host", h.name}, env)
	default:
		f.t.Errorf("%s: unexpected command %q", h.name, cmd)
		return 1
	}
	return 0
}

// sh runs cmd in a real sh in h's home.
func (h *fleetHost) sh(cmd string, errOut io.Writer) int {
	c := exec.Command("sh", "-c", cmd)
	c.Env, c.Stderr = []string{"HOME=" + h.home, "PATH=/usr/bin:/bin"}, errOut
	if err := c.Run(); err != nil {
		fmt.Fprintln(errOut, err)
		return 1
	}
	return 0
}

// marked reports whether h holds the maintenance mark.
func (h *fleetHost) marked() bool {
	_, err := os.Stat(filepath.Join(h.home, hosts.MaintenanceMark))
	return err == nil
}

// serve starts or stops the server's unit, and the control server with it.
func (f *upgradeFleet) serve(start bool) {
	if f.stack != nil && start != f.up {
		if start {
			f.stack.start()
		} else {
			f.stack.stop()
		}
	}
	f.up = start
}

// writeBackup runs the backup as the engine at h's ~/.local/bin/engine
// would: the real `engine serve --backup` on h's database.
func (f *upgradeFleet) writeBackup(h *fleetHost, rel string, errOut io.Writer) int {
	f.record(h.name, "backup by %s", h.engine.commit[:7])
	if f.up {
		f.t.Errorf("the backup ran while the server was up")
	}
	path := filepath.Join(h.home, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		f.t.Fatal(err)
	}
	f.backup = path
	code := Run([]string{"serve", "--backup", path}, Env{Out: errOut, Err: errOut, Home: h.home, Getenv: func(string) string { return "" }})
	if f.stack != nil {
		// The backup opened and closed the server's store in this process.
		awaitUnlocked(f.t, f.stack.db)
	}
	return code
}

// writeHold runs the hold as the engine at h's ~/.local/bin/engine would:
// the real `engine serve --upgrade-hold` on h's database, which only the
// target's engine knows.
func (f *upgradeFleet) writeHold(h *fleetHost, m []string, errOut io.Writer) int {
	f.record(h.name, "hold %s by %s", m[2], h.engine.commit[:7])
	if f.up {
		f.t.Errorf("the hold ran while the server was up")
	}
	if h.engine.commit != headCommit {
		fmt.Fprintln(errOut, "flag provided but not defined: -upgrade-hold")
		return 2
	}
	code := Run([]string{"serve", "--upgrade-hold", m[0], "--commit", m[1], "--hosts", m[2]}, Env{Out: errOut, Err: errOut, Home: h.home, Getenv: func(string) string { return "" }})
	if f.stack != nil {
		awaitUnlocked(f.t, f.stack.db)
	}
	return code
}

// newEngine is the engine the caller on installed, run as a subprocess:
// `setup` there, or `setup --host <name>` for another host. It brings the
// host to its own build and the caller's plugin version, its Codex copy
// included on a host that lists Codex, unless that setup ends open.
func (f *upgradeFleet) newEngine(on string, out io.Writer, args []string) int {
	caller := f.hosts[on]
	a, err := parseSetup(args[min(1, len(args)):])
	if len(args) == 0 || args[0] != "setup" || err != nil || a.upgrade == "" {
		f.t.Errorf("the new engine ran with %q", args)
		return 2
	}
	name := cmp.Or(a.host, on)
	h := f.hosts[name]
	f.record(name, "setup by %s", caller.engine.commit[:7])
	if !f.up {
		f.downSetups = append(f.downSetups, "setup "+name)
	}
	fmt.Fprintf(out, "engine setup: %s\n", name)
	if h.setupOpen {
		fmt.Fprintf(out, "1 open item(s); run each command, then rerun engine setup --host %s:\n  6. gh auth: gh auth login\n", name)
		return 1
	}
	h.engine, h.claude = caller.engine, caller.claude
	if h.runs("codex") && name != on {
		// Setup brings a Codex copy to the caller's plugin version.
		h.codex = caller.claude
	}
	// Its last step lifts the run's hold through the real server.
	if f.stack != nil {
		res, err := f.stack.operator().Call(context.Background(), control.Request{Op: "upgrade", State: control.UpgradeRelease, ID: name,
			Upgrade: &control.UpgradeRequest{Run: a.upgrade}, Key: control.Secret()})
		if err != nil || res.Host == nil || res.Host.Released == nil {
			fmt.Fprintf(out, "1 open item(s): the server did not lift the hold: %v\n", err)
			return 1
		}
	}
	fmt.Fprintf(out, "%s is set up\n", name)
	return 0
}

// seed creates a repository, a plan and a task on the server, and returns
// a seeder for more.
func (f *upgradeFleet) seed() (*seeder, control.Item) {
	f.t.Helper()
	sd := &seeder{t: f.t, s: f.stack, op: f.stack.operator(), w: &world{attempts: map[string]control.Attempt{}, windows: map[string]string{}}, workers: map[string]control.Client{}}
	plan := sd.plan(sd.repo("Alpha", "owner/alpha"), "Rollout", "## Outcome\n\nShip.\n")
	sd.call(sd.op, control.Request{Op: "approve", ID: plan.ID, Version: plan.Version})
	sd.state(sd.op, plan.ID, "planned")
	sd.task(plan, "Waiting", "## Outcome\n\nWorks.\n")
	return sd, plan
}

// tasks is the server's task list as the operator reads it, which fails
// unless the server answers.
func (f *upgradeFleet) tasks() []control.Item {
	f.t.Helper()
	res, err := f.stack.operator().Call(context.Background(), control.Request{Op: "list", State: "task"})
	if err != nil {
		f.t.Fatalf("the server does not answer: %v", err)
	}
	return res.Items
}
