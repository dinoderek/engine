package hostops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/session"
	"github.com/dinoderek/engine/internal/version"
)

// The readiness checks, by the name a report and a note give them.
const (
	GHCheck     = "gh auth status"
	DoctorCheck = "./dev doctor"
)

// ReadyTTL is how long a probe's result answers for an unchanged head and
// host config.
const ReadyTTL = 6 * time.Hour

// readyDir is where this host keeps a repo's readiness: the cached result,
// the probe's step files and, while it runs, its scratch worktree.
const readyDir = ".local/share/engine/readiness"

// ReadyRequest asks whether sessions of Repo can work on this host. Remote is
// where a first clone comes from; without it the repo must be cloned here
// already. Fresh probes again even when a cached result would answer.
type ReadyRequest struct {
	Repo   string
	Remote string
	Fresh  bool
}

// Readiness is the ready op's reply: the probe's checks on the default
// branch's head, under one hosts.toml, and when it ran.
type Readiness struct {
	ProbedOn string `json:"probed_on"`
	Repo     string `json:"repo"`
	Head     string `json:"head"`
	Config   string `json:"config"`
	// Engine is the engine build that probed: an upgraded engine's probe
	// never answers from an older engine's result.
	Engine string       `json:"engine,omitempty"`
	At     time.Time    `json:"at"`
	Checks []ReadyCheck `json:"checks"`
	// NoDoctor is true when the repo's dev offers no doctor, so only gh
	// was checked.
	NoDoctor bool `json:"no_doctor,omitempty"`
	// Cached is true when an earlier probe's result answered.
	Cached bool `json:"cached,omitempty"`
}

// ReadyCheck is one check of the probe: whether it passed, and the tail of
// what it printed.
type ReadyCheck struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Output string `json:"output,omitempty"`
}

// Failed are the checks that did not pass.
func (r Readiness) Failed() []ReadyCheck {
	var out []ReadyCheck
	for _, c := range r.Checks {
		if !c.OK {
			out = append(out, c)
		}
	}
	return out
}

// OK reports whether every check passed.
func (r Readiness) OK() bool { return len(r.Checks) > 0 && len(r.Failed()) == 0 }

// readyKey is what a cached result answers for.
type readyKey struct{ host, repo, head, config, engine string }

func (r Readiness) key() readyKey { return readyKey{r.ProbedOn, r.Repo, r.Head, r.Config, r.Engine} }

// reusable reports whether cached answers for key at now: the same host,
// repo, head, config and engine build, probed less than ReadyTTL ago.
func reusable(cached Readiness, key readyKey, now time.Time) bool {
	age := now.Sub(cached.At)
	return cached.key() == key && age >= 0 && age < ReadyTTL
}

// Ready syncs engine's clone of the repo and answers whether its sessions can
// work here, from the cached result when it still answers, else by probing
// the default branch's head (probeReady) and caching the result.
func Ready(d Deps, r ReadyRequest) (Readiness, error) {
	repo, err := session.ParseRepo(r.Repo)
	if err != nil {
		return Readiness{}, refuse("%v", err)
	}
	_, host, err := openHost(d.Home)
	if err != nil {
		return Readiness{}, err
	}
	config, err := configDigest(d.Home)
	if err != nil {
		return Readiness{}, refuse("%v", err)
	}
	if d.Context == nil {
		d.Context = context.Background()
	}
	ctx, cancel := context.WithTimeout(d.Context, ReadyCallLimit)
	defer cancel()
	d.Context = ctx
	if d.Tmux != nil {
		tmux := *d.Tmux
		tmux.Context = ctx
		d.Tmux = &tmux
	}
	timing := session.Timing{Out: d.Progress, Now: d.Now, Host: host.Name, Repo: repo.String()}
	repos := session.Repos{Run: readyGit(d, timing), Context: ctx, Probe: d.Probe, Home: d.Home, BaseURL: d.BaseURL, Control: true, RemoteURL: r.Remote}
	if repos.RemoteURL == "" {
		if repos.RemoteURL, err = repos.Origin(repo); err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				return Readiness{}, err
			}
			return Readiness{}, refuse("%v; pass --remote to clone it", err)
		}
	}
	clone, err := repos.Sync(repo)
	if err != nil {
		return Readiness{}, err
	}
	head, err := repos.Head(clone)
	if err != nil {
		return Readiness{}, err
	}
	dir := filepath.Join(d.Home, filepath.FromSlash(readyDir), repo.Owner, repo.Name)
	unlock, err := session.LockContext(ctx, dir+".lock")
	if err != nil {
		return Readiness{}, err
	}
	defer unlock()
	engine := version.Current().String()
	key := readyKey{host.Name, repo.String(), head, config, engine}
	if cached, ok := readReadiness(dir); ok && !r.Fresh && reusable(cached, key, d.Now()) {
		cached.Cached = true
		return cached, nil
	}
	checks, noDoctor, err := probeReady(d, host, readyProbe{repos: repos, clone: clone, head: head, dir: dir, timing: timing})
	if err != nil {
		return Readiness{}, err
	}
	out := Readiness{ProbedOn: host.Name, Repo: repo.String(), Head: head, Config: config, Engine: engine, At: d.Now().UTC(), Checks: checks, NoDoctor: noDoctor}
	return out, writeReadiness(dir, out)
}

// ReadyCallLimit covers the Git sync, lock waits and probe window together.
const ReadyCallLimit = 10 * time.Minute

func readyGit(d Deps, timing session.Timing) session.RunFunc {
	return func(dir string, env []string, name string, args ...string) (string, error) {
		operation, limit := gitOperation(args)
		run := d.Run
		if d.RunWithin != nil {
			run = d.RunWithin(d.Context, limit)
		}
		finish := timing.Begin(operation, "")
		out, err := run(dir, env, name, args...)
		finish("ok", err)
		if d.RunWithin != nil && err != nil &&
			!errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			if detail, _, _ := strings.Cut(strings.TrimSpace(out), "\n"); detail != "" {
				err = fmt.Errorf("%w: %s", err, detail)
			}
		}
		return out, session.TimedError(operation, err)
	}
}

func gitOperation(args []string) (string, time.Duration) {
	switch args[0] {
	case "clone":
		return "git clone", 3 * time.Minute
	case "fetch":
		return "git fetch", 2 * time.Minute
	case "remote", "symbolic-ref":
		return "git default-branch lookup", 45 * time.Second
	default:
		return "git " + args[0], 45 * time.Second
	}
}

// configDigest names this host's hosts.toml by its content.
func configDigest(home string) (string, error) {
	data, err := os.ReadFile(filepath.Join(hosts.ConfigDir(home), "hosts.toml"))
	if err != nil {
		return "", fmt.Errorf("read host config: %w", err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8]), nil
}

// readyFile is the cached result in a repo's readiness directory.
const readyFile = "result.json"

func readReadiness(dir string) (Readiness, bool) {
	data, err := os.ReadFile(filepath.Join(dir, readyFile))
	if err != nil {
		return Readiness{}, false
	}
	var r Readiness
	if json.Unmarshal(data, &r) != nil {
		return Readiness{}, false
	}
	return r, true
}

func writeReadiness(dir string, r Readiness) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(dir, readyFile+".new")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, readyFile))
}

// RunReady probes the repo afresh, prints the report to out, and reports
// whether every check passed.
func RunReady(d Deps, repo string, out io.Writer) (bool, error) {
	r, err := Ready(d, ReadyRequest{Repo: repo, Fresh: true})
	if err != nil {
		return false, err
	}
	ReportReady(out, r)
	return r.OK(), nil
}

// ReportReady prints a probe's checks, with the output of each that failed.
func ReportReady(out io.Writer, r Readiness) {
	mark := map[bool]string{true: "ok  ", false: "FAIL"}
	for _, c := range r.Checks {
		fmt.Fprintf(out, "%s %s: %s at %s\n", mark[c.OK], r.Repo, c.Name, short(r.Head))
		if !c.OK {
			fmt.Fprintln(out, indent(c.Output))
		}
	}
	if r.NoDoctor {
		fmt.Fprintf(out, "note %s's dev offers no doctor, so only gh was checked\n", r.Repo)
	}
}

// short is a commit as a report shows it.
func short(sha string) string { return sha[:min(len(sha), 12)] }
