package remote

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestContextExecPreservesStreamsExitAndCancellation(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh absent")
	}
	var out, stderr bytes.Buffer
	run := ExecContext(context.Background(), time.Minute)
	code, err := run(nil, &out, &stderr, "sh", "-c", "printf output; printf failure >&2; exit 7")
	if code != 7 || err != nil || out.String() != "output" || stderr.String() != "failure" {
		t.Fatal(code, err, &out, &stderr)
	}
	if code, err = run(nil, &out, &stderr, "sh", "-c", "exit 0"); code != 0 || err != nil {
		t.Fatal(code, err)
	}
	if _, err = run(nil, &out, &stderr, "/missing-engine-tool"); err == nil {
		t.Fatal("missing executable accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err = ExecContext(ctx, time.Minute)(nil, &out, &stderr, "sh", "-c", "exit 0"); !errors.Is(err, context.Canceled) {
		t.Fatal("cancellation ignored", err)
	}
}

func TestCommandDeadlineKillsShellAndItsChild(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	run := CommandWithin(context.Background(), time.Second, nil)
	const blocked = `sleep 60 & child=$!; printf '%s\n' "$child"; wait "$child"`
	code, err := run(nil, &out, io.Discard, "sh", "-c", blocked)
	if code != -1 || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("exit %d, error %v", code, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(out.String()))
	if err != nil || pid <= 0 {
		t.Fatalf("shell did not start its descendant: %q, %v", &out, err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	state, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if err == nil && !strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
		t.Fatalf("descendant survived cancellation: %s", state)
	}
}
