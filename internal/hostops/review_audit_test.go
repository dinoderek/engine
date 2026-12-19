package hostops

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestReviewAuditListsTheOriginalCommitsOfASquashedPR(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	base, work := bareRemote(t), t.TempDir()
	origin := filepath.Join(base, "o", "r.git")
	mustGit(t, work, "clone", "--quiet", origin, ".")
	mustGit(t, work, "switch", "--quiet", "-c", "candidate")
	mustGit(t, work, "commit", "--allow-empty", "--quiet", "-m", "reviewed")
	reviewed := auditSHA(t, work, "HEAD")
	mustGit(t, work, "commit", "--allow-empty", "--quiet", "-m", "post-review")
	fix := auditSHA(t, work, "HEAD")
	mustGit(t, work, "switch", "--quiet", "main")
	mustGit(t, work, "commit", "--allow-empty", "--quiet", "-m", "upstream")
	upstream := auditSHA(t, work, "HEAD")
	mustGit(t, work, "switch", "--quiet", "candidate")
	mustGit(t, work, "merge", "--quiet", "--no-edit", "main")
	head := auditSHA(t, work, "HEAD")
	mustGit(t, work, "switch", "--quiet", "main")
	mustGit(t, work, "merge", "--quiet", "--squash", "candidate")
	mustGit(t, work, "commit", "--allow-empty", "--quiet", "-m", "squashed")
	landed := auditSHA(t, work, "HEAD")
	mustGit(t, work, "push", "--quiet", "origin", "main", "candidate")

	run := func(dir string, env []string, name string, args ...string) (string, error) {
		if name == "gh" {
			return fmt.Sprintf(`{"state":"MERGED","headRefOid":%q,"mergeCommit":{"oid":%q}}`, head, landed), nil
		}
		return realGit(dir, env, name, args...)
	}
	d := Deps{Run: run, Home: t.TempDir(), BaseURL: base}
	req := ReviewAuditRequest{Repo: "o/r", PR: 7, Reviewed: reviewed}
	got, err := ReviewAudit(d, req)
	if err != nil || got.Head != head || got.Landed != landed || !slices.Equal(got.Commits, []string{fix, head}) {
		t.Fatalf("audit = %+v, %v, want original commits %s and %s, excluding upstream %s", got, err, fix, head, upstream)
	}
}

func auditSHA(t *testing.T, work, rev string) string {
	t.Helper()
	out, err := realGit(work, nil, "git", "rev-parse", rev)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}
