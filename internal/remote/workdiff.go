package remote

import (
	"fmt"

	"github.com/dinoderek/engine/internal/hostops"
)

// WorkDiff reads what a run changed in its worktree on the client's host.
func WorkDiff(client Client, r hostops.WorkDiffRequest) (hostops.WorkDiffReply, error) {
	switch c := client.(type) {
	case Local:
		return hostops.WorkDiff(c.Deps, r)
	case SSH:
		args := []string{"--run-id", r.RunID, "--branch", r.Branch}
		if r.Base != "" {
			args = append(args, "--base", r.Base)
		}
		var reply hostops.WorkDiffReply
		return reply, c.callOp("work-diff", args, &reply)
	default:
		if c, ok := client.(interface {
			WorkDiff(hostops.WorkDiffRequest) (hostops.WorkDiffReply, error)
		}); ok {
			return c.WorkDiff(r)
		}
		return hostops.WorkDiffReply{}, fmt.Errorf("host client does not read a run's diff")
	}
}
