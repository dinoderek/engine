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

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/registry"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
	"github.com/dinoderek/engine/internal/setup"
	"github.com/dinoderek/engine/internal/start"
	"github.com/dinoderek/engine/internal/telegram"
)

const setupUsage = "usage: engine setup [--host <name>] | telegram\n"

// parseSetup reads the host to set up, as `--host name` or `--host=name`; no
// flag is this host.
func parseSetup(args []string) (string, error) {
	switch {
	case len(args) == 0:
		return "", nil
	case len(args) == 2 && args[0] == "--host" && args[1] != "":
		return args[1], nil
	case len(args) == 1 && strings.HasPrefix(args[0], "--host=") && len(args[0]) > len("--host="):
		return strings.TrimPrefix(args[0], "--host="), nil
	}
	return "", fmt.Errorf("want --host <name> or nothing, got %q", strings.Join(args, " "))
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
	host, err := parseSetup(args)
	if err != nil {
		fmt.Fprintf(env.Err, "engine setup: %v\n%s", err, setupUsage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	d := setupDeps(ctx, env, host)
	closed, err := setup.Run(host, d, env.Out)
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
