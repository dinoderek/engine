package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestDashboardScripts runs the dashboard's real scripts against its own
// index.html in a small DOM shim (testdata/dom_shim.js) and checks keyboard
// behaviour, focus handling and rendering of server data. Each scenario file
// prints one "ok"/"FAIL" line per scenario: panel_test.js covers the item
// panel, sessions_test.js the Sessions tab and the feedback links, writes_test.js
// the request-key helper (no DOM), inbox_test.js the Inbox cards, drafts and
// conflicts, control_test.js the plan and task actions and their confirmations,
// filters_test.js the Plans and Inbox filters and how a row names an item,
// theme_test.js the theme control and its stored choice, delivery_test.js a
// plan in plan delivery's facts on the plan pane, progress_test.js the Progress
// page's period, lists and timeline, changes_test.js drop, delete, reopen and
// restore, their reply and its undo, initiatives_test.js the Initiatives page,
// its comment, and plans grouped under their initiative.
func TestDashboardScripts(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	for _, file := range []string{"panel_test.js", "sessions_test.js", "writes_test.js", "inbox_test.js", "control_test.js", "filters_test.js", "theme_test.js", "delivery_test.js", "progress_test.js", "changes_test.js", "initiatives_test.js"} {
		t.Run(file, func(t *testing.T) {
			_, out, err := runScript(node, "testdata/"+file)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s", out)
		})
	}
}

// scriptHeap caps a script's V8 heap, so a script that runs away fails in
// seconds with a heap error instead of exhausting the host.
const scriptHeap = "--max-old-space-size=1024"

// scriptCommand runs a test script under node with its heap capped.
func scriptCommand(ctx context.Context, node, file string) *exec.Cmd {
	return exec.CommandContext(ctx, node, scriptHeap, file)
}

func TestScriptsRunWithACappedHeap(t *testing.T) {
	args := scriptCommand(context.Background(), "node", "testdata/panel_test.js").Args
	if want := []string{"node", "--max-old-space-size=1024", "testdata/panel_test.js"}; strings.Join(args, " ") != strings.Join(want, " ") {
		t.Errorf("args %q, want %q", args, want)
	}
}

// errScriptTimeout is a script that ran past scriptTimeout.
var errScriptTimeout = errors.New("ran past the timeout")

const scriptTimeout = 2 * time.Minute

// runScript runs one script of the dashboard's JS lane as the lane does:
// its process, its output, and an error naming the file and its output when
// it exits non-zero or runs past scriptTimeout.
func runScript(node, file string) (*os.ProcessState, string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), scriptTimeout)
	defer cancel()
	cmd := scriptCommand(ctx, node, file)
	out, err := cmd.CombinedOutput()
	switch {
	case ctx.Err() != nil:
		return cmd.ProcessState, string(out), fmt.Errorf("%s %w (%s)\n%s", file, errScriptTimeout, scriptTimeout, out)
	case err != nil:
		return cmd.ProcessState, string(out), fmt.Errorf("%s failed: %w\n%s", file, err, out)
	}
	return cmd.ProcessState, string(out), nil
}

// peakMemory is the most memory an ended process held, in bytes.
func peakMemory(s *os.ProcessState) int64 {
	usage, ok := s.SysUsage().(*syscall.Rusage)
	if !ok {
		return 0
	}
	if runtime.GOOS == "darwin" {
		return usage.Maxrss // bytes on macOS, KiB on Linux
	}
	return usage.Maxrss << 10
}

// A script that allocates without bound fails the lane as a test failure,
// with V8's heap error, well before the timeout, and holds about the 1024 MB
// heap: node's own default would let it grow to several GB first.
func TestARunawayScriptFailsWithinTheHeap(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	state, out, err := runScript(node, "testdata/runaway.js")
	if err == nil || errors.Is(err, errScriptTimeout) {
		t.Fatalf("the runaway script ended with %v", err)
	}
	if !strings.Contains(out, "heap out of memory") || !strings.Contains(err.Error(), "runaway.js failed") {
		t.Errorf("the lane failed without node's heap error: %v", err)
	}
	if peak := peakMemory(state); peak <= 0 || peak > 3<<29 {
		t.Errorf("the runaway script held %d bytes; want at most 1.5 GiB under the 1024 MB heap", peak)
	}
}
