package controlcmd

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// loadEnv is an initiative without a brief, and a run of its commands, which
// gives what each wrote to the two streams.
func loadEnv(t *testing.T) (e Env, id string, run func(code int, in string, args ...string) (out, said string)) {
	t.Helper()
	e, _ = environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "remote").Item
	id = command(t, e, "init", "create", "--repo", repo.ID, "--word", "goal", "--title", "Goal").Item.ID
	return e, id, func(code int, in string, args ...string) (string, string) {
		t.Helper()
		out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
		e.Out, e.Err, e.In = out, errOut, strings.NewReader(in)
		if got := Main(append([]string{"init"}, args...), e); got != code {
			t.Fatalf("%v: %d %s", args, got, errOut)
		}
		return out.String(), errOut.String()
	}
}

func TestLoadPrintsTheBriefAndTheIndex(t *testing.T) {
	t.Parallel()
	_, id, run := loadEnv(t)
	empty, _ := run(0, "", "load", id)
	want := fmt.Sprintf("demo-goal-%s  Goal — open (version 1)\n\nBrief\n\n   None yet: engine initiative brief %s --file <path|-> --version 1 writes one.\n\nDocuments\n   None with an --about line.\n", id, id)
	if empty != want {
		t.Errorf("an empty one:\n%s\nwant\n%s", empty, want)
	}
	run(0, "Make it **fast**.\n", "brief", id, "--file", "-", "--version", "1")
	run(0, "x", "file", "put", id, "speed.md", "--about", "What was measured, for a change to the cache")
	run(0, "x", "file", "put", id, "raw.log")
	full, _ := run(0, "", "load", id)
	holds(t, "loaded", full, "open (version 2)\n\nBrief\n\n", "Make it **fast**.\n\nDocuments\n   speed.md — What was measured, for a change to the cache (version 1, ",
		"engine initiative file get "+id+" <name>", "1 file has no line: engine initiative file list "+id)
	if strings.Contains(full, "raw.log") {
		t.Errorf("a file without a line is named:\n%s", full)
	}
	run(0, "x", "file", "put", id, "more.log")
	full, _ = run(0, "", "load", id)
	holds(t, "two without", full, "2 files have no line")
	js, _ := run(0, "", "load", id, "--json")
	holds(t, "as JSON", js, `"about": "What was measured`, `"unlisted": 2`)
}

func TestOutcomesPrintsWhatPlansAndTasksGave(t *testing.T) {
	t.Parallel()
	_, id, run := loadEnv(t)
	empty, _ := run(0, "", "outcomes", id)
	holds(t, "with nothing", empty, "Goal — open", "No plan has ended, and no task is finished.")
	text := outcomesText(control.InitiativeView{Item: control.Item{ID: "n1", Name: "demo-goal-n1", Title: "Goal", State: "open"}, Outcomes: []control.PlanOutcome{
		{InitiativePlan: control.InitiativePlan{ID: "p2", Name: "demo-cache-p2", Title: "Cache it", State: "done", Order: 1, Result: "Twice as fast", Lesson: "Measure first"}, Ended: true,
			Tasks: []control.TaskOutcome{{ID: "t3", Name: "demo-cache-t3", Title: "Add it", Result: "Reads are cached"}, {ID: "t4", Title: "Bound it"}}},
		{InitiativePlan: control.InitiativePlan{ID: "p5", Title: "Drop it", State: "done", Order: 2}, Ended: true},
		{InitiativePlan: control.InitiativePlan{ID: "p6", Title: "Go on", State: "running", Order: 3}, Tasks: []control.TaskOutcome{{ID: "t7", Title: "Start", Result: "Begun"}}},
	}})
	holds(t, "outcomes", text, "demo-goal-n1  Goal — open\n", "Twice as fast", "Measure first", "demo-cache-t3  Add it — Reads are cached\n", "t4  Bound it — no result line\n", "t7  Start — Begun\n")
	if n := strings.Count(text, "not recorded"); n != 2 {
		t.Errorf("%d results and lessons are missing, want those of the second plan alone:\n%s", n, text)
	}
}

// A refused save shows what it would have lost, or how to get there.
func TestARefusedSaveShowsWhatChanged(t *testing.T) {
	t.Parallel()
	_, id, run := loadEnv(t)
	put := func(code int, text string, version string) string {
		t.Helper()
		args := []string{"file", "put", id, "notes.md"}
		if version != "" {
			args = append(args, "--version", version)
		}
		_, said := run(code, text, args...)
		return said
	}
	put(0, "one\ntwo\n", "")
	_, said := run(0, "", "file", "get", id, "notes.md")
	holds(t, "what was read", said, "notes.md is version 1: to save over it, --version 1")
	put(0, "one\n2\n", "1")
	refused := put(1, "one\ntwo\nthree\n", "1")
	holds(t, "an old version", refused, `"notes.md" is at version 2, not 1`, "What changed since version 1:\n@@ line 1\n  one\n- two\n+ 2\n")
	refused = put(1, "x", "")
	holds(t, "no version", refused, "save over it with --version 2")
	if strings.Contains(refused, "@@") {
		t.Errorf("a difference to nothing: %s", refused)
	}
	holds(t, "one that never was", put(1, "x", "9"), "Cannot read version 9")
	put(0, "\xff\x00", "2")
	holds(t, "bytes", put(1, "x", "1"), "It is no text: 8 bytes at version 1, 2 bytes now")

	// A download to a file tells its version too.
	path := filepath.Join(t.TempDir(), "out")
	_, said = run(0, "", "file", "get", id, "notes.md", "--version", "1", "--out", path)
	if got, err := os.ReadFile(path); err != nil || string(got) != "one\ntwo\n" {
		t.Errorf("read %q, %v", got, err)
	}
	holds(t, "an old one read", said, "is version 1")
}

func TestARestartIsAskedForAndShown(t *testing.T) {
	t.Parallel()
	e, svc, in, _, step := keptEnv(t)
	holds(t, "before any", says(t, e, 1, "session", "restart", in), "engine initiative session open "+in+" starts a new one")
	*step = opens(t, svc, in, "devbox")
	says(t, e, 0, "session", "open", in)
	holds(t, "restart", says(t, e, 0, "session", "restart", in), "It starts a new conversation once it has saved")
	holds(t, "twice", says(t, e, 1, "session", "restart", in), "already")
}
