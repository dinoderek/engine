package remote

import (
	"fmt"

	"github.com/dinoderek/engine/internal/hostops"
)

// UnchangedChecker is a Client that confirms a run holds no change itself, in
// process.
type UnchangedChecker interface {
	Unchanged(runID, branch, base string) (hostops.Work, error)
}

// Unchanged asks the run's own host to confirm that it holds no change to
// land (hostops.Unchanged).
func Unchanged(client Client, runID, branch, base string) (hostops.Work, error) {
	switch c := client.(type) {
	case Local:
		return hostops.Unchanged(c.Deps, runID, branch, base)
	case SSH:
		var reply hostops.Work
		return reply, c.callOp("unchanged", withFlag([]string{"--run-id", runID, "--branch", branch}, "--base", base), &reply)
	case UnchangedChecker:
		return c.Unchanged(runID, branch, base)
	default:
		return hostops.Work{}, fmt.Errorf("host cannot confirm that a run holds no change")
	}
}
