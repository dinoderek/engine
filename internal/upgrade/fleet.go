package upgrade

import (
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// whyOf is why a command failed: its error, else what it said.
func whyOf(res harness.Result, err error) string {
	if err != nil {
		return err.Error()
	}
	return res.Why()
}

// pluginActions bring the caller's own plugins to the marketplace's latest,
// for every harness its host lists, through the adapters. A failed command
// stays open and the run goes on: setup then brings the other hosts to the
// version the caller has.
func (f *fleet) pluginActions() []action {
	var acts []action
	for _, a := range listed(f.d.Harnesses, f.caller) {
		cmds, err := a.Setup().PluginUpdate(f.caller, f.d.Home)
		if err != nil {
			why := a.Name() + "'s plugin update: " + err.Error()
			acts = append(acts, action{where: "here", show: why, do: func(out io.Writer) bool {
				f.openf(out, "engine setup", "%s", why)
				return true
			}})
			continue
		}
		for _, cmd := range cmds {
			acts = append(acts, action{where: "here", show: cmd.Line, do: func(out io.Writer) bool {
				f.runOn(f.caller, cmd, out)
				return true
			}})
		}
	}
	return acts
}

// listed are the adapters of the harnesses h lists, in the registry's order.
func listed(set harness.Adapters, h hosts.Host) []harness.Adapter {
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

// setupArgs are the new engine's arguments that set up h. As part of a held
// run, its setup leaves readiness to the coordinator and lifts the run's
// hold on h once it passes; unheld, it is the full setup, whose readiness
// sweep probes every repo afresh.
func (f *fleet) setupArgs(h hosts.Host, held bool) []string {
	args := []string{"setup", "--host", h.Name}
	if f.local(h) {
		args = []string{"setup"}
	}
	if !held {
		return args
	}
	return append(args, "--upgrade", f.run)
}

// setupLine is h's setup as a held run runs it.
func (f *fleet) setupLine(h hosts.Host) string {
	return "~/" + newBinary + " " + strings.Join(f.setupArgs(h, true), " ")
}

// manualSetup is h's setup as the operator reruns it: it lifts the hold of
// this run's commit once it passes.
func (f *fleet) manualSetup(h hosts.Host) string {
	if f.local(h) {
		return "~/" + newBinary + " setup"
	}
	return "~/" + newBinary + " setup --host " + h.Name
}

// setupAction sets up h with the new engine, as a subprocess: setup brings a
// host to the commit of the binary that runs it, and this process is still
// the old one. A setup that stays open does not stop the run, and leaves h
// held.
func (f *fleet) setupAction(h hosts.Host) action {
	return action{where: "here", show: f.setupLine(h), do: func(out io.Writer) bool {
		f.setupHost(h, out)
		return true
	}}
}

// setupHost runs h's setup, its report going to out, then reads what h has.
func (f *fleet) setupHost(h hosts.Host, out io.Writer) {
	r := f.results[h.Name]
	if r.unreachable != "" {
		fmt.Fprintf(out, "   skipped: %s could not be reached at the preflight\n", h.Name)
		return
	}
	r.ran = true
	if !f.held {
		fmt.Fprintf(out, "   no hold was written, so it runs as %s, probing every repo afresh\n", f.manualSetup(h))
	}
	finish := f.timing(h.Name).Begin("setup host", "")
	code, err := remote.SetupWithin(f.d.Context, 45*time.Minute, f.d.Exec)(nil, out, out, f.newBinary(), f.setupArgs(h, f.held)...)
	finish(session.ExitOutcome(code), err)
	err = session.TimedError("setup host", err)
	switch {
	case err != nil:
		r.open = "setup did not run: " + err.Error()
	case code != 0:
		r.open = "setup ended open; its report is above"
	default:
		r.released = true
	}
	after, err := f.engineOn(h)
	if err != nil {
		after = "unknown"
	}
	r.after, r.plugin = after, f.pluginOn(h)
}

// pluginOn is the version of engine's plugin the user has on h: the first of
// h's harnesses that keeps one, else none.
func (f *fleet) pluginOn(h hosts.Host) string {
	for _, a := range listed(f.d.Harnesses, h) {
		version, found, err := a.Setup().Plugin(f.shell(h).Timed(f.d.Context, f.timing(h.Name), "read plugin version"))
		switch {
		case err != nil:
			return "unknown"
		case found:
			return version
		}
	}
	return "none"
}
