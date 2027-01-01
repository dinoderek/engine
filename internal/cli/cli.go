// Package cli is the engine command line: it parses arguments and dispatches
// to the command that handles them.
package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/controlcmd"
	"github.com/dinoderek/engine/internal/gatecmd"
	"github.com/dinoderek/engine/internal/ghrepo"
	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/keys"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/revalidate"
	"github.com/dinoderek/engine/internal/session"
	"github.com/dinoderek/engine/internal/timings"
	"github.com/dinoderek/engine/internal/ui"
	"github.com/dinoderek/engine/internal/version"
)

const usage = `usage: engine <command>

commands:
  serve                     run the private control server (engine serve --help)
  do, repo, plan, task      manage server repositories, plans and tasks
  initiative (or init)      an initiative's brief, ordered plans and ideas, results,
                            findings and session (engine initiative --help)
  session                   research or planning given to a session of its own
                            (engine session --help)
  summary [--json]          open questions, stuck work, running tasks and pending plans
  updates, inbox            read durable task updates or open questions
  ask, reply, resolve       exchange and resolve operator questions
  answered <question> <decision> --quote <words>
                            record the answer the operator typed in this
                            session's pane in their own words
  merge-queue, attempt      a repository's merge queue and execution attempts
  balance show|set|clear|reset
                            view or change fixed and temporary backend weights
  recovery status [--json]  the coordinator's recovery policy and the active
                            and recent recovery incidents
  review submit|dispose|list|metrics
                            store a review round, its findings' dispositions,
                            read a task's rounds, or review metrics
  timeline <task>           a task's timeline: its phases and events
  timeline floor --repo <id>  a repository's task session-time statistics
  queue [--host <host>] [--watch]
                            what holds each host's slots, and what waits for
                            them, a turn, a merge or a start
  report status             running work, stuck items, slots and next starts
  report progress           what was finished and how the hosts' slots were
                            used, in the last day or a period of up to 31 days
  report settings [<setting> <value>]
                            show or change how Telegram reports plans, and its
                            quiet hours
  export reviews|timeline   review rounds or timeline events as JSON Lines
  ui [--listen <addr>] [--host <name>] [--local]
                            serve the dashboard on 127.0.0.1:7332 and, unless
                            --local, the same port of this machine's Tailscale
                            addresses; --host admits a proxy's name
  revalidate [--scope focused|full ...] <reviewed-sha> <pr-url>|<plan-tip>
                            run the local gate after refreshing a PR, at the
                            scope its merge turn names, or a plan task's
                            candidate onto its plan's new tip
  gate record               record this worktree's last gate run with the server
                            and print its reference, verdict and drift; exits 0
  gate check                check this repo's engine.toml and read the reports
                            it declares from the last gate run, recording nothing
  gate runs <repo> [--json] [--limit <n>]
                            a repository's stored gate runs, newest first, with
                            each lane's level, arrival and measurements
  timings <repo> [runs|slow|trend <key>|stragglers|coverage|adoption]
  timings <repo> observations <run-id> --json
  timings --adoption        a repository's gate timing, coverage and adoption
                            reports, one run's observed test cases, or every
                            repository's adoption
                            (engine timings --help)
  version                   print the engine version
  hook <entry> --harness <name> [args]
                            run a harness hook on the event on stdin: pre-tool-use
                            (the merge guard), permission (log, and deny or leave
                            to the harness's review in unattended sessions), state
                            (record a session's state), prompt (record the
                            operator's pane input on the server), or the
                            harness's own
  ps [--json]               list server tasks
  attach <task>             attach to the tmux window of a task, an initiative's
                            session or a focused one, here or over SSH
  tell <task> <text>        message a task; a lone - reads the text from stdin
  run <plan>                run a plan by name or ID
  lint <plan>               check a plan: task sections, cycles, the acceptance
                            task and shared open questions
  start --check [--harness <name>] [--host <name>]
                            launch a throwaway session to find prompts that would
                            stop an unattended one
  setup telegram            pair a Telegram bot with the operator chat
  setup [--host <name>]     bring a host to this engine's commit, plugin and config,
                            or check this one; exits 1 while any item is open
  upgrade [--dry-run]       bring every host to the head of main: stop the server,
                            back it up, install, set up each host, start it again;
                            exits 1 while any item is open
  server status|restart [--json]
                            from any host: the server's unit, API, database,
                            disk and last 50 log lines, or restart its unit
  watch --chat <id>         call the server every minute; on Telegram, say when
                            it stops answering and when it answers again
  host <op> --json          run one of this host's ops for a caller on any host:
                            sync-repo, spawn, status, collect or release
  host status --all [--json]
                            every host's reachability, windows, quota and
                            readiness, from the coordinator's latest pass
  host quiet <host> --for <duration> --why <text>
                            start no new session there for a time; alone, show
                            the hold and what still runs, or --end it
  host log <host>           what the coordinator noted about a host
  key provision|status|smoke
                            enroll or rotate a named API key on this host from
                            stdin, check each declared key's readiness, or try
                            one with a real request (engine key --help)
`

// Env is what a command reads and runs: the standard streams, the runners for
// outside CLIs, the environment, the home directory and the clock.
type Env struct {
	// TelegramHTTP replaces the Bot API transport in setup tests.
	TelegramHTTP *http.Client
	In           io.Reader
	Out          io.Writer
	Err          io.Writer
	Stream       Streamer
	// Local runs the host's own CLIs (tmux, the harnesses, git) and returns their
	// standard output.
	Local session.Runner
	// Run runs git and gh for engine's clones.
	Run session.RunFunc
	// GH runs gh for a repository's default branch; nil is the real gh.
	GH        ghrepo.Runner
	RunWithin func(context.Context, time.Duration) session.RunFunc
	Tmux      *session.Tmux
	// ServerTmux drives the control server's private tmux server, which
	// engine serve opens its window in; nil is the real one.
	ServerTmux *session.Tmux
	// SSH runs ssh to reach another host's ops, and systemctl for a server
	// host that records a service manager; nil starts real processes.
	SSH remote.Exec
	// Sleep waits for a started server to settle, or answer; nil is
	// time.Sleep.
	Sleep func(time.Duration)
	// Build is this engine's own build, whose commit engine setup installs on
	// another host.
	Build  version.Info
	Getenv func(string) string
	Home   string
	// Dir is the working directory; empty is the process's.
	Dir string
	Now func() time.Time
	// Detach starts this engine with args in the background, without waiting.
	Detach func(args ...string) error
	// Harnesses are the harness adapters; nil builds the registry's from
	// Local, Home, Getenv and Now.
	Harnesses harness.Adapters
}

// System is the Env of the running process.
func System() Env {
	home, _ := os.UserHomeDir()
	return Env{
		In: os.Stdin, Out: os.Stdout, Err: os.Stderr, Stream: StreamExec,
		Local: session.Exec, Run: session.RunCommand, RunWithin: session.RunCommandContext, Tmux: session.New(), Getenv: os.Getenv, Home: home, Now: time.Now, Build: version.Current(),
		Detach: detachSelf,
	}
}

// Run executes the command named by args and returns the process exit code.
func Run(args []string, env Env) int {
	if len(args) == 0 {
		fmt.Fprint(env.Err, usage)
		return 2
	}
	if serverCommand(args) {
		return controlcmd.Main(args, controlEnv(env))
	}
	switch args[0] {
	case "revalidate":
		return revalidate.Main(args[1:], revalidate.Env{Local: env.Local, Out: env.Out, Err: env.Err,
			Stream: func(out, errs io.Writer, name string, args ...string) (int, error) {
				return env.Stream(nil, Streams{In: env.In, Out: out, Err: errs}, name, args...)
			}})
	case "gate":
		return gatecmd.Main(args[1:], gatecmd.Env{Dir: workDir(env), Out: env.Out, Err: env.Err, Connect: func() (control.Client, error) {
			return controlcmd.Connect(controlEnv(env))
		}, Getenv: env.Getenv, Home: env.Home, Run: env.Local, Hostname: os.Hostname, Now: env.Now, Writer: version.Current().Version})
	case "timings":
		return runTimings(args[1:], env)
	case "version":
		fmt.Fprintln(env.Out, version.Current())
		return 0
	case "hook":
		return runHook(args[1:], env)
	case "start":
		return runStart(args[1:], env)
	case "ps", "attach", "tell", "run", "lint":
		fmt.Fprint(env.Err, removedUsage[args[0]])
		return 2
	case "host":
		return runHost(args[1:], env)
	case "key":
		return keys.Main(args[1:], keys.Deps{Home: env.Home, Harnesses: adapters(env), UID: os.Getuid(), In: env.In, Out: env.Out, Err: env.Err})
	case "setup":
		return runSetup(args[1:], env)
	case "upgrade":
		return runUpgrade(args[1:], env)
	case "server":
		return runServerOps(args[1:], env)
	case "watch":
		return runWatch(args[1:], env)
	case "ui":
		return ui.Main(args[1:], ui.Env{Out: env.Out, Err: env.Err, Now: env.Now, Connect: func() (ui.Caller, error) {
			return controlcmd.Connect(controlEnv(env))
		}})
	case "help", "-h", "--help":
		fmt.Fprint(env.Out, usage)
		return 0
	default:
		fmt.Fprintf(env.Err, "engine: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

// runTimings is engine timings, asking the operator's gh for coverage's
// default branch.
func runTimings(args []string, env Env) int {
	gh, now := env.GH, env.Now
	if gh == nil {
		gh = ghrepo.Command("gh")
	}
	if now == nil {
		now = time.Now
	}
	return timings.Main(args, timings.Env{Out: env.Out, Err: env.Err, Branches: ghrepo.New(gh, now), Connect: func() (timings.Caller, error) {
		return controlcmd.Connect(controlEnv(env))
	}})
}

// workDir is the command's working directory: env.Dir, else the
// process's.
func workDir(env Env) string {
	if env.Dir != "" {
		return env.Dir
	}
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	return dir
}

// runHost runs one of this host's ops for a caller, which may be on another
// host.
func runHost(args []string, env Env) int {
	d := hostDeps(env)
	if len(args) > 0 && args[0] == "ready" && env.RunWithin != nil {
		d.Tmux = boundedTmux(env, context.Background())
	}
	return hostops.Main(args, d, env.In, env.Out, env.Err)
}

// hostDeps is what this host's ops run with.
func hostDeps(env Env) hostops.Deps {
	return hostops.Deps{Run: env.Run, RunWithin: env.RunWithin, Probe: session.RunCommandWithin(session.ProbeLimit), Teardown: session.RunCommandWithin(session.TeardownLimit), Exec: env.Local, Tmux: env.Tmux, Home: env.Home, Getenv: env.Getenv, Now: env.Now, JoinRemote: true,
		Harnesses: adapters(env)}
}
