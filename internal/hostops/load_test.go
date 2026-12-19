package hostops

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

// loadFake answers the load probe's commands from outs, keyed by the whole
// command line; any other command fails.
func loadFake(outs map[string]string) session.Runner {
	return func(name string, args ...string) (string, error) {
		line := strings.Join(append([]string{name}, args...), " ")
		out, ok := outs[line]
		if !ok {
			return "", errors.New("unexpected " + line)
		}
		return out, nil
	}
}

const (
	procLoadavg = "cat /proc/loadavg"
	vmLoadavg   = "sysctl -n vm.loadavg"
	psBusiest   = "ps -Ao pcpu=,pid=,comm="
)

func TestParseLoadavgReadsTheOneMinuteLoad(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, out string
		want      float64
		ok        bool
	}{
		{"loadavg", "0.52 0.58 0.59 1/1234 5678\n", 0.52, true},
		{"idle", "0.00 0.01 0.05 1/90 12\n", 0, true},
		{"empty", "", 0, false},
		{"garbled", "lots 0.58 0.59 1/1234 5678\n", 0, false},
		{"negative", "-1.0 0.58 0.59 1/1234 5678\n", 0, false},
		{"not a number", "NaN 0.58 0.59 1/1234 5678\n", 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseLoadavg(c.out)
			if (err == nil) != c.ok || got != c.want {
				t.Errorf("parseLoadavg(%q) = %v, %v; want %v, ok %v", c.out, got, err, c.want, c.ok)
			}
		})
	}
}

func TestParseVMLoadavgReadsTheOneMinuteLoad(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, out string
		want      float64
		ok        bool
	}{
		{"sysctl", "{ 1.23 1.45 1.67 }\n", 1.23, true},
		{"empty", "", 0, false},
		{"no brace", "1.23 1.45 1.67\n", 0, false},
		{"brace only", "{ }\n", 0, false},
		{"garbled", "{ lots 1.45 1.67 }\n", 0, false},
		{"infinite", "{ +Inf 1.45 1.67 }\n", 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseVMLoadavg(c.out)
			if (err == nil) != c.ok || got != c.want {
				t.Errorf("parseVMLoadavg(%q) = %v, %v; want %v, ok %v", c.out, got, err, c.want, c.ok)
			}
		})
	}
}

// ps names each process by its percent, ID and command, the command kept
// whole with its spaces; a line it cannot read is skipped.
func TestParsePSReadsPercentPIDAndCommand(t *testing.T) {
	t.Parallel()
	out := "  98.5   412 /usr/bin/go\n" +
		" 12.0 77 /Applications/Google Chrome.app/Contents/MacOS/Google Chrome\n" +
		"\n" +
		"lots 12 broken\n" +
		"  1.0 notapid broken\n" +
		"  2.0 13\n" +
		" -1.0 14 negative\n" +
		"  0.0     1 launchd\n"
	want := []Process{
		{CPU: 98.5, PID: 412, Command: "/usr/bin/go"},
		{CPU: 12, PID: 77, Command: "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"},
		{CPU: 0, PID: 1, Command: "launchd"},
	}
	if got := parsePS(out); !reflect.DeepEqual(got, want) {
		t.Errorf("parsePS:\n got %+v\nwant %+v", got, want)
	}
	if got := parsePS(""); got != nil {
		t.Errorf("parsePS of nothing: %+v", got)
	}
}

func TestBusiestKeepsTheTopProcessesBusiestFirst(t *testing.T) {
	t.Parallel()
	procs := []Process{{CPU: 1, PID: 1}, {CPU: 50, PID: 9}, {CPU: 50, PID: 3}, {CPU: 7, PID: 4}}
	want := []Process{{CPU: 50, PID: 3}, {CPU: 50, PID: 9}, {CPU: 7, PID: 4}}
	if got := busiest(procs, 3); !reflect.DeepEqual(got, want) {
		t.Errorf("busiest: %+v, want %+v", got, want)
	}
	if got := busiest(nil, 5); len(got) != 0 {
		t.Errorf("busiest of none: %+v", got)
	}
}

// The probe reads each system's own source, and lists processes only when
// the load per CPU passes the threshold.
func TestSampleLoadOnLinuxAndMacOS(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 19, 20, 15, 0, 0, time.FixedZone("x", 3600))
	ps := "10.0 1 a\n90.0 2 b\n30.0 3 c\n20.0 4 d\n80.0 5 e\n70.0 6 f\n"
	top := []Process{{90, 2, "b"}, {80, 5, "e"}, {70, 6, "f"}, {30, 3, "c"}, {20, 4, "d"}}
	cases := []struct {
		name string
		goos string
		cpus int
		outs map[string]string
		want LoadSample
	}{
		{"linux quiet", "linux", 4, map[string]string{procLoadavg: "6.00 1 1 1/2 3\n", psBusiest: ps},
			LoadSample{At: at.UTC(), Load1: 6, CPUs: 4}},
		{"linux busy", "linux", 4, map[string]string{procLoadavg: "6.04 1 1 1/2 3\n", psBusiest: ps},
			LoadSample{At: at.UTC(), Load1: 6.04, CPUs: 4, Top: top}},
		{"macos quiet", "darwin", 8, map[string]string{vmLoadavg: "{ 2.50 1 1 }\n", psBusiest: ps},
			LoadSample{At: at.UTC(), Load1: 2.5, CPUs: 8}},
		{"macos busy", "darwin", 8, map[string]string{vmLoadavg: "{ 12.50 1 1 }\n", psBusiest: ps},
			LoadSample{At: at.UTC(), Load1: 12.5, CPUs: 8, Top: top}},
		{"busy without ps", "darwin", 1, map[string]string{vmLoadavg: "{ 3.00 1 1 }\n"},
			LoadSample{At: at.UTC(), Load1: 3, CPUs: 1}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			got, err := SampleLoad(loadFake(c.outs), c.goos, c.cpus, at)
			if err != nil || !reflect.DeepEqual(got, c.want) {
				t.Errorf("SampleLoad = %+v, %v; want %+v", got, err, c.want)
			}
		})
	}
}

func TestSampleLoadFailsWithoutALoad(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 19, 20, 15, 0, 0, time.UTC)
	ok := map[string]string{procLoadavg: "1.0 1 1 1/2 3\n", vmLoadavg: "{ 1.0 1 1 }\n"}
	cases := []struct {
		name string
		run  session.Runner
		goos string
		cpus int
	}{
		{"no runner", nil, "linux", 4},
		{"no CPUs", loadFake(ok), "linux", 0},
		{"another system", loadFake(ok), "windows", 4},
		{"unreadable", loadFake(nil), "linux", 4},
		{"garbled", loadFake(map[string]string{vmLoadavg: "nothing"}), "darwin", 4},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			if got, err := SampleLoad(c.run, c.goos, c.cpus, at); err == nil {
				t.Errorf("SampleLoad = %+v, want an error", got)
			}
		})
	}
}

// loadOr answers the load probe's commands in outs and passes the rest to
// run.
func loadOr(outs map[string]string, run session.Runner) session.Runner {
	return func(name string, args ...string) (string, error) {
		if out, ok := outs[strings.Join(append([]string{name}, args...), " ")]; ok {
			return out, nil
		}
		return run(name, args...)
	}
}

// status carries the host's load sample on Linux and macOS, its busiest
// processes only above the threshold, and no sample, with no error, when
// the probe fails.
func TestStatusCarriesTheLoadSample(t *testing.T) {
	t.Parallel()
	ps := "55.0 300 go\n5.0 301 tmux\n"
	cases := []struct {
		name string
		goos string
		outs map[string]string
		want *LoadSample
	}{
		{"linux", "linux", map[string]string{procLoadavg: "3.00 1 1 1/2 3\n", psBusiest: ps},
			&LoadSample{At: fixedNow(), Load1: 3, CPUs: 2}},
		{"linux busy", "linux", map[string]string{procLoadavg: "3.10 1 1 1/2 3\n", psBusiest: ps},
			&LoadSample{At: fixedNow(), Load1: 3.1, CPUs: 2, Top: []Process{{55, 300, "go"}, {5, 301, "tmux"}}}},
		{"macos", "darwin", map[string]string{vmLoadavg: "{ 0.75 1 1 }\n", psBusiest: ps},
			&LoadSample{At: fixedNow(), Load1: 0.75, CPUs: 2}},
		{"macos busy", "darwin", map[string]string{vmLoadavg: "{ 9.00 1 1 }\n", psBusiest: ps},
			&LoadSample{At: fixedNow(), Load1: 9, CPUs: 2, Top: []Process{{55, 300, "go"}, {5, 301, "tmux"}}}},
		{"probe fails", "darwin", map[string]string{psBusiest: ps}, nil},
		{"another system", "plan9", map[string]string{vmLoadavg: "{ 9.00 1 1 }\n"}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := newHome(t, "mac")
			tm := &tmuxFake{serverPid: "42", windows: []string{"@1 %1 0 r-1"}}
			d := Deps{Tmux: tm.tmux(), Home: h.dir, Now: fixedNow, GOOS: c.goos, CPUs: 2,
				Exec: loadOr(c.outs, statusFixtureExec(h.dir, agentsFake("[]", nil)))}
			got, err := ReadStatus(d)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got.Load, c.want) {
				t.Errorf("load %+v, want %+v", got.Load, c.want)
			}
		})
	}
}

// An older host's reply has no load field, and a reply without a sample
// writes none.
func TestStatusWireFormOfTheLoadSample(t *testing.T) {
	t.Parallel()
	var old Status
	if err := json.Unmarshal([]byte(`{"slots":1,"windows":[],"runs":[]}`), &old); err != nil || old.Load != nil {
		t.Fatalf("an older reply: %+v, %v", old.Load, err)
	}
	if out, _ := json.Marshal(Status{}); strings.Contains(string(out), `"load"`) {
		t.Errorf("a reply without a sample: %s", out)
	}
	s := Status{Load: &LoadSample{At: fixedNow(), Load1: 1.5, CPUs: 4, Top: []Process{{CPU: 12.5, PID: 7, Command: "go"}}}}
	out, _ := json.Marshal(s)
	if !strings.Contains(string(out), `"load":{"at":"2026-01-02T03:04:05Z","load1":1.5,"cpus":4,"top":[{"cpu":12.5,"pid":7,"command":"go"}]}`) {
		t.Errorf("wire form %s", out)
	}
}
