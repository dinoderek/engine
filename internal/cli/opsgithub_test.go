package cli

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// devScript is the repo's own ./dev: a usage that offers doctor, and a
// doctor that fails with the text of ~/doctor.fail on a host that has one.
const devScript = `#!/bin/sh
case "$1" in
doctor)
  if [ -f "$HOME/doctor.fail" ]; then cat "$HOME/doctor.fail"; exit 1; fi
  echo "doctor: every tool is installed"; exit 0 ;;
"")
  echo "usage: ./dev <verb>"
  echo "  doctor   install the tools and report any gap"
  echo "  test     run the gates"
  exit 0 ;;
*) echo "unknown verb $1" >&2; exit 2 ;;
esac
`

// ghCheck is one entry of a PR's status check rollup.
type ghCheck struct {
	Type       string    `json:"__typename"`
	Name       string    `json:"name"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"`
	StartedAt  time.Time `json:"startedAt"`
}

// ghPR is a pull request of the fleet's repo. Track makes its head follow
// its branch on origin while it is open, as a plan's final PR does; Base,
// main when empty, is the branch it targets, and Cross a head in a fork.
// Merged is the commit its merge made.
type ghPR struct {
	Number              int
	Branch, Head, Title string
	Body, State         string
	Checks              []ghCheck
	Track, Cross        bool
	Base, Merged        string
	// Opened and MergedAt are when it opened and merged.
	Opened, MergedAt time.Time
	// Comments are what was said on it.
	Comments []string
}

// ghPush is a push the repository's activity API lists.
type ghPush struct {
	ID     int64     `json:"id"`
	At     time.Time `json:"timestamp"`
	Type   string    `json:"activity_type"`
	Before string    `json:"before"`
	After  string    `json:"after"`
}

// ghRun is a GitHub Actions run.
type ghRun struct {
	ID         int64     `json:"id"`
	Attempt    int       `json:"run_attempt"`
	Name       string    `json:"name"`
	Event      string    `json:"event"`
	Head       string    `json:"head_sha"`
	Status     string    `json:"status"`
	Conclusion string    `json:"conclusion"`
	Created    time.Time `json:"created_at"`
	Started    time.Time `json:"run_started_at"`
	Updated    time.Time `json:"updated_at"`
}

// fakeGitHub is GitHub for the fleet's one repo: its origin is a bare
// repository on disk, which every host clones and pushes to with real git,
// and its pull requests live here. A merge squashes the PR's head onto main
// in the bare repository, with the subject and body gh pr merge was given.
type fakeGitHub struct {
	f      *opsFleet
	slug   string
	origin string
	mu     sync.Mutex
	prs    map[int]*ghPR
	next   int
	// merges are the PRs merged, in order.
	merges []int
	// pushes and runs are each branch's pushes and Actions runs, which
	// only a test that adds them has.
	pushes map[string][]ghPush
	runs   map[string][]ghRun
}

// newGitHub makes the bare origin, with main holding a README and devScript.
func newGitHub(f *opsFleet, slug string, h *opsHost) *fakeGitHub {
	g := &fakeGitHub{f: f, slug: slug, origin: filepath.Join(f.t.TempDir(), "app.git"), prs: map[int]*ghPR{}, next: 40,
		pushes: map[string][]ghPush{}, runs: map[string][]ghRun{}}
	h.git("", "init", "--quiet", "--bare", "-b", "main", g.origin)
	seed := filepath.Join(f.t.TempDir(), "seed")
	h.git("", "clone", "--quiet", g.origin, seed)
	writeFile(f.t, filepath.Join(seed, "README.md"), "# App\n")
	writeExec(f.t, filepath.Join(seed, "dev"), devScript)
	h.git(seed, "add", ".")
	h.git(seed, "commit", "--quiet", "-m", "Start the app")
	h.git(seed, "push", "--quiet", "origin", "main")
	return g
}

// originGit runs git in the bare origin.
func (g *fakeGitHub) originGit(args ...string) string {
	return g.f.hosts[g.f.names[0]].git(g.origin, args...)
}

// open opens a PR of branch at head and returns its number.
func (g *fakeGitHub) open(branch, head, title, body string) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.next++
	g.prs[g.next] = &ghPR{Number: g.next, Branch: branch, Head: head, Title: title, Body: body, State: "OPEN", Opened: g.f.clock.now()}
	return g.next
}

// pushed lists a push to branch from before to after, at.
func (g *fakeGitHub) pushed(branch, before, after string, at time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	id := int64(900 + len(g.pushes[branch]))
	g.pushes[branch] = append(g.pushes[branch], ghPush{ID: id, At: at, Type: "push", Before: before, After: after})
}

// ran lists a four-minute run of the gates workflow on branch at head,
// from start, with conclusion.
func (g *fakeGitHub) ran(branch, head, conclusion string, start time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	id := int64(700 + len(g.runs[branch]))
	g.runs[branch] = append(g.runs[branch], ghRun{ID: id, Attempt: 1, Name: "gates", Event: "push", Head: head, Status: "completed",
		Conclusion: conclusion, Created: start, Started: start, Updated: start.Add(4 * time.Minute)})
}

func (g *fakeGitHub) url(n int) string {
	return fmt.Sprintf("https://github.com/%s/pull/%d", g.slug, n)
}

// check adds a run of the check called name to PR n: pending, or completed
// with conclusion, started at.
func (g *fakeGitHub) check(n int, name, conclusion string, at time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	c := ghCheck{Type: "CheckRun", Name: name, Status: "COMPLETED", Conclusion: conclusion, StartedAt: at}
	if conclusion == "" {
		c.Status = "IN_PROGRESS"
	}
	g.prs[n].Checks = append(g.prs[n].Checks, c)
}

// finish completes the newest run of check name on PR n with conclusion.
func (g *fakeGitHub) finish(n int, name, conclusion string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	checks := g.prs[n].Checks
	for i := len(checks) - 1; i >= 0; i-- {
		if checks[i].Name == name {
			checks[i].Status, checks[i].Conclusion = "COMPLETED", conclusion
			return
		}
	}
}

func (g *fakeGitHub) pr(n int) ghPR {
	g.mu.Lock()
	defer g.mu.Unlock()
	return *g.prs[n]
}

// run answers the gh command lines engine runs.
func (g *fakeGitHub) run(args ...string) (string, error) {
	line := strings.Join(args, " ")
	switch {
	case len(args) > 4 && args[0] == "pr" && args[1] == "view" && args[3] == "-R" && args[4] == g.slug:
		return g.view(args[2])
	case len(args) == 4 && args[0] == "api" && strings.HasPrefix(args[1], "repos/"+g.slug+"/git/commits/"):
		sha := filepath.Base(args[1])
		return fmt.Sprintf(`{"tree":%q,"parent":%q}`, g.originGit("rev-parse", sha+"^{tree}"), g.originGit("rev-parse", sha+"^")), nil
	case len(args) == 4 && args[0] == "api" && strings.HasPrefix(args[1], "repos/"+g.slug+"/compare/"):
		return g.compare(strings.TrimPrefix(args[1], "repos/"+g.slug+"/compare/"), args[3])
	case len(args) > 2 && args[0] == "repo" && args[1] == "view" && args[2] == g.slug:
		return "main\n", nil
	case len(args) > 4 && args[0] == "pr" && args[1] == "merge" && args[4] == g.slug:
		return g.merge(args)
	case len(args) > 4 && args[0] == "pr" && args[1] == "close" && args[4] == g.slug:
		return g.closePR(args)
	case len(args) > 5 && args[0] == "api" && args[3] == "repos/"+g.slug+"/activity":
		return g.listed(func() any { return append([]ghPush{}, g.pushes[strings.TrimPrefix(args[5], "ref=refs/heads/")]...) })
	case len(args) > 5 && args[0] == "api" && args[3] == "repos/"+g.slug+"/actions/runs":
		return g.listed(func() any {
			return map[string][]ghRun{"workflow_runs": append([]ghRun{}, g.runs[strings.TrimPrefix(args[5], "branch=")]...)}
		})
	}
	g.f.t.Errorf("unexpected gh %s", line)
	return "", fmt.Errorf("gh %s: not in this fleet", line)
}

// listed is the JSON of what list reads, under g.mu.
func (g *fakeGitHub) listed(list func() any) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	data, err := json.Marshal(list())
	return string(data), err
}

func (g *fakeGitHub) view(number string) (string, error) {
	n, _ := strconv.Atoi(number)
	g.mu.Lock()
	defer g.mu.Unlock()
	p, ok := g.prs[n]
	if !ok {
		return "", fmt.Errorf("gh pr view %s: no pull request", number)
	}
	owner, name, _ := strings.Cut(g.slug, "/")
	comments := []map[string]string{}
	for _, body := range p.Comments {
		comments = append(comments, map[string]string{"body": body})
	}
	data, err := json.Marshal(map[string]any{"number": p.Number, "createdAt": p.Opened, "mergedAt": p.MergedAt, "state": p.State, "headRefOid": g.headOf(p), "baseRefName": cmp.Or(p.Base, "main"), "mergeable": "MERGEABLE",
		"mergeStateStatus": "CLEAN", "reviewDecision": "", "statusCheckRollup": p.Checks, "title": p.Title, "body": p.Body,
		"headRefName": p.Branch, "isCrossRepository": p.Cross, "headRepository": map[string]string{"name": name},
		"headRepositoryOwner": map[string]string{"login": owner}, "mergeCommit": map[string]string{"oid": p.Merged}, "comments": comments})
	return string(data), err
}

// headOf is the PR's head: while a tracking PR is open, its branch's tip on
// origin. g.mu is held.
func (g *fakeGitHub) headOf(p *ghPR) string {
	if !p.Track || p.State != "OPEN" {
		return p.Head
	}
	out, _ := g.f.hosts[g.f.names[0]].run(g.origin, nil, "git", "rev-parse", "--verify", "--quiet", "refs/heads/"+p.Branch)
	return strings.TrimSpace(out)
}

// compare answers the compare API's a...b: behind_by is the commits of a
// that b lacks, ahead_by those of b that a lacks. A task's read asks for a's
// commit too.
func (g *fakeGitHub) compare(span, field string) (string, error) {
	a, b, _ := strings.Cut(span, "...")
	if field == "{base: .base_commit.sha, behind: .behind_by}" {
		return `{"base":"` + g.originGit("rev-parse", a) + `","behind":` + g.originGit("rev-list", "--count", b+".."+a) + "}\n", nil
	}
	if strings.Contains(field, ".files") {
		files := []string{}
		for _, path := range strings.Fields(g.originGit("diff", "--name-only", span)) {
			files = append(files, fmt.Sprintf(`{"filename":%q,"status":"modified"}`, path))
		}
		return fmt.Sprintf(`{"base":%q,"behind":%s,"files":[%s]}`, g.originGit("rev-parse", a), g.originGit("rev-list", "--count", b+".."+a), strings.Join(files, ",")), nil
	}
	if field == ".behind_by" {
		a, b = b, a
	}
	return g.originGit("rev-list", "--count", a+".."+b) + "\n", nil
}

// closePR closes an open PR with the comment it is given. Its branch stays.
func (g *fakeGitHub) closePR(args []string) (string, error) {
	n, _ := strconv.Atoi(args[2])
	g.mu.Lock()
	defer g.mu.Unlock()
	p := g.prs[n]
	if p == nil || p.State != "OPEN" {
		return "", fmt.Errorf("gh pr close %d: not open", n)
	}
	p.State, p.Head = "CLOSED", g.headOf(p)
	if i := slices.Index(args, "--comment"); i > 0 {
		p.Comments = append(p.Comments, args[i+1])
	}
	return "", nil
}

// merge squashes the PR's head onto main: a new commit with the merged tree,
// main as its parent, and the subject and body as its message.
func (g *fakeGitHub) merge(args []string) (string, error) {
	n, _ := strconv.Atoi(args[2])
	flag := func(name string) string { return args[slices.Index(args, name)+1] }
	g.mu.Lock()
	p := g.prs[n]
	open := p != nil && p.State == "OPEN" && g.headOf(p) == flag("--match-head-commit")
	head := ""
	if open {
		head = g.headOf(p)
	}
	g.mu.Unlock()
	if !open || !slices.Contains(args, "--squash") {
		return "", fmt.Errorf("gh pr merge %d: refused %q", n, args)
	}
	msg := filepath.Join(g.f.t.TempDir(), "message")
	writeFile(g.f.t, msg, flag("--subject")+"\n\n"+flag("--body")+"\n")
	tree := g.originGit("merge-tree", "--write-tree", "main", head)
	commit := g.originGit("commit-tree", tree, "-p", "main", "-F", msg)
	g.originGit("update-ref", "refs/heads/main", commit)
	_ = os.Remove(msg)
	g.mu.Lock()
	defer g.mu.Unlock()
	p.State, p.Head, p.Merged, p.MergedAt = "MERGED", head, commit, g.f.clock.now()
	g.merges = append(g.merges, n)
	return "", nil
}
