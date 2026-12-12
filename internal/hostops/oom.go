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

// oomDeathWithin is how long before its scope ended an OOM kill still counts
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
// killer ended run r's scope: the unit's own result while a failed unit
// lingers, else the journal, where an ended scope's kill and memory peak
// stay. Not on Linux, without systemd, or with no journal to read, it
// returns nil: the death stays a plain one.
func (d Deps) oomOf(goos string, r session.Run) *RunOOM {
	unit := session.PaneUnit(r.Record.RunID)
	if goos != "linux" || unit == "" || d.Exec == nil {
		return nil
	}
	if out, err := d.Exec("systemctl", "--user", "show", unit, "-p", "Result", "-p", "MemoryPeak"); err == nil {
		if oom := parseUnitShow(out); oom != nil {
			return oom
		}
	}
	out, err := d.Exec("journalctl", "--user", "-u", unit, "--no-pager", "-o", "json", "-n", "200")
	if err != nil {
		return nil
	}
	return parseJournal(out)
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
// result when the unit logged a kill within oomDeathWithin of its stop; with
// no stop line to compare to, any kill counts, and the peak is unknown.
func parseJournal(out string) *RunOOM {
	var killed, stopped time.Time
	var peak int64
	var seen bool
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
			seen = true
			if at.After(killed) {
				killed = at
			}
		case journalConsumed:
			stopped, peak = at, byteCount(e.MemoryPeak)
		}
	}
	if !seen || !stopped.IsZero() && !killed.IsZero() && stopped.Sub(killed) > oomDeathWithin {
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
	if !recentLog(d.clock(), r.Dir) {
		return nil
	}
	return d.oomOf(runtime.GOOS, r)
}
