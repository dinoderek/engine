package timings

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/dinoderek/engine/devtools/internal/repo"
)

// ProbeTimeout bounds each probe command, so a hung one cannot hang the gate.
const ProbeTimeout = 5 * time.Second

// TimedExec is a repo.Runner whose commands are killed after timeout.
func TimedExec(timeout time.Duration) repo.Runner {
	return func(dir, name string, args ...string) (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		cmd := exec.CommandContext(ctx, name, args...)
		cmd.Dir = dir
		out, err := cmd.Output()
		if ctx.Err() != nil {
			return string(out), fmt.Errorf("%s: %w", name, ctx.Err())
		}
		return string(out), err
	}
}

// Probe reads the host's load.
type Probe interface {
	Load() (float64, error)      // the 1-minute load average
	Top(n int) ([]string, error) // the n busiest processes, "%cpu pid command"
}

// OSProbe reads load from /proc/loadavg on Linux and sysctl elsewhere
// (macOS), and processes from ps.
type OSProbe struct {
	Run      repo.Runner
	GOOS     string
	ReadFile func(string) ([]byte, error)
}

// Load returns the 1-minute load average.
func (p OSProbe) Load() (float64, error) {
	if p.GOOS == "linux" {
		data, err := p.ReadFile("/proc/loadavg")
		if err != nil {
			return 0, err
		}
		return parseLoad(string(data))
	}
	out, err := p.Run("", "sysctl", "-n", "vm.loadavg")
	if err != nil {
		return 0, err
	}
	return parseLoad(out)
}

// Top returns the n processes using the most CPU.
func (p OSProbe) Top(n int) ([]string, error) {
	out, err := p.Run("", "ps", "-Ao", "pcpu=,pid=,comm=")
	if err != nil {
		return nil, err
	}
	return parseTop(out, n), nil
}

// parseLoad reads the first number of "0.52 0.58 0.59 …" or macOS's
// "{ 0.52 0.58 0.59 }".
func parseLoad(s string) (float64, error) {
	for _, f := range strings.Fields(s) {
		if f == "{" {
			continue
		}
		v, err := strconv.ParseFloat(f, 64)
		if err != nil {
			break
		}
		return v, nil
	}
	return 0, fmt.Errorf("no load average in %q", strings.TrimSpace(s))
}

// parseTop keeps the n lines of `ps -Ao pcpu=,pid=,comm=` with the highest
// CPU, each as "%cpu pid command" with the command's base name.
func parseTop(out string, n int) []string {
	type proc struct {
		cpu  float64
		line string
	}
	var procs []proc
	for _, l := range strings.Split(out, "\n") {
		f := strings.Fields(l)
		if len(f) < 3 {
			continue
		}
		cpu, err := strconv.ParseFloat(f[0], 64)
		if err != nil {
			continue
		}
		command := filepath.Base(strings.Join(f[2:], " "))
		procs = append(procs, proc{cpu, fmt.Sprintf("%.0f%% %s %s", cpu, f[1], command)})
	}
	sort.SliceStable(procs, func(i, j int) bool { return procs[i].cpu > procs[j].cpu })
	var top []string
	for i := 0; i < len(procs) && i < n; i++ {
		top = append(top, procs[i].line)
	}
	return top
}

// activeDir holds one file per gate run in progress, named by its process id.
func activeDir(dir string) string { return filepath.Join(dir, "active") }

// mark records that process pid is running a gate run, and returns the
// marker's path.
func mark(dir string, pid int) (string, error) {
	if err := os.MkdirAll(activeDir(dir), 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(activeDir(dir), strconv.Itoa(pid))
	return path, os.WriteFile(path, nil, 0o644)
}

// MarkerStale is how long a marker lives without its run's heartbeat. A
// killed gate cannot remove its marker, and its process id is soon reused.
const MarkerStale = 2 * time.Minute

// otherRuns counts the gate runs in progress other than self, deleting the
// markers of processes that are gone or whose heartbeat stopped.
func otherRuns(dir string, self int, alive func(int) bool, now time.Time) int {
	entries, err := os.ReadDir(activeDir(dir))
	if err != nil {
		return 0
	}
	n := 0
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		info, ierr := e.Info()
		switch {
		case err != nil || pid == self:
		case ierr == nil && now.Sub(info.ModTime()) < MarkerStale && alive(pid):
			n++
		default:
			_ = os.Remove(filepath.Join(activeDir(dir), e.Name()))
		}
	}
	return n
}

// ProcessAlive reports whether a process with this id exists.
func ProcessAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
