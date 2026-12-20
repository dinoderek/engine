package checks

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// BaseEnv names the environment variable CI sets to the commit a change is
// judged against. Set but empty, all zeros or naming a missing commit, it
// means the base is unknown: the unit lane then skips incremental coverage.
const BaseEnv = "DEV_UNIT_BASE"

// changes maps a repository-relative Go file to the lines the change adds or
// edits in it.
type changes map[string]map[int]bool

func (c changes) add(file string, from, count int) {
	if count <= 0 {
		return
	}
	if c[file] == nil {
		c[file] = map[int]bool{}
	}
	for l := from; l < from+count; l++ {
		c[file][l] = true
	}
}

// ChangeBase returns the commit a change is judged against: the merge base of
// HEAD with flagBase, else with BaseEnv's commit, else with the remote's
// default branch. An unknown BaseEnv commit returns "" and why, not an error.
// The unit lane and ./dev test for --diff both take their base from here.
func (e Env) ChangeBase(flagBase string) (base, unknown string, err error) {
	from := flagBase
	if from == "" {
		if v, ok := e.lookupEnv(BaseEnv); ok {
			switch {
			case strings.Trim(v, "0") == "":
				return "", fmt.Sprintf("%s is %q", BaseEnv, v), nil
			case e.git("cat-file", "-e", v+"^{commit}") != nil:
				return "", fmt.Sprintf("%s names %s, which this clone lacks", BaseEnv, v), nil
			}
			from = v
		} else if from, err = e.defaultBranch(); err != nil {
			return "", "", err
		}
	}
	out, err := e.Run(e.Root, "git", "merge-base", from, "HEAD")
	if err != nil {
		return "", "", fmt.Errorf("no merge base of %s and HEAD: %w", from, err)
	}
	return strings.TrimSpace(out), "", nil
}

// defaultBranch names origin's default branch as a remote-tracking ref, from
// origin/HEAD when it is set, else by asking origin.
func (e Env) defaultBranch() (string, error) {
	if out, err := e.Run(e.Root, "git", "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD"); err == nil {
		return strings.TrimSpace(out), nil
	}
	out, err := e.Run(e.Root, "git", "ls-remote", "--symref", "origin", "HEAD")
	if err != nil {
		return "", fmt.Errorf("cannot find origin's default branch, so set DEV_UNIT_BASE=<commit> or pass -base <commit>: %w", err)
	}
	for _, line := range strings.Split(out, "\n") {
		if ref, ok := strings.CutPrefix(line, "ref: refs/heads/"); ok {
			return "origin/" + strings.Fields(ref)[0], nil
		}
	}
	return "", fmt.Errorf("origin named no default branch, so set DEV_UNIT_BASE=<commit> or pass -base <commit>")
}

// changedLines lists the Go lines added or edited since base, in the working
// tree: committed, staged and unstaged edits, plus untracked files that are not
// ignored, which count as wholly added. Deletions count for nothing.
func (e Env) changedLines(base string) (changes, error) {
	out, err := e.Run(e.Root, "git", "-c", "core.quotePath=false", "diff", "--no-color", "--no-ext-diff",
		"--find-renames", "--unified=0", "--src-prefix=a/", "--dst-prefix=b/", base, "--", "*.go")
	if err != nil {
		return nil, err
	}
	c, err := parseDiff(out)
	if err != nil {
		return nil, err
	}
	untracked, err := e.Run(e.Root, "git", "ls-files", "-z", "--others", "--exclude-standard", "--", "*.go")
	if err != nil {
		return nil, err
	}
	for _, f := range strings.Split(untracked, "\x00") {
		if f == "" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(e.Root, filepath.FromSlash(f)))
		if err != nil {
			return nil, err
		}
		lines := bytes.Count(data, []byte("\n"))
		if len(data) > 0 && data[len(data)-1] != '\n' {
			lines++
		}
		c.add(f, 1, lines)
	}
	return c, nil
}

// parseDiff reads a `git diff --unified=0` with a/ and b/ prefixes: each
// hunk's new-side range is a run of added or edited lines. A "+++" line names
// the file only in a header, so an added line that starts "++" is content.
func parseDiff(text string) (changes, error) {
	c := changes{}
	file, header := "", false
	for i, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			file, header = "", true
			continue
		}
		if name, ok := strings.CutPrefix(line, "+++ "); ok && header {
			file = diffPath(name)
			continue
		}
		hunk, ok := strings.CutPrefix(line, "@@ ")
		if !ok {
			continue
		}
		header = false
		if file == "" {
			continue
		}
		from, count, err := newRange(hunk)
		if err != nil {
			return nil, fmt.Errorf("diff line %d: %q", i+1, line)
		}
		c.add(file, from, count)
	}
	return c, nil
}

// diffPath turns a diff's new-file name into a repository path, or "" for a
// deleted file.
func diffPath(name string) string {
	if strings.HasPrefix(name, `"`) {
		if unquoted, err := strconv.Unquote(name); err == nil {
			name = unquoted
		}
	}
	path, ok := strings.CutPrefix(name, "b/")
	if !ok {
		return ""
	}
	return path
}

// newRange parses the "+start[,count]" part of a hunk header.
func newRange(hunk string) (int, int, error) {
	fields := strings.Fields(hunk)
	if len(fields) < 2 || !strings.HasPrefix(fields[1], "+") {
		return 0, 0, fmt.Errorf("no new range")
	}
	start, count, found := strings.Cut(fields[1][1:], ",")
	from, err := strconv.Atoi(start)
	if err != nil {
		return 0, 0, err
	}
	n := 1
	if found {
		if n, err = strconv.Atoi(count); err != nil {
			return 0, 0, err
		}
	}
	return from, n, nil
}

// git runs a git command in the root for its exit status alone.
func (e Env) git(args ...string) error {
	_, err := e.Run(e.Root, "git", args...)
	return err
}

// lookupEnv reads the environment through Env, so tests can set it.
func (e Env) lookupEnv(name string) (string, bool) {
	if e.LookupEnv == nil {
		return "", false
	}
	return e.LookupEnv(name)
}
