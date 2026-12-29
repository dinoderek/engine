package hostops

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"time"

	"github.com/dinoderek/engine/internal/session"
)

type CIStatus struct {
	Pending bool `json:"pending"`
}

// FinalCI reads only. Even a green result means the executor must recheck.
func FinalCI(d Deps, r MergeRequest) (bool, error) {
	if _, err := session.ParseRepo(r.Repo); err != nil {
		return false, err
	}
	if r.PR < 1 || r.Plan == nil {
		return false, refuse("need a PR and plan binding")
	}
	if err := checkPlanMerge(r); err != nil {
		return false, err
	}
	parent := d.Context
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithTimeout(parent, 20*time.Second)
	defer cancel()
	if d.RunWithin != nil {
		d.Run = d.RunWithin(ctx, 20*time.Second)
	}
	raw, err := d.Run(d.Home, nil, "gh", "pr", "view", strconv.Itoa(r.PR), "-R", r.Repo, "--json", "state,headRefOid,baseRefName,statusCheckRollup"+planFields)
	if err != nil {
		return false, err
	}
	var p prState
	if err = json.Unmarshal([]byte(raw), &p); err != nil {
		return false, err
	}
	if p.State != "OPEN" || p.Head != r.Head || !runningCI(p, r.Plan.Checks) {
		return false, nil
	}
	m, _, err := judgePlan(d, r, raw, p)
	return m.Code == CodePendingChecks || m.Code == "" && err == nil, err
}

// runningCI excludes missing, unrecognised and failed checks even when
// another check is pending. Required checks cannot be skipped.
func runningCI(p prState, names []string) bool {
	failed, pending := checks(p)
	if failed != "" || pending == "" {
		return false
	}
	for _, c := range p.Checks {
		if c.Type != "StatusContext" && !slices.Contains([]string{"COMPLETED", "IN_PROGRESS", "QUEUED", "PENDING", "WAITING", "REQUESTED"}, c.Status) || c.name() == "" {
			return false
		}
	}
	for _, name := range names {
		var newest prCheck
		for _, c := range p.Checks {
			if c.name() == name && !c.start().Before(newest.start()) {
				newest = c
			}
		}
		if newest.name() == "" {
			return false
		}
		if _, waiting := checks(prState{Checks: []prCheck{newest}}); waiting == "" && !succeeded(newest) {
			return false
		}
	}
	return true
}
