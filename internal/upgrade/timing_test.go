package upgrade

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestUpgradeTimesAnInstallDeadlineAndStillRestarts(t *testing.T) {
	t.Parallel()
	f := newFleet(t)
	d := f.deps()
	now := d.Now()
	d.Now = func() time.Time { return now }
	d.Exec = func(in io.Reader, out, stderr io.Writer, name string, args ...string) (int, error) {
		if strings.HasPrefix(args[len(args)-1], "GOBIN=") {
			if !strings.Contains(f.out.String(), `begin "go install" host="mac"`) {
				t.Fatal("install started before progress was printed")
			}
			now = now.Add(13 * time.Second)
			return -1, context.DeadlineExceeded
		}
		return f.exec(in, out, stderr, name, args...)
	}
	d.Answers = func(ctx context.Context) error {
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("control server call has no short deadline")
		}
		if len(f.log) != 0 {
			now = now.Add(2 * time.Second)
		}
		return f.answers()
	}
	closed, err := Run(false, d, &f.out)
	if closed || err != nil {
		t.Fatalf("want open upgrade report, got %v, %v", closed, err)
	}
	wantChanges(t, f, "box: stop", "box: backup", "box: start")
	wantOutput(t, f,
		`end "go install" host="mac" elapsed=13s outcome=timeout`,
		`begin "await control server" host="box"`,
		`end "await control server" host="box" elapsed=2s outcome=ok`,
		"OPEN: go install failed: go install timed out",
		"go install failed: go install timed out: GOBIN=",
		"and started and answers")
}
