package hostops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"syscall"
	"time"
)

// process is one diagnosis's harness process.
type process struct {
	bin   string
	args  []string
	env   []string
	dir   string
	stdin []byte
	// timeout is when the process and its children are killed.
	timeout time.Duration
}

// procRun is what a process did.
type procRun struct {
	stdout []byte
	// over is output past MaxDiagnosisOutput, which was dropped.
	over     bool
	exit     int
	timedOut bool
	// start is why the process did not start, or nil.
	start error
}

// failed is why the run gave no output to read, or "".
func (r procRun) failed(timeoutSeconds int) string {
	switch {
	case r.timedOut:
		return fmt.Sprintf("the harness timed out after %d seconds and was killed", timeoutSeconds)
	case r.start != nil:
		return "the harness did not run: " + r.start.Error()
	case r.over:
		return fmt.Sprintf("the harness printed more than %d bytes", MaxDiagnosisOutput)
	case r.exit != 0:
		return fmt.Sprintf("the harness exited %d", r.exit)
	case len(bytes.TrimSpace(r.stdout)) == 0:
		return "the harness printed nothing"
	}
	return ""
}

// runDiagnosis runs p in its own process group, which it kills at the
// timeout, and again once the process ends, so no child outlives it.
func runDiagnosis(p process) procRun {
	ctx, cancel := context.WithTimeout(context.Background(), p.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.bin, p.args...)
	cmd.Dir, cmd.Env = p.dir, p.env
	cmd.Stdin = bytes.NewReader(p.stdin)
	var out capped
	cmd.Stdout, cmd.Stderr = &out, io.Discard
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Only the timeout cancels: a run whose harness ended first is not
	// timed out, however close to the deadline.
	timedOut := false
	cmd.Cancel = func() error {
		timedOut = true
		return killGroup(cmd)
	}
	// A child that keeps the output open must not hold the op past the
	// kill.
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	_ = killGroup(cmd)
	r := procRun{stdout: out.buf.Bytes(), over: out.over, exit: -1, timedOut: timedOut}
	var exit *exec.ExitError
	switch {
	// A child left holding the output open past WaitDelay does not undo
	// the harness's own clean exit.
	case err == nil, errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success():
		r.exit = 0
	case errors.As(err, &exit):
		r.exit = exit.ExitCode()
	case cmd.Process == nil:
		r.start = err
	}
	return r
}

// killGroup kills the process group of cmd's process, once it started.
func killGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

// capped keeps the first MaxDiagnosisOutput bytes written to it, and drops
// the rest, noting that it did.
type capped struct {
	buf  bytes.Buffer
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	room := MaxDiagnosisOutput - c.buf.Len()
	if len(p) > room {
		c.over = true
		c.buf.Write(p[:max(room, 0)])
		return len(p), nil
	}
	return c.buf.Write(p)
}
