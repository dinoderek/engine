package controlrun

import (
	"errors"
	"fmt"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/remote"
)

// CheckWork probes the original host. Unknown results block conversion.
func (c *Coordinator) CheckWork(at control.Attempt) control.BranchStatus {
	cfg, _, err := c.configuration()
	if err != nil {
		return control.BranchStatus{}
	}
	h, ok := cfg.Hosts[at.Host]
	if !ok || at.Branch == "" {
		return control.BranchStatus{}
	}
	work, err := remote.CheckWork(c.Client(h), at.RunID, at.Branch)
	if err != nil {
		return control.BranchStatus{}
	}
	return control.BranchStatus{Head: work.Head, Problem: work.Problem}
}

// CheckUnchanged has the run's own host confirm that it holds no change to
// land beside base, its plan's branch when it has one. What keeps the host
// from answering is a problem of its own, so the finish is refused with it.
func (c *Coordinator) CheckUnchanged(at control.Attempt, base string) control.BranchStatus {
	cfg, _, err := c.configuration()
	if err != nil {
		return control.BranchStatus{}
	}
	h, ok := cfg.Hosts[at.Host]
	if !ok || at.Branch == "" {
		return control.BranchStatus{}
	}
	work, err := remote.Unchanged(c.Client(h), at.RunID, at.Branch, base)
	if outdated, ok := errors.AsType[*remote.OutdatedError](err); ok {
		return control.BranchStatus{Problem: outdated.Error()}
	}
	if err != nil {
		c.log("check that %s holds no change: %v", at.Item, err)
		return control.BranchStatus{Problem: fmt.Sprintf("host %s could not confirm that its worktree holds none; try again", at.Host)}
	}
	return control.BranchStatus{Head: work.Head, Problem: work.Problem}
}
