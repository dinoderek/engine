package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/controlcmd"
	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/registry"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
	"github.com/dinoderek/engine/internal/setup"
	"github.com/dinoderek/engine/internal/start"
	"github.com/dinoderek/engine/internal/telegram"
)

const setupUsage = "usage: engine setup [--host <name>] [--upgrade <run>] | telegram\n"

// setupArgs are setup's flags: the host to set up, as `--host name` or
// `--host=name`, no flag being this host; and the upgrade run it is part of,
// which engine upgrade passes.
type setupArgs struct{ host, upgrade string }

// parseSetup reads setup's flags.
func parseSetup(args []string) (setupArgs, error) {
	var a setupArgs
	for len(args) > 0 {
		flag, value, inline := strings.Cut(args[0], "=")
		target := map[string]*string{"--host": &a.host, "--upgrade": &a.upgrade}[flag]
		if !inline && len(args) > 1 {
			value, args = args[1], args[1:]
		}
		args = args[1:]
		if target == nil || *target != "" || value == "" {
			return setupArgs{}, fmt.Errorf("want [--host <name>] [--upgrade <run>], got %q", strings.Join(append([]string{flag}, args...), " "))
		}
		*target = value
	}
	return a, nil
}

// runSetup brings a host to this engine's commit, plugin and config, or checks
// this one. It exits 1 while any item is open.
func runSetup(args []string, env Env) int {
	if len(args) > 0 && args[0] == "telegram" {
		if len(args) != 1 {
			fmt.Fprint(env.Err, setupUsage)
			return 2
		}
		if err := telegram.Setup(context.Background(), env.Home, env.In, env.Out, telegram.Bot{HTTP: env.TelegramHTTP}); err != nil {
			fmt.Fprintln(env.Err, "engine setup telegram:", err)
			return 1
		}
		return 0
	}
	a, err := parseSetup(args)
	if err != nil {
		fmt.Fprintf(env.Err, "engine setup: %v\n%s", err, setupUsage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	d := setupDeps(ctx, env, a.host)
	d.Upgrade, d.Release = a.upgrade, releaseHold(ctx, env)
	closed, err := setup.Run(a.host, d, env.Out)
	if err != nil {
		fmt.Fprintln(env.Err, "engine setup:", err)
		return 1
	}
	return checkCode(closed)
}

func setupDeps(ctx context.Context, env Env, host string) setup.Deps {
	return setup.Deps{
		Home: env.Home, Getenv: env.Getenv, Exec: env.SSH, GH: boundedRun(env, ctx, 45*time.Second), Info: env.Build, Context: ctx, Now: env.Now,
		Harnesses: registry.New(harness.Env{Exec: env.Local, Home: env.Home, Getenv: env.Getenv, Now: env.Now}),
		Check: func(harness string, out io.Writer) (bool, error) {
			check, cancel := context.WithTimeout(ctx, 6*time.Minute)
			defer cancel()
			return start.Check(setupProbeDeps(check, env, 6*time.Minute), host, harness, out)
		},
		Ready: func(repo string, out io.Writer) (bool, error) {
			return start.Ready(setupProbeDeps(ctx, env, hostops.ReadyCallLimit+time.Minute), host, repo, out)
		},
	}
}

func setupProbeDeps(ctx context.Context, env Env, limit time.Duration) start.Deps {
	d := startDeps(env)
	d.Context, d.RunWithin = ctx, env.RunWithin
	d.SSH = remote.CommandWithin(ctx, limit, env.SSH)
	if env.RunWithin != nil {
		d.Exec = session.ExecContext(context.WithoutCancel(ctx), 15*time.Second)
		d.Tmux = boundedTmux(env, ctx)
	}
	return d
}

// Bound tmux commands separately so probe cleanup can still reach the window
// after the probe context ends.
func boundedTmux(env Env, ctx context.Context) *session.Tmux {
	if env.Tmux == nil {
		return nil
	}
	t := *env.Tmux
	t.Run = session.ExecContextIn(context.WithoutCancel(ctx), 10*time.Second, env.Home)
	t.Context = ctx
	return &t
}

// releaseHold asks the server to lift host's upgrade hold: the run's, or
// the commit's. Every server version without holds refuses the request.
func releaseHold(ctx context.Context, env Env) func(host, run, commit string) (bool, error) {
	return func(host, run, commit string) (bool, error) {
		client, err := controlcmd.Connect(controlEnv(env))
		if err != nil {
			return false, err
		}
		call, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		res, err := client.Call(call, control.Request{Op: "upgrade", State: control.UpgradeRelease, ID: host,
			Upgrade: &control.UpgradeRequest{Run: run, Commit: commit}, Key: "upgrade-release-" + control.Secret()})
		if err != nil {
			return false, err
		}
		return res.Host != nil && res.Host.Released != nil, nil
	}
}
