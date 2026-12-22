package timings

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/ghrepo"
)

// Arguments select a view and what it takes; anything else is a usage
// error naming the problem.
func TestParse(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		args []string
		want options
		err  string
	}{
		{args: []string{"owner/demo"}, want: options{repo: "owner/demo", view: "runs"}},
		{args: []string{"r1", "trend", `test:unit:pkg TestA\:b`, "--host", "mac", "--limit", "100", "--json"},
			want: options{repo: "r1", view: "trend", key: `test:unit:pkg TestA\:b`, host: "mac", limit: 100, asJSON: true}},
		{args: []string{"r1", "coverage", "--default-branch", "trunk", "--cursor", "c"}, want: options{repo: "r1", view: "coverage", branch: "trunk", cursor: "c"}},
		{args: []string{"--adoption", "--limit", "1"}, want: options{view: "adoption", all: true, limit: 1}},
		{args: []string{"r1", "adoption"}, want: options{repo: "r1", view: "adoption"}},
		{args: []string{"r1", "observations", "run-1", "--json"}, want: options{repo: "r1", view: "observations", run: "run-1", asJSON: true}},
		{args: []string{"r1", "observations", "--json"}, err: "observations takes one run ID"},
		{args: []string{"r1", "observations", "a", "b", "--json"}, err: "observations takes one run ID"},
		{args: []string{"r1", "observations", "", "--json"}, err: "observations takes one run ID"},
		{args: []string{"r1", "observations", "run-1"}, err: "needs --json"},
		{args: []string{"r1", "observations", "run-1", "--json", "--limit", "5"}, err: "takes no --limit or --cursor"},
		{args: []string{"r1", "observations", "run-1", "--json", "--cursor", "c"}, err: "takes no --limit or --cursor"},
		{args: []string{"r1", "observations", "run-1", "--json", "--host", "mac"}, err: "--host selects runs"},
		{args: []string{"r1", "observations", "run-1", "--json", "--default-branch", "x"}, err: "--default-branch is for coverage only"},
		{args: nil, err: "a repo is required"},
		{args: []string{"r1", "fast"}, err: `unknown view "fast"`},
		{args: []string{"r1", "trend"}, err: "trend takes one measurement key"},
		{args: []string{"r1", "trend", "lane:a", "lane:b"}, err: "trend takes one measurement key"},
		{args: []string{"r1", "trend", "bogus:x"}, err: `invalid measurement key "bogus:x"`},
		{args: []string{"r1", "trend", `lane:a\b`}, err: "invalid measurement key"},
		{args: []string{"r1", "slow", "lane:unit"}, err: `slow takes no argument "lane:unit"`},
		{args: []string{"r1", "--limit", "0"}, err: "--limit 0 is not a number from 1 to 100"},
		{args: []string{"r1", "--limit", "101"}, err: "--limit 101"},
		{args: []string{"r1", "--limit", "x"}, err: "--limit x"},
		{args: []string{"r1", "--limit"}, err: "--limit needs a value"},
		{args: []string{"r1", "--host", ""}, err: "--host needs a value"},
		{args: []string{"r1", "--verbose"}, err: "unknown flag --verbose"},
		{args: []string{"r1", "coverage", "--host", "mac"}, err: "--host selects runs"},
		{args: []string{"r1", "adoption", "--host", "mac"}, err: "--host selects runs"},
		{args: []string{"r1", "--default-branch", "trunk"}, err: "--default-branch is for coverage only"},
		{args: []string{"r1", "adoption", "--limit", "3"}, err: "one repository's adoption takes no --limit or --cursor"},
		{args: []string{"--adoption", "r1"}, err: "--adoption takes no repo"},
		{args: []string{"--adoption", "--host", "mac"}, err: "--adoption takes no repo"},
	} {
		got, err := parse(c.args)
		switch {
		case c.err == "" && (err != nil || got != c.want):
			t.Errorf("%q: %+v, %v; want %+v", c.args, got, err, c.want)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%q: %v; want %q", c.args, err, c.err)
		}
	}
}

// fakeServer answers each request with its function, recording them.
type fakeServer struct {
	reqs   []control.Request
	answer func(control.Request) (control.Response, error)
}

func (f *fakeServer) Call(_ context.Context, r control.Request) (control.Response, error) {
	f.reqs = append(f.reqs, r)
	return f.answer(r)
}

// Observations is no part of these tests.
func (f *fakeServer) Observations(context.Context, string, string) (control.ObservedRun, error) {
	return control.ObservedRun{}, errors.New("unexpected observations")
}

func repos(r control.Request) (control.Response, error) {
	if r.Op == "list" {
		return control.Response{Items: []control.Item{{ID: "r1", Kind: "repo", Slug: "owner/demo"}, {ID: "r2", Kind: "repo", Slug: "bad slug"}}}, nil
	}
	return control.Response{Report: &control.GateReport{Repo: r.ID, View: r.Report.View, DefaultBranch: r.Report.DefaultBranch, Coverage: []control.CoverageEntry{}}}, nil
}

type ghCalls struct{ n int }

func (g *ghCalls) resolver(out string, err error) *ghrepo.Resolver {
	return ghrepo.New(func(context.Context, ...string) ([]byte, error) { g.n++; return []byte(out), err }, time.Now)
}

func run(t *testing.T, server *fakeServer, branches *ghrepo.Resolver, args ...string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Main(args, Env{Out: &out, Err: &errOut, Branches: branches, Connect: func() (Caller, error) { return server, nil }})
	return code, out.String(), errOut.String()
}

// Coverage asks gh for the registered slug's default branch, which a
// --default-branch skips; without either it still reads coverage, labelled,
// and says why. An unregistered repository or an invalid registered slug
// never reaches gh.
func TestCoverageBranch(t *testing.T) {
	t.Parallel()
	var gh ghCalls
	server := &fakeServer{answer: repos}
	code, out, errOut := run(t, server, gh.resolver(`{"defaultBranchRef":{"name":"trunk"}}`, nil), "owner/demo", "coverage", "--json")
	var reply struct {
		Repo, DefaultBranch, Source string
	}
	if err := json.Unmarshal([]byte(out), &struct {
		Repo          *string `json:"repo"`
		DefaultBranch *string `json:"default_branch"`
		Source        *string `json:"default_branch_source"`
	}{&reply.Repo, &reply.DefaultBranch, &reply.Source}); err != nil || code != 0 || errOut != "" || gh.n != 1 {
		t.Fatalf("exit %d, gh ran %d times, %v\n%s%s", code, gh.n, err, out, errOut)
	}
	if reply.Repo != "r1" || reply.DefaultBranch != "trunk" || reply.Source != ghrepo.SourceGH || server.reqs[1].Report.DefaultBranch != "trunk" {
		t.Errorf("reply %+v, request %+v", reply, server.reqs[1].Report)
	}
	if code, out, _ = run(t, server, gh.resolver("", errors.New("never")), "r1", "coverage", "--default-branch", "release"); code != 0 || gh.n != 1 ||
		!strings.Contains(out, "default branch release from --default-branch") {
		t.Errorf("--default-branch: exit %d, gh ran %d times\n%s", code, gh.n, out)
	}
	code, out, errOut = run(t, server, gh.resolver("", errors.New("exit status 4: gh auth login")), "r1", "coverage", "--json")
	if code != 0 || gh.n != 2 || !strings.Contains(errOut, "the default branch is unknown") || !strings.Contains(errOut, "exit status 4: gh auth login") ||
		!strings.Contains(out, `"default_branch_error": "gh repo view owner/demo: exit status 4: gh auth login"`) || strings.Contains(out, `"default_branch":`) {
		t.Errorf("gh failing: exit %d, gh ran %d times\n%s%s", code, gh.n, out, errOut)
	}
	for _, repo := range []string{"owner/unknown", "r2"} {
		code, _, errOut = run(t, server, gh.resolver(`{"defaultBranchRef":{"name":"trunk"}}`, nil), repo, "coverage")
		if gh.n != 2 {
			t.Errorf("%s reached gh", repo)
		}
		if repo == "owner/unknown" && (code != 1 || !strings.Contains(errOut, "no repository owner/unknown is registered")) {
			t.Errorf("an unregistered repo: exit %d, %s", code, errOut)
		}
	}
}

// One repository's adoption reads pages until one holds its entry and
// prints that entry alone.
func TestRepoAdoptionPages(t *testing.T) {
	t.Parallel()
	server := &fakeServer{answer: func(r control.Request) (control.Response, error) {
		if r.Op == "list" {
			return repos(r)
		}
		rep := &control.GateReport{View: "adoption", Limit: r.Limit, Window: 1, Adoption: []control.RepoAdoption{{Repo: "r0"}}, Next: "more"}
		if r.Report != nil && r.Report.Cursor == "more" {
			rep.Adoption, rep.Next = []control.RepoAdoption{{Repo: "r1", Slug: "owner/demo", Plan: "p2"}, {Repo: "r2"}}, "rest"
		}
		return control.Response{Report: rep}, nil
	}}
	code, out, errOut := run(t, server, nil, "owner/demo", "adoption")
	if code != 0 || out != "r1 adoption: 1 repository\nr1 owner/demo: plan p2, routes -\n" || errOut != "" {
		t.Errorf("exit %d\n%s%s", code, out, errOut)
	}
	if len(server.reqs) != 3 || server.reqs[1].Report != nil || server.reqs[2].Report.Cursor != "more" || server.reqs[2].Limit != 100 {
		t.Errorf("requests %+v", server.reqs)
	}
	server.answer = func(r control.Request) (control.Response, error) {
		if r.Op == "list" {
			return repos(r)
		}
		return control.Response{Report: &control.GateReport{View: "adoption", Adoption: []control.RepoAdoption{}}}, nil
	}
	if code, _, errOut = run(t, server, nil, "r1", "adoption"); code != 1 || !strings.Contains(errOut, "no entry for r1") {
		t.Errorf("a missing entry: exit %d, %s", code, errOut)
	}
}

// A refused request is a usage error, any other failure a read error, as
// is a reply without a report or no server to connect to.
func TestExitCodes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		err   error
		reply control.Response
		code  int
		say   string
	}{
		{err: &control.Problem{Status: 400, Message: "invalid gate-report cursor"}, code: 2, say: "invalid gate-report cursor"},
		{err: &control.Problem{Status: 404, Message: "no repository x is registered"}, code: 1, say: "no repository x"},
		{err: errors.New("connection refused"), code: 1, say: "connection refused"},
		{code: 1, say: "holds no report; is it older than this engine?"},
		{reply: control.Response{Report: &control.GateReport{View: "runs"}}, code: 0},
	} {
		server := &fakeServer{answer: func(control.Request) (control.Response, error) { return c.reply, c.err }}
		if code, _, errOut := run(t, server, nil, "x", "--cursor", "c"); code != c.code || !strings.Contains(errOut, c.say) {
			t.Errorf("%v: exit %d, %q", c.err, code, errOut)
		}
	}
	var errOut bytes.Buffer
	code := Main([]string{"r1"}, Env{Err: &errOut, Connect: func() (Caller, error) { return nil, errors.New("no server URL") }})
	if code != 1 || errOut.String() != "engine timings: no server URL\n" {
		t.Errorf("no connection: exit %d, %q", code, errOut.String())
	}
}
