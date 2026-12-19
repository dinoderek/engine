package hostops

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

// BusyLoadPerCPU is the 1-minute load per CPU above which a load sample also
// names the busiest processes, and TopProcesses how many it names.
const (
	BusyLoadPerCPU = 1.5
	TopProcesses   = 5
)

// LoadSample is how busy the host was at At, by its own clock: the 1-minute
// load average, the CPU count and, when the load per CPU passed
// BusyLoadPerCPU, the busiest processes, busiest first. A busy sample whose
// process list could not be read has none.
type LoadSample struct {
	At    time.Time `json:"at"`
	Load1 float64   `json:"load1"`
	CPUs  int       `json:"cpus"`
	Top   []Process `json:"top,omitempty"`
}

// Process is one process of a busy sample: its share of one CPU, in
// percent, as ps reports it, its ID and its command.
type Process struct {
	CPU     float64 `json:"cpu"`
	PID     int     `json:"pid"`
	Command string  `json:"command"`
}

// SampleLoad takes one load sample through run, on a host of system goos
// with cpus CPUs, stamped now: /proc/loadavg on Linux, `sysctl -n
// vm.loadavg` on macOS, and `ps` for a busy host's processes. Another
// system, a CPU count below one, or a load that cannot be read is an error.
func SampleLoad(run session.Runner, goos string, cpus int, now time.Time) (LoadSample, error) {
	if run == nil {
		return LoadSample{}, errors.New("load sample: no runner")
	}
	if cpus < 1 {
		return LoadSample{}, fmt.Errorf("load sample: %d CPUs", cpus)
	}
	var load float64
	var err error
	switch goos {
	case "linux":
		load, err = readLoad(run, parseLoadavg, "cat", "/proc/loadavg")
	case "darwin":
		load, err = readLoad(run, parseVMLoadavg, "sysctl", "-n", "vm.loadavg")
	default:
		err = fmt.Errorf("load sample: unsupported on %s", goos)
	}
	if err != nil {
		return LoadSample{}, err
	}
	s := LoadSample{At: now.UTC(), Load1: load, CPUs: cpus}
	if load/float64(cpus) > BusyLoadPerCPU {
		if out, err := run("ps", "-Ao", "pcpu=,pid=,comm="); err == nil {
			s.Top = busiest(parsePS(out), TopProcesses)
		}
	}
	return s, nil
}

// loadSample is status's sample of this host, or nil when it cannot be
// taken: a failed probe never fails status.
func (d Deps) loadSample(goos string, cpus int) *LoadSample {
	if d.Exec == nil {
		return nil
	}
	s, err := SampleLoad(d.Exec, goos, cpus, d.clock())
	if err != nil {
		return nil
	}
	return &s
}

// goos is the system the probes read for: d.GOOS, else this process's.
func (d Deps) goos() string { return cmp.Or(d.GOOS, runtime.GOOS) }

// cpus is the host's CPU count: d.CPUs, else this process's.
func (d Deps) cpus() int { return cmp.Or(d.CPUs, runtime.NumCPU()) }

func readLoad(run session.Runner, parse func(string) (float64, error), name string, args ...string) (float64, error) {
	out, err := run(name, args...)
	if err != nil {
		return 0, fmt.Errorf("load sample: %w", err)
	}
	return parse(out)
}

// parseLoadavg reads the 1-minute load average from /proc/loadavg, as
// "0.52 0.58 0.59 1/1234 5678".
func parseLoadavg(out string) (float64, error) {
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return 0, errors.New("load sample: /proc/loadavg is empty")
	}
	return parseLoad(fields[0])
}

// parseVMLoadavg reads the 1-minute load average from `sysctl -n
// vm.loadavg`, as "{ 1.23 1.45 1.67 }".
func parseVMLoadavg(out string) (float64, error) {
	fields := strings.Fields(out)
	if len(fields) < 2 || fields[0] != "{" {
		return 0, fmt.Errorf("load sample: vm.loadavg reads %q", strings.TrimSpace(out))
	}
	return parseLoad(fields[1])
}

func parseLoad(field string) (float64, error) {
	load, err := strconv.ParseFloat(field, 64)
	if err != nil || load < 0 || math.IsInf(load, 0) || math.IsNaN(load) {
		return 0, fmt.Errorf("load sample: load average %q", field)
	}
	return load, nil
}

// parsePS reads `ps -Ao pcpu=,pid=,comm=`, a process a line as "<percent>
// <pid> <command>", the command possibly holding spaces. A line it cannot
// read is skipped.
func parsePS(out string) []Process {
	var procs []Process
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		cpu, err := strconv.ParseFloat(fields[0], 64)
		if err != nil || cpu < 0 || math.IsInf(cpu, 0) || math.IsNaN(cpu) {
			continue
		}
		pid, err := strconv.Atoi(fields[1])
		if err != nil || pid < 0 {
			continue
		}
		rest := strings.TrimSpace(line)
		rest = strings.TrimSpace(rest[len(fields[0]):])
		rest = strings.TrimSpace(rest[len(fields[1]):])
		procs = append(procs, Process{CPU: cpu, PID: pid, Command: rest})
	}
	return procs
}

// busiest are the n processes of procs that use the most CPU, busiest
// first, the lower process ID first on a tie.
func busiest(procs []Process, n int) []Process {
	slices.SortStableFunc(procs, func(a, b Process) int {
		return cmp.Or(cmp.Compare(b.CPU, a.CPU), cmp.Compare(a.PID, b.PID))
	})
	return procs[:min(n, len(procs))]
}
