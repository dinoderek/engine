package upgrade

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/harnesstest"
	"github.com/dinoderek/engine/internal/hosts"
)

const (
	mainSHA  = "2a08a0c1f2a2b3c4d5e6f708192a3b4c5d6e7f80"
	oldSHA   = "d8c1744aa2b3c4d5e6f708192a3b4c5d6e7f8091"
	targetGo = "go1.27.3"
	unit     = "engine-server.service"
)

// fleetTOML is three hosts: mac, the caller; box, the server's host, with
// its unit; lab, one more.
const fleetTOML = `default_harness = "claude"
gb_per_session = 8
reserve_gb = 8

[harness.claude]
max_sessions = 8
launch = "{bin} --model {model} --effort {effort} -n {name} --remote-control {name}"
tiers.deep     = { model = "opus-x",   effort = "high" }
tiers.standard = { model = "sonnet-x", effort = "high" }
tiers.light    = { model = "haiku-x",  effort = "medium" }

[host.mac]
address = "me@mac"
harnesses = ["claude"]
ram_gb = 24
bin = { claude = "~/bin/claude" }

[host.box]
address = "dev@box"
harnesses = ["claude"]
ram_gb = 24
bin = { claude = "~/bin/claude" }

[host.box.services]
manager = "systemd"
server = "engine-server.service"

[host.lab]
address = "dev@lab"
harnesses = ["claude"]
ram_gb = 24
bin = { claude = "~/bin/claude" }
`

// node is one host of the fake fleet.
type node struct {
	name string
	rev  string // the engine on its PATH: a full commit, or "" for none
	down bool   // ssh cannot connect
	// The exit codes of what changes it: the server's stop, backup and
	// start, the staging's install, its activation, the hold and its setup.
	stop, backup, start, install, activate, hold, setup int
	// activateLands is an activation that renames, then exits activate.
	activateLands bool
	// ui is the exit code of the dashboard's restart, mark the maintenance
	// mark's.
	ui, mark int
	// installs is what the staging's go install builds; "" is the commit
	// asked for, "broken" an engine that does not run. stagedGo is the Go
	// it reports; "" is the target's. staged is what the staging holds now.
	installs, stagedGo, staged string
}

// fleet is the fake world: three hosts, the server, gh, and a log of every
// command that changes something, in order.
type fakeFleet struct {
	t     *testing.T
	home  string
	nodes map[string]*node // by name
	// active is is-active's answer; up is whether the server answers.
	active string
	up     bool
	// downTries is how many calls fail after a start before it answers.
	downTries int
	// marks are the upgrade's marks the server took, each with how many
	// changes came before it; markFail fails them.
	marks []string
	// told is what each mark said the upgrade changes, and compare gh's
	// answer to what is between two commits, or its failure when empty.
	told     []Changes
	compare  string
	markFail bool
	// held are the maintenance mark's sets and clears, each with how many
	// changes came before it.
	held []string
	// plugin fails, by command.
	pluginFail map[string]bool
	heads      int // reads of main's head
	log        []string
	programs   []string // every program Exec ran
	sleeps     int
	// afterStop runs once the server's stop succeeds, afterActivate once
	// the server host's activation does, and duringHold while the hold runs.
	afterStop, afterActivate, duringHold func()
	// holds are the hold commands the server's host ran, and setups the
	// new engine's arguments for each setup.
	holds  []string
	setups [][]string
	// backupBy is the engine on the server's host when its backup ran, and
	// downSteps the plugin updates and setups that ran with the server down.
	backupBy string
	disk     string
	// files are what the server's backups folder holds; listFail and
	// pruneFail fail its listing and the removal of a stamp. pruned are the
	// removal's commands.
	files     []string
	listFail  bool
	pruneFail map[string]string
	pruned    []string
	downSteps []string
	// now is the run's clock, which each change moves on by tick.
	now     time.Time
	tick    time.Duration
	ctx     context.Context
	adapter *harnesstest.Fake
	out     bytes.Buffer
}

func newFleet(t *testing.T) *fakeFleet {
	t.Helper()
	home := t.TempDir()
	write := func(name, content string) {
		path := filepath.Join(home, ".config", "engine", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("hosts.toml", fleetTOML)
	write("host", "mac\n")
	write("config.toml", "[server]\nhost = \"box\"\n")
	f := &fakeFleet{t: t, home: home, active: "active", up: true, pluginFail: map[string]bool{}, ctx: context.Background(), now: time.Date(2026, 11, 10, 19, 0, 0, 0, time.UTC),
		disk:  "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/sda 9000000 4000000 5000000 45% /\n2097152 control.db\n1024 control.db-wal\n524288 archive\n",
		nodes: map[string]*node{"mac": {name: "mac", rev: oldSHA}, "box": {name: "box", rev: oldSHA}, "lab": {name: "lab", rev: oldSHA}}}
	f.adapter = &harnesstest.Fake{Called: "claude", PluginVersion: "0.9.0",
		PluginUpdate: []string{"plug refresh", "plug update"}}
	return f
}

// withUI records engine-ui.service as box's dashboard unit.
func (f *fakeFleet) withUI() *fakeFleet {
	path := filepath.Join(f.home, ".config", "engine", "hosts.toml")
	toml := strings.Replace(fleetTOML, `server = "engine-server.service"`, "server = \"engine-server.service\"\nui = \"engine-ui.service\"", 1)
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		f.t.Fatal(err)
	}
	return f
}

func (f *fakeFleet) record(format string, args ...any) {
	f.log = append(f.log, fmt.Sprintf(format, args...))
	f.now = f.now.Add(f.tick)
}

func (f *fakeFleet) deps() Deps {
	return Deps{
		Home: f.home, Exec: f.exec, GH: f.gh, Harnesses: harness.NewAdapters(f.adapter),
		Answers: func(context.Context) error { return f.answers() }, Mark: func(_ context.Context, end bool, c Changes) error { return f.mark(end, c) }, Now: func() time.Time { return f.now },
		Sleep: func(time.Duration) { f.sleeps++ }, Context: f.ctx,
	}
}

func (f *fakeFleet) run(dryRun bool) (bool, error) {
	f.out.Reset()
	return Run(dryRun, f.deps(), &f.out)
}

func (f *fakeFleet) answers() error {
	if !f.up {
		return errors.New("connection refused")
	}
	if f.downTries > 0 {
		f.downTries--
		return errors.New("connection refused")
	}
	return nil
}

func (f *fakeFleet) mark(end bool, c Changes) error {
	if f.markFail {
		return errors.New("unknown operation")
	}
	if err := f.answers(); err != nil {
		return err
	}
	what := "start"
	if end {
		what = "end"
	}
	f.marks = append(f.marks, fmt.Sprintf("%s after %d", what, len(f.log)))
	f.told = append(f.told, c)
	return nil
}

func (f *fakeFleet) gh(_ string, _ []string, _ string, args ...string) (string, error) {
	joined := strings.Join(args, " ")
	switch {
	case strings.Contains(joined, "contents/go.mod?ref="+mainSHA):
		return "module github.com/dinoderek/engine\n\ngo 1.27.0\n\ntoolchain " + targetGo + "\n", nil
	case joined == "api repos/dinoderek/engine/commits/main --jq .sha":
		f.heads++
		return mainSHA + "\n", nil
	case strings.HasPrefix(joined, "api repos/dinoderek/engine/compare/"+oldSHA[:12]+"..."+mainSHA+" --jq ") && f.compare != "":
		return f.compare, nil
	}
	return "", fmt.Errorf("unexpected gh %s", joined)
}

func (f *fakeFleet) byAddress(address string) *node {
	for _, n := range f.nodes {
		if "dev@"+n.name == address || "me@"+n.name == address {
			return n
		}
	}
	f.t.Fatalf("no host at %s", address)
	return nil
}

func (f *fakeFleet) exec(_ io.Reader, out, errOut io.Writer, name string, args ...string) (int, error) {
	f.programs = append(f.programs, name)
	switch name {
	case "sh":
		return f.answer(f.nodes["mac"], args[len(args)-1], out), nil
	case "ssh":
		n := f.byAddress(args[len(args)-2])
		if n.down {
			fmt.Fprintf(errOut, "ssh: connect to host %s port 22: No route to host", n.name)
			return 255, nil
		}
		return f.answer(n, args[len(args)-1], out), nil
	case filepath.Join(f.home, ".local", "bin", "engine"):
		f.setups = append(f.setups, args)
		target := f.nodes["mac"]
		if i := slices.Index(args, "--host"); i >= 0 {
			target = f.nodes[args[i+1]]
		}
		f.record("setup %s", target.name)
		if !f.up {
			f.downSteps = append(f.downSteps, "setup "+target.name)
		}
		fmt.Fprintf(out, "engine setup: %s\n", target.name)
		if target.setup == 0 {
			target.rev = mainSHA
		}
		return target.setup, nil
	}
	return -1, fmt.Errorf("unexpected program %s", name)
}

func versionLine(rev string) string { return versionWith(rev, "go1.27.2") }

func versionWith(rev, goVersion string) string {
	return fmt.Sprintf("engine v0.0.0-20261110131219-%s (%s, %s)\n", rev[:12], rev[:12], goVersion)
}

// answer is n's reply to one command line.
func (f *fakeFleet) answer(n *node, cmd string, out io.Writer) int {
	switch cmd {
	case `flock -w 45 "$HOME/.local/share/engine/server/control.db.lock" true`:
		return 0
	case listBackups:
		if f.listFail {
			return 1
		}
		for _, name := range f.files {
			fmt.Fprintln(out, "backups/"+name)
		}
		return 0
	case backupSpace:
		fmt.Fprint(out, f.disk)
		return 0
	case "engine version":
		if n.rev == "" {
			return 127
		}
		fmt.Fprint(out, versionLine(n.rev))
		return 0
	case `"$HOME/.local/bin/.engine-stage/engine" version`:
		switch n.staged {
		case "":
			return 127
		case "broken":
			return 126
		}
		fmt.Fprint(out, versionWith(n.staged, cmp.Or(n.stagedGo, targetGo)))
		return 0
	case "systemctl --user is-active " + unit:
		fmt.Fprintln(out, f.active)
		if f.active != "active" {
			return 3
		}
		return 0
	}
	if strings.HasPrefix(cmd, "set -e\ncd \""+backupDir+"\"") {
		fmt.Fprintln(out, "1234 backup.db\n56 backup.db.archive")
		return 0
	}
	if strings.Contains(cmd, hosts.MaintenanceMark) {
		return f.maintain(n, cmd)
	}
	if _, list, ok := strings.Cut(cmd, "\nfor b in "); ok && strings.HasPrefix(cmd, "set -e\ncd \""+serverDir+"\"") {
		list, _, _ = strings.Cut(list, ";")
		return f.prune(strings.Fields(list), out)
	}
	return f.change(n, cmd)
}

// backUp is the server's host writing a backup, which adds its file.
func (f *fakeFleet) backUp(n *node, cmd string) {
	f.backupBy = n.rev
	if _, name, ok := strings.Cut(cmd, backupDir+"/"); ok && n.backup == 0 {
		name, _, _ = strings.Cut(name, `"`)
		f.files = append(f.files, name)
	}
}

// prune is the server's host removing the backups stamps, each of 100 KiB,
// half of it shared with the archive.
func (f *fakeFleet) prune(stamps []string, out io.Writer) int {
	f.record("box: prune")
	f.pruned = append(f.pruned, stamps...)
	fmt.Fprintf(out, "500\tarchive\n%d\tbackups\n", 50*len(f.files))
	for _, stamp := range stamps {
		if why := f.pruneFail[stamp]; why != "" {
			fmt.Fprintf(out, "failed %s %s\n", stamp, why)
			continue
		}
		f.files = slices.DeleteFunc(f.files, func(name string) bool { return name == stamp+".db" })
		fmt.Fprintf(out, "removed %s\n", stamp)
	}
	fmt.Fprintf(out, "500\tarchive\n%d\tbackups\n", 50*len(f.files))
	return 0
}

// maintain is n's reply to setting or clearing the maintenance mark, noted
// in held with how many changes came before it.
func (f *fakeFleet) maintain(n *node, cmd string) int {
	what := "clear"
	if cmd == hosts.MarkMaintenanceLine() {
		what = "set"
	} else if cmd != hosts.ClearMaintenanceLine() {
		f.t.Errorf("%s: unexpected maintenance command %q", n.name, cmd)
	}
	f.held = append(f.held, fmt.Sprintf("%s: %s after %d", n.name, what, len(f.log)))
	if what == "set" {
		return n.mark
	}
	return 0
}

// change is n's reply to a command that changes it, logged.
func (f *fakeFleet) change(n *node, cmd string) int {
	f.record("%s: %s", n.name, cmd)
	switch {
	case cmd == "systemctl --user stop "+unit:
		if n.stop == 0 {
			f.up = false
			if f.afterStop != nil {
				f.afterStop()
			}
		}
		return n.stop
	case cmd == "systemctl --user start "+unit:
		if n.start == 0 {
			f.up = true
		}
		return n.start
	case cmd == "systemctl --user restart engine-ui.service":
		return n.ui
	case strings.Contains(cmd, "serve --backup"):
		f.backUp(n, cmd)
		return n.backup
	case strings.HasPrefix(cmd, `rm -rf "$HOME/.local/bin/.engine-stage" && GOBIN="$HOME/.local/bin/.engine-stage" `):
		n.staged = ""
		if n.install == 0 {
			n.staged = cmp.Or(n.installs, mainSHA)
		}
		return n.install
	case cmd == `mv -f "$HOME/.local/bin/.engine-stage/engine" "$HOME/.local/bin/engine" && { rm -rf "$HOME/.local/bin/.engine-stage" || :; }`:
		if n.activate != 0 && !n.activateLands || n.staged == "" {
			return cmp.Or(n.activate, 1)
		}
		n.rev, n.staged = n.staged, ""
		if n.activateLands {
			return n.activate
		}
		if n.name == "box" && f.afterActivate != nil {
			f.afterActivate()
		}
		return 0
	case strings.HasPrefix(cmd, `"$HOME/.local/bin/engine" serve --upgrade-hold `):
		f.holds = append(f.holds, cmd)
		if f.duringHold != nil {
			f.duringHold()
		}
		if f.up {
			f.t.Errorf("the hold ran while the server was up")
		}
		return n.hold
	case f.pluginFail[cmd]:
		return 1
	case strings.HasPrefix(cmd, "plug "):
		if !f.up {
			f.downSteps = append(f.downSteps, cmd)
		}
		return 0
	}
	f.t.Errorf("%s: unexpected command %q", n.name, cmd)
	return 1
}

// changes are the log's lines, each cut to its host and the command's first
// two words, for comparing orders.
func (f *fakeFleet) changes() []string {
	out := make([]string, len(f.log))
	for i, l := range f.log {
		host, cmd, found := strings.Cut(l, ": ")
		if !found {
			out[i] = l
			continue
		}
		words := strings.Fields(cmd)
		switch {
		case strings.HasPrefix(cmd, "systemctl"):
			cmd = words[2]
		case strings.Contains(cmd, "serve --backup"):
			cmd = "backup"
		case strings.HasPrefix(cmd, "rm -rf"):
			cmd = "stage"
		case strings.HasPrefix(cmd, "mv -f"):
			cmd = "activate"
		case strings.Contains(cmd, "serve --upgrade-hold"):
			cmd = "hold"
		}
		out[i] = host + ": " + cmd
	}
	return out
}
