package hostops

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/session"
)

// bothSides are the paths head and base each changed since the one commit
// they share, read by Git in this host's clone of repo, so no list is cut
// short. The commits are fetched by name and no ref moves.
func bothSides(d Deps, repo, base, head string) (pr, incoming []string, err error) {
	parsed, err := session.ParseRepo(repo)
	if err != nil {
		return nil, nil, err
	}
	clone, err := session.Repos{Run: d.Run, Home: d.Home, Control: true}.Open(parsed)
	if err != nil {
		return nil, nil, err
	}
	git := func(args ...string) (string, error) {
		return d.Run(clone.Path, []string{"GIT_TERMINAL_PROMPT=0"}, "git", args...)
	}
	if _, err := git("fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "origin", base, head); err != nil {
		return nil, nil, err
	}
	out, err := git("merge-base", base, head)
	if err != nil {
		return nil, nil, err
	}
	shared := strings.TrimSpace(out)
	if !fullSHA.MatchString(shared) {
		return nil, nil, fmt.Errorf("unexpected merge base %q", shared)
	}
	if pr, err = changedPaths(git, shared, head); err != nil {
		return nil, nil, err
	}
	incoming, err = changedPaths(git, shared, base)
	return pr, incoming, err
}

// changedPaths are the paths that differ between two commits, both names of
// a rename. A runner mixes what git warns into what it prints, always with a
// line break, so a path holding one is an error, never a wrong path.
func changedPaths(git func(args ...string) (string, error), from, to string) ([]string, error) {
	out, err := git("diff-tree", "-r", "-z", "--name-only", "--no-renames", "--ignore-submodules=none", from, to, "--")
	if err != nil || out == "" {
		return nil, err
	}
	list, whole := strings.CutSuffix(out, "\x00")
	if !whole || strings.ContainsAny(list, "\r\n") {
		return nil, errors.New("unreadable list of changed files")
	}
	return strings.Split(list, "\x00"), nil
}

// notMarkdown is the first of paths that is not a Markdown file, or "".
func notMarkdown(paths []string) string {
	if i := slices.IndexFunc(paths, func(p string) bool { return !strings.EqualFold(path.Ext(p), ".md") }); i >= 0 {
		return paths[i]
	}
	return ""
}
