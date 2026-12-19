package timings

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseLoad(t *testing.T) {
	for in, want := range map[string]float64{"{ 2.31 2.10 1.98 }\n": 2.31, "0.52 0.58 0.59 1/389 12345\n": 0.52} {
		if got, err := parseLoad(in); err != nil || got != want {
			t.Errorf("parseLoad(%q) = %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "{ }", "load: high"} {
		if _, err := parseLoad(in); err == nil {
			t.Errorf("parseLoad(%q): want an error", in)
		}
	}
}

func TestParseTop(t *testing.T) {
	out := "  0.0   1 /sbin/launchd\n 12.5 200 /usr/bin/go test\n 99.0 300 java\nbad line\n x 4 y\n 50.0 400 /a/b/c.test\n"
	want := []string{"99% 300 java", "50% 400 c.test"}
	if got := parseTop(out, 2); !reflect.DeepEqual(got, want) {
		t.Errorf("parseTop = %q", got)
	}
}

func TestOSProbe(t *testing.T) {
	var ran []string
	p := OSProbe{
		GOOS: "darwin",
		Run: func(_, name string, args ...string) (string, error) {
			ran = append(ran, name)
			if name == "sysctl" {
				return "{ 3.00 2.00 1.00 }", nil
			}
			return " 10.0 7 go\n", nil
		},
		ReadFile: func(string) ([]byte, error) { return []byte("1.25 1 1 1/2 3\n"), nil },
	}
	if v, err := p.Load(); err != nil || v != 3 {
		t.Errorf("darwin Load = %v, %v", v, err)
	}
	if top, err := p.Top(5); err != nil || len(top) != 1 {
		t.Errorf("Top = %v, %v", top, err)
	}
	p.GOOS = "linux"
	if v, err := p.Load(); err != nil || v != 1.25 {
		t.Errorf("linux Load = %v, %v", v, err)
	}
	if !reflect.DeepEqual(ran, []string{"sysctl", "ps"}) {
		t.Errorf("ran %v", ran)
	}

	fail := errors.New("no")
	p = OSProbe{GOOS: "linux", ReadFile: func(string) ([]byte, error) { return nil, fail },
		Run: func(string, string, ...string) (string, error) { return "", fail }}
	if _, err := p.Load(); err == nil {
		t.Error("linux read failure: want an error")
	}
	p.GOOS = "darwin"
	if _, err := p.Load(); err == nil {
		t.Error("sysctl failure: want an error")
	}
	if _, err := p.Top(1); err == nil {
		t.Error("ps failure: want an error")
	}
}

func TestTimedExec(t *testing.T) {
	if _, err := exec.LookPath("sleep"); err != nil {
		t.Skip("no sleep")
	}
	if out, err := TimedExec(time.Minute)("", "echo", "hi"); err != nil || out != "hi\n" {
		t.Errorf("echo = %q, %v", out, err)
	}
	if _, err := TimedExec(10*time.Millisecond)("", "sleep", "30"); err == nil || !strings.Contains(err.Error(), "deadline") {
		t.Errorf("a hung command was not stopped: %v", err)
	}
}

func TestMarkersCountOtherLiveRuns(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	if n := otherRuns(dir, 1, nil, now); n != 0 {
		t.Errorf("no markers: %d", n)
	}
	for _, pid := range []int{1, 2, 3} {
		if _, err := mark(dir, pid); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(activeDir(dir), "junk"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	alive := func(pid int) bool { return pid == 2 }
	if n := otherRuns(dir, 1, alive, now); n != 1 {
		t.Errorf("otherRuns = %d, want 1", n)
	}
	// A killed gate's marker stops beating; its reused process id is alive.
	old := now.Add(-MarkerStale - time.Second)
	if err := os.Chtimes(filepath.Join(activeDir(dir), "2"), old, old); err != nil {
		t.Fatal(err)
	}
	if n := otherRuns(dir, 1, alive, now); n != 0 {
		t.Errorf("a stale marker counted: %d", n)
	}
	if _, err := os.Stat(filepath.Join(activeDir(dir), "2")); !os.IsNotExist(err) {
		t.Errorf("a stale marker survived: %v", err)
	}
	if _, err := os.Stat(filepath.Join(activeDir(dir), "3")); !os.IsNotExist(err) {
		t.Errorf("a dead run's marker survived: %v", err)
	}
	if _, err := mark(filepath.Join(dir, "active", "1"), 4); err == nil {
		t.Error("marker under a file: want an error")
	}
	if !ProcessAlive(os.Getpid()) {
		t.Error("this process is not alive")
	}
}
