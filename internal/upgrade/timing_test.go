package upgrade

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestBackupLimitIncludesTheWALAndArchive(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		size string
		want time.Duration
	}{
		{"0 control.db", 5 * time.Minute},
		{"1048576 control.db", 6 * time.Minute},
		{"1048576 control.db\n1 control.db-wal", 7 * time.Minute},
		{"2097152 control.db\n1024 control.db-wal\n524288 archive", 8 * time.Minute},
	} {
		f := newFleet(t)
		f.disk = "header\n/dev/sda 9000000 4000000 5000000 45% /\n" + tc.size
		run, err := survey(f.deps(), &f.out)
		if err != nil {
			t.Fatal(err)
		}
		if got := run.backupStep().Limit; got != tc.want {
			t.Errorf("%s: limit %s, want %s", tc.size, got, tc.want)
		}
	}
}

func TestUpgradeRefusesBeforeStagingWhenTheBackupWillNotFit(t *testing.T) {
	t.Parallel()
	f := newFleet(t)
	f.disk = "header\n/dev/sda 9000000 8000000 1000000 89% /\n900000 control.db\n200000 archive"
	closed, err := f.run(false)
	if closed || err == nil || !strings.Contains(err.Error(), "need 1100000 KiB for the database and archive, only 1000000 KiB free") {
		t.Fatalf("upgrade = %v, %v", closed, err)
	}
	wantChanges(t, f)
	if !f.up || len(f.held) != 0 {
		t.Fatal("the upgrade touched the server")
	}
}

func TestUpgradeRefusesAnUnreadableSpaceCheck(t *testing.T) {
	t.Parallel()
	for _, disk := range []string{"", "header\nunknown\n1 control.db", "header\n/dev/sda 10 5 5 50% /\n? control.db"} {
		f := newFleet(t)
		f.disk = disk
		if closed, err := f.run(false); closed || err == nil {
			t.Errorf("accepted %q", disk)
		}
		wantChanges(t, f)
	}
}

func TestUpgradeRechecksSpaceAfterStaging(t *testing.T) {
	t.Parallel()
	f := newFleet(t)
	d := f.deps()
	d.Exec = func(in io.Reader, out, stderr io.Writer, name string, args ...string) (int, error) {
		if args[len(args)-1] == backupSpace && len(f.log) > 0 {
			f.disk = "header\n/dev/sda 9000000 8000000 1000000 89% /\n900000 control.db\n200000 archive"
		}
		return f.exec(in, out, stderr, name, args...)
	}
	if closed, err := Run(false, d, &f.out); closed || err != nil {
		t.Fatalf("upgrade = %v, %v", closed, err)
	}
	wantChanges(t, f, stagings...)
	wantOutput(t, f, "need 1100000 KiB for the database and archive, only 1000000 KiB free", "was not stopped")
	if !f.up || len(f.held) != 0 || len(f.marks) != 0 {
		t.Fatal("the upgrade touched the server")
	}
}

func TestUpgradePrintsTheRecheckedBackupLimit(t *testing.T) {
	t.Parallel()
	f := newFleet(t)
	d := f.deps()
	d.Exec = func(in io.Reader, out, stderr io.Writer, name string, args ...string) (int, error) {
		if args[len(args)-1] == backupSpace && len(f.log) > 0 {
			f.disk = "header\n/dev/sda 9000000 4000000 5000000 45% /\n3145728 control.db\n1 archive"
		}
		return f.exec(in, out, stderr, name, args...)
	}
	if closed, err := Run(false, d, &f.out); !closed || err != nil {
		t.Fatalf("upgrade = %v, %v", closed, err)
	}
	wantChanges(t, f, fullRun...)
	command := strings.TrimPrefix(f.log[4], "box: ")
	if !strings.Contains(command, "timeout -k 30s 540s") {
		t.Fatalf("backup command %q", command)
	}
	wantOutput(t, f, "5. on box: "+command)
}

func TestUpgradeWaitsForRemoteBackupCleanupBeforeRestart(t *testing.T) {
	t.Parallel()
	f := newFleet(t)
	d := f.deps()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d.Context = ctx
	copying := false
	d.Exec = func(in io.Reader, out, stderr io.Writer, name string, args ...string) (int, error) {
		line := args[len(args)-1]
		switch {
		case strings.Contains(line, "serve --backup"):
			copying = true
			cancel()
			if _, err := io.ReadAll(in); err != nil {
				t.Fatal(err)
			}
			// SSH lost the reply while the remote process still owns the store.
			return 255, nil
		case strings.HasPrefix(line, "flock -w"):
			copying = false
		case strings.Contains(line, "systemctl --user start") && copying:
			t.Fatal("the backup still owns the store")
		}
		return f.exec(in, out, stderr, name, args...)
	}
	if closed, err := Run(false, d, &f.out); closed || err != nil {
		t.Fatalf("upgrade = %v, %v", closed, err)
	}
	wantChanges(t, f, after(stagings, "box: stop", "box: start")...)
	wantOutput(t, f, "wait for backup cleanup", "the backup interrupted", "was not backed up; it started and answers")
}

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
