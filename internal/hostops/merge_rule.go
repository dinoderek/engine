package hostops

import (
	"fmt"
	"slices"
	"strings"
)

// MergeRule travels with the repository's current required checks. A map
// without Unlisted was stored before maps could say what an unlisted path
// is, and keeps its meaning (legacy).
type MergeRule struct {
	Version   int                 `json:"version"`
	Paths     map[string][]string `json:"paths"`
	Leaf      []string            `json:"leaf,omitempty"`
	Shareable []string            `json:"shareable,omitempty"`
	Exclusive []string            `json:"exclusive,omitempty"`
	Full      []string            `json:"full,omitempty"`
	Checks    []string            `json:"checks"`
	// Unlisted is what a path no prefix matches is: UnlistedOrdinary or
	// UnlistedRefuse.
	Unlisted string `json:"unlisted,omitempty"`
	// CommitLimit is how many commits behind a head may merge; 0 is no limit.
	CommitLimit int `json:"commit_limit,omitempty"`
}

// An unlisted path is ordinary, which both sides may change, or needs the
// full command.
const (
	UnlistedOrdinary = "ordinary"
	UnlistedRefuse   = "refuse"
)

// The limits a legacy map keeps.
const (
	legacyCommits = 10
	legacyFiles   = 300
)

// legacy reports whether the map predates Unlisted: it refuses an unlisted
// path, keeps the limits above, and only one that names its Full areas says
// how much a refresh must test (scopes).
func (rule *MergeRule) legacy() bool { return rule.Unlisted == "" }

func (rule *MergeRule) valid() bool {
	if rule.Version < 1 || len(rule.Checks) == 0 || rule.CommitLimit < 0 {
		return false
	}
	switch rule.Unlisted {
	case UnlistedOrdinary:
		return true
	case UnlistedRefuse, "":
		return len(rule.Paths) > 0
	}
	return false
}

func (rule *MergeRule) commitLimit() int {
	if rule.legacy() {
		return legacyCommits
	}
	return rule.CommitLimit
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
func (rule *MergeRule) scopes() bool {
	return rule != nil && (!rule.legacy() || len(rule.Full) > 0)
}

// refresh is the reply's refresh for scope onto base, nil when the map does
// not say.
func (rule *MergeRule) refresh(scope, base string) *Refresh {
	if !rule.scopes() {
		return nil
	}
	return &Refresh{Scope: scope, Base: base}
}

// ruleNeed judges a head b says is behind by the operator's map, on both
// sides' changed paths. Whatever cannot be read or judged needs the full
// command.
func ruleNeed(d Deps, r MergeRequest, p prState, b LandedBehind) need {
	rule := r.Behind.Rule
	if !slices.Contains([]string{"CLEAN", "HAS_HOOKS", "UNSTABLE", "BEHIND"}, p.MergeState) {
		return needFull("GitHub merge state is uncertain")
	}
	if limit := rule.commitLimit(); limit > 0 && b.Commits > limit {
		return needFull("the limit is %d commits", limit)
	}
	if failed, done := namedChecks(p, rule.Checks); done {
		return needFull("%s", failed.Reason)
	}
	pr, incoming, err := bothSides(d, r.Repo, b.Base, r.Head)
	if err != nil {
		return needFull("cannot read the changed files: %.300s", err)
	}
	return rule.overlap(pr, incoming)
}

type changes struct {
	files      map[string]bool
	areas      []string
	leavesOnly bool
}

// overlap judges the two sides' changes. The rows that need the full
// command come first, so a related change never hides one.
func (rule *MergeRule) overlap(pr, incoming []string) need {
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
	for _, path := range incoming {
		if left.files[path] && !rule.shareable(path) {
			return needFocused("shared file %.160q", path)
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
// is shareable, or it is in none.
func (rule *MergeRule) shareable(path string) bool {
	return !slices.ContainsFunc(rule.areas(path), func(a string) bool { return !slices.Contains(rule.Shareable, a) })
}

func (rule *MergeRule) classify(paths []string) (changes, string) {
	c := changes{files: map[string]bool{}, leavesOnly: true}
	if rule.legacy() && (len(paths) == 0 || len(paths) >= legacyFiles) {
		return c, fmt.Sprintf("changes no file, or %d or more", legacyFiles)
	}
	for _, path := range paths {
		areas := rule.areas(path)
		if len(areas) == 0 {
			if rule.Unlisted != UnlistedOrdinary {
				return c, fmt.Sprintf("unlisted path %.160q", path)
			}
			c.leavesOnly = false
		}
		c.files[path] = true
		c.areas = append(c.areas, areas...)
		for _, a := range areas {
			c.leavesOnly = c.leavesOnly && slices.Contains(rule.Leaf, a)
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
