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
// slug every TTL, never holding its lock across the call; concurrent calls
// for one slug share one gh. Callers pass only a slug read from the
// repository's server record, and call it outside any store transaction.
type Resolver struct {
	run      Runner
	now      func() time.Time
	timeout  time.Duration
	ttl      time.Duration
	mu       sync.Mutex
	cache    map[string]cached
	inflight map[string]*flight
}

type cached struct {
	name string
	at   time.Time
}

// flight is one gh call that every caller for its slug waits on: done
// closes once name or err is set.
type flight struct {
	done chan struct{}
	name string
	err  error
}

// New is a Resolver that runs gh with run, bounding each call by Timeout
// and caching each answer for CacheFor by now.
func New(run Runner, now func() time.Time) *Resolver {
	return &Resolver{run: run, now: now, timeout: Timeout, ttl: CacheFor, cache: map[string]cached{}, inflight: map[string]*flight{}}
}

// Resolve is override as SourceOverride when set, without asking gh;
// otherwise the default branch gh reports for slug. It refuses a slug that
// is not owner/name before running gh, and a reply that is not a branch.
// A caller whose ctx ends stops waiting; the shared gh call goes on, to
// its own timeout, for the others.
func (r *Resolver) Resolve(ctx context.Context, slug, override string) (Branch, error) {
	if override != "" {
		return Branch{Name: override, Source: SourceOverride}, nil
	}
	if !ValidSlug(slug) {
		return Branch{}, fmt.Errorf("%q is not a GitHub owner/name", slug)
	}
	f, name, ok := r.join(ctx, slug)
	if ok {
		return Branch{Name: name, Source: SourceGH}, nil
	}
	select {
	case <-f.done:
	case <-ctx.Done():
		return Branch{}, fmt.Errorf("gh repo view %s: %w", slug, ctx.Err())
	}
	if f.err != nil {
		return Branch{}, f.err
	}
	return Branch{Name: f.name, Source: SourceGH}, nil
}

// join is slug's cached branch, or the flight to wait on: the one under
// way, else a new one it starts.
func (r *Resolver) join(ctx context.Context, slug string) (*flight, string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.cache[slug]; ok && r.now().Sub(c.at) < r.ttl && !r.now().Before(c.at) {
		return nil, c.name, true
	}
	if f, ok := r.inflight[slug]; ok {
		return f, "", false
	}
	f := &flight{done: make(chan struct{})}
	r.inflight[slug] = f
	go r.fly(context.WithoutCancel(ctx), slug, f)
	return f, "", false
}

// fly runs gh for slug within the timeout, caches a branch, and lands f.
func (r *Resolver) fly(ctx context.Context, slug string, f *flight) {
	f.name, f.err = r.ask(ctx, slug)
	r.mu.Lock()
	if f.err == nil {
		r.cache[slug] = cached{name: f.name, at: r.now()}
	}
	delete(r.inflight, slug)
	r.mu.Unlock()
	close(f.done)
}

// ask runs gh repo view for slug within the timeout and reads its branch.
func (r *Resolver) ask(ctx context.Context, slug string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()
	out, err := r.run(ctx, "repo", "view", slug, "--json", "defaultBranchRef")
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return "", fmt.Errorf("gh repo view %s: no answer within %s", slug, r.timeout)
	}
	if err != nil {
		return "", fmt.Errorf("gh repo view %s: %w", slug, err)
	}
	name, err := parse(out)
	if err != nil {
		return "", fmt.Errorf("gh repo view %s: %w", slug, err)
	}
	return name, nil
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
