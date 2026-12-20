// Package ghrepo resolves a registered repository's current default branch
// from GitHub, through the operator's gh, for the commands and the
// dashboard backend that report on it.
package ghrepo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode"
)

const (
	// Timeout bounds one gh call; CacheFor is how long a resolved branch
	// serves repeat calls for the same slug.
	Timeout  = 10 * time.Second
	CacheFor = 5 * time.Minute
	// SourceGH names a branch gh reported; SourceOverride one the caller
	// supplied, as engine timings' --default-branch.
	SourceGH       = "gh"
	SourceOverride = "--default-branch"
	maxBranch      = 1024
)

// Runner runs gh with args, honouring ctx's deadline, and returns its
// standard output.
type Runner func(ctx context.Context, args ...string) ([]byte, error)

// Command is the Runner that starts the program at path, such as "gh": its
// standard output is the answer, and its standard error explains a
// failure. The process is killed at ctx's deadline.
func Command(path string) Runner {
	return func(ctx context.Context, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Env = append(cmd.Environ(), "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1")
		cmd.WaitDelay = time.Second
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			err = fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
		}
		return out, err
	}
}

// Branch is a default branch and where it came from: SourceGH or
// SourceOverride.
type Branch struct {
	Name   string `json:"name"`
	Source string `json:"source"`
}

// Resolver asks gh for a repository's default branch, at most once per
// slug every TTL, never holding its lock across the call. Callers pass
// only a slug read from the repository's server record, and call it
// outside any store transaction.
type Resolver struct {
	run     Runner
	now     func() time.Time
	timeout time.Duration
	ttl     time.Duration
	mu      sync.Mutex
	cache   map[string]cached
}

type cached struct {
	name string
	at   time.Time
}

// New is a Resolver that runs gh with run, bounding each call by Timeout
// and caching each answer for CacheFor by now.
func New(run Runner, now func() time.Time) *Resolver {
	return &Resolver{run: run, now: now, timeout: Timeout, ttl: CacheFor, cache: map[string]cached{}}
}

// Resolve is override as SourceOverride when set, without asking gh;
// otherwise the default branch gh reports for slug. It refuses a slug that
// is not owner/name before running gh, and a reply that is not a branch.
func (r *Resolver) Resolve(ctx context.Context, slug, override string) (Branch, error) {
	if override != "" {
		return Branch{Name: override, Source: SourceOverride}, nil
	}
	if !ValidSlug(slug) {
		return Branch{}, fmt.Errorf("%q is not a GitHub owner/name", slug)
	}
	if name, ok := r.lookup(slug); ok {
		return Branch{Name: name, Source: SourceGH}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	out, err := r.run(ctx, "repo", "view", slug, "--json", "defaultBranchRef")
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return Branch{}, fmt.Errorf("gh repo view %s: no answer within %s", slug, r.timeout)
	}
	if err != nil {
		return Branch{}, fmt.Errorf("gh repo view %s: %w", slug, err)
	}
	name, err := parse(out)
	if err != nil {
		return Branch{}, fmt.Errorf("gh repo view %s: %w", slug, err)
	}
	r.mu.Lock()
	r.cache[slug] = cached{name: name, at: r.now()}
	r.mu.Unlock()
	return Branch{Name: name, Source: SourceGH}, nil
}

func (r *Resolver) lookup(slug string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.cache[slug]
	if !ok || r.now().Sub(c.at) >= r.ttl || r.now().Before(c.at) {
		return "", false
	}
	return c.name, true
}

// parse reads gh's {"defaultBranchRef":{"name":…}}, refusing a missing,
// empty, overlong or unprintable name.
func parse(out []byte) (string, error) {
	var reply struct {
		Ref *struct {
			Name string `json:"name"`
		} `json:"defaultBranchRef"`
	}
	if err := json.Unmarshal(out, &reply); err != nil {
		return "", errors.New("the reply is not gh's JSON")
	}
	if reply.Ref == nil || reply.Ref.Name == "" {
		return "", errors.New("the reply names no default branch")
	}
	name := reply.Ref.Name
	if len(name) > maxBranch || strings.IndexFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return "", fmt.Errorf("the reply's default branch %q is not a branch name", name)
	}
	return name, nil
}

// ValidSlug reports whether slug is a GitHub owner/name: an owner of
// letters, digits and '-', not starting with '-', and a name of letters,
// digits, '.', '_' and '-', neither "." nor "..".
func ValidSlug(slug string) bool {
	owner, name, ok := strings.Cut(slug, "/")
	if !ok || owner == "" || len(owner) > 39 || owner[0] == '-' || name == "" || len(name) > 100 || name == "." || name == ".." {
		return false
	}
	return strings.IndexFunc(owner, func(r rune) bool { return !isAlnum(r) && r != '-' }) < 0 &&
		strings.IndexFunc(name, func(r rune) bool { return !isAlnum(r) && !strings.ContainsRune("._-", r) }) < 0
}

func isAlnum(r rune) bool {
	return r < unicode.MaxASCII && (unicode.IsLetter(r) || unicode.IsDigit(r))
}
