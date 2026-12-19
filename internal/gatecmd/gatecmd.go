// Package gatecmd is the engine gate command: it checks a worktree's
// engine.toml and the reports it declares.
package gatecmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/dinoderek/engine/internal/gatewrite"
)

const usage = "usage: engine gate check\n"

// Env is where the command runs and writes.
type Env struct {
	// Dir is the working directory; the repo root is the nearest directory
	// at or above it that holds .git.
	Dir      string
	Out, Err io.Writer
}

// Main runs engine gate with args and returns its exit code: 0 when the
// check passes or the repo has no engine.toml, 1 when it names a problem,
// 2 for a usage error.
func Main(args []string, env Env) int {
	if len(args) != 1 || args[0] != "check" {
		fmt.Fprint(env.Err, usage)
		return 2
	}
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
