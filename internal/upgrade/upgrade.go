// Package upgrade is `engine upgrade [--dry-run]`: it brings every host in
// hosts.toml, the caller included, to the commit at the head of main on
// GitHub. It is a fleet loop around `engine setup`, which does each host's
// work; what it adds is the target commit, the staging of the new engine on
// every host it reaches, the server's outage through the systemd unit
// hosts.toml records for the server's host, and a dispatch hold on every
// host until its setup passes.
//
// The run, in order: a preflight and the target, which change nothing; the
// staging, which builds and checks the target beside each host's engine
// while the server serves, and stops the run before the outage when the
// caller's or the server's host's fails; the upgrade's start, marked on the
// server; the outage: the server's stop, its backup with the engine the
// server ran, the staged engine's activation, the hold, written by that
// engine, and the server's start; then, with the server answering, the
// dashboard, the caller's engine and plugins, and setup on every host, the
// server's first, each of which lifts its host's hold; then the removal of
// the backups the rule does not keep; then the upgrade's end, marked on the
// server. The start runs on every exit once the stop has been tried. A host
// that cannot be reached, or whose setup stays open, does not stop the others
// and stays held.
//
// The readiness of each active repo is left to the coordinator, which
// probes a host again once its hold is lifted, past the old engine's results: the command's return proves
// no probe passed.
//
// It runs with tasks busy: the server's stop kills no session, a host still
// on the old protocol is read as unknown, never dead, and the coordinator
// takes a session that dies between the marks for an engine bug.
package upgrade

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
	"github.com/dinoderek/engine/internal/setup"
)

// Deps are the outside world. Tests replace each one.
type Deps struct {
	Home string
	// Exec runs ssh, this host's sh, and the new engine's setup.
	Exec remote.Exec
	// GH runs gh, to read the head of main and its go.mod.
	GH session.RunFunc
	// Harnesses are the adapters; the caller's plugin update runs those its
	// host lists.
	Harnesses harness.Adapters
	// Answers calls the server; an error is a server that does not answer.
	Answers func(context.Context) error
	// Mark records the upgrade's start (end false) or its end on the server,
	// with what it changes.
	Mark func(ctx context.Context, end bool, c Changes) error
	// Now stamps the backup's file name; Sleep paces the wait for the
	// server to answer after its start.
	Now   func() time.Time
	Sleep func(time.Duration)
	// Context ends the run early, as an interrupt does: no further step
	// runs, except the server's start.
	Context context.Context
}

// answerTries and answerPause bound the wait for the server to answer after
// its start: about half a minute.
const (
	answerTries = 30
	answerPause = time.Second
)

// newBinary is where `go install` puts the engine, relative to the home.
const newBinary = ".local/bin/engine"

// refuse is an upgrade that stopped before changing anything.
func refuse(format string, args ...any) error {
	return fmt.Errorf(format+"; nothing was changed", args...)
}

// Run upgrades the fleet, or with dryRun prints the steps it would take, and
// reports whether every item is closed. A preflight that refuses is an
// error, and nothing was changed.
func Run(dryRun bool, d Deps, out io.Writer) (bool, error) {
	if d.Context == nil {
		d.Context = context.Background()
	}
	begun := d.Now()
	preflight := (session.Timing{Out: out, Now: d.Now}).Begin("upgrade preflight", "")
	f, err := survey(d, out)
	preflight("ok", err)
	if err != nil {
		return false, err
	}
	f.begun = begun
	if err := f.resolveTarget(); err != nil {
		return false, err
	}
	f.actions = f.plan()
	if dryRun {
		f.printPlan(out)
		return true, nil
	}
	f.execute(out)
	if f.marked {
		f.mark(out, true)
	}
	return f.report(out), nil
}

// mark records the upgrade's start or end on the server. A mark the server
// does not take is a note, not an open item: without it, a session that
// dies during the upgrade counts as an ordinary death, and an unended
// upgrade ends by itself an hour after its start.
func (f *fleet) mark(out io.Writer, end bool) {
	what := "start"
	if end {
		what = "end"
	}
	ctx := f.d.Context
	if end {
		ctx = context.WithoutCancel(ctx)
	}
	err := f.serverCall(ctx, "record upgrade "+what, func(ctx context.Context) error { return f.d.Mark(ctx, end, f.changes) })
	if err != nil {
		f.note(out, "the server did not record the upgrade's %s: %v", what, err)
	}
}

// note prints what went wrong without leaving anything open.
func (f *fleet) note(out io.Writer, format string, args ...any) {
	fmt.Fprintf(out, "   note: "+format+"\n", args...)
}

// fleet is one upgrade: the hosts, what the preflight found, and what each
// step left.
type fleet struct {
	d      Deps
	out    io.Writer
	caller hosts.Host
	server hosts.Host
	// hosts are every host, in name order; results is each one's line in
	// the report.
	hosts   []hosts.Host
	results map[string]*hostResult
	// active is what is-active said about the server's unit.
	active string
	// commit and toolchain are the target: main's head and its go.mod's Go.
	commit, toolchain string
	// changes is what the run brings the server, read just before its stop.
	changes Changes
	// stamp names the backup: the run's start, in UTC.
	stamp                      string
	backupLimit, backupElapsed time.Duration
	actions                    []action
	// opens are the items outside any host's setup still open: a failed
	// stop, backup, install, plugin update or start.
	opens []openItem
	// stopped is set once the stop has been tried, started once the start
	// has run; backedUp once the backup is written, answered once the
	// started server answers; uiRestarted once the dashboard's unit
	// restarts; held once the dispatch hold is written.
	stopped, started, backedUp, answered, uiRestarted, held bool
	// marked is set once the upgrade's start was marked, just before the
	// stop: a run that ends at its staging marks nothing. swapTried is set
	// once the server host's activation was tried.
	marked, swapTried bool
	// run names this upgrade's dispatch hold: its stamp and target.
	run string
	// staged are the hosts whose checked staging awaits activation, and
	// activated those whose staging was renamed into place.
	staged, activated map[string]bool
	// begun is the run's start, and down and up when the server's stop
	// began and when the started server answered.
	begun, down, up time.Time
	// pruned is what became of the old backups, nil when the run stopped
	// before their removal.
	pruned *pruning
}

// hostResult is one host's line in the report.
type hostResult struct {
	before, after, plugin string
	// commit is before as its build records it, empty when unknown.
	commit string
	// unreachable is why the preflight could not reach the host.
	unreachable string
	// ran is set once its setup ran; open says why it is still open, and
	// released is set once its setup passed and so lifted its hold.
	ran, released bool
	open          string
}

// openItem is an item for the operator, closed by command.
type openItem struct{ detail, command string }

func (f *fleet) newBinary() string { return filepath.Join(f.d.Home, newBinary) }

// local reports whether h is the caller.
func (f *fleet) local(h hosts.Host) bool { return h.Name == f.caller.Name }

// shell is h's shell: this host's sh for the caller, else ssh.
func (f *fleet) shell(h hosts.Host) setup.Shell {
	return f.shellWith(h, f.d.Exec)
}

func (f *fleet) shellWith(h hosts.Host, exec remote.Exec) setup.Shell {
	if f.local(h) {
		return setup.NewShell(h.Name, "", exec)
	}
	return setup.NewShell(h.Name, h.Address, exec)
}

// where names h in the steps: "here" for the caller.
func (f *fleet) timing(host string) session.Timing {
	return session.Timing{Out: f.out, Now: f.d.Now, Host: host}
}

func (f *fleet) serverCall(ctx context.Context, operation string, call func(context.Context) error) error {
	finish := f.timing(f.server.Name).Begin(operation, "")
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	err := call(ctx)
	finish("ok", err)
	return session.TimedError(operation, err)
}

func (f *fleet) where(h hosts.Host) string {
	if f.local(h) {
		return "here"
	}
	return "on " + h.Name
}

func (f *fleet) interrupted() bool { return f.d.Context.Err() != nil }
