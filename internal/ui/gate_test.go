package ui

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/ghrepo"
)

func TestDashboardBlocksGateSubmissionAndRawRuns(t *testing.T) {
	t.Parallel()
	rc := &recorder{aggregates: true}
	up := newUpstream(rc, time.Now, nil)
	for _, op := range []string{"gate-submit", "gate-runs"} {
		if _, err := up.call(context.Background(), control.Request{Op: op, ID: "r1"}); err == nil || !strings.Contains(err.Error(), "not a dashboard read") {
			t.Errorf("%s: %v", op, err)
		}
	}
}

func TestGateReadRoutes(t *testing.T) {
	t.Parallel()
	for _, op := range []string{"gate-report", "gate-adoption"} {
		stub := &reviewReadStub{out: control.Response{Report: &control.GateReport{}}}
		d := newDashboard(stub)
		for _, method := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"} {
			stub.calls = nil
			res, _ := d.get(t, method, "localhost", "/api/"+op+"?repo=r1&limit=3&cursor=more")
			if method != "GET" && method != "HEAD" {
				want := 405
				if method == "POST" {
					want = 403
				}
				if res.StatusCode != want || len(stub.calls) != 0 {
					t.Errorf("%s %s: %d %v", method, op, res.StatusCode, stub.calls)
				}
				continue
			}
			if res.StatusCode != 200 || res.Header.Get("Cache-Control") != "no-store" || len(stub.calls) != 1 || stub.calls[0].Op != op || stub.calls[0].Limit != 3 || stub.calls[0].Report.Cursor != "more" {
				t.Errorf("%s %s: %v %v", method, op, res, stub.calls)
			}
		}
		for _, code := range []int{400, 404} {
			stub.err = &control.Problem{Status: code, Message: "unknown operation"}
			res, _ := d.get(t, "GET", "localhost", "/api/"+op+"?repo=r1")
			if res.StatusCode != code {
				t.Errorf("%s: %d", op, res.StatusCode)
			}
		}
	}
}

func TestGateCoverageBranch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		override, want, source string
		offline                bool
	}{
		{"", "trunk", "gh", false}, {"", "", "Default branch unavailable", true}, {"release", "release", "--default-branch", true},
	} {
		stub := &reviewReadStub{out: control.Response{Items: []control.Item{{ID: "r1", Kind: "repo", Slug: "org/demo"}}, Report: &control.GateReport{}}}
		up := newUpstream(stub, time.Now, nil)
		up.branches = ghrepo.New(func(_ context.Context, args ...string) ([]byte, error) {
			if tc.override != "" || strings.Join(args, " ") != "repo view org/demo --json defaultBranchRef" {
				t.Errorf("unexpected gh %v", args)
			}
			if tc.offline {
				return nil, errors.New("private stderr")
			}
			return []byte(`{"defaultBranchRef":{"name":"trunk"}}`), nil
		}, time.Now)
		d := dashboard{h: handler(up, nil)}
		res, body := d.get(t, "GET", "localhost", "/api/gate-report?repo=r1&view=coverage&branch="+tc.override)
		if res.StatusCode != 200 || !strings.Contains(body, tc.source) || strings.Contains(body, "private") || len(stub.calls) != 2 || stub.calls[1].Report.DefaultBranch != tc.want {
			t.Errorf("%v: %s %v", tc, body, stub.calls)
		}
	}
}

func TestGateReportFailures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		query         string
		status, calls int
	}{
		{"repo=r1&limit=101", 400, 0},
		{"repo=org/demo&view=coverage", 400, 0},
		{"repo=r1&view=coverage", 404, 1},
		{"repo=r1", 502, 1},
	} {
		stub := &reviewReadStub{out: control.Response{Items: []control.Item{{Kind: "repo", ID: "r2", Slug: "org/demo"}}}}
		res, _ := newDashboard(stub).get(t, "GET", "localhost", "/api/gate-report?"+tc.query)
		if res.StatusCode != tc.status || len(stub.calls) != tc.calls {
			t.Errorf("%s: %d %v", tc.query, res.StatusCode, stub.calls)
		}
	}
}
