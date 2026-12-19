package hostops

import (
	"strconv"
	"strings"
)

// memoryAvailable is how much memory this host can give new work without
// swapping, in bytes: the kernel's MemAvailable estimate, on Linux only.
// Zero is unknown: another system, or a /proc/meminfo that cannot be read
// or holds no such line.
func (d Deps) memoryAvailable(goos string) int64 {
	if goos != "linux" || d.Exec == nil {
		return 0
	}
	out, err := d.Exec("cat", "/proc/meminfo")
	if err != nil {
		return 0
	}
	return parseMeminfo(out)
}

// parseMeminfo reads MemAvailable, in kB, from /proc/meminfo, as bytes; zero
// when it has none.
func parseMeminfo(out string) int64 {
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "MemAvailable:" {
			continue
		}
		kb, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || kb < 0 {
			return 0
		}
		return kb * 1024
	}
	return 0
}
