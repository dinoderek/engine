package control

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"
)

// BehindRule is the operator's map. The repository version at which it
// was set identifies the immutable update that contains the map.
type BehindRule struct {
	Paths map[string][]string `json:"paths" toml:"paths"`
	Leaf  []string            `json:"leaf,omitempty" toml:"leaf"`
	// Shareable areas may change on both sides, even in one file. Exclusive
	// ones need the full command when both sides touch them, and Full ones
	// when either does.
	Shareable []string `json:"shareable,omitempty" toml:"shareable"`
	Exclusive []string `json:"exclusive,omitempty" toml:"exclusive"`
	Full      []string `json:"full,omitempty" toml:"full"`
	// Unlisted is what a path no prefix matches is: UnlistedOrdinary, which
	// setBehind fills in, or UnlistedRefuse. A map stored without it predates
	// it and keeps its meaning until the operator replaces it: it refuses
	// such a path, and more than ten commits.
	Unlisted string `json:"unlisted,omitempty" toml:"unlisted"`
	// CommitLimit is how many commits behind a head may merge; 0 is no limit.
	CommitLimit int `json:"commit_limit,omitempty" toml:"commit_limit"`
	Version     int `json:"version,omitempty" toml:"-"`
}

// An unlisted path is ordinary, which both sides may change, or needs the
// full command.
const (
	UnlistedOrdinary = "ordinary"
	UnlistedRefuse   = "refuse"
)

// relaxed is the repository's mode in which its map, not the operator,
// decides whether a head behind its base merges.
const relaxed = "relaxed"

// Scopes reports whether the map says what a refresh must test, and covers a
// plan's final PR: any but one stored before Unlisted that names no Full
// areas.
func (rule *BehindRule) Scopes() bool {
	return rule != nil && (rule.Unlisted != "" || len(rule.Full) > 0)
}

func (rule *BehindRule) validate() error {
	switch {
	case rule.Version != 0:
		return problem(400, "relaxed takes a map without a version")
	case rule.Unlisted != UnlistedOrdinary && rule.Unlisted != UnlistedRefuse:
		return problem(400, "unlisted is %s or %s", UnlistedOrdinary, UnlistedRefuse)
	case rule.Unlisted == UnlistedRefuse && len(rule.Paths) == 0:
		return problem(400, "a map that refuses unlisted paths lists some")
	case rule.CommitLimit < 0:
		return problem(400, "commit_limit is at least 0, for no limit")
	}
	known := map[string]bool{}
	for path, areas := range rule.Paths {
		if path == "" || len(areas) == 0 {
			return problem(400, "each prefix and its area list must be nonempty")
		}
		for _, a := range areas {
			if a == "" || strings.TrimSpace(a) != a {
				return problem(400, "invalid area %q", a)
			}
			known[a] = true
		}
	}
	for kind, areas := range map[string][]string{"leaf": rule.Leaf, "shareable": rule.Shareable, "exclusive": rule.Exclusive, "full": rule.Full} {
		for _, a := range areas {
			if !known[a] {
				return problem(400, "unknown %s area %q", kind, a)
			}
		}
	}
	for _, a := range slices.Concat(rule.Exclusive, rule.Full) {
		if slices.Contains(rule.Leaf, a) || slices.Contains(rule.Shareable, a) {
			return problem(400, "area %q cannot be both leaf or shareable and exclusive or full", a)
		}
	}
	return nil
}

func behindFields(a Actor, r Request) error {
	if r.Op != "repo-behind" && r.Item.BehindRule == nil && r.Item.BehindMode == "" {
		return nil
	}
	if err := operator(a); err != nil {
		return err
	}
	if r.Op != "repo-behind" || r.Item.BehindMode != "" {
		return problem(400, "use repo behind to set the rule")
	}
	return nil
}

func (s Service) setBehind(tx *Tx, a Actor, r Request) (Response, error) {
	repo, ok := tx.Item(r.ID)
	if !ok || repo.Kind != "repo" {
		return Response{}, problem(404, "unknown repository")
	}
	if repo.Version != r.Version {
		return Response{}, problem(409, "version is %d", repo.Version)
	}
	repo.Version++
	switch r.State {
	case "strict":
		if r.Item.BehindRule != nil {
			return Response{}, problem(400, "strict takes no rule")
		}
		repo.BehindRule = nil
	case relaxed:
		if r.Item.BehindRule == nil {
			return Response{}, problem(400, "relaxed takes a map, which may be empty")
		}
		rule := *r.Item.BehindRule
		rule.Unlisted = cmp.Or(rule.Unlisted, UnlistedOrdinary)
		if err := rule.validate(); err != nil {
			return Response{}, err
		}
		if repo.Gates == nil || len(repo.Gates.Checks) == 0 {
			return Response{}, problem(409, "relaxed requires named gate checks")
		}
		rule.Version = repo.Version
		repo.BehindRule = &rule
	default:
		return Response{}, problem(400, "choose strict or relaxed")
	}
	repo.BehindMode = r.State
	tx.PutItem(repo)
	u := tx.AppendUpdate(a, Request{ID: repo.ID}, "behind", r.State, s.now())
	u.Snapshot.BehindRule = repo.BehindRule
	tx.PutUpdate(u)
	return Response{Item: &repo}, nil
}

// RefreshWindow uses all the task's attempts, once at the start of a turn.
func (t *Tx) RefreshWindow(task string) time.Duration {
	run, _ := fetch[StoredGateRun](t, `SELECT data FROM gate_runs WHERE json_extract(data,'$.task')=? AND json_extract(data,'$.run.result')='pass' ORDER BY json_extract(data,'$.run.seconds') DESC LIMIT 1`, task)
	seconds := math.Ceil(1.25*run.Run.Seconds + (30 * time.Minute).Seconds())
	return max(TurnWait, time.Duration(min((3*time.Hour).Seconds(), seconds))*time.Second)
}

func (t *Tx) recentBehind(repo string, now time.Time) string {
	updates := fetchAll[Update](t, `SELECT u.data FROM updates u JOIN items i ON i.id=u.item
 WHERE u.kind='merged' AND json_extract(u.data,'$.behind') IS NOT NULL
 AND json_extract(u.data,'$.at')>=? AND i.repo=? ORDER BY u.id`, now.Add(-48*time.Hour).UTC().Format(time.DateOnly), repo)
	var list strings.Builder
	for _, u := range updates {
		if age := now.Sub(u.At); age < 0 || age > 48*time.Hour {
			continue
		}
		fmt.Fprintf(&list, "\n- %s (update %d) at %s", u.Item, u.ID, u.Behind.Head)
	}
	if list.Len() == 0 {
		return ""
	}
	return fmt.Sprintf("\n\nMerges while behind in the last 48 hours%s\nOperator can restore strict mode with `engine repo behind %s strict --version %d`.", list.String(), repo, t.item(repo).Version)
}
