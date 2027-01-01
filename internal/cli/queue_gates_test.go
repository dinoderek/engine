package cli

import (
	"encoding/json"
	"html"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/session"
	"github.com/dinoderek/engine/internal/telegram"
)

// gateQueue reads one session's gates from engine queue --json, and checks
// that its text and Telegram's /queue show line for the first of them.
func (j *journey) gateQueue(task, line string) []control.QueueTesting {
	j.t.Helper()
	j.pass()
	var q control.FleetQueue
	if err := json.Unmarshal([]byte(j.mustOperator("queue", "--json")), &q); err != nil {
		j.t.Fatal(err)
	}
	for name, text := range map[string]string{"engine queue": j.mustOperator("queue"), "/queue": html.UnescapeString(j.command("/queue"))} {
		if line == "" && strings.Contains(text, "Local test") || !strings.Contains(text, line) {
			j.t.Errorf("%s shows no %q in\n%s", name, line, text)
		}
	}
	at := slices.IndexFunc(q.Sessions, func(s control.QueueSession) bool { return s.ID == task })
	if at < 0 || q.Tests != control.TestsReported {
		j.t.Fatalf("tests %s, sessions %+v", q.Tests, q.Sessions)
	}
	return q.Sessions[at].Tests
}

// Engine's own runner, inside the captured gate of an opted-in repository, is
// seen lane by lane from the CLI, its JSON and the phone while it runs, and
// once it has ended or died. None of it is a gate run, or word of the task.
func TestQueueFollowsAGateFromItsWorktree(t *testing.T) {
	t.Parallel()
	helper, err := filepath.Abs("../../plugins/engine/skills/build/capture.sh")
	if err != nil {
		t.Fatal(err)
	}
	dev := filepath.Join(t.TempDir(), "dev")
	if out, err := exec.Command("go", "build", "-o", dev, "../../devtools/cmd/dev").CombinedOutput(); err != nil {
		t.Fatalf("build dev: %v\n%s", err, out)
	}
	f := newOpsFleet(t, "mac")
	f.clock.set(time.Now().UTC()) // the runners' clock
	j := &journey{opsFleet: f, bot: newFakeTelegram(t)}
	j.loop = &telegram.Loop{Service: f.coord.Service, Chat: operatorChat, Bot: j.bot.bot(), Logf: t.Logf, PollEvery: 10 * time.Millisecond}
	// The loop's pass would send the pinned status, which may come before the
	// answer to a command and be taken for it.
	f.mustOperator("report", "settings", "pinned_status", "off")
	task := f.task("Speed up builds")
	f.passes(2)
	s := runningSession(f, task)
	before := len(f.updates(task.ID))

	bin := t.TempDir()
	captureScript(t, filepath.Join(bin, "engine"), "#!/bin/sh\nexit 0\n")
	w := captureWorld{root: s.worktree, bin: bin, held: ended(t)}
	w.env = []string{"HOME=" + t.TempDir(), "PATH=" + bin + ":/usr/bin:/bin", session.RunDirVar + "=" + s.dir}
	writeFile(t, filepath.Join(w.root, "AGENTS.md"), "Engine capture: after gate\n")
	writeFile(t, filepath.Join(w.root, "go.mod"), "module m\n")
	writeFile(t, filepath.Join(w.root, "wait.sh"), "touch $1.on; until [ -e $1.off ] || [ ! -e $1.on ]; do sleep 0.02; done\n")
	if err := os.Mkdir(filepath.Join(w.root, "scripts"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(w.root, "scripts", "lanes.tsv"), "lint\trequired\t*\tsh wait.sh lint\nunit\trequired\t*\tsh wait.sh unit\n")

	if got := j.gateQueue(task.ID, ""); got != nil {
		t.Fatalf("before any gate: %+v", got)
	}
	cmd := w.command(t, "sh", helper, "--full", dev, "test")
	t.Cleanup(func() { // ends the lanes of a test that failed
		_ = os.Remove(filepath.Join(w.root, "lint.on"))
		_ = os.Remove(filepath.Join(w.root, "unit.on"))
	})
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	inLanes := func(want ...string) {
		t.Helper()
		eventually(t, "lanes "+strings.Join(want, ", "), func() bool {
			got := session.TestStages(w.root, s.runID, time.Now())
			return len(got) == 1 && slices.Equal(got[0].Lanes, want)
		})
	}
	inLanes("lint", "unit")
	got := j.gateQueue(task.ID, "Local test: full gate running for under 1 min · in lint, unit · seen under 1 min ago")
	if len(got) != 1 || got[0].State != control.TestRunning || got[0].Source != "dev" || !slices.Equal(got[0].Lanes, []string{"lint", "unit"}) {
		t.Fatalf("while it runs: %+v", got)
	}
	w.release(t, "lint")
	inLanes("unit")
	j.gateQueue(task.ID, "Local test: full gate running for under 1 min · in unit · ")
	w.release(t, "unit")
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the end", func() bool {
		got := session.TestStages(w.root, s.runID, time.Now())
		return len(got) == 1 && got[0].State == session.StagePassed
	})
	if got = j.gateQueue(task.ID, "Local test: full gate passed after under 1 min · ended under 1 min ago"); len(got) != 1 || got[0].Ended.IsZero() || got[0].Lanes != nil {
		t.Fatalf("once it ended: %+v", got)
	}

	// Killed outright, it leaves a file that nobody keeps fresh.
	git := f.hosts["mac"].git(w.root, "rev-parse", "--absolute-git-dir")
	orphan := filepath.Join(git, session.StageDir, "orphan.json")
	writeFile(t, orphan, `{"format":1,"run":"`+s.runID+`","id":"orphan","source":"dev","stage":"focused","started":"`+
		time.Now().UTC().Add(-20*time.Minute).Format(time.RFC3339)+`","state":"running"}`)
	died := time.Now().Add(-5 * time.Minute)
	if err := os.Chtimes(orphan, died, died); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(git, session.StageDir, "last.json")); err != nil {
		t.Fatal(err)
	}
	if got = j.gateQueue(task.ID, "Local test: focused gate lost after 15 min · last seen 5 min ago, and may have ended"); len(got) != 1 || got[0].State != control.TestLost {
		t.Fatalf("a dead gate: %+v", got)
	}

	if runs := j.mustOperator("gate", "runs", f.repo.ID, "--json"); strings.Contains(runs, `"run":`) {
		t.Errorf("an observation became a gate run: %s", runs)
	}
	if after := len(f.updates(task.ID)); after != before {
		t.Errorf("%d updates on the task, had %d", after, before)
	}
	if now := f.get(task.ID); now.State != "running" {
		t.Errorf("the task is %s", now.State)
	}
}
