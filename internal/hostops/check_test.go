package hostops

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

// checkTmux plays tmux for the check: the session engine exists, new-window
// opens @7, and the session behind it runs act when its command starts. The
// window stays listed for openPolls polls. A window named GHProbeName opens
// as @8 and, as its command starts, writes ghOut and ghCode to runDir, as gh
// auth status would, unless ghStuck; it is gone at the next listing.
type checkTmux struct {
	runDir    string
	ghCode    int
	ghOut     string
	ghStuck   bool // the probe's gh never finishes: @8 stays listed, alive
	probed    bool
	killedGH  bool
	openPolls int
	dead      bool  // the window's command has exited
	listErr   error // list-windows fails once the session runs
	screen    string
	act       func()
	polls     int
	started   bool
	killed    bool
	command   string
}

func (f *checkTmux) run(_ string, args ...string) (string, error) {
	switch args[0] {
	case "new-window":
		if slices.Contains(args, GHProbeName) {
			return "@8 %8\n", nil
		}
		return "@7 %7\n", nil
	case "respawn-pane":
		if slices.Contains(args, "%8") {
			f.probe()
			return "", nil
		}
		f.started, f.command = true, args[len(args)-1]
		if f.act != nil {
			f.act()
		}
	case "list-windows":
		if f.probed && f.ghStuck && !f.started {
			return "@8 %8 0 " + GHProbeName + "\n", nil
		}
		if !f.started {
			return "@1 %1 0 other\n", nil
		}
		if f.listErr != nil {
			return "", f.listErr
		}
		f.polls++
		if f.dead {
			return "@7 %7 1 " + CheckName + "\n", nil
		}
		if f.polls <= f.openPolls {
			return "@1 %1 0 other\n@7 %7 0 " + CheckName + "\n", nil
		}
		return "@1 %1 0 other\n", nil
	case "capture-pane":
		return f.screen, nil
	case "kill-window":
		if strings.HasSuffix(args[len(args)-1], "@8") {
			f.killedGH = true
			return "", nil
		}
		f.killed = true
	}
	return "", nil
}

// probe is the gh probe's command: gh's output and exit code in the run
// directory.
func (f *checkTmux) probe() {
	f.probed = true
	if f.ghStuck {
		return
	}
	out := f.ghOut
	if out == "" && f.ghCode == 0 {
		out = "github.com\n  ✓ Logged in to github.com account octo (/home/me/.config/gh/hosts.yml)\n"
	}
	_ = os.WriteFile(filepath.Join(f.runDir, ghAuthOut), []byte(out), 0o600)
	_ = os.WriteFile(filepath.Join(f.runDir, ghAuthExit), []byte(strconv.Itoa(f.ghCode)+"\n"), 0o600)
}

func checkDeps(t *testing.T, f *checkTmux) (Deps, home, *int) {
	h := newHome(t, "mac")
	tmp := t.TempDir()
	f.runDir = filepath.Join(h.dir, ".local/share/engine/runs", checkRun)
	sleeps := 0
	d := Deps{Tmux: &session.Tmux{Run: f.run, Bin: "tmux"}, Home: h.dir, Getenv: func(string) string { return "" },
		Now: fixedNow, Sleep: func(time.Duration) { sleeps++ }, CheckTmp: tmp}
	return d, h, &sleeps
}

const checkRun = "check-20260102T030405Z"

func TestCheckPasses(t *testing.T) {
	t.Parallel()
	f := &checkTmux{openPolls: 2}
	d, h, sleeps := checkDeps(t, f)
	f.act = func() { write(t, filepath.Join(d.CheckTmp, "engine-"+checkRun), "ok\ndone\n", 0o600) }
	var out bytes.Buffer
	r, err := Check(d, "", &out)
	if err != nil {
		t.Fatal(err)
	}
	if !r.OK() || r.RunDir != filepath.Join(h.dir, ".local/share/engine/runs", checkRun) || *sleeps != 3 || f.killed || !f.probed || !r.GH.OK {
		t.Errorf("result %+v, sleeps %d, killed %v", r, *sleeps, f.killed)
	}
	for _, want := range []string{"export ENGINE_UNATTENDED=1", "--model haiku-x", "preflight check", filepath.Join(h.dir, ".claude/plugins/cache/engine/skills/engine/SKILL.md")} {
		if !strings.Contains(f.command, want) {
			t.Errorf("command lacks %q:\n%s", want, f.command)
		}
	}
	if _, err := os.Stat(filepath.Join(d.CheckTmp, "engine-"+checkRun)); !os.IsNotExist(err) {
		t.Errorf("marker left behind: %v", err)
	}
	var report bytes.Buffer
	ReportCheck(&report, r)
	if strings.Contains(report.String(), "FAIL") {
		t.Errorf("report:\n%s", report.String())
	}
}

func TestCheckReportsAStallAndDenials(t *testing.T) {
	t.Parallel()
	f := &checkTmux{openPolls: 1 << 30, screen: "Read outside the working directories\n Allow this read?\n\n"}
	d, _, sleeps := checkDeps(t, f)
	f.act = func() {
		runDir := filepath.Join(d.Home, ".local/share/engine/runs", checkRun)
		write(t, filepath.Join(runDir, session.PermissionLog),
			`{"event":"PermissionRequest","tool":"Read","input":{"file_path":"/opt/x"},"decision":"deny"}`+"\n"+
				`{"event":"PermissionDenied","tool":"Bash","input":{"command":"rm"},"decision":"denied by auto mode","reason":"[Destruction]"}`+"\n", 0o600)
	}
	r, err := Check(d, "", &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if r.OK() || r.Closed || r.Finished || !f.killed || !strings.Contains(r.Screen, "Allow this read?") || len(r.Denied) != 2 ||
		*sleeps != int(CheckTimeout/checkPoll) {
		t.Fatalf("result %+v, killed %v, sleeps %d", r, f.killed, *sleeps)
	}
	var report bytes.Buffer
	ReportCheck(&report, r)
	for _, want := range []string{"FAIL the session closed", "Allow this read?", `Read {"file_path":"/opt/x"}: deny`, "(" + "[Destruction])", "would stop"} {
		if !strings.Contains(report.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, report.String())
		}
	}
}

func TestCheckRefusals(t *testing.T) {
	t.Parallel()
	t.Run("a check is running", func(t *testing.T) {
		f := &checkTmux{}
		d, _, _ := checkDeps(t, f)
		d.Tmux.Run = func(_ string, args ...string) (string, error) {
			if args[0] == "list-windows" {
				return "@7 %7 0 " + CheckName + "\n", nil
			}
			return "", nil
		}
		if _, err := Check(d, "", &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "a check is running") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("no host config", func(t *testing.T) {
		d, h, _ := checkDeps(t, &checkTmux{})
		if err := os.Remove(filepath.Join(h.dir, ".config/engine/hosts.toml")); err != nil {
			t.Fatal(err)
		}
		if _, err := Check(d, "", &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "host config") {
			t.Errorf("got %v", err)
		}
	})
	t.Run("a bad permission log", func(t *testing.T) {
		f := &checkTmux{}
		d, _, _ := checkDeps(t, f)
		f.act = func() {
			write(t, filepath.Join(d.Home, ".local/share/engine/runs", checkRun, session.PermissionLog), "{", 0o600)
		}
		if _, err := Check(d, "", &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "permissions.jsonl") {
			t.Errorf("got %v", err)
		}
	})
}

func TestCheckIgnoresAStaleMarker(t *testing.T) {
	t.Parallel()
	f := &checkTmux{}
	d, _, _ := checkDeps(t, f)
	write(t, filepath.Join(d.CheckTmp, "engine-"+checkRun), "ok\ndone\n", 0o600)
	r, err := Check(d, "", &bytes.Buffer{})
	if err != nil || r.Finished || r.OK() {
		t.Errorf("result %+v, %v", r, err)
	}
}

func TestCheckStopsWaitingForADeadWindow(t *testing.T) {
	t.Parallel()
	f := &checkTmux{dead: true, screen: "Error: not logged in"}
	d, _, sleeps := checkDeps(t, f)
	r, err := Check(d, "", &bytes.Buffer{})
	if err != nil || r.Closed || *sleeps != 1 || r.Screen != "Error: not logged in" || !f.killed {
		t.Errorf("result %+v, %v, sleeps %d, killed %v", r, err, *sleeps, f.killed)
	}
}

func TestCheckClosesTheWindowWhenPollingFails(t *testing.T) {
	t.Parallel()
	f := &checkTmux{listErr: errors.New("tmux died")}
	d, _, _ := checkDeps(t, f)
	f.act = func() { write(t, filepath.Join(d.CheckTmp, "engine-"+checkRun), "ok\n", 0o600) }
	if _, err := Check(d, "", &bytes.Buffer{}); err == nil || !f.killed {
		t.Errorf("err %v, killed %v", err, f.killed)
	}
	if _, err := os.Stat(filepath.Join(d.CheckTmp, "engine-"+checkRun)); !os.IsNotExist(err) {
		t.Errorf("marker left behind: %v", err)
	}
}

func TestRunCheckPrintsTheReportAndItsVerdict(t *testing.T) {
	t.Parallel()
	f := &checkTmux{openPolls: 1}
	d, _, _ := checkDeps(t, f)
	f.act = func() { write(t, filepath.Join(d.CheckTmp, "engine-"+checkRun), "ok\ndone\n", 0o600) }
	var out bytes.Buffer
	if ok, err := RunCheck(d, "", &out); !ok || err != nil || !strings.Contains(out.String(), "ok   the session did every step") {
		t.Errorf("a clean check: %v, %v\n%s", ok, err, out.String())
	}
	if !strings.Contains(out.String(), "this takes about a minute\n") || strings.Contains(out.String(), "few minutes") {
		t.Errorf("the progress line gives the wrong duration:\n%s", out.String())
	}
	stalled := &checkTmux{openPolls: 1 << 30}
	d, _, _ = checkDeps(t, stalled)
	out.Reset()
	if ok, err := RunCheck(d, "", &out); ok || err != nil || !strings.Contains(out.String(), "would stop") {
		t.Errorf("a stalled check: %v, %v\n%s", ok, err, out.String())
	}
	if err := os.Remove(filepath.Join(d.Home, ".config/engine/hosts.toml")); err != nil {
		t.Fatal(err)
	}
	if ok, err := RunCheck(d, "", &bytes.Buffer{}); ok || !isRefusal(err) {
		t.Errorf("a check that cannot run: %v, %v", ok, err)
	}
}

// A joined session the apps cannot see reports both the join and why.
func TestReportCheckNotesAJoinedSessionTheAppsCannotSee(t *testing.T) {
	t.Parallel()
	var report bytes.Buffer
	ReportCheck(&report, CheckResult{Joined: true, Note: "its remote control is not connected (no connection logged since the daemon started)"})
	out := report.String()
	if !strings.Contains(out, "ok   the session joined remote control\nnote its remote control is not connected") {
		t.Errorf("report:\n%s", out)
	}
}
