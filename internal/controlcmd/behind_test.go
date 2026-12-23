package controlcmd

import (
	"os"
	"path/filepath"
	"testing"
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
	write("unknown = true")
	for _, bad := range [][]string{args, args[:6], args[:3], {"repo", "behind"}, {"repo", "behind", "demo", "strict", "--bad"}} {
		if _, err := Parse(bad, e); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
}
