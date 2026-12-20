// Package setup is `engine setup [--host <name>]`: it brings a host to the
// caller's engine commit, plugin and config. Its own steps check the host's
// tools, engine, config and suspend; each harness the host lists adds its
// steps after them, through its adapter; gh's sign-in, the preflight
// check, a path suggestion and the readiness probe come next, and a local
// setup on a Mac ends with the watcher's launchd agent. The report numbers
// the steps in order. It is safe to rerun. It changes only engine's own
// files (~/.config/engine, ~/.local/bin, ~/.local/share/engine, and the
// watcher's plist in ~/Library/LaunchAgents) and what the adapters change
// (Codex's plugin in the operator's Codex home, through Codex's own CLI),
// and for anything else it
// prints the exact command for the operator to run. With no host it
// checks this one; an adapter's steps may still act on it.
package setup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
	"github.com/dinoderek/engine/internal/version"
)

// Deps are the outside world: the caller's build, the commands it runs, the
// harness adapters and the preflight check. Tests replace each one.
type Deps struct {
	Home    string
	Context context.Context
	Now     func() time.Time
	Getenv  func(string) string
	// Exec runs ssh, and sh for this host's own checks.
	Exec remote.Exec
	// GH runs gh, to confirm the caller's commit is on GitHub.
	GH session.RunFunc
	// Info is the caller's own build.
	Info version.Info
	// Harnesses are the adapters; a host gets the steps of those it lists.
	Harnesses harness.Adapters
	// Check runs `engine start --check` for the named harness on the host
	// being set up, prints its report, and reports whether an unattended
	// session there would run.
	Check func(harness string, out io.Writer) (bool, error)
	// OS is this host's GOOS, which decides whether a local setup installs
	// the watcher; empty is the running engine's.
	OS string
	// Ready runs the readiness probe of the repo (owner/name) afresh on the
	// host being set up, prints its report, and reports whether it passed.
	Ready func(repo string, out io.Writer) (bool, error)
	// Upgrade is the upgrade run this setup is part of (engine setup
	// --upgrade <run>): the readiness sweep is left to the coordinator, and
	// the run's hold on the host is lifted once its required steps pass.
	Upgrade string
	// Release lifts host's upgrade hold, the run's when run is set, else
	// the hold of the engine at commit, and reports whether one was lifted
	// (hold.go). Nil when no control server answers.
	Release func(host, run, commit string) (bool, error)
}

// runner is one setup run against one target.
type runner struct {
	d      Deps
	caller string
	t      target
	want   wanted
	// host is the target's entry in hosts.toml, and cfg all of it.
	host hosts.Host
	cfg  *hosts.Config
	// defaultHarness is the harness a request that names none runs.
	defaultHarness string
	// adapters are the adapters of the harnesses the host lists, in the
	// registry's order.
	adapters []harness.Adapter
	// names are the run's step names, in report order.
	names []string
	// missing are the tools the tools step did not find, which later steps
	// need.
	missing map[string]bool
	// opened counts the steps so far that ended open, and readinessOpen
	// those of the readiness sweep, which the upgrade hold does not wait on.
	opened, readinessOpen int
}

// refuse is a setup that stopped before changing anything.
func refuse(format string, args ...any) error {
	return fmt.Errorf(format+"; nothing was changed", args...)
}

// Run sets up host, which is this one when empty or its own name, and reports
// whether every item is closed. A host that cannot be set up, or reached, is
// an error. The steps print as they finish, then the commands still to run.
func Run(host string, d Deps, out io.Writer) (bool, error) {
	cfg, local, err := hosts.Open(hosts.ConfigDir(d.Home))
	if err != nil {
		return false, refuse("%v", err)
	}
	if err = harness.CheckAPIKeys(cfg, d.Harnesses); err != nil {
		return false, refuse("%v", err)
	}
	t, h := target{name: local.Name, exec: d.Exec}, local
	if host != "" && host != local.Name {
		other, found := cfg.Hosts[host]
		if !found {
			return false, refuse("host %q is not in hosts.toml; its machines are %s", host, strings.Join(cfg.HostNames(), ", "))
		}
		t, h = target{name: other.Name, address: other.Address, exec: d.Exec}, other
	}
	t.ctx, t.timing = d.Context, session.Timing{Out: out, Now: d.Now, Host: h.Name}
	r := &runner{d: d, caller: local.Name, t: t, host: h, cfg: cfg, defaultHarness: cfg.DefaultHarness, missing: map[string]bool{}}
	r.adapters = hostAdapters(d.Harnesses, h)
	if r.defaultHarness == "" {
		if a, ok := lookup(d.Harnesses, ""); ok {
			r.defaultHarness = a.Name()
		}
	}
	finish := t.timing.Begin("setup preflight", "")
	if t.remote() {
		if r.want, err = r.resolveWanted(); err != nil {
			finish("", err)
			return false, err
		}
	} else if r.want.plugin, err = r.callerPlugin(); err != nil {
		finish("", err)
		// A local check brings a harness's own copies (engine's Codex home)
		// to the user's plugin; with none installed, the plugin step says so.
		return false, err
	}
	finish("ok", nil)
	steps := r.steps(out)
	fmt.Fprintf(out, "engine setup: %s\n", r.t.label())
	return r.runSteps(steps, out)
}

func (r *runner) runSteps(steps []harness.Step, out io.Writer) (bool, error) {
	var opens []string
	for i, s := range steps {
		finish := r.t.timing.Begin(s.Name, "")
		res, err := s.Run()
		finish(strings.ToLower(string(res.State)), err)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				opens = append(opens, fmt.Sprintf("%d. %s: %s", i+1, s.Name, r.rerun()))
				report(out, r.t, opens)
			}
			return false, session.TimedError(s.Name, err)
		}
		line := fmt.Sprintf("%d. %s: %s", i+1, s.Name, res.State)
		if res.Detail != "" {
			line += " (" + res.Detail + ")"
		}
		fmt.Fprintln(out, line)
		if res.State == harness.StepOpen {
			r.opened++
			opens = append(opens, fmt.Sprintf("%d. %s: %s", i+1, s.Name, res.Command))
		}
	}
	return report(out, r.t, opens), nil
}

// lookup is the adapter called name in set, which may be nil.
func lookup(set harness.Adapters, name string) (harness.Adapter, bool) {
	if set == nil {
		return nil, false
	}
	return set.Get(name)
}

// hostAdapters are the adapters of the harnesses h lists, in set's order.
func hostAdapters(set harness.Adapters, h hosts.Host) []harness.Adapter {
	if set == nil {
		return nil
	}
	var out []harness.Adapter
	for _, name := range set.Names() {
		if a, ok := set.Get(name); ok && h.Runs(name) {
			out = append(out, a)
		}
	}
	return out
}

// report prints the commands still to run, and whether there are none.
func report(out io.Writer, t target, opens []string) bool {
	if len(opens) == 0 {
		fmt.Fprintf(out, "%s is set up\n", t.name)
		return true
	}
	fmt.Fprintf(out, "%d open item(s); run each command, then rerun engine setup%s:\n", len(opens), t.flag())
	for _, o := range opens {
		fmt.Fprintln(out, "  "+o)
	}
	return false
}

// steps lists the steps for the target, and records their names and which
// harnesses act on this host. A host that is this one has no engine to
// install or config to copy: it only checks. Each harness the host lists
// adds its steps, in the registry's order. gh's sign-in comes next, then
// the check, the path suggestion and the readiness probe; a local setup
// ends with the watcher. The server's host adds a check of its unit after
// the suspend check. The last step lifts an upgrade's hold on the host.
func (r *runner) steps(out io.Writer) []harness.Step {
	steps := []harness.Step{{Name: "tools", Run: r.tools}, {Name: "engine", Run: r.enginePath}, {Name: "no suspend", Run: r.noSuspend}}
	if r.t.remote() {
		steps = []harness.Step{{Name: "tools", Run: r.tools}, {Name: "engine", Run: r.installEngine},
			{Name: "config", Run: r.copyConfig}, {Name: "no suspend", Run: r.noSuspend}}
	}
	if r.runsServer() {
		steps = append(steps, harness.Step{Name: "server unit", Run: r.serverUnit})
	}
	for _, a := range r.adapters {
		own := a.Setup().Steps(stepTarget{r})
		if !r.t.remote() && slices.ContainsFunc(own, func(s harness.Step) bool { return s.Acts }) {
			r.t.acts = append(r.t.acts, a.Name())
		}
		steps = append(steps, own...)
	}
	steps = append(steps, harness.Step{Name: "gh auth", Run: r.ghAuth},
		harness.Step{Name: "preflight", Run: func() (harness.Outcome, error) { return r.preflight(out) }},
		harness.Step{Name: "path", Run: r.path},
		harness.Step{Name: "readiness", Run: func() (harness.Outcome, error) { return r.readiness(out) }})
	if !r.t.remote() {
		if _, watches, _ := r.watched(); watches {
			r.t.acts = append(r.t.acts, "watcher")
		}
		steps = append(steps, harness.Step{Name: "watcher", Run: r.watcher, Acts: true})
	}
	steps = append(steps, harness.Step{Name: "upgrade hold", Run: r.upgradeHold})
	r.names = make([]string, len(steps))
	for i, s := range steps {
		r.names[i] = s.Name
	}
	return steps
}
