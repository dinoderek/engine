package dev

import (
	"errors"
	"fmt"
	"os/exec"
	"slices"

	"github.com/dinoderek/engine/devtools/internal/lanes"
)

// runLanes runs the lanes, the end of every test path, and then records the
// run when it wrote its summary, whether or not a lane failed. With no lane
// selected it runs, writes and records nothing. While it runs, an engine
// session's host can see it at stage.
func (t Tool) runLanes(stage string, selected []lanes.Lane) int {
	if len(selected) == 0 {
		fmt.Fprintln(t.Stdout, "dev: no lane to run")
		return 0
	}
	seen := t.observe(stage, selected)
	if seen != nil {
		selected = slices.Clone(selected)
		for i, l := range selected {
			selected[i].Env = append(slices.Clone(l.Env), stageVar+"="+stageNested)
		}
	}
	seen.start()
	_, code, summarised := lanes.Run(selected, t.Root, t.Self, t.Stdout, seen.lane)
	seen.end(code)
	if summarised {
		t.recordGate()
	}
	return code
}

// recordGate runs the installed `engine gate record` once from the root,
// with this process's environment and its output forwarded: engine builds
// the record from the summary and the reports engine.toml declares, sends
// it, and prints the run's drift. Off CI only, whose runners keep their
// reports as artifacts. Nothing it does changes the gate's result: a missing
// engine is skipped, its exit status ignored, and a failure to start it
// prints one line.
func (t Tool) recordGate() {
	if t.onCI() {
		return
	}
	path, err := t.LookPath("engine")
	if err != nil {
		return
	}
	cmd := exec.Command(path, "gate", "record")
	cmd.Dir, cmd.Stdout, cmd.Stderr = t.Root, t.Stdout, t.Stderr
	var exit *exec.ExitError
	if err := cmd.Run(); err != nil && !errors.As(err, &exit) {
		fmt.Fprintln(t.Stderr, "dev: engine gate record:", err)
	}
}
