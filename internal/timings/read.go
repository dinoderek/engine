package timings

import (
	"context"
	"fmt"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/ghrepo"
)

// read is the page opts select: gate-adoption for --adoption, else
// gate-report, coverage with its resolved default branch.
func read(ctx context.Context, c Caller, branches *ghrepo.Resolver, opts options) (Reply, error) {
	switch {
	case opts.all:
		return call(ctx, c, control.Request{Op: "gate-adoption", Limit: opts.limit, Report: selection(control.GateReportRequest{Cursor: opts.cursor})})
	case opts.view == control.ReportAdoption:
		return repoAdoption(ctx, c, opts.repo)
	case opts.view == control.ReportCoverage:
		return coverage(ctx, c, branches, opts)
	}
	return call(ctx, c, control.Request{Op: "gate-report", ID: opts.repo, Limit: opts.limit,
		Report: &control.GateReportRequest{View: opts.view, Key: opts.key, Host: opts.host, Cursor: opts.cursor}})
}

// selection is sel, or nil when it selects nothing.
func selection(sel control.GateReportRequest) *control.GateReportRequest {
	if sel == (control.GateReportRequest{}) {
		return nil
	}
	return &sel
}

// call sends r and returns its report.
func call(ctx context.Context, c Caller, r control.Request) (Reply, error) {
	resp, err := c.Call(ctx, r)
	if err != nil {
		return Reply{}, err
	}
	if resp.Report == nil {
		return Reply{}, fmt.Errorf("the server's %s reply holds no report; is it older than this engine?", r.Op)
	}
	return Reply{GateReport: resp.Report}, nil
}

// coverage reads the coverage view of the registered repository named by
// ID or slug, on its default branch: --default-branch, else what gh says
// for its registered slug. Without one, the server labels the gap and the
// reply says why.
func coverage(ctx context.Context, c Caller, branches *ghrepo.Resolver, opts options) (Reply, error) {
	repo, err := registered(ctx, c, opts.repo)
	if err != nil {
		return Reply{}, err
	}
	branch, berr := branches.Resolve(ctx, repo.Slug, opts.branch)
	reply, err := call(ctx, c, control.Request{Op: "gate-report", ID: repo.ID, Limit: opts.limit,
		Report: &control.GateReportRequest{View: control.ReportCoverage, DefaultBranch: branch.Name, Cursor: opts.cursor}})
	if err != nil {
		return Reply{}, err
	}
	reply.DefaultBranchSource = branch.Source
	if berr != nil {
		reply.DefaultBranchError = berr.Error()
	}
	return reply, nil
}

// repoAdoption reads adoption pages, repositories by ascending ID, until
// one holds the repository's entry, and returns that entry alone.
func repoAdoption(ctx context.Context, c Caller, ref string) (Reply, error) {
	repo, err := registered(ctx, c, ref)
	if err != nil {
		return Reply{}, err
	}
	var cursor string
	for range maxPages {
		page, err := call(ctx, c, control.Request{Op: "gate-adoption", Limit: control.MaxGateReportLimit, Report: selection(control.GateReportRequest{Cursor: cursor})})
		if err != nil {
			return Reply{}, err
		}
		for _, a := range page.Adoption {
			if a.Repo == repo.ID {
				return Reply{GateReport: &control.GateReport{Repo: repo.ID, View: control.ReportAdoption, Limit: page.Limit, Window: 1,
					Adoption: []control.RepoAdoption{a}}}, nil
			}
		}
		if cursor = page.Next; cursor == "" {
			break
		}
	}
	return Reply{}, fmt.Errorf("the server's adoption report has no entry for %s", repo.ID)
}

// registered is the repository item named by ID or slug.
func registered(ctx context.Context, c Caller, ref string) (control.Item, error) {
	resp, err := c.Call(ctx, control.Request{Op: "list", State: "repo"})
	if err != nil {
		return control.Item{}, err
	}
	for _, it := range resp.Items {
		if it.Kind == "repo" && (it.ID == ref || it.Slug == ref) {
			return it, nil
		}
	}
	return control.Item{}, fmt.Errorf("no repository %s is registered", ref)
}
