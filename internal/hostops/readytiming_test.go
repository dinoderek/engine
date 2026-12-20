package hostops

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

func TestReadyGitNamesFetchAndDefaultBranchBeforeBlocking(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		args      []string
		operation string
	}{
		{[]string{"fetch", "origin"}, "git fetch"},
		{[]string{"remote", "set-head", "origin", "--auto"}, "git default-branch lookup"},
	} {
		var out bytes.Buffer
		now := fixedNow()
		timing := session.Timing{Out: &out, Now: func() time.Time { return now }, Host: "mac", Repo: "o/r"}
		tag := `"` + tc.operation + `" host="mac" repo="o/r"`
		d := Deps{Context: context.Background(), RunWithin: func(ctx context.Context, limit time.Duration) session.RunFunc {
			return func(_ string, env []string, _ string, _ ...string) (string, error) {
				if out.String() != "begin "+tag+"\n" || ctx == nil || limit <= 0 || len(env) != 1 {
					t.Fatalf("operation not announced before bounded git call: %s", &out)
				}
				now = now.Add(1500 * time.Millisecond)
				return "", errors.Join(context.DeadlineExceeded, errors.New("private Git configuration"))
			}
		}}
		_, err := readyGit(d, timing)("/private/clone", []string{"TOKEN=private"}, "git", tc.args...)
		if out.String() != "begin "+tag+"\nend "+tag+" elapsed=1.5s outcome=timeout\n" || !errors.Is(err, context.DeadlineExceeded) ||
			err.Error() != tc.operation+" timed out" {
			t.Fatalf("out %s, err %v", &out, err)
		}
	}
}

func TestReadyProgressIdentifiesTheActiveDoctorOnTimeout(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	var out bytes.Buffer
	now := fixedNow()
	timing := session.Timing{Out: &out, Now: func() time.Time { return now }, Host: "mac", Repo: "o/r"}
	progress := readyProgress{p: readyProbe{dir: dir, timing: timing}, gh: timing.Begin(GHCheck, "")}
	write(t, filepath.Join(dir, readyGHExit), "0\n", 0o600)
	write(t, filepath.Join(dir, usageOut), "private tool usage\n", 0o600)
	now = now.Add(time.Second)
	progress.observe()
	if !strings.Contains(out.String(), `begin "./dev doctor" host="mac" repo="o/r"`) {
		t.Fatalf("doctor did not announce itself while running: %s", &out)
	}
	now = now.Add(4 * time.Second)
	if name := progress.finish(context.DeadlineExceeded); name != DoctorCheck {
		t.Fatal(name)
	}
	if !strings.Contains(out.String(), `end "./dev doctor" host="mac" repo="o/r" elapsed=4s outcome=timeout`) ||
		!strings.Contains(out.String(), `end "gh auth status" host="mac" repo="o/r" elapsed=1s outcome=ok`) ||
		strings.Contains(out.String(), "private tool usage") {
		t.Fatal(&out)
	}
}

func TestReadyWindowReportsEarlyExitCancellationAndTimeoutSeparately(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, job, outcome string
		cancel             bool
	}{
		{"early exit", "@9 %9 1 probe", "failed", false},
		{"canceled", "@9 %9 0 probe", "interrupted", true},
		{"deadline", "@9 %9 0 probe", "timeout", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tm := &tmuxFake{windows: []string{tc.job}}
			dir := t.TempDir()
			write(t, filepath.Join(dir, readyStarted), "", 0o600)
			d := Deps{Context: ctx, Tmux: tm.tmux(), Sleep: func(time.Duration) {
				if tc.cancel {
					cancel()
				}
			}}
			p := readyProbe{dir: dir, timing: session.Timing{Out: &out, Now: fixedNow}}
			checks, _, err := runReadyWindow(d, p, dir, nil)
			if !strings.HasSuffix(out.String(), "outcome="+tc.outcome+"\n") || errors.Is(err, context.Canceled) != tc.cancel {
				t.Fatalf("err %v, progress %s", err, &out)
			}
			if !tc.cancel && (len(checks) != 1 || checks[0].OK ||
				strings.Contains(checks[0].Output, "did not finish within") != (tc.outcome == "timeout")) {
				t.Fatalf("readiness checks %+v", checks)
			}
		})
	}
}

func TestReadyReportsOrdinaryGitFailureWithoutPuttingDiagnosisInTiming(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	d := Deps{Context: context.Background(), RunWithin: func(context.Context, time.Duration) session.RunFunc {
		return func(string, []string, string, ...string) (string, error) {
			return "fatal: authentication failed\nextra output\n", errors.New("exit status 128")
		}
	}}
	_, err := readyGit(d, session.Timing{Out: &out, Now: fixedNow})("", nil, "git", "fetch")
	if err == nil || err.Error() != "exit status 128: fatal: authentication failed" ||
		out.String() != "begin \"git fetch\"\nend \"git fetch\" elapsed=0s outcome=failed\n" {
		t.Fatalf("report %q, error %v", out.String(), err)
	}
}
