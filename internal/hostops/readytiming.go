package hostops

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

var readyOperations = []string{
	"git clone", "git fetch", "git default-branch lookup",
	"git config", "git checkout", "git rev-parse", "git worktree",
	GHCheck, DoctorCheck,
}

// ReadyTimingLine identifies a safe progress record for the requested host
// and repo among the SSH process's stderr lines.
func ReadyTimingLine(line, host, repo string) bool {
	event, tail, ok := strings.Cut(line, " ")
	if !ok {
		return false
	}
	for _, op := range readyOperations {
		label := fmt.Sprintf("%q host=%q repo=%q", op, host, repo)
		if event == "begin" && tail == label {
			return true
		}
		if rest, ok := strings.CutPrefix(tail, label+" elapsed="); event == "end" && ok {
			elapsed, status, ok := strings.Cut(rest, " outcome=")
			_, err := time.ParseDuration(elapsed)
			return ok && err == nil && slices.Contains([]string{"ok", "failed", "timeout", "interrupted", "skipped"}, status)
		}
	}
	return false
}
