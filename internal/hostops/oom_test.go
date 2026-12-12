package hostops

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

// journalLine is one `journalctl -o json` entry.
func journalLine(id string, at time.Time, extra string) string {
	return fmt.Sprintf(`{"MESSAGE_ID":%q,"__REALTIME_TIMESTAMP":"%d"%s}`, id, at.UnixMicro(), extra)
}

func stopLine(at time.Time, peak int) string {
	return journalLine(journalConsumed, at, fmt.Sprintf(`,"MEMORY_PEAK":"%d"`, peak))
}

// unitFake answers systemctl show and journalctl for one run's scope: the
// show output, the journal, and an error for each tool that is absent.
func unitFake(unit, show, journal string, showErr, journalErr error) (session.Runner, *[]string) {
	var calls []string
	return func(name string, args ...string) (string, error) {
		calls = append(calls, name)
		if !strings.Contains(strings.Join(args, " "), unit) {
			return "", errors.New("unexpected " + name + " " + strings.Join(args, " "))
		}
		switch name {
		case "systemctl":
			return show, showErr
		case "journalctl":
			return journal, journalErr
		}
		return "", errors.New("unexpected " + name)
	}, &calls
}

func TestOOMOfReadsAnEndedScopesResultAndPeak(t *testing.T) {
	stop := fixedNow()
	run := session.Run{Record: session.Record{RunID: "r-1-a"}}
	unit := session.PaneUnit("r-1-a")
	oom := func(peak int64) *RunOOM { return &RunOOM{Result: ResultOOMKill, MemoryPeak: peak} }
	for _, tc := range []struct {
		name       string
		show       string
		journal    string
		showErr    error
		journalErr error
		want       *RunOOM
		calls      []string
	}{
		{"a failed unit that lingers", "Result=oom-kill\nMemoryPeak=67108864\n", "", nil, errors.New("unused"), oom(64 << 20), []string{"systemctl"}},
		{"an infinite peak is unknown", "Result=oom-kill\nMemoryPeak=18446744073709551615\n", "", nil, nil, oom(0), []string{"systemctl"}},
		{"an unset peak is unknown", "Result=oom-kill\nMemoryPeak=[not set]\n", "", nil, nil, oom(0), []string{"systemctl"}},
		{"a unit that is gone, the journal's kill and peak", "Result=success\nMemoryPeak=[not set]\n",
			journalLine(journalOOMKill, stop.Add(-time.Second), "") + "\n" + stopLine(stop, 3<<30) + "\n", nil, nil, oom(3 << 30), []string{"systemctl", "journalctl"}},
		{"systemctl absent, the journal still answers", "", journalLine(journalOOMKill, stop, "") + "\n" + stopLine(stop, 1<<20) + "\n",
			errors.New("not found"), nil, oom(1 << 20), []string{"systemctl", "journalctl"}},
		{"a kill with no stop line has no peak", "", journalLine(journalOOMKill, stop, "") + "\n", nil, nil, oom(0), []string{"systemctl", "journalctl"}},
		{"a kill long before the stop spared the window", "", journalLine(journalOOMKill, stop.Add(-time.Hour), "") + "\n" + stopLine(stop, 1<<20) + "\n", nil, nil, nil, []string{"systemctl", "journalctl"}},
		{"the newest of several kills decides", "", journalLine(journalOOMKill, stop.Add(-time.Hour), "") + "\n" + journalLine(journalOOMKill, stop.Add(-time.Second), "") + "\n" + stopLine(stop, 5) + "\n", nil, nil, oom(5), []string{"systemctl", "journalctl"}},
		{"a plain exit", "Result=success\n", journalLine("39f53479d3a045ac8e11786248231fbf", stop, "") + "\n" + stopLine(stop, 1<<20) + "\n", nil, nil, nil, []string{"systemctl", "journalctl"}},
		{"another failure result", "Result=timeout\n", "not json\n\n" + stopLine(stop, 1), nil, nil, nil, []string{"systemctl", "journalctl"}},
		{"no journal to read", "Result=success\n", "", nil, errors.New("no journal"), nil, []string{"systemctl", "journalctl"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exec, calls := unitFake(unit, tc.show, tc.journal, tc.showErr, tc.journalErr)
			if got := (Deps{Exec: exec}).oomOf("linux", run); !reflect.DeepEqual(got, tc.want) || !reflect.DeepEqual(*calls, tc.calls) {
				t.Errorf("got %+v after %v, want %+v after %v", got, *calls, tc.want, tc.calls)
			}
		})
	}
}

// Without systemd's scope there is nothing to read: macOS, and a run whose ID
// cannot name a unit.
func TestOOMOfReadsNothingOffLinuxOrWithoutAUnit(t *testing.T) {
	exec, calls := unitFake("", "Result=oom-kill\n", "", nil, nil)
	for _, tc := range []struct{ goos, id string }{{"darwin", "r-1-a"}, {"linux", ""}, {"linux", "bad/id"}} {
		if got := (Deps{Exec: exec}).oomOf(tc.goos, session.Run{Record: session.Record{RunID: tc.id}}); got != nil || len(*calls) != 0 {
			t.Errorf("%+v: got %+v after %v", tc, got, *calls)
		}
	}
}

// status reports the result for an ended run whose log is recent, and reads
// nothing for a live window, an old run or one with no log.
func TestStatusReportsAnEndedRunsOOM(t *testing.T) {
	h := newHome(t, "mac")
	tm := &tmuxFake{serverPid: "42", windows: []string{"@1 %1 0 r-live"}}
	now := fixedNow()
	ended := writeRun(t, h, session.Record{RunID: "r-ended-a", Name: "r-ended", Harness: Claude, Spawned: now})
	old := writeRun(t, h, session.Record{RunID: "r-old-a", Name: "r-old", Harness: Claude, Spawned: now})
	live := writeRun(t, h, session.Record{RunID: "r-live-a", Name: "r-live", Harness: Claude, Spawned: now})
	writeLog(t, ended, "tail\n", now.Add(-time.Minute))
	writeLog(t, old, "tail\n", now.Add(-2*time.Hour))
	writeLog(t, live, "tail\n", now)
	var asked []string
	exec := func(name string, args ...string) (string, error) {
		if name == "systemctl" || name == "journalctl" {
			asked = append(asked, strings.Join(args, " "))
			return "Result=oom-kill\nMemoryPeak=2147483648\n", nil
		}
		return statusFixtureExec(h.dir, agentsFake("[]", nil))(name, args...)
	}
	got, err := ReadStatus(Deps{Tmux: tm.tmux(), Home: h.dir, Exec: exec, Now: fixedNow})
	if err != nil {
		t.Fatal(err)
	}
	oomOfRun := map[string]*RunOOM{}
	for _, r := range got.Runs {
		oomOfRun[r.Name] = r.OOM
	}
	want := map[string]*RunOOM{"r-ended": nil, "r-old": nil, "r-live": nil}
	if runtime.GOOS == "linux" {
		want["r-ended"] = &RunOOM{Result: ResultOOMKill, MemoryPeak: 2 << 30}
	}
	if !reflect.DeepEqual(oomOfRun, want) {
		t.Errorf("runs' OOM %+v, want %+v (asked %v)", oomOfRun, want, asked)
	}
}

// A scope the kernel OOM-kills a process in, under the user's systemd
// manager, reads back as an OOM kill with its memory peak: while the failed
// unit lingers, and from the journal once it is gone.
func TestRealScopeOOMKillReadsBack(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd scopes are Linux's")
	}
	for _, policy := range []string{"stop", "continue"} {
		t.Run(policy, func(t *testing.T) {
			id := fmt.Sprintf("oomstatus-%s-%d-%d", policy, os.Getpid(), time.Now().UnixNano())
			unit := session.PaneUnit(id)
			cmd := exec.Command("systemd-run", "--user", "--scope", "--quiet", "--unit="+unit, "-p", "OOMPolicy="+policy,
				"-p", "MemoryMax=64M", "-p", "MemorySwapMax=0", "/bin/sh", "-c", `x=a; while :; do x=$x$x; done`)
			out, err := cmd.CombinedOutput()
			// systemd-run runs the shell as the scope's own process, so the
			// kernel's kill is the shell's signal.
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGKILL {
				t.Skipf("no systemd user manager is reachable, or it did not cap the scope's memory: %v: %s", err, strings.TrimSpace(string(out)))
			}
			t.Cleanup(func() { _ = exec.Command("systemctl", "--user", "reset-failed", unit).Run() })
			d := Deps{Exec: session.Exec}
			var got *RunOOM
			deadline := time.Now().Add(20 * time.Second)
			for time.Now().Before(deadline) {
				if got = d.oomOf("linux", session.Run{Record: session.Record{RunID: id}}); got != nil {
					break
				}
				time.Sleep(200 * time.Millisecond)
			}
			if got == nil {
				t.Fatalf("the scope %s was killed for memory, but no OOM kill reads back", unit)
			}
			// A failed unit keeps its peak. A scope that ends in success under
			// OOMPolicy=continue leaves only the journal, which logs the peak
			// of some stops and not of others.
			if got.Result != ResultOOMKill || got.MemoryPeak > 128<<20 || policy == "stop" && got.MemoryPeak <= 0 {
				t.Errorf("got %+v, want %s with a peak up to its 64M cap", got, ResultOOMKill)
			}
		})
	}
}
