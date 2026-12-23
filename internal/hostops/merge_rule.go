package hostops

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// MergeRule travels with the repository's current required checks.
type MergeRule struct {
	Version int                 `json:"version"`
	Paths   map[string][]string `json:"paths"`
	Leaf    []string            `json:"leaf,omitempty"`
	Checks  []string            `json:"checks"`
}

type changedFile struct {
	Name   string `json:"filename"`
	Old    string `json:"previous_filename"`
	Status string `json:"status"`
}

const ruleQuery = "{base: .base_commit.sha, behind: .behind_by, files: [.files[] | {filename, previous_filename, status}]}"

func ruleFailure(d Deps, r MergeRequest, p prState, b LandedBehind, files []changedFile) string {
	rule := r.Behind.Rule
	if p.MergeState != "CLEAN" && p.MergeState != "HAS_HOOKS" && p.MergeState != "UNSTABLE" {
		return "GitHub merge state is uncertain"
	}
	if b.Commits > 10 {
		return "the limit is 10 commits"
	}
	if failed, done := namedChecks(p, rule.Checks); done {
		return failed.Reason
	}
	out, err := d.Run(d.Home, nil, "gh", "api", fmt.Sprintf("repos/%s/compare/%s...%s", r.Repo, r.Head, b.Base), "--jq", ruleQuery)
	var incoming comparison
	if err != nil || json.Unmarshal([]byte(out), &incoming) != nil || incoming.Base != r.Head || incoming.Behind == nil || *incoming.Behind < 0 {
		return "cannot read incoming changes"
	}
	return rule.overlap(files, incoming.Files)
}

type comparison struct {
	Base   string        `json:"base"`
	Behind *int          `json:"behind"`
	Files  []changedFile `json:"files"`
}

type changes struct {
	files      map[string]bool
	areas      []string
	leavesOnly bool
}

func (rule *MergeRule) overlap(pr, incoming []changedFile) string {
	left, why := rule.classify(pr)
	if why != "" {
		return "PR " + why
	}
	right, why := rule.classify(incoming)
	if why != "" {
		return "incoming " + why
	}
	for _, f := range incoming {
		for _, name := range []string{f.Name, f.Old} {
			if left.files[name] {
				return fmt.Sprintf("shared file %.160q", name)
			}
		}
	}
	if !left.leavesOnly && !right.leavesOnly {
		for _, a := range left.areas {
			if slices.Contains(right.areas, a) {
				return fmt.Sprintf("shared area %.160q", a)
			}
		}
	}
	return ""
}

func (rule *MergeRule) classify(files []changedFile) (changes, string) {
	c := changes{files: map[string]bool{}, leavesOnly: true}
	if files == nil || len(files) >= 300 {
		return c, "file list missing or truncated"
	}
	for _, f := range files {
		if f.Name == "" || f.Status == "" || f.Status == "renamed" && f.Old == "" {
			return c, "file entry incomplete"
		}
		for _, path := range []string{f.Name, f.Old} {
			if path == "" {
				continue
			}
			areas := rule.areas(path)
			if len(areas) == 0 {
				return c, fmt.Sprintf("unmapped path %.160q", path)
			}
			c.files[path] = true
			c.areas = append(c.areas, areas...)
			for _, a := range areas {
				c.leavesOnly = c.leavesOnly && slices.Contains(rule.Leaf, a)
			}
		}
	}
	return c, ""
}

func (rule *MergeRule) areas(path string) []string {
	longest := ""
	for prefix := range rule.Paths {
		if len(prefix) > len(longest) && strings.HasPrefix(path, prefix) {
			longest = prefix
		}
	}
	return rule.Paths[longest]
}
