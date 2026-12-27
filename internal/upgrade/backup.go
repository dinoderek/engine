package upgrade

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/remote"
)

// Keep the deadline on the server even if SSH disappears. The watcher
// signals timeout on EOF, and wait lets the engine finish its cleanup.
func remoteCopy(command string, limit time.Duration) string {
	return fmt.Sprintf(`{
timeout -k 30s %ds %s &
copy=$!
(read -r _; kill -TERM "$copy" 2>/dev/null) <&3 &
watch=$!
wait "$copy"; result=$?
kill "$watch" 2>/dev/null || :
exit "$result"
} 3<&0`, limit/time.Second, command)
}

// For a local copy, signal the process group. For SSH, close stdin and
// keep the connection until the remote command returns its exit status.
func (f *fleet) backupExec(limit time.Duration) remote.Exec {
	ctx := f.d.Context
	if f.local(f.server) {
		return remote.SetupWithin(ctx, limit, f.d.Exec)
	}
	// Allow time for the host to return the outcome after its deadline.
	if limit <= math.MaxInt64-time.Minute {
		limit += time.Minute
	}
	return func(_ io.Reader, out, stderr io.Writer, name string, args ...string) (int, error) {
		if err := ctx.Err(); err != nil {
			return -1, err
		}
		in, cancel, err := os.Pipe()
		if err != nil {
			return -1, err
		}
		defer func() {
			_ = in.Close()
			_ = cancel.Close()
		}()
		wait, stop := context.WithCancel(context.WithoutCancel(ctx))
		defer stop()
		interrupt := context.AfterFunc(ctx, func() {
			_ = cancel.Close()
			timer := time.AfterFunc(45*time.Second, stop)
			defer timer.Stop()
			<-wait.Done()
		})
		defer interrupt()
		exec := remote.CommandWithin(wait, limit, f.d.Exec)
		code, err := exec(in, out, stderr, name, args...)
		if err != nil || code == 255 {
			f.awaitBackupRelease()
		}
		if ctx.Err() != nil {
			return -1, ctx.Err()
		}
		if code == 124 {
			return -1, context.DeadlineExceeded
		}
		return code, err
	}
}

// A lost SSH reply leaves the copy's exit unknown. Wait for the store's
// ownership lock before trying to start the unit on a fresh connection.
func (f *fleet) awaitBackupRelease() {
	sh := f.shell(f.server).Timed(context.WithoutCancel(f.d.Context), f.timing(f.server.Name), "wait for backup cleanup")
	line := `flock -w 45 "` + serverDir + `/control.db.lock" true`
	res, err := sh.Sh(line, "")
	if err != nil || res.Code != 0 {
		f.openf(f.out, sh.OnHost(line, false), "cannot confirm backup cleanup: %s", whyOf(res, err))
	}
}

// Count the WAL as well as the database while the server is running.
// Measure free space where the backup will land, even on a separate mount.
const backupSpace = `set -e
cd "` + serverDir + `"
if test -d backups; then df -Pk backups; else df -Pk .; fi
du -sk control.db
if test -f control.db-wal; then du -sk control.db-wal; fi
if test -d archive; then du -sk archive; fi`

const kibPerGiB = 1 << 20

func (f *fleet) checkBackupSpace() error {
	sh := f.shell(f.server).Timed(f.d.Context, f.timing(f.server.Name), "check backup space")
	res, err := sh.Sh(backupSpace, "")
	if err != nil || res.Code != 0 {
		return fmt.Errorf("cannot check disk space: %s", whyOf(res, err))
	}
	lines := res.Lines()
	if len(lines) < 3 {
		return fmt.Errorf("incomplete disk usage: %q", res.Out)
	}
	fields := strings.Fields(lines[1])
	if len(fields) < 6 {
		return fmt.Errorf("invalid free space: %q", lines[1])
	}
	free, err := strconv.ParseUint(fields[3], 10, 64)
	if err != nil {
		return err
	}
	size, err := diskUsage(lines[2:])
	if err != nil {
		return err
	}
	if size > free {
		return fmt.Errorf("need %d KiB for the database and archive, only %d KiB free", size, free)
	}
	// Round up before converting to a duration, saturating at its maximum.
	minutes := 5 + (size+kibPerGiB-1)/kibPerGiB
	f.backupLimit = time.Duration(math.MaxInt64)
	if minutes <= math.MaxInt64/uint64(time.Minute) {
		f.backupLimit = time.Duration(minutes) * time.Minute
	}
	return nil
}

func diskUsage(lines []string) (uint64, error) {
	var total uint64
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return 0, fmt.Errorf("invalid disk usage: %q", line)
		}
		kib, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil || kib > math.MaxInt64-total {
			return 0, fmt.Errorf("invalid disk usage: %q", line)
		}
		total += kib
	}
	return total, nil
}

// Measure the finished copy after the restart, outside the outage.
func (f *fleet) backupSize() (uint64, error) {
	line := fmt.Sprintf(`set -e
cd "%s"
du -sk %s.db
if test -d %s.db.archive; then du -sk %s.db.archive; fi`, backupDir, f.stamp, f.stamp, f.stamp)
	sh := f.shell(f.server).Timed(f.d.Context, f.timing(f.server.Name), "measure backup")
	res, err := sh.Sh(line, "")
	if err != nil || res.Code != 0 {
		return 0, fmt.Errorf("%s", whyOf(res, err))
	}
	return diskUsage(res.Lines())
}
