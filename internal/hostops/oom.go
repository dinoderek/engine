package hostops

import (
	"bufio"
	"encoding/json"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

// ResultOOMKill is the unit result systemd records when the kernel's OOM
// killer kills a process of the unit.
const ResultOOMKill = "oom-kill"

// RunOOM is an ended run's session scope that systemd recorded an OOM kill
// in, close to the scope's end: the run's window died of it, or of the
// failure it caused.
type RunOOM struct {
	// Result is the unit's systemd result, always ResultOOMKill.
	Result string `json:"result"`
	// MemoryPeak is the most memory the scope held, in bytes, or zero when
	// systemd did not say.
	MemoryPeak int64 `json:"memory_peak,omitempty"`
}

// oomDeathWithin is how far from its scope's end an OOM kill still counts
// as the window's death. The scope keeps running after an OOM kill that
// spared its harness, so an earlier one says nothing of how the window died.
const oomDeathWithin = 30 * time.Second

// The journal's message IDs for a kill by the kernel's OOM killer in a unit,
// and for the accounting line a unit logs as it stops.
const (
	journalOOMKill  = "fe6faa94e7774663a0da52717891d8ef"
	journalConsumed = "ae8f7b866b0347b9af31fe1c80b127c0"
)

// oomOf reads, as the user's systemd manager says it, whether the OOM
// killer ended run r's scope, whose window's pane log was last written at
// logged: the user journal's kill line, within oomDeathWithin of the scope's
// stop line or, when it has none, of that last write. The unit's own peak
// fills in a journal without one while a failed unit lingers. Without a
// journal, a lingering failed unit's own result answers. Not on Linux,
// without systemd or with neither to read, it returns nil: the death stays a
// plain one.
func (d Deps) oomOf(goos string, r session.Run, logged time.Time) *RunOOM {
	unit := session.PaneUnit(r.Record.RunID)
	if goos != "linux" || unit == "" || d.Exec == nil {
		return nil
	}
	journal, err := d.Exec("journalctl", "--user", "-u", unit, "--no-pager", "-o", "json", "-n", "200")
	var oom *RunOOM
	if err == nil {
		oom = parseJournal(journal, logged)
	}
	if err == nil && oom == nil {
		return nil
	}
	if err == nil && oom.MemoryPeak > 0 {
		return oom
	}
	shown, showErr := d.Exec("systemctl", "--user", "show", unit, "-p", "Result", "-p", "MemoryPeak")
	lingering := parseUnitShow(shown)
	switch {
	case showErr != nil || lingering == nil:
		return oom
	case oom == nil:
		return lingering
	}
	oom.MemoryPeak = lingering.MemoryPeak
	return oom
}

// parseUnitShow reads `systemctl show -p Result -p MemoryPeak`: the OOM
// result with its peak, or nil for any other result.
func parseUnitShow(out string) *RunOOM {
	props := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			props[k] = v
		}
	}
	if props["Result"] != ResultOOMKill {
		return nil
	}
	return &RunOOM{Result: ResultOOMKill, MemoryPeak: byteCount(props["MemoryPeak"])}
}

// byteCount is a systemd byte count, zero when it is unset, unknown or
// infinity.
func byteCount(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// journalEntry is the part of a journal line, in JSON output, that matters.
type journalEntry struct {
	ID         string `json:"MESSAGE_ID"`
	MemoryPeak string `json:"MEMORY_PEAK"`
	Realtime   string `json:"__REALTIME_TIMESTAMP"`
}

// parseJournal reads a unit's journal, one JSON entry a line. It is the OOM
// result when the unit logged a kill within oomDeathWithin of its stop line,
// or of logged, the last write of its window's pane log, when it has no stop
// line: the harness redraws every second, so that tracks the window's death.
func parseJournal(out string, logged time.Time) *RunOOM {
	var killed, stopped time.Time
	var peak int64
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var e journalEntry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		at := journalTime(e.Realtime)
		switch e.ID {
		case journalOOMKill:
			if at.After(killed) {
				killed = at
			}
		case journalConsumed:
			stopped, peak = at, byteCount(e.MemoryPeak)
		}
	}
	anchor := stopped
	if anchor.IsZero() {
		anchor = logged
	}
	if killed.IsZero() || anchor.Sub(killed).Abs() > oomDeathWithin {
		return nil
	}
	return &RunOOM{Result: ResultOOMKill, MemoryPeak: peak}
}

// journalTime is a journal entry's timestamp, microseconds since the epoch,
// or the zero time when it has none.
func journalTime(micros string) time.Time {
	n, err := strconv.ParseInt(micros, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.UnixMicro(n)
}

// readOOM is what listRuns asks for a run with no live window: its OOM
// result, for a run whose pane log was written within PaneTailAge, so a
// host's older runs cost no read.
func (d Deps) readOOM(r session.Run) *RunOOM {
	logged, ok := logWrite(d.clock(), r.Dir)
	if !ok {
		return nil
	}
	return d.oomOf(runtime.GOOS, r, logged)
}
