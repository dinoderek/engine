package gatecmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/gatewrite"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/session"
)

// build builds the record of the worktree's last gate run, shrunk to fit
// gate.MaxSize, or warns why there is none.
func (r *recorder) build() (gate.Record, bool) {
	summary, err := gatewrite.ReadSummary(r.root)
	if err != nil {
		r.warn("nothing to record: %v", err)
		return gate.Record{}, false
	}
	facts, err := r.facts(summary.Started)
	if err != nil {
		r.warn("nothing recorded: %v", err)
		return gate.Record{}, false
	}
	built, err := gatewrite.Build(r.root, facts)
	if err != nil {
		r.warn("nothing recorded: %v", err)
		return gate.Record{}, false
	}
	return r.finish(built), true
}

func (r *recorder) finish(built gatewrite.Built) gate.Record {
	if n := len(built.Problems); n > 0 {
		r.warn("%s has %d problem(s), which engine gate check names", gatewrite.ConfigFile, n)
	}
	rec, cut := gatewrite.Shrink(built.Record, gate.MaxSize)
	if cut > 0 {
		r.warn("%d row(s) left out to fit %d bytes", cut, gate.MaxSize)
	}
	return rec
}

// facts are what the record command knows of the run that started at
// started: its ID, repo, host, commit, branch, and the host's load now. A
// failed load probe leaves the end sample out: load1, cpus and top zero.
func (r *recorder) facts(started time.Time) (gate.Run, error) {
	remote, err := r.git("remote", "get-url", "origin")
	if err != nil {
		return gate.Run{}, fmt.Errorf("no origin remote to name the repo: %w", err)
	}
	repo, ok := repoSlug(remote)
	if !ok {
		return gate.Run{}, fmt.Errorf("origin %q names no owner/repo", remote)
	}
	host := r.hostName()
	run := gate.Run{Run: gatewrite.RunID(started, host, r.root), Repo: repo, Host: host, OS: runtime.GOOS, Writer: r.env.Writer}
	run.Commit, _ = r.git("rev-parse", "HEAD")
	if branch, err := r.git("rev-parse", "--abbrev-ref", "HEAD"); err == nil && branch != "HEAD" {
		run.Branch = branch
	}
	if status, err := r.git("--no-optional-locks", "status", "--porcelain"); err == nil {
		run.Dirty = status != ""
	}
	if s, err := hostops.SampleLoad(r.env.Run, runtime.GOOS, runtime.NumCPU(), r.now()); err == nil {
		run.Load1, run.CPUs = s.Load1, s.CPUs
		for _, p := range s.Top {
			run.Top = append(run.Top, gate.Process{PID: p.PID, Command: p.Command, CPU: p.CPU})
		}
	}
	if run.Writer == "" {
		run.Writer = "engine"
	}
	return run, nil
}

// git runs git in the worktree and returns its trimmed output.
func (r *recorder) git(args ...string) (string, error) {
	if r.env.Run == nil {
		return "", errors.New("no runner for git")
	}
	out, err := r.env.Run("git", append([]string{"-C", r.root}, args...)...)
	return strings.TrimSpace(out), err
}

// hostName is engine's name for this host, from its host file, else the
// machine's hostname, else "unknown".
func (r *recorder) hostName() string {
	if name, err := hosts.ReadHostName(filepath.Join(hosts.ConfigDir(r.env.Home), "host")); err == nil {
		return name
	}
	if r.env.Hostname != nil {
		if name, err := r.env.Hostname(); err == nil && strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name)
		}
	}
	return "unknown"
}

// slugPart is a GitHub owner or repo name.
var slugPart = regexp.MustCompile(`^[\w.-]+$`)

// repoSlug is the owner/repo a remote URL names: its last two path parts,
// without .git, as in https://github.com/o/r.git, git@github.com:o/r or
// ssh://git@github.com/o/r.git.
func repoSlug(remote string) (string, bool) {
	s := strings.TrimSuffix(strings.TrimRight(strings.TrimSpace(remote), "/"), ".git")
	s = strings.ReplaceAll(s, ":", "/")
	parts := strings.Split(s, "/")
	if len(parts) < 2 {
		return "", false
	}
	owner, name := parts[len(parts)-2], parts[len(parts)-1]
	if !slugPart.MatchString(owner) || !slugPart.MatchString(name) || owner == "." || owner == ".." || name == "." || name == ".." {
		return "", false
	}
	return owner + "/" + name, true
}

// server is where a record is sent: the client, or why there is none;
// whether its credential is an engine session's; and, for a session's,
// when its run spawned, or zero when that is not known.
type server struct {
	client  control.Client
	err     error
	session bool
	run     session.Record
	dir     string
}

// serverOf is the server the record is sent to: inside an engine session,
// marked by the attempt its launch exports, with the session's endpoint and
// credential from that environment, or else from its run directory, never
// the operator's; outside one, the run directory's of the session whose
// worktree holds root when the environment names no server, so the server
// knows its task and attempt, else the operator's.
func serverOf(env Env, root string) server {
	if env.Connect == nil {
		return server{err: errors.New("no server to send to")}
	}
	if env.Getenv("ENGINE_ATTEMPT_ID") != "" {
		s := server{session: true}
		dir := env.Getenv(session.RunDirVar)
		if dir != "" {
			s.run, _ = session.ReadRecord(dir)
		} else if found, rec, ok := session.FindRun(env.Home, root); ok {
			dir, s.run = found, rec
		}
		s.dir = dir
		if env.Getenv("ENGINE_SERVER_URL") != "" {
			s.client, s.err = env.Connect()
			return s
		}
		s.err = errors.New("the session names no server")
		if dir != "" {
			if c, ok := runClient(dir); ok {
				s.client, s.err = c, nil
			}
		}
		return s
	}
	if env.Getenv("ENGINE_SERVER_URL") == "" {
		if dir, rec, ok := session.FindRun(env.Home, root); ok {
			if c, ok := runClient(dir); ok {
				return server{client: c, session: true, run: rec, dir: dir}
			}
		}
	}
	c, err := env.Connect()
	return server{client: c, err: err}
}

// ownRun reports whether root is the worktree of the session's run, whose
// spawn is known: only then may a session resend unsent records.
func (s server) ownRun(root string) bool {
	return !s.run.Spawned.IsZero() && s.run.Worktree != "" && samePath(root, s.run.Worktree)
}

// samePath reports whether a and b name one directory, symbolic links
// resolved.
func samePath(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}

// runClient is the client of the engine session whose run directory is
// dir, from the server session it records, when it records one.
func runClient(dir string) (control.Client, bool) {
	data, err := os.ReadFile(filepath.Join(dir, hostops.ServerSessionFile))
	if err != nil {
		return control.Client{}, false
	}
	var s struct{ URL string }
	if json.Unmarshal(data, &s) != nil || s.URL == "" {
		return control.Client{}, false
	}
	token, err := control.ReadCredential(filepath.Join(dir, hostops.ServerTokenFile))
	if err != nil {
		return control.Client{}, false
	}
	return control.Client{URL: s.URL, Token: token}, true
}
