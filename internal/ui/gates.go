package ui

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/dinoderek/engine/internal/control"
)

type gatePage struct {
	*control.GateReport
	Changes map[string][]string `json:"drift_changes,omitempty"`
	Source  string              `json:"default_branch_source,omitempty"`
	Warning string              `json:"default_branch_error,omitempty"`
}

func (u *upstream) gateReport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, err := strconv.Atoi(q.Get("limit"))
	if q.Has("limit") && (err != nil || limit < 1 || limit > control.MaxGateReportLimit) {
		reply(w, 400, Envelope{Error: "invalid limit"})
		return
	}
	sel := &control.GateReportRequest{Cursor: q.Get("cursor")}
	req := control.Request{Op: "gate-adoption", Limit: limit, Report: sel}
	if r.URL.Path == "/api/gate-report" {
		req.Op, req.ID = "gate-report", q.Get("repo")
		sel.View, sel.Host, sel.Key = q.Get("view"), q.Get("host"), q.Get("key")
		if !itemID(req.ID, 'r') {
			reply(w, 400, Envelope{Error: "choose a repository"})
			return
		}
	}
	env, status := u.fresh(r.Context(), func(ctx context.Context) (any, error) {
		var page gatePage
		if sel.View == control.ReportCoverage {
			if err := u.resolveGateBranch(ctx, req, q.Get("branch"), &page); err != nil {
				return nil, err
			}
		}
		got, err := u.call(ctx, req)
		if err != nil {
			return nil, err
		}
		if got.Report == nil {
			return nil, errors.New("missing gate report")
		}
		page.GateReport = got.Report
		page.Changes = make(map[string][]string)
		for _, run := range got.Report.Runs {
			for _, d := range run.Drift {
				page.Changes[run.Run] = append(page.Changes[run.Run], fmt.Sprintf("%+.0f%%", 100*d.Change()))
			}
		}
		return page, nil
	})
	reply(w, status, env)
}

// Only a registered slug reaches gh. Its stderr stays out of the browser.
func (u *upstream) resolveGateBranch(ctx context.Context, req control.Request, override string, page *gatePage) error {
	repos, err := u.call(ctx, control.Request{Op: "list", State: "repo"})
	if err != nil {
		return err
	}
	for _, repo := range repos.Items {
		if repo.Kind != "repo" || repo.ID != req.ID {
			continue
		}
		branch, err := u.branches.Resolve(ctx, repo.Slug, override)
		if err != nil {
			page.Warning = "Default branch unavailable from gh. Enter a branch override."
		}
		req.Report.DefaultBranch, page.Source = branch.Name, branch.Source
		return nil
	}
	return &control.Problem{Status: 404, Message: "unknown repository"}
}
