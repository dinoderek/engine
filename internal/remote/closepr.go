package remote

import (
	"fmt"
	"strconv"

	"github.com/dinoderek/engine/internal/hostops"
)

// ClosePR has the host close a dropped task's PR with its gh (the close-pr
// op).
func ClosePR(client Client, r hostops.ClosePRRequest) (hostops.ClosedPR, error) {
	switch c := client.(type) {
	case Local:
		return hostops.ClosePR(c.Deps, r)
	case SSH:
		var reply hostops.ClosedPR
		return reply, c.callOp("close-pr", []string{"--repo", r.Repo, "--pr", strconv.Itoa(r.PR), "--branch", r.Branch}, &reply)
	default:
		if c, ok := client.(interface {
			ClosePR(hostops.ClosePRRequest) (hostops.ClosedPR, error)
		}); ok {
			return c.ClosePR(r)
		}
		return hostops.ClosedPR{}, fmt.Errorf("host client does not close PRs")
	}
}
