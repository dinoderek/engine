package remote

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"syscall"
	"time"
)

// ExecContext bounds SSH calls by server lifetime. A canceled call has unknown outcome.
func ExecContext(parent context.Context, limit time.Duration) Exec {
	return execWithin(parent, limit, false)
}

// SetupWithin gives the nested setup process time to cancel its own bounded
// subprocesses and close probe windows when it receives an interrupt.
func SetupWithin(parent context.Context, limit time.Duration, override Exec) Exec {
	if override != nil {
		return override
	}
	return execWithin(parent, limit, true)
}

func execWithin(parent context.Context, limit time.Duration, graceful bool) Exec {
	return func(in io.Reader, out, errOut io.Writer, name string, args ...string) (int, error) {
		ctx, cancel := context.WithTimeout(parent, limit)
		defer cancel()
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
		cmd.WaitDelay = time.Second
		if graceful {
			cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
			cmd.WaitDelay = 30 * time.Second
		}
		cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, errOut
		err := cmd.Run()
		if (ctx.Err() != nil || errors.Is(err, exec.ErrWaitDelay)) && cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		if ctx.Err() != nil {
			return -1, fmt.Errorf("%s: %w", name, ctx.Err())
		}
		if err == nil {
			return 0, nil
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return exit.ExitCode(), nil
		}
		return -1, fmt.Errorf("%s: %w", name, err)
	}
}

// CommandWithin supplies a bounded production runner while preserving an
// injected runner. A nil context keeps the ordinary shell behavior.
func CommandWithin(ctx context.Context, limit time.Duration, override Exec) Exec {
	if override != nil {
		return override
	}
	if ctx == nil {
		return ExecCommand
	}
	return ExecContext(ctx, limit)
}
