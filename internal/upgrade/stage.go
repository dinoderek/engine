package upgrade

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/setup"
	"github.com/dinoderek/engine/internal/version"
)

// stageDir is where each host builds the target, under its home: beside
// the engine it replaces, so on the same filesystem and activated by one
// rename, and off the PATH, which lists no subdirectory. Each staging first
// removes what an earlier run left there, and each activation removes the
// directory, so a retry after any failure stages afresh.
const stageDir = ".local/bin/.engine-stage"

// stageCommand removes any earlier staging, then builds the target there.
func (f *fleet) stageCommand() string {
	return fmt.Sprintf(`rm -rf "$HOME/%s" && %s`, stageDir, setup.InstallInto(stageDir, f.toolchain, f.commit))
}

// activateCommand renames the staged engine over ~/.local/bin/engine, which
// a running process survives (install's note). The rename alone decides it:
// the staging's removal is best effort, and the next staging removes it too.
func activateCommand() string {
	return fmt.Sprintf(`mv -f "$HOME/%[1]s/engine" "$HOME/%[2]s" && { rm -rf "$HOME/%[1]s" || :; }`, stageDir, newBinary)
}

// holdCommand writes the run's hold on every host into the stopped server's
// store, with the engine just activated: the restarted server's first pass
// then places nothing on a host this run has not set up.
func (f *fleet) holdCommand() string {
	names := make([]string, len(f.hosts))
	for i, h := range f.hosts {
		names[i] = h.Name
	}
	return fmt.Sprintf(`"$HOME/%s" serve --upgrade-hold %s --commit %s --hosts %s`, newBinary, hosts.ShellWord(f.run), f.commit, hosts.ShellWord(strings.Join(names, ",")))
}

// stageActions build and check the target on the caller, the server's host
// and every other host the preflight reached, while the server serves. The
// caller's or the server's host's failure stops the run before the stop;
// another host's leaves its setup to install the engine.
func (f *fleet) stageActions() []action {
	acts := []action{f.stageAction(f.caller, true)}
	if !f.local(f.server) {
		acts = append(acts, f.stageAction(f.server, true))
	}
	for _, h := range f.rest() {
		if !f.local(h) {
			acts = append(acts, f.stageAction(h, false))
		}
	}
	return acts
}

func (f *fleet) stageAction(h hosts.Host, required bool) action {
	return action{where: f.where(h), show: f.stageCommand() + ", then check the staged engine", do: func(out io.Writer) bool {
		if f.results[h.Name].unreachable != "" {
			fmt.Fprintf(out, "   skipped: %s could not be reached at the preflight\n", h.Name)
			return true
		}
		ok := f.stage(h, out)
		return ok || !required
	}}
}

// stage builds the target into h's staging and checks that the staged
// engine is the target's commit, built with its toolchain.
func (f *fleet) stage(h hosts.Host, out io.Writer) bool {
	if !f.runOn(h, harness.SetupCommand{Line: f.stageCommand(), Operation: "stage engine", Limit: setup.BuildLimit}, out) {
		return false
	}
	check := `"$HOME/` + stageDir + `/engine" version`
	res, err := f.shell(h).Timed(f.d.Context, f.timing(h.Name), "verify staged engine").Sh(check, "")
	if err != nil || res.Code != 0 {
		f.openf(out, f.shell(h).OnHost(check, false), "the staged engine %s does not run: %s", f.where(h), whyOf(res, err))
		return false
	}
	info := version.Parse(res.Out)
	got := info.Commit()
	if len(got) < shortRev || !strings.HasPrefix(f.commit, got) || info.Go != f.toolchain || info.Dirty() {
		f.openf(out, "engine upgrade", "the engine staged %s is %s %s, not %s %s", f.where(h), harness.OrNone(short(got)), harness.OrNone(info.Go), short(f.commit), f.toolchain)
		return false
	}
	f.staged[h.Name] = true
	return true
}

// activate renames h's staged engine into place. Only a staging this run
// checked is activated.
func (f *fleet) activate(h hosts.Host, out io.Writer) bool {
	if !f.staged[h.Name] {
		f.openf(out, "engine upgrade", "%s has no checked staging to activate", h.Name)
		return false
	}
	f.swapTried = f.swapTried || h.Name == f.server.Name
	if !f.runOn(h, serviceCommand("activate staged engine", activateCommand()), out) {
		return false
	}
	f.staged[h.Name], f.activated[h.Name] = false, true
	return true
}

// activateAction activates h's staging as a step of its own: the server's
// host's in the outage, the caller's once the server answers. Either one
// failing stops every later step but the start.
func (f *fleet) activateAction(h hosts.Host) action {
	return action{where: f.where(h), show: activateCommand(), do: func(out io.Writer) bool { return f.activate(h, out) }}
}

// hold writes the hold, past an interrupt: once the swap was tried, the
// start brings up whatever engine is in place. After a failed activation it
// first reads the server host's engine, and skips the hold only when it reads
// another commit.
// A hold that fails is open, and the run goes on: its hosts are upgraded all
// the same, but placement does not wait for them.
func (f *fleet) hold(out io.Writer) bool {
	ctx := context.WithoutCancel(f.d.Context)
	if !f.activated[f.server.Name] {
		// An engine that cannot be read may be the target: the hold is tried,
		// and an older engine refuses its flag, writing nothing.
		if rev, _, err := f.engineAt(ctx, f.server); err == nil && rev != "none" && rev != short(f.commit) {
			fmt.Fprintf(out, "   skipped: %s runs engine %s, not the target, and holds nothing\n", f.server.Name, rev)
			return true
		}
	}
	f.held = f.runOnWithin(ctx, f.server, serviceCommand("hold dispatch", f.holdCommand()), out)
	return true
}

// stagedActivation activates another host's staging just before its setup.
// A host with none, or whose activation fails, is left to its setup, which
// installs the engine itself.
func (f *fleet) stagedActivation(h hosts.Host) action {
	return action{where: f.where(h), show: activateCommand() + ", if it was staged", do: func(out io.Writer) bool {
		if !f.staged[h.Name] {
			fmt.Fprintf(out, "   skipped: nothing is staged on %s; its setup installs the engine\n", h.Name)
			return true
		}
		f.activate(h, out)
		return true
	}}
}
