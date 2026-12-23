package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/controlcmd"
	"github.com/dinoderek/engine/internal/session"
	"github.com/dinoderek/engine/internal/upgrade"
)

const upgradeUsage = "usage: engine upgrade [--dry-run]\n"

// runUpgrade brings every host to the head of main, or with --dry-run prints
// the steps. It exits 1 while any item is open, and 2 on bad flags. An
// interrupt ends the run early, but still starts the server it stopped.
func runUpgrade(args []string, env Env) int {
	dryRun := false
	switch {
	case len(args) == 1 && args[0] == "--dry-run":
		dryRun = true
	case len(args) != 0:
		fmt.Fprintf(env.Err, "engine upgrade: unknown arguments %q\n%s", args, upgradeUsage)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	closed, err := upgrade.Run(dryRun, upgradeDeps(env, ctx), env.Out)
	if err != nil {
		fmt.Fprintln(env.Err, "engine upgrade:", err)
		return 1
	}
	return checkCode(closed)
}

// upgradeDeps are what the upgrade runs with: env's runners, the server
// through the operator's client, and env's clock.
func upgradeDeps(env Env, ctx context.Context) upgrade.Deps {
	return upgrade.Deps{
		Home: env.Home, Exec: env.SSH, GH: boundedRun(env, ctx, 45*time.Second), Harnesses: adapters(env), Now: env.Now, Sleep: env.Sleep, Context: ctx,
		Answers: func(ctx context.Context) error { return serverAnswers(ctx, env) },
		Mark:    func(ctx context.Context, end bool) error { return markUpgrade(ctx, env, end) },
	}
}

// serverAnswers lists the server's repositories, a call every server version
// answers and whose reply stays small however many tasks the server holds.
// The caller supplies the deadline for this attempt.
func serverAnswers(ctx context.Context, env Env) error {
	client, err := controlcmd.Connect(controlEnv(env))
	if err != nil {
		return err
	}
	_, err = client.Call(ctx, control.Request{Op: "list", State: "repo"})
	return err
}

// markUpgrade records the upgrade's start, or with end its end, on the
// server, under a request key of its own.
func markUpgrade(ctx context.Context, env Env, end bool) error {
	client, err := controlcmd.Connect(controlEnv(env))
	if err != nil {
		return err
	}
	stage := control.UpgradeStart
	if end {
		stage = control.UpgradeEnd
	}
	_, err = client.Call(ctx, control.Request{Op: "upgrade", State: stage, Key: "upgrade-" + stage + "-" + control.Secret()})
	return err
}

func boundedRun(env Env, ctx context.Context, limit time.Duration) session.RunFunc {
	if env.RunWithin == nil {
		return env.Run
	}
	run := env.RunWithin(ctx, limit)
	return func(dir string, vars []string, name string, args ...string) (string, error) {
		out, err := run(dir, vars, name, args...)
		if detail := strings.TrimSpace(out); detail != "" && err != nil &&
			!errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			err = fmt.Errorf("%w\n%s", err, detail)
		}
		return out, err
	}
}
