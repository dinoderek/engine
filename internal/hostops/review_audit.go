package hostops

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dinoderek/engine/internal/session"
)

// ReviewAuditRequest identifies the delivered source and target commits.
// For a task PR the host reads any missing commits from the merged PR.
type ReviewAuditRequest struct {
	Repo, Remote string
	PR           int
	Head, Landed string
	Reviewed     string
	Base         string
	Sync         bool
}

type ReviewAuditReply struct {
	Head    string   `json:"head"`
	Landed  string   `json:"landed"`
	Commits []string `json:"commits,omitempty"`
}

func bindReviewAuditFlags(fs *flag.FlagSet, r *ReviewAuditRequest) {
	fs.StringVar(&r.Repo, "repo", "", "")
	fs.StringVar(&r.Remote, "remote", "", "")
	fs.IntVar(&r.PR, "pr", 0, "")
	fs.StringVar(&r.Head, "head", "", "")
	fs.StringVar(&r.Landed, "landed", "", "")
	fs.StringVar(&r.Reviewed, "reviewed", "", "")
	fs.StringVar(&r.Base, "base", "", "")
	fs.BoolVar(&r.Sync, "sync", false, "")
}

// ReviewAudit reads the commits introduced since review on the delivered
// source head. For a PR, the landed commit's first parent excludes history
// already on the target branch, including upstream commits in a refresh.
func ReviewAudit(d Deps, r ReviewAuditRequest) (ReviewAuditReply, error) {
	repo, err := session.ParseRepo(r.Repo)
	if err != nil {
		return ReviewAuditReply{}, refuse("%v", err)
	}
	if err := readAuditPR(d, &r); err != nil {
		return ReviewAuditReply{}, err
	}
	if !fullSHA.MatchString(r.Head) || !fullSHA.MatchString(r.Landed) ||
		r.Reviewed != "" && !fullSHA.MatchString(r.Reviewed) || r.Base != "" && !fullSHA.MatchString(r.Base) {
		return ReviewAuditReply{}, refuse("review audit needs full commit SHAs")
	}
	out := ReviewAuditReply{Head: r.Head, Landed: r.Landed}
	if r.Reviewed == "" || r.Reviewed == r.Head {
		return out, nil
	}
	out.Commits, err = auditCommits(d, repo, r)
	return out, err
}

func readAuditPR(d Deps, r *ReviewAuditRequest) error {
	if r.PR < 1 || r.Head != "" && r.Landed != "" {
		return nil
	}
	raw, err := d.Run(d.Home, nil, "gh", "pr", "view", strconv.Itoa(r.PR), "-R", r.Repo, "--json", "state,headRefOid,mergeCommit")
	if err != nil {
		return fmt.Errorf("read merged PR %s#%d: %w", r.Repo, r.PR, err)
	}
	var pr landedPR
	if err := json.Unmarshal([]byte(raw), &pr); err != nil {
		return fmt.Errorf("decode merged PR %s#%d: %w", r.Repo, r.PR, err)
	}
	if pr.State != "MERGED" {
		return fmt.Errorf("PR %s#%d is %s", r.Repo, r.PR, pr.State)
	}
	r.Head, r.Landed = pr.Head, pr.MergeCommit.Oid
	return nil
}

func auditCommits(d Deps, repo session.Repo, r ReviewAuditRequest) ([]string, error) {
	dir, err := (session.Repos{Home: d.Home, Control: true}).Path(repo)
	if err != nil {
		return nil, err
	}
	origin := "origin"
	if _, err := os.Stat(filepath.Join(dir, ".git")); os.IsNotExist(err) {
		dir, err = os.MkdirTemp("", "engine-review-audit-")
		if err != nil {
			return nil, err
		}
		defer func() { _ = os.RemoveAll(dir) }()
		if _, err := d.Run(dir, nil, "git", "init", "--bare", "--quiet"); err != nil {
			return nil, err
		}
		origin = auditOrigin(d, repo, r.Remote)
	}
	return listAuditCommits(d, dir, origin, r)
}

func auditOrigin(d Deps, repo session.Repo, registered string) string {
	if registered != "" {
		return registered
	}
	base := d.BaseURL
	if base == "" {
		base = session.GitHubURL
	}
	return strings.TrimRight(base, "/") + "/" + repo.String() + ".git"
}

func listAuditCommits(d Deps, dir, origin string, r ReviewAuditRequest) ([]string, error) {
	git := func(args ...string) (string, error) {
		return d.Run(dir, []string{"GIT_TERMINAL_PROMPT=0"}, "git", args...)
	}
	args := []string{"rev-list", "--reverse", "--topo-order", r.Head, "^" + r.Reviewed}
	tips := []string{r.Head, r.Reviewed}
	switch {
	case r.PR > 0:
		args = append(args, "^"+r.Landed+"^1")
		tips = append(tips, r.Landed)
	case r.Base != "":
		args = append(args, "^"+r.Base)
		tips = append(tips, r.Base)
	}
	if r.Sync {
		args = append(args, "^"+r.Head+"^2")
	}
	raw, err := git(args...)
	if err != nil {
		if err := fetchAuditCommits(git, origin, tips); err != nil {
			return nil, err
		}
		raw, err = git(args...)
		if err != nil {
			return nil, fmt.Errorf("list audit commits: %w", err)
		}
	}
	commits := strings.Fields(raw)
	for _, sha := range commits {
		if !fullSHA.MatchString(sha) {
			return nil, fmt.Errorf("git returned an invalid commit in the audit range")
		}
	}
	return commits, nil
}

// A reviewed commit may survive only in the clone after a branch is
// rewritten. Fetch only objects that are missing locally.
func fetchAuditCommits(git func(...string) (string, error), origin string, tips []string) error {
	var missing []string
	for _, sha := range tips {
		if _, err := git("cat-file", "-e", sha+"^{commit}"); err != nil {
			missing = append(missing, sha)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	args := []string{"fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--", origin}
	if _, err := git(append(args, missing...)...); err != nil {
		return fmt.Errorf("fetch audit commits: %w", err)
	}
	return nil
}
