package hostops

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// change commits files on parent in the work clone and publishes it as
// branch; an empty content removes the file.
func (p *planRemote) change(parent, branch string, files map[string]string) string {
	p.t.Helper()
	p.git(p.work, "checkout", "--quiet", "--detach", parent)
	for name, content := range files {
		path := filepath.Join(p.work, name)
		if content == "" {
			if err := os.Remove(path); err != nil {
				p.t.Fatal(err)
			}
			continue
		}
		write(p.t, path, content, 0o644)
	}
	p.git(p.work, "add", "--all")
	p.git(p.work, "commit", "--quiet", "-m", branch)
	return p.publish(p.rev(p.work, "HEAD"), branch)
}

// Both sides are read from the commit they share: whole lists, both names of
// a rename, and names Git would quote, while no ref of the clone moves.
func TestBothSidesAreReadFromTheCommitTheyShare(t *testing.T) {
	t.Parallel()
	p := created(t)
	p.main = p.change(p.main, "main", map[string]string{"old name.txt": strings.Repeat("kept\n", 20), "api/a": "one\n"})
	many := map[string]string{"api/a": "two\n", "docs/é \"q\".md": "x\n"}
	for i := range 400 {
		many[fmt.Sprintf("ui/%d", i)] = "x\n"
	}
	head := p.change(p.main, "task", many)
	base := p.change(p.main, "main", map[string]string{"old name.txt": "", "new/name.txt": strings.Repeat("kept\n", 20)})
	clone := filepath.Join(p.d.Home, ".local/share/engine/control-repos/o/r")
	before := p.git(clone, "for-each-ref")
	pr, incoming, err := bothSides(p.d, "o/r", base, head)
	if err != nil {
		t.Fatal(err)
	}
	if len(pr) != 402 || !slices.Contains(pr, `docs/é "q".md`) || !slices.Contains(pr, "ui/399") || slices.Contains(pr, "old name.txt") {
		t.Errorf("the PR's %d paths %q", len(pr), pr)
	}
	if !slices.Equal(incoming, []string{"new/name.txt", "old name.txt"}) {
		t.Errorf("incoming %q; want both names of the rename", incoming)
	}
	if after := p.git(clone, "for-each-ref"); after != before {
		t.Errorf("the read moved refs from %s to %s", before, after)
	}
}

func TestChangedFilesThatCannotBeReadAreAnError(t *testing.T) {
	t.Parallel()
	p := created(t)
	head := p.change(p.main, "task", map[string]string{"api/a": "one\n"})
	odd := p.change(p.main, "odd", map[string]string{"two\nlines": "x\n"})
	unrelated := p.publish(p.git(p.work, "commit-tree", head+"^{tree}", "-m", "unrelated"), "unrelated")
	for name, c := range map[string]struct{ repo, base, head string }{
		"a name with a line break": {"o/r", p.main, odd},
		"no shared commit":         {"o/r", unrelated, head},
		"a commit origin lacks":    {"o/r", p.main, offTip},
		"no clone":                 {"o/other", p.main, head},
		"not a repository":         {"r", p.main, head},
	} {
		if pr, incoming, err := bothSides(p.d, c.repo, c.base, c.head); err == nil {
			t.Errorf("%s: read %q and %q", name, pr, incoming)
		}
	}
	noise := func(...string) (string, error) { return "warning: odd attributes\na.md\x00", nil }
	if paths, err := changedPaths(noise, p.main, head); err == nil {
		t.Errorf("a warning was read as the path %q", paths)
	}
	for _, garbled := range []string{"a.md", "a.md\x00b"} {
		if paths, err := changedPaths(func(...string) (string, error) { return garbled, nil }, p.main, head); err == nil {
			t.Errorf("%q was read as %q", garbled, paths)
		}
	}
	if paths, err := changedPaths(func(...string) (string, error) { return "", nil }, p.main, head); err != nil || paths != nil {
		t.Errorf("no change was read as %q, %v", paths, err)
	}
}
