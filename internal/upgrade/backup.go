package upgrade

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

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
