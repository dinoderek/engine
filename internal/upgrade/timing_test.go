package upgrade

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

// A staging that times out names its operation and stops the run before
// the stop.
func TestUpgradeTimesAStagingDeadlineBeforeTheOutage(t *testing.T) {
	t.Parallel()
	f := newFleet(t)
	d := f.deps()
	now := d.Now()
	d.Now = func() time.Time { return now }
	d.Exec = func(in io.Reader, out, stderr io.Writer, name string, args ...string) (int, error) {
		if strings.Contains(args[len(args)-1], "go install") {
			if !strings.Contains(f.out.String(), `begin "stage engine" host="mac"`) {
				t.Fatal("the staging started before progress was printed")
			}
			now = now.Add(13 * time.Second)
			return -1, context.DeadlineExceeded
		}
		return f.exec(in, out, stderr, name, args...)
	}
	closed, err := Run(false, d, &f.out)
	if closed || err != nil {
		t.Fatalf("want an open upgrade report, got %v, %v", closed, err)
	}
	wantChanges(t, f)
	wantOutput(t, f, `end "stage engine" host="mac" elapsed=13s outcome=timeout`,
		"OPEN: stage engine failed: stage engine timed out", "was not stopped")
}

// A backup that times out after the stop names its operation, and the
// server still starts and answers.
func TestUpgradeTimesABackupDeadlineAndStillRestarts(t *testing.T) {
	t.Parallel()
	f := newFleet(t)
	d := f.deps()
	now := d.Now()
	d.Now = func() time.Time { return now }
	d.Exec = func(in io.Reader, out, stderr io.Writer, name string, args ...string) (int, error) {
		if strings.Contains(args[len(args)-1], "serve --backup") {
			now = now.Add(13 * time.Second)
			return -1, context.DeadlineExceeded
		}
		return f.exec(in, out, stderr, name, args...)
	}
	d.Answers = func(ctx context.Context) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("control server call has no short deadline")
		}
		if !f.up {
			now = now.Add(2 * time.Second)
		}
		return f.answers()
	}
	closed, err := Run(false, d, &f.out)
	if closed || err != nil {
		t.Fatalf("want an open upgrade report, got %v, %v", closed, err)
	}
	wantChanges(t, f, after(stagings, "box: stop", "box: start")...)
	wantOutput(t, f,
		`end "the backup" host="box" elapsed=13s outcome=timeout`,
		`begin "await control server" host="box"`,
		`end "await control server" host="box" elapsed=0s outcome=ok`,
		"OPEN: the backup failed: the backup timed out",
		"was not backed up; it started and answers", "server offline: 13s, from its stop until it answered")
}
