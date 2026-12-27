package controlcmd

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/session"
)

func TestPreviewReadsOriginWithoutSyncingTheControlClone(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	e, svc := environment(t)
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	git := func(dir string, args ...string) string {
		t.Helper()
		out, err := session.RunCommand(dir, nil, "git", args...)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(out)
	}
	remote := t.TempDir()
	git(remote, "init", "-q", "-b", "main")
	git(remote, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-qm", "base", "--allow-empty")
	base := git(remote, "rev-parse", "HEAD")
	clone := filepath.Join(e.Home, session.ControlReposDir, "owner", "demo")
	git(e.Home, "clone", "-q", remote, clone)
	git(clone, "checkout", "-qb", "local")
	before := git(clone, "show-ref")
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", remote).Item
	command(t, e, "repo", "gates", repo.ID, "--version", "1", "--focused", "fast", "--full", "all")
	p := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Demo", "--delivery", "plan").Item
	git(remote, "branch", p.Integration.Branch, base)
	if err := svc.RecordBranch(p.ID, base, base); err != nil {
		t.Fatal(err)
	}
	wired, _, _, _ := wire(svc.Store, "", e)
	preview, err := wired.Execute(control.Actor{Role: "operator", Name: "operator"}, control.Request{Op: "conversion-preview", ID: p.ID})
	if err != nil || len(preview.Conversion.Blockers) != 0 {
		t.Fatal(preview.Conversion, err)
	}
	if git(clone, "show-ref") != before || git(clone, "branch", "--show-current") != "local" || git(clone, "rev-parse", "HEAD") != base {
		t.Fatal("preview changed clone")
	}
}
