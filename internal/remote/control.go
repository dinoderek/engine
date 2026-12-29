package remote

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
)

// ControlSpawn uses the host's JSON stdin channel to transfer execution credentials.
func ControlSpawn(client Client, r hostops.ControlRequest) (hostops.Spawned, error) {
	switch c := client.(type) {
	case Local:
		return hostops.ControlSpawn(c.Deps, r)
	case SSH:
		b, err := json.Marshal(r)
		if err != nil {
			return hostops.Spawned{}, err
		}
		var reply hostops.Spawned
		if r.BaseBranch == "" && r.Contains == "" {
			return reply, c.call("control-spawn", nil, string(b), &reply)
		}
		// An engine that predates task bases, or the continuity check,
		// refuses their fields.
		feature := "plan task base"
		switch {
		case r.BaseBranch == "":
			feature = "branch continuity"
		case r.Contains != "":
			feature = "plan task base or branch continuity"
		}
		return reply, c.callNewer("control-spawn", nil, string(b), &reply, newer{feature, func(reason string) bool {
			return strings.Contains(reason, `unknown field "base_`) || strings.Contains(reason, `unknown field "contains"`)
		}})
	default:
		if c, ok := client.(interface {
			ControlSpawn(hostops.ControlRequest) (hostops.Spawned, error)
		}); ok {
			return c.ControlSpawn(r)
		}
		return hostops.Spawned{}, fmt.Errorf("host client does not support control dispatch")
	}
}

// ControlMerge has the task's host merge its PR with that host's gh, so the
// merge runs as the coordinator's code, never as an agent's tool call.
func ControlMerge(client Client, r hostops.MergeRequest) (hostops.Merged, error) {
	switch c := client.(type) {
	case Local:
		return hostops.Merge(c.Deps, r)
	case SSH:
		var reply hostops.Merged
		args := []string{"--repo", r.Repo, "--pr", strconv.Itoa(r.PR), "--head", r.Head, "--method", r.Method}
		if r.Behind != nil {
			behind, err := behindArgs(r)
			if err != nil {
				return reply, err
			}
			args = append(args, behind...)
		}
		if r.Plan == nil {
			// Older hosts may know only the numeric approval form.
			return reply, c.callNewer("merge", args, "", &reply, newer{"merge while behind", func(reason string) bool {
				return strings.Contains(reason, "flag provided but not defined: -behind-") || strings.Contains(reason, "for flag -behind-")
			}})
		}
		args = append(args, "--plan-branch", r.Plan.Branch, "--plan-tip", r.Plan.Tip)
		// An engine that would not check that the head holds the base refuses
		// this name for it.
		args = withFlag(withFlag(args, "--plan-held-base", r.Plan.Base), "--plan-tree", r.Plan.Tree)
		for _, name := range r.Plan.Checks {
			args = append(args, "--check", name)
		}
		// An engine that predates plan merges, or their merging while
		// behind, refuses the flags.
		feature := "plan binding"
		if r.Behind != nil {
			feature = "plan merge while behind"
		}
		return reply, c.callNewer("merge", args, "", &reply, newer{feature, func(reason string) bool {
			return strings.Contains(reason, "flag provided but not defined: -plan-") || strings.Contains(reason, "flag provided but not defined: -behind-") ||
				strings.Contains(reason, "for flag -behind-")
		}})
	default:
		if c, ok := client.(interface {
			ControlMerge(hostops.MergeRequest) (hostops.Merged, error)
		}); ok {
			return c.ControlMerge(r)
		}
		return hostops.Merged{}, fmt.Errorf("host client does not support merges")
	}
}

// behindArgs is the flag for r's permission to merge while behind. A plan's,
// or a map that says what a refresh must test, goes under a flag that an
// engine predating them refuses, since it would read less than was sent.
func behindArgs(r hostops.MergeRequest) ([]string, error) {
	b := r.Behind
	newer := r.Plan != nil || b.Rule != nil && (len(b.Rule.Full) > 0 || b.Rule.Unlisted != "")
	if !newer && b.Rule == nil && b.Readback == nil {
		return []string{"--behind-approval", strconv.Itoa(b.Approval)}, nil
	}
	data, err := json.Marshal(b)
	if newer {
		return []string{"--behind-permit", string(data)}, err
	}
	return []string{"--behind-approval", string(data)}, err
}

// Ready asks the host whether the repo's sessions can work there (the ready
// op). A client without the op says so in its error.
func Ready(client Client, r hostops.ReadyRequest) (hostops.Readiness, error) {
	switch c := client.(type) {
	case Local:
		return hostops.Ready(c.Deps, r)
	case SSH:
		args := []string{"--repo", r.Repo}
		if r.Remote != "" {
			args = append(args, "--remote", r.Remote)
		}
		if r.Fresh {
			args = append(args, "--fresh")
		}
		var reply hostops.Readiness
		return reply, c.call("ready", args, "", &reply)
	default:
		if c, ok := client.(interface {
			Ready(hostops.ReadyRequest) (hostops.Readiness, error)
		}); ok {
			return c.Ready(r)
		}
		return hostops.Readiness{}, fmt.Errorf("host client does not support the readiness probe")
	}
}

// RunReady probes the repo on the host afresh, prints the report to out, and
// reports whether every check passed.
func RunReady(client Client, repo string, out io.Writer) (bool, error) {
	switch c := client.(type) {
	case Local:
		c.Deps.Progress = out
		client = c
	case SSH:
		c.progress = &readyProgress{out: out, host: c.Name, repo: repo}
		client = c
	}
	r, err := Ready(client, hostops.ReadyRequest{Repo: repo, Fresh: true})
	if err != nil {
		return false, err
	}
	hostops.ReportReady(out, r)
	return r.OK(), nil
}

// Typed logs, on the session's host, the hash of text about to be typed
// into the session of the run, in the run's typed-text log (the typed op).
// Text whose hash is not logged must not be typed: the run's prompt hook
// would take it for the operator's. A host whose engine predates the op
// has no prompt hook either, so its refusal of the op is no error.
func Typed(client Client, runID, text string) error {
	hash := session.TextHash(text)
	switch c := client.(type) {
	case Local:
		_, err := hostops.LogTyped(c.Deps, runID, hash)
		return err
	case SSH:
		var reply hostops.Typed
		err := c.call("typed", []string{"--run-id", runID, "--sha256", hash}, "", &reply)
		var refused *hostops.RefusedError
		if errors.As(err, &refused) && refused.Reason == hostops.UnknownOp("typed") {
			return nil
		}
		return err
	default:
		if c, ok := client.(interface {
			Typed(runID, hash string) error
		}); ok {
			return c.Typed(runID, hash)
		}
		return fmt.Errorf("host client does not log typed text")
	}
}

// FinalCI never falls back to the merge operation on older hosts.
func FinalCI(client Client, r hostops.MergeRequest) (bool, error) {
	switch c := client.(type) {
	case Local:
		return hostops.FinalCI(c.Deps, r)
	case SSH:
		args := []string{"--repo", r.Repo, "--pr", strconv.Itoa(r.PR), "--head", r.Head, "--plan-branch", r.Plan.Branch, "--plan-tip", r.Plan.Tip}
		for _, name := range r.Plan.Checks {
			args = append(args, "--check", name)
		}
		var reply hostops.CIStatus
		err := c.callOp("final-ci", args, &reply)
		return reply.Pending, err
	case interface {
		FinalCI(hostops.MergeRequest) (bool, error)
	}:
		return c.FinalCI(r)
	}
	return false, fmt.Errorf("host cannot observe final checks")
}
