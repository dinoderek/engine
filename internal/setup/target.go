package setup

import (
	"bytes"
	"context"
	"io"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// target is the host being set up. Its commands run in the non-interactive
// shell that ssh gives the coordinator, or, for this host, in sh.
type target struct {
	name string
	// address is how ssh reaches the host; empty for this host.
	address   string
	exec      remote.Exec
	ctx       context.Context
	timing    session.Timing
	operation string
	// acts names the harnesses whose steps change this host when setup
	// checks it.
	acts []string
}

func (t target) remote() bool { return t.address != "" }

// label names the target in the report.
func (t target) label() string {
	if t.remote() {
		return t.name + " (" + t.address + ")"
	}
	if len(t.acts) > 0 {
		return t.name + " (this host; the " + strings.Join(t.acts, " and ") + " steps act)"
	}
	return t.name + " (this host, checked only)"
}

// flag is the part of the rerun command that names the host.
func (t target) flag() string {
	if t.remote() {
		return " --host " + t.name
	}
	return ""
}

// Sh runs a shell command line on the target, with stdin when given. A host
// that does not answer is an *remote.UnreachableError: nothing it would have
// said is known, so no step may read it as an answer.
func (t target) Sh(command, stdin string) (harness.Result, error) {
	if t.operation != "" {
		return t.run(t.operation, "", 2*time.Minute, command, stdin)
	}
	return t.shell(remote.CommandWithin(t.ctx, 2*time.Minute, t.exec), command, stdin)
}

func (t target) run(operation, profile string, limit time.Duration, command, stdin string) (harness.Result, error) {
	finish := t.timing.Begin(operation, profile)
	res, err := t.shell(remote.CommandWithin(t.ctx, limit, t.exec), command, stdin)
	finish(session.ExitOutcome(res.Code), err)
	return res, session.TimedError(operation, err)
}

func (t target) shell(exec remote.Exec, command, stdin string) (harness.Result, error) {
	var in io.Reader
	if stdin != "" {
		in = strings.NewReader(stdin)
	}
	var out, errOut bytes.Buffer
	var code int
	var err error
	if t.remote() {
		code, err = remote.SSH{Name: t.name, Address: t.address, Exec: exec}.Run(in, &out, &errOut, command)
	} else {
		code, err = exec(in, &out, &errOut, "sh", "-c", command)
	}
	if err != nil {
		return harness.Result{}, err
	}
	res := harness.Result{Out: out.String(), ErrOut: errOut.String(), Code: code}
	if t.remote() && code == sshExit {
		return harness.Result{}, &remote.UnreachableError{Host: t.name, Address: t.address, Detail: res.Why()}
	}
	return res, nil
}

// sshExit is the exit code ssh gives when it could not connect or log in.
const sshExit = 255

// onHost is the command as the operator would run it: over ssh for another
// host, as it is for this one. A command that asks for input gets a terminal.
func (t target) onHost(command string, tty bool) string {
	if !t.remote() {
		return command
	}
	flags := ""
	if tty {
		flags = "-t "
	}
	return "ssh " + flags + t.address + " " + remote.ShellJoin([]string{command})
}

// Shell is a host's shell as setup reaches it: ssh to address, or this
// host's sh when address is empty.
type Shell struct{ t target }

// NewShell is the shell of the host called name at address.
func NewShell(name, address string, exec remote.Exec) Shell {
	return Shell{target{name: name, address: address, exec: exec}}
}

// Sh runs a command line on the host, as a setup step does: a host that does
// not answer is an *remote.UnreachableError.
func (s Shell) Sh(command, stdin string) (harness.Result, error) { return s.t.Sh(command, stdin) }

// OnHost is the command as the operator would run it on the host.
func (s Shell) OnHost(command string, tty bool) string { return s.t.onHost(command, tty) }

// Timed returns a shell that reports the named operation and uses its deadline.
func (s Shell) Timed(ctx context.Context, timing session.Timing, operation string) Shell {
	s.t.ctx, s.t.timing, s.t.operation = ctx, timing, operation
	return s
}

// Run runs one named command under its operation-specific deadline.
func (s Shell) Run(op harness.SetupCommand) (harness.Result, error) {
	return s.t.run(op.Operation, op.Profile, op.Limit, op.Line, "")
}

// stepTarget is the target as the adapters' steps see it, with what the
// run has found so far.
type stepTarget struct{ r *runner }

func (s stepTarget) Sh(command, stdin string) (harness.Result, error) {
	return s.r.t.Sh(command, stdin)
}
func (s stepTarget) Run(op harness.SetupCommand) (harness.Result, error) {
	t := s.r.t
	if op.Cleanup && t.ctx != nil {
		t.ctx = context.WithoutCancel(t.ctx)
	}
	return t.run(op.Operation, op.Profile, op.Limit, op.Line, "")
}

func (s stepTarget) OnHost(command string, tty bool) string { return s.r.t.onHost(command, tty) }
func (s stepTarget) Remote() bool                           { return s.r.t.remote() }
func (s stepTarget) Rerun() string                          { return s.r.rerun() }
func (s stepTarget) Missing(tool string) bool               { return s.r.missing[tool] }
func (s stepTarget) Plugin() string                         { return s.r.want.plugin }
func (s stepTarget) Host() hosts.Host                       { return s.r.host }

// APIKeys are the keys declared for this host and the harness called h.
func (s stepTarget) APIKeys(h string) []string {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(s.r.cfg.APIKeys)) {
		key := s.r.cfg.APIKeys[name]
		if slices.Contains(key.Hosts, s.r.host.Name) && slices.Contains(key.Harnesses, h) {
			names = append(names, name)
		}
	}
	return names
}

// Ref numbers the named steps as this run's report does.
func (s stepTarget) Ref(names ...string) string {
	numbers := make([]int, len(names))
	for i, name := range names {
		numbers[i] = slices.Index(s.r.names, name) + 1
	}
	return harness.Ref(numbers...)
}
