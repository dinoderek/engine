package controlrun

import (
	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/remote"
)

// BranchTip reads the remote integration branch before a mode change.
func (c *Coordinator) BranchTip(repo control.Item, branch string) string {
	_, local, err := c.configuration()
	if err != nil {
		return ""
	}
	got, err := remote.PlanBranch(c.Client(local), hostops.PlanBranchRequest{Repo: repo.Slug, Remote: repo.Remote, Branch: branch})
	if err != nil || got.Code != hostops.BranchPresent {
		return ""
	}
	return got.Tip
}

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
