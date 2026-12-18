package controlrun

import (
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
