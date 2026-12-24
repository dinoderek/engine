package controlcmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestRepoBehindCommands(t *testing.T) {
	t.Parallel()
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "remote").Item
	if command(t, e, "repo", "show", repo.ID).Item.BehindMode != "strict" {
		t.Fatal("default")
	}
	command(t, e, "repo", "gates", repo.ID, "--version", "1", "--focused", "test", "--full", "all", "--check", "ci")
	path := filepath.Join(t.TempDir(), "rule.toml")
	write := func(data string) {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	args := []string{"repo", "behind", "demo", "relaxed", "--version", "2", "--rule-file", path}
	write("leaf=['tests']\n[paths]\n'src/'=['api','tests']")
	command(t, e, args...)
	got := command(t, e, "repo", "show", repo.ID).Item
	if got.BehindMode != "relaxed" || got.BehindRule.Leaf[0] != "tests" || len(got.BehindRule.Paths["src/"]) != 2 {
		t.Fatal(got)
	}
	if command(t, e, "repo", "behind", repo.ID, "strict", "--version", "3").Item.BehindRule != nil {
		t.Fatal("strict retained rule")
	}
	write("shareable=['docs']\nexclusive=['db']\nfull=['build']\n[paths]\n'docs/'=['docs']\n'db/'=['db']\n'go.mod'=['build']")
	command(t, e, "repo", "behind", repo.ID, "relaxed", "--version", "4", "--rule-file", path)
	if rule := command(t, e, "repo", "show", repo.ID).Item.BehindRule; rule.Shareable[0] != "docs" || rule.Exclusive[0] != "db" || rule.Full[0] != "build" {
		t.Fatal(rule)
	}
	write("unlisted='refuse'\ncommit_limit=40\n[paths]\n'src/'=['api']")
	command(t, e, "repo", "behind", repo.ID, "relaxed", "--version", "5", "--rule-file", path)
	if rule := command(t, e, "repo", "show", repo.ID).Item.BehindRule; rule.Unlisted != control.UnlistedRefuse || rule.CommitLimit != 40 {
		t.Fatal(rule)
	}
	// Without a file, the map has no exceptions.
	command(t, e, "repo", "behind", repo.ID, "relaxed", "--version", "6")
	if rule := command(t, e, "repo", "show", repo.ID).Item.BehindRule; rule.Unlisted != control.UnlistedOrdinary || len(rule.Paths) != 0 || rule.CommitLimit != 0 {
		t.Fatal(rule)
	}
	write("unknown = true")
	for _, bad := range [][]string{args, append(args[:3:3], "lenient"), args[:3], {"repo", "behind"}, {"repo", "behind", "demo", "strict", "--bad"}} {
		if _, err := Parse(bad, e); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}
