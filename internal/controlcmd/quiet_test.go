package controlcmd

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func TestHostQuietParses(t *testing.T) {
	t.Parallel()
	e := Env{In: strings.NewReader(""), Getenv: func(string) string { return "" }}
	for name, c := range map[string]struct {
		args []string
		op   string
		secs int
	}{
		"start": {[]string{"devbox", "--for", "90m", "--why", "Time the gate"}, control.OpHostQuiet, 5400},
		"show":  {[]string{"devbox", "--json"}, control.OpHostQuietShow, 0},
		"end":   {[]string{"--end", "devbox"}, control.OpHostQuietEnd, 0},
	} {
		r, err := Parse(append([]string{"host", "quiet"}, c.args...), e)
		if err != nil || r.Op != c.op || r.ID != "devbox" || r.QuietSeconds != c.secs || r.Key == "" || c.secs > 0 && r.Body != "Time the gate" {
			t.Errorf("%s: %+v, %v", name, r, err)
		}
	}
	for _, args := range [][]string{{}, {"devbox", "mac"}, {"devbox", "--for", "1h"}, {"devbox", "--why", "x"}, {"devbox", "--for", "1h", "--why", "x", "--end"},
		{"devbox", "--for", "4h", "--why", "x"}, {"devbox", "--for", "1ms", "--why", "x"}, {"devbox", "--for", "soon", "--why", "x"}, {"devbox", "--yes"}} {
		if r, err := Parse(append([]string{"host", "quiet"}, args...), e); err == nil {
			t.Errorf("%v parsed as %+v", args, r)
		}
	}
	if !strings.Contains(Usage, quietUsage) || !strings.Contains(hostUsage, quietUsage) {
		t.Error("the usage does not show host quiet")
	}
}

func TestHostQuietStartsShowsAndEndsTheHold(t *testing.T) {
	t.Parallel()
	e, task := moving(t, false)
	out := command(t, e, "host", "quiet", "devbox", "--for", "1h", "--why", "Time the gate").Host
	if out == nil || out.Quiet == nil || out.Quiet.Why != "Time the gate" || len(out.Running) != 1 || !strings.HasSuffix(out.Running[0].Name, task) {
		t.Fatalf("start printed %+v", out)
	}
	if show := command(t, e, "host", "quiet", "devbox").Host; show.Quiet == nil || *show.Quiet != *out.Quiet {
		t.Errorf("show printed %+v", show.Quiet)
	}
	if end := command(t, e, "host", "quiet", "devbox", "--end").Host; end.Quiet != nil || end.QuietEnded == nil {
		t.Errorf("end printed %+v", end)
	}
}

func TestStatusNamesAQuietHold(t *testing.T) {
	t.Parallel()
	row := control.HostRow{Name: "lab", Slots: 1, FreeSlots: 1, Quiet: &control.QuietHold{By: "demo-goal-n9", Until: time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)}}
	const want = "held quiet for demo-goal-n9 until 10:00 UTC"
	var out bytes.Buffer
	if err := renderHostStatus(&out, control.HostStatus{At: fleetAt, Hosts: []control.HostRow{row}}, fleetAt); err != nil || !strings.Contains(out.String(), "lab ("+want+")") {
		t.Errorf("%v\n%s", err, out.String())
	}
	if got := statusHost(control.StatusHost{HostRow: row}); !strings.Contains(got, want) || strings.Contains(got, "work") {
		t.Errorf("the status report: %s", got)
	}
}
