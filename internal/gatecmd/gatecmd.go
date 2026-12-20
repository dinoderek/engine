// Package gatecmd is the engine gate command: it records a worktree's last
// gate run, checks its engine.toml and the reports it declares, and reads a
// repo's stored gate runs from the server.
package gatecmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gatewrite"
	"github.com/dinoderek/engine/internal/session"
)

const usage = "usage: engine gate record [--capture <id>]\n       engine gate check\n       engine gate runs <repo> [--json] [--limit <n>]\n"

// Env is where the command runs and writes.
type Env struct {
	// Dir is the working directory; the repo root is the nearest directory
	// at or above it that holds .git.
	Dir      string
	Out, Err io.Writer
	// Connect is the operator's client of the control server, which gate
	// runs reads, and gate record sends with outside an engine session.
	Connect func() (control.Client, error)
	// Getenv and Home find the host's engine data directory, its host
	// file and an engine session's run records.
	Getenv func(string) string
	Home   string
	// Run runs git and the load probe for gate record; nil runs nothing.
	Run session.Runner
	// Hostname is the machine's hostname, which names a host with no host
	// file.
	Hostname func() (string, error)
	Now      func() time.Time
	// SubmitLimit bounds gate record's submit; zero is SubmitLimit.
	SubmitLimit time.Duration
	// Writer is the engine version a record names as its writer.
	Writer string
}

// Main runs engine gate with args and returns its exit code: 0 when the
// command succeeds (for check, when the repo has no engine.toml too; record
// always), 1 when check names a problem or runs fails, 2 for a usage error.
func Main(args []string, env Env) int {
	if env.Getenv == nil {
		env.Getenv = func(string) string { return "" }
	}
	switch {
	case len(args) == 1 && args[0] == "record":
		return record(env, nil)
	case len(args) == 3 && args[0] == "record" && args[1] == "--capture":
		return record(env, &args[2])
	case len(args) == 1 && args[0] == "check":
		return check(env)
	case len(args) > 0 && args[0] == "runs":
		return runs(args[1:], env)
	}
	fmt.Fprint(env.Err, usage)
	return 2
}

// check is engine gate check: it validates the worktree's engine.toml and
// reads each report it declares, recording nothing.
func check(env Env) int {
	root, ok := repoRoot(env.Dir)
	if !ok {
		fmt.Fprintf(env.Err, "engine gate check: %s is not inside a repository\n", env.Dir)
		return 1
	}
	in := gatewrite.Inspect(root)
	if !in.Configured {
		fmt.Fprintf(env.Out, "no %s at %s: this repo declares no gate reports\n", gatewrite.ConfigFile, root)
		return 0
	}
	for _, line := range in.Read {
		fmt.Fprintln(env.Out, line)
	}
	if len(in.Problems) > 0 {
		for _, p := range in.Problems {
			fmt.Fprintln(env.Err, "engine gate check:", p)
		}
		fmt.Fprintf(env.Err, "engine gate check: %d problem(s)\n", len(in.Problems))
		return 1
	}
	fmt.Fprintf(env.Out, "%s: ok\n", gatewrite.ConfigFile)
	return 0
}

// repoRoot is the nearest directory at or above dir that holds .git, a
// directory in a checkout or a file in a worktree.
func repoRoot(dir string) (string, bool) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", false
	}
	for {
		if _, err := os.Lstat(filepath.Join(abs, ".git")); err == nil {
			return abs, true
		}
		parent := filepath.Dir(abs)
		if parent == abs {
			return "", false
		}
		abs = parent
	}
}
