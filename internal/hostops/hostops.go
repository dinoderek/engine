// Package hostops is the work one host does on itself for a caller on any
// host: `engine host <op> --json`. Each op does one job and returns one
// reply, and the command prints it as one JSON object inside the envelope.
// The ops never read the tracker: the caller has already decided, and passes
// what it decided, such as the model and the kickoff.
package hostops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/session"
)

// Protocol is the version of the ops' wire format. A caller refuses a reply
// that carries another.
const Protocol = 13

// The executor's modes. The kickoff names one, and a hands-off session is
// marked unattended.
const (
	HandsOff = "hands-off"
	Gated    = "gated"
)

// Deps are the outside world: the CLIs, the home directory, the environment
// and the clock. Tests replace each one.
type Deps struct {
	// Run runs git and gh for engine's clones and worktrees.
	Run session.RunFunc
	// Readiness can bound its Git subprocesses and stream named progress.
	RunWithin func(context.Context, time.Duration) session.RunFunc
	Progress  io.Writer
	Context   context.Context
	// Probe reads a repo's own `dev` usage under a deadline; nil uses Run.
	Probe session.RunFunc
	// Teardown runs a repo's own `dev worktree release` under a deadline
	// (session.TeardownLimit); nil uses Run.
	Teardown session.RunFunc
	// Exec runs the host's own CLIs, such as the harness binaries.
	Exec session.Runner
	Tmux *session.Tmux
	Home string
	// Getenv reads the caller's environment.
	Getenv func(string) string
	Now    func() time.Time
	// GOOS and CPUs are the system and CPU count status's memory and load
	// probes read for; empty and zero are this process's own.
	GOOS string
	CPUs int
	// BaseURL is where repos are cloned from; GitHub when empty.
	BaseURL string
	// Sleep waits between the check's polls; nil is time.Sleep.
	Sleep func(time.Duration)
	// CheckTmp is where the check's session writes its marker; empty is
	// /tmp.
	CheckTmp string
	// GH is the gh the check's sign-in probe runs; empty is gh on the tmux
	// server's PATH.
	GH string
	// JoinRemote lets a spawn and the check join engine's remote-control
	// daemon when it runs with remote control on. Off, a session starts
	// embedded and nothing asks the daemon its state. The commands set it.
	JoinRemote bool
	// Harnesses are the harness adapters, built from the same Exec, Home,
	// Getenv and Now.
	Harnesses harness.Adapters
}

// A refusal's causes. CauseConfig is the host's own setup: it does not run
// the harness, the harness's binary cannot be launched, or the host has no
// usable entry in hosts.toml. Retrying changes nothing until the host is
// fixed. CauseTransient is anything else, such as a window already open or a
// held lock.
const (
	CauseConfig    = "config"
	CauseTransient = "transient"
	// CauseDirGone is a copied conversation whose directory is gone.
	CauseDirGone = "dir-gone"
)

// RefusedError is an op that refused before it changed anything, and why.
type RefusedError struct {
	Reason string
	// Cause is CauseConfig, CauseTransient or CauseDirGone; empty reads as
	// transient.
	Cause string
}

func (e *RefusedError) Error() string { return e.Reason + "; nothing was changed" }

// Config reports whether the refusal is the host's own setup.
func (e *RefusedError) Config() bool { return e.Cause == CauseConfig }

func refuse(format string, args ...any) error {
	return &RefusedError{Reason: fmt.Sprintf(format, args...), Cause: CauseTransient}
}

// refuseConfig is a refusal the host's setup causes.
func refuseConfig(format string, args ...any) error {
	return &RefusedError{Reason: fmt.Sprintf(format, args...), Cause: CauseConfig}
}

// nameRe is a session name, as tmux takes it for a window.
var nameRe = regexp.MustCompile(`^[A-Za-z0-9_.][A-Za-z0-9_.-]*$`)

// openHost reads hosts.toml and the host file, and returns this host.
func openHost(home string) (*hosts.Config, hosts.Host, error) {
	cfg, host, err := hosts.Open(hosts.ConfigDir(home))
	if err != nil {
		return nil, hosts.Host{}, refuseConfig("%v", err)
	}
	return cfg, host, nil
}

// checkHarness refuses a host that does not run the harness, or whose
// harness binary is not an executable file. It returns the binary's path.
func checkHarness(host hosts.Host, harness, home string) (string, error) {
	if !host.Runs(harness) {
		return "", refuseConfig("host %s does not run %s", host.Name, harness)
	}
	bin, why := harnessBin(host, harness, home)
	if why != "" {
		return "", refuseConfig("%s", why)
	}
	return bin, nil
}

// harnessBin is the harness's pinned binary on host, and why it cannot be
// launched, empty when it can: its path does not resolve, or it is not an
// executable file. It only stats the binary, never runs it.
func harnessBin(host hosts.Host, harness, home string) (bin, why string) {
	bin, err := host.BinPath(harness, home)
	if err != nil {
		return "", err.Error()
	}
	var detail string
	switch info, err := os.Stat(bin); {
	case errors.Is(err, fs.ErrNotExist):
		detail = "it does not exist"
	case err != nil:
		detail = err.Error()
	case info.IsDir():
		detail = "it is a directory"
	case info.Mode()&0o111 == 0:
		detail = "it is not executable"
	default:
		return bin, ""
	}
	return bin, fmt.Sprintf("%s is not an executable %s binary (hosts.toml, host %s, bin): %s", bin, harness, host.Name, detail)
}

// Synced is sync-repo's reply.
type Synced struct {
	Clone         string `json:"clone"`
	DefaultBranch string `json:"default_branch"`
}

// SyncRepo makes sure engine's clone of repo (owner/name) exists, fetches it
// and leaves it at the remote's default branch.
func SyncRepo(d Deps, repo string) (Synced, error) {
	r, err := session.ParseRepo(repo)
	if err != nil {
		return Synced{}, refuse("%v", err)
	}
	clone, err := session.Repos{Run: d.Run, Home: d.Home, BaseURL: d.BaseURL}.Sync(r)
	if err != nil {
		return Synced{}, err
	}
	return Synced{Clone: clone.Path, DefaultBranch: clone.Default}, nil
}
