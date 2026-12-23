package controlrun

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/remote"
)

// green is a check rollup in which the gate contract's one check, test,
// succeeded; red is one in which it failed.
const (
	greenRollup = `{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"SUCCESS"}`
	redRollup   = `{"__typename":"CheckRun","name":"test","status":"COMPLETED","conclusion":"FAILURE"}`
)

// github is a fake GitHub over a real bare origin: it answers the gh calls
// the host's merge op makes from origin's refs, and merges a PR by writing
// its merge commit onto main there, as GitHub would. Every other command
// runs for real.
type github struct {
	t    *testing.T
	bare string
	prs  map[int]*pullRequest
	// merges are the PRs gh pr merge merged, in order.
	merges []int
	// loseMerge lands the next merge, then fails its reply.
	loseMerge bool
}

// pullRequest is one PR: its head branch and check rollup, and once merged,
// the head it merged at and the commit the merge made.
type pullRequest struct {
	branch, state, checks string
	head, commit          string
	// merge is its mergeStateStatus, CLEAN when empty.
	merge string
}

func newGitHub(t *testing.T, bare string) *github {
	return &github{t: t, bare: bare, prs: map[int]*pullRequest{}}
}

// open opens PR n from branch into main, its checks green.
func (g *github) open(n int, branch string) *pullRequest {
	pr := &pullRequest{branch: branch, state: "OPEN", checks: greenRollup}
	g.prs[n] = pr
	return pr
}

func (g *github) git(args ...string) (string, error) {
	out, err := realGit(g.bare, nil, "git", args...)
	return strings.TrimSpace(out), err
}

// headOf is pr's head: the commit it merged at, or its branch's tip.
func (g *github) headOf(pr *pullRequest) string {
	if pr.head != "" {
		return pr.head
	}
	head, _ := g.git("rev-parse", "--verify", "--quiet", "refs/heads/"+pr.branch)
	return head
}

func (g *github) run(dir string, env []string, name string, args ...string) (string, error) {
	if name != "gh" {
		return realGit(dir, env, name, args...)
	}
	switch {
	case len(args) > 2 && args[0] == "pr" && args[1] == "view":
		return g.view(args)
	case len(args) > 1 && args[0] == "repo" && args[1] == "view":
		return "main\n", nil
	case len(args) > 1 && args[0] == "api":
		if _, commit, ok := strings.Cut(args[1], "/git/commits/"); ok {
			tree, err := g.git("rev-parse", commit+"^{tree}")
			if err != nil {
				return "", err
			}
			parent, err := g.git("rev-parse", commit+"^")
			if err != nil {
				return "", err
			}
			return encode(map[string]string{"tree": tree, "parent": parent})
		}
		return g.compare(args)
	case len(args) > 2 && args[0] == "pr" && args[1] == "merge":
		return g.merge(args)
	}
	return "", fmt.Errorf("fake GitHub: unexpected gh %q", args)
}

func (g *github) pr(arg string) (*pullRequest, error) {
	n, _ := strconv.Atoi(arg)
	if pr, ok := g.prs[n]; ok {
		return pr, nil
	}
	return nil, fmt.Errorf("fake GitHub: no PR %s", arg)
}

func (g *github) view(args []string) (string, error) {
	pr, err := g.pr(args[2])
	if err != nil {
		return "", err
	}
	head := g.headOf(pr)
	if slices.Contains(args, "state,headRefOid,mergeCommit") {
		return encode(map[string]any{"state": pr.state, "headRefOid": head, "mergeCommit": map[string]string{"oid": pr.commit}})
	}
	var checks []any
	if err := json.Unmarshal([]byte("["+pr.checks+"]"), &checks); err != nil {
		return "", err
	}
	return encode(map[string]any{"state": pr.state, "headRefOid": head, "baseRefName": "main", "mergeable": "MERGEABLE",
		"mergeStateStatus": cmp.Or(pr.merge, "CLEAN"), "statusCheckRollup": checks, "title": "Deliver", "body": "",
		"headRefName": pr.branch, "isCrossRepository": false, "headRepository": map[string]string{"name": "demo"},
		"headRepositoryOwner": map[string]string{"login": "owner"}})
}

func encode(v any) (string, error) {
	data, err := json.Marshal(v)
	return string(data), err
}

// compare answers repos/<r>/compare/<a>...<b> with the commits b lacks of a
// (.behind_by) or a lacks of b (.ahead_by), a's commit, or both of a task's.
func (g *github) compare(args []string) (string, error) {
	_, span, _ := strings.Cut(args[1], "/compare/")
	a, b, _ := strings.Cut(span, "...")
	if strings.Contains(args[len(args)-1], "files:") {
		base, err := g.git("rev-parse", a)
		if err != nil {
			return "", err
		}
		count, err := g.git("rev-list", "--count", b+".."+a)
		if err != nil {
			return "", err
		}
		behind, err := strconv.Atoi(count)
		if err != nil {
			return "", err
		}
		paths, err := g.git("diff", "--name-only", span)
		if err != nil {
			return "", err
		}
		files := []map[string]string{}
		for path := range strings.SplitSeq(paths, "\n") {
			files = append(files, map[string]string{"filename": path, "status": "added"})
		}
		return encode(map[string]any{"base": base, "behind": behind, "files": files})
	}
	switch args[len(args)-1] {
	case ".base_commit.sha":
		return g.git("rev-parse", a)
	case "{base: .base_commit.sha, behind: .behind_by}":
		base, err := g.git("rev-parse", a)
		if err != nil {
			return "", err
		}
		behind, err := g.git("rev-list", "--count", b+".."+a)
		return `{"base":"` + base + `","behind":` + behind + `}`, err
	}
	if args[len(args)-1] == ".behind_by" {
		a, b = b, a
	}
	return g.git("rev-list", "--count", a+".."+b)
}

// merge merges a PR at --match-head-commit onto main, by its method.
func (g *github) merge(args []string) (string, error) {
	pr, err := g.pr(args[2])
	if err != nil {
		return "", err
	}
	head := args[slices.Index(args, "--match-head-commit")+1]
	if pr.state != "OPEN" || g.headOf(pr) != head {
		return "", errors.New("fake GitHub: the PR is not open at " + head)
	}
	main, err := g.git("rev-parse", "refs/heads/main")
	if err != nil {
		return "", err
	}
	parents := []string{"-p", main}
	if slices.Contains(args, "--merge") {
		parents = append(parents, "-p", head)
	}
	tree, err := g.git("merge-tree", "--write-tree", main, head)
	if err != nil {
		return "", err
	}
	commit, err := g.git(append([]string{"commit-tree", tree, "-m", "Deliver"}, parents...)...)
	if err == nil {
		_, err = g.git("update-ref", "refs/heads/main", commit, main)
	}
	if err != nil {
		return "", err
	}
	pr.state, pr.head, pr.commit = "MERGED", head, commit
	n, _ := strconv.Atoi(args[2])
	g.merges = append(g.merges, n)
	if g.loseMerge {
		g.loseMerge = false
		return "", errors.New("connection reset after the merge")
	}
	return "", nil
}

// ControlMerge runs the host's real merge op against the fake GitHub.
func (g *gitHost) ControlMerge(r hostops.MergeRequest) (hostops.Merged, error) {
	g.mergeRequests = append(g.mergeRequests, r)
	if g.mergeUnreachable {
		return hostops.Merged{}, &remote.UnreachableError{Host: "devbox", Address: "devbox", Detail: "no route to host"}
	}
	if g.duringMerge != nil {
		g.duringMerge()
	}
	if g.mergeReply != nil {
		return *g.mergeReply, nil
	}
	return hostops.Merge(hostops.Deps{Home: g.t.TempDir(), Run: g.gh.run}, r)
}
