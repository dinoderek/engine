package controlcmd

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestRepoInstructionsRoundTrip(t *testing.T) {
	t.Parallel()
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "remote",
		"--requires", "ios", "--instructions", "Build locally.").Item
	check := func(want string, caps ...string) {
		t.Helper()
		got := command(t, e, "repo", "show", repo.ID).Item
		if !slices.Equal(got.Requires, caps) {
			t.Errorf("requires = %v, want %v", got.Requires, caps)
		}
		if want == "" {
			if got.Instructions != nil {
				t.Errorf("instructions not cleared: %q", *got.Instructions)
			}
		} else if got.Instructions == nil || *got.Instructions != want {
			t.Errorf("repo show = %+v, want instructions %q", got, want)
		}
	}
	check("Build locally.", "ios")
	text := "Use a simulator.\n  Keep this indentation.\n"
	path := filepath.Join(t.TempDir(), "rules.md")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	command(t, e, "repo", "edit", repo.ID, "--version", "1", "--instructions-file", path)
	check(text, "ios")
	command(t, e, "repo", "edit", repo.ID, "--version", "2", "--requires", "docker")
	check(text, "docker")
	e.In = strings.NewReader("Run the fast tests.")
	command(t, e, "repo", "edit", repo.ID, "--version", "3", "--instructions-file", "-", "--requires", "")
	check("Run the fast tests.")
	command(t, e, "repo", "edit", repo.ID, "--version", "4", "--instructions", "", "--requires", "vm")
	check("", "vm")
}

func TestInstructionFlagsRejectInvalidInput(t *testing.T) {
	t.Parallel()
	e, _ := environment(t)
	for _, args := range [][]string{
		{"task", "create", "--instructions", "no"},
		{"plan", "edit", "p1", "--instructions-file", "-"},
		{"repo", "show", "r1", "--instructions", "no"},
		{"repo", "add", "--instructions", "one", "--instructions-file", "-"},
		{"repo", "edit", "r1", "--instructions-file", filepath.Join(t.TempDir(), "missing")},
		{"repo", "add", "--instructions", "\xff"},
	} {
		if _, err := Parse(args, e); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}
