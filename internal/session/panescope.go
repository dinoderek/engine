package session

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// A session window's command, one with a run ID or a scope ID, on a Linux host
// with systemd runs in a transient scope
// of its own under the user's manager, with OOMPolicy=continue: when the
// kernel's OOM killer kills one of its processes, such as a runaway gate,
// systemd leaves the rest of the scope, the harness included, running, where
// the manager's default policy would stop the whole scope. The harness keeps
// the OOM score it inherits, and every bash it starts raises its own above it
// (ShellHookFile), so the killer picks a gate before the harness that started
// it. A pane outside the user's manager, or a manager that cannot be reached,
// runs the command unscoped. Other windows, such as the control server's or a
// probe's, run as they are: their environment must not reach the processes
// they start, such as a tmux server.

// ShellHookFile is the file, in engine's data directory, that every bash a
// session starts reads through BASH_ENV. It runs before the shell's command.
const ShellHookFile = "session-shell.bash"

// childOOMRaise is how far a session's shells raise their OOM score above the
// harness's, within the kernel's maximum of 1000.
const childOOMRaise = 300

// PaneScopeProperty keeps the scope, and the harness in it, running after the
// kernel kills one of its processes for memory.
const PaneScopeProperty = "OOMPolicy=continue"

// shellHook raises the shell's OOM score to ENGINE_CHILD_OOM_SCORE_ADJ, never
// lowering it, unless the shell is the pane's own process, such as a bash
// wrapper the harness's launch execs through (ENGINE_PANE_PID). It then reads
// the BASH_ENV the session's environment had, once, and only when it exists,
// as bash itself would. It must neither print, even
// under -x, nor fail, nor stop a shell started with -e or -u.
const shellHook = `# Written by engine: a shell a session's harness starts runs at a higher OOM
# score than the harness, so the kernel's OOM killer picks it first.
{ [ -z "${engine_hook_reading-}" ] || return 0; engine_hook_flags=$-; set +x; } 2>/dev/null
if [ -n "${ENGINE_CHILD_OOM_SCORE_ADJ-}" ] && [ "$$" != "${ENGINE_PANE_PID-}" ] && read -r engine_oom_adj 2>/dev/null </proc/self/oom_score_adj &&
	[ "$engine_oom_adj" -lt "$ENGINE_CHILD_OOM_SCORE_ADJ" ] 2>/dev/null; then
	{ echo "$ENGINE_CHILD_OOM_SCORE_ADJ" 2>/dev/null >/proc/self/oom_score_adj; } 2>/dev/null || :
fi
unset engine_oom_adj
if [ -n "${ENGINE_BASH_ENV-}" ] && [ -r "$ENGINE_BASH_ENV" ]; then
	engine_hook_reading=1
	case $engine_hook_flags in *x*) set -x ;; esac
	. "$ENGINE_BASH_ENV"
	{ set +x; } 2>/dev/null
	unset engine_hook_reading
fi
case $engine_hook_flags in
*x*) unset engine_hook_flags; set -x ;;
*) unset engine_hook_flags ;;
esac
`

// PaneUnit is the scope unit a run's window command runs in, by its run ID:
// none when the ID cannot name a unit.
func PaneUnit(runID string) string {
	if !nameRe.MatchString(runID) {
		return ""
	}
	return "engine-" + runID + ".scope"
}

// systemdHost reports a Linux host booted with systemd (sd_booted).
func systemdHost(goos string, stat func(string) (os.FileInfo, error)) bool {
	if goos != "linux" {
		return false
	}
	info, err := stat(systemdDir)
	return err == nil && info.IsDir()
}

// writeShellHook writes ShellHookFile into engine's data directory under
// t.Home and returns its path, or "" when t has no Home.
func (t *Tmux) writeShellHook() (string, error) {
	if t.Home == "" {
		return "", nil
	}
	dir := filepath.Join(t.Home, TmuxLockDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, ShellHookFile)
	if err := WriteFile(path, []byte(shellHook), 0o644); err != nil {
		return "", fmt.Errorf("write the session shell hook: %w", err)
	}
	return path, nil
}

// scopesPane reports whether w's command runs in its scope: a session
// window, which carries its run's ID or a ScopeID, on a host with
// t.PaneScope.
func (t *Tmux) scopesPane(w Window) bool { return t.PaneScope && w.scopeID() != "" }

func (w Window) scopeID() string { return cmp.Or(w.RunID, w.ScopeID) }

// paneCommand is w's command as the window runs it: unchanged unless
// t.scopesPane(w), else paneScript under /bin/sh, whatever the tmux server's
// default shell is.
func (t *Tmux) paneCommand(w Window, hook string) string {
	if !t.scopesPane(w) {
		return w.Command
	}
	return "exec /bin/sh -c " + shellQuote(t.paneScript(w, hook))
}

// paneRunner runs the window's command from ENGINE_PANE_COMMAND.
const paneRunner = `c=$ENGINE_PANE_COMMAND; unset ENGINE_PANE_COMMAND; eval "$c"`

// paneScript runs w's command in its scope, with its shells' OOM score raised
// when hook names the shell hook.
func (t *Tmux) paneScript(w Window, hook string) string {
	steps := oomSteps(hook)
	// systemd-run from systemd 254 expands $VAR in the command it runs, as a
	// unit's ExecStart does: the command must reach the shell as written.
	steps = append(steps, "engine_expand=; systemd-run --help 2>/dev/null | grep -q -e --expand-environment && engine_expand=--expand-environment=no")
	// Only a pane already under the user's manager moves into a scope of its
	// own: one in a login's session scope would otherwise die with the
	// manager when the last login ends on a host without linger.
	probe := `grep -qs '/user@[0-9]*\.service/' /proc/self/cgroup && ` +
		"systemd-run --user --scope --quiet --collect $engine_expand -p " + PaneScopeProperty + " true >/dev/null 2>&1"
	run := []string{"systemd-run", "--user", "--scope", "--quiet", "$engine_expand"}
	if unit := PaneUnit(w.scopeID()); unit != "" {
		run = append(run, "--unit="+unit)
	}
	run = append(run, shellQuote("--description=engine session "+w.Name), "-p", PaneScopeProperty)
	for _, p := range t.paneProps {
		run = append(run, "-p", shellQuote(p))
	}
	// The command travels in the environment, so the window's line carries
	// it once, quoted once more; the shell that runs it unsets it first.
	run = append(run, "/bin/sh", "-c", shellQuote(paneRunner))
	steps = append(steps,
		"ENGINE_PANE_COMMAND="+shellQuote(w.Command)+"; export ENGINE_PANE_COMMAND",
		"if "+probe+"; then exec "+strings.Join(run, " ")+"; fi",
		"exec /bin/sh -c "+shellQuote(paneRunner))
	return strings.Join(steps, "; ")
}

// oomSteps export what the shell hook needs: the shells' OOM score, the
// harness's raised by childOOMRaise, and the hook as BASH_ENV. None without a
// hook.
func oomSteps(hook string) []string {
	if hook == "" {
		return nil
	}
	return []string{
		"read -r engine_adj </proc/self/oom_score_adj || engine_adj=0",
		fmt.Sprintf("engine_adj=$((engine_adj + %d))", childOOMRaise),
		`[ "$engine_adj" -le 1000 ] || engine_adj=1000`,
		// A session started from inside another keeps the outer one's
		// original BASH_ENV, never the outer session's hook.
		`[ -n "${ENGINE_CHILD_OOM_SCORE_ADJ+x}" ] || export ENGINE_BASH_ENV="${BASH_ENV-}"`,
		// The pane's pid stays its harness's through every exec on the way.
		"export ENGINE_PANE_PID=$$ ENGINE_CHILD_OOM_SCORE_ADJ=$engine_adj BASH_ENV=" + shellQuote(hook),
	}
}
