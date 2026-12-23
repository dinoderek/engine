package hostops

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// MergeRule travels with the repository's current required checks. Only a
// map that names its Full areas says how much a refresh must test (scopes);
// without them the rule only allows a merge or not.
type MergeRule struct {
	Version   int                 `json:"version"`
	Paths     map[string][]string `json:"paths"`
	Leaf      []string            `json:"leaf,omitempty"`
	Shareable []string            `json:"shareable,omitempty"`
	Exclusive []string            `json:"exclusive,omitempty"`
	Full      []string            `json:"full,omitempty"`
	Checks    []string            `json:"checks"`
}

// Refresh's scopes: the affected tests, by the registered focused command,
// or the full command.
const (
	RefreshFocused = "focused"
	RefreshFull    = "full"
)

// Refresh is how much a head must test once it takes in Base, the base
// commit it was judged against.
type Refresh struct {
	Scope string `json:"scope"`
	Base  string `json:"base"`
}

// need is why a head behind its base must refresh, and the scope of its
// tests. The zero need merges as it is.
type need struct{ scope, why string }

func needFull(format string, args ...any) need {
	return need{RefreshFull, fmt.Sprintf(format, args...)}
}

func needFocused(format string, args ...any) need {
	return need{RefreshFocused, fmt.Sprintf(format, args...)}
}

// scopes reports whether the map says how much a refresh must test.
func (rule *MergeRule) scopes() bool { return rule != nil && len(rule.Full) > 0 }

// refresh is the reply's refresh for scope onto base, nil when the map does
// not say.
func (rule *MergeRule) refresh(scope, base string) *Refresh {
	if !rule.scopes() {
		return nil
	}
	return &Refresh{Scope: scope, Base: base}
}

type changedFile struct {
	Name   string `json:"filename"`
	Old    string `json:"previous_filename"`
	Status string `json:"status"`
}

const ruleQuery = "{base: .base_commit.sha, behind: .behind_by, files: [.files[] | {filename, previous_filename, status}]}"

// ruleNeed judges a head b says is behind by the operator's map: files are
// its own changes, and the incoming ones are read from the same base commit.
// Whatever cannot be read or judged needs the full command.
func ruleNeed(d Deps, r MergeRequest, p prState, b LandedBehind, files []changedFile) need {
	rule := r.Behind.Rule
	if !slices.Contains([]string{"CLEAN", "HAS_HOOKS", "UNSTABLE", "BEHIND"}, p.MergeState) {
		return needFull("GitHub merge state is uncertain")
	}
	if b.Commits > 10 {
		return needFull("the limit is 10 commits")
	}
	if failed, done := namedChecks(p, rule.Checks); done {
		return needFull("%s", failed.Reason)
	}
	out, err := d.Run(d.Home, nil, "gh", "api", fmt.Sprintf("repos/%s/compare/%s...%s", r.Repo, r.Head, b.Base), "--jq", ruleQuery)
	var incoming comparison
	if err != nil || json.Unmarshal([]byte(out), &incoming) != nil || incoming.Base != r.Head || incoming.Behind == nil || *incoming.Behind < 0 {
		return needFull("cannot read incoming changes")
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

// overlap judges the two sides' changes. The rows that need the full
// command come first, so a related change never hides one.
func (rule *MergeRule) overlap(pr, incoming []changedFile) need {
	left, why := rule.classify(pr)
	if why != "" {
		return needFull("PR %s", why)
	}
	right, why := rule.classify(incoming)
	if why != "" {
		return needFull("incoming %s", why)
	}
	for _, a := range slices.Concat(left.areas, right.areas) {
		if slices.Contains(rule.Full, a) {
			return needFull("always-full area %.160q", a)
		}
	}
	for _, a := range left.areas {
		if slices.Contains(rule.Exclusive, a) && slices.Contains(right.areas, a) {
			return needFull("both sides touch exclusive area %.160q", a)
		}
	}
	for _, f := range incoming {
		for _, name := range []string{f.Name, f.Old} {
			if left.files[name] && !rule.shareable(name) {
				return needFocused("shared file %.160q", name)
			}
		}
	}
	if !left.leavesOnly && !right.leavesOnly {
		for _, a := range left.areas {
			if slices.Contains(right.areas, a) && !slices.Contains(rule.Shareable, a) {
				return needFocused("shared area %.160q", a)
			}
		}
	}
	return need{}
}

// shareable reports whether both sides may change path: every area it is in
// is shareable.
func (rule *MergeRule) shareable(path string) bool {
	return !slices.ContainsFunc(rule.areas(path), func(a string) bool { return !slices.Contains(rule.Shareable, a) })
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
