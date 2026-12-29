package hostops

import (
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/version"
)

// Usage is `engine host`'s usage text.
const Usage = `usage: engine host <op> --json

ops, each printing one JSON object:
  sync-repo --repo <owner/repo>      sync engine's clone of a repo
  spawn --repo <owner/repo> --task <n> --mode hands-off|gated --model <m>
        --effort <e> --run-id <id> [--harness <name>] [--tier <t>]
        [--feature <owner/repo#n>] [--heavy] [--api-key-name <name>]
                                     launch a session, on the named API key
                                     when given; the kickoff is on stdin
  status                             windows and their sessions' states, newest
                                     runs, quota, free slots and free heavy
                                     slots, and harnesses that cannot launch
  collect --run-id <id>              a run directory and its run.json
  archive --run-id <id> [--summary] [--keyed]
                                     a run's files for the run archive, each
                                     compressed, and with --summary its gate
                                     lanes and reviewer subagents; --keyed
                                     leaves out its pane log and transcripts
  check-work --run-id <id> --branch <name>  check retained work before conversion
  unchanged --run-id <id> --branch <name> [--base <branch>]
                                     whether a run holds no change to land
  work-diff --run-id <id> --branch <name> [--base <branch>]
                                     what a run's worktree changed since it
                                     left its base branch, read only
  release --name <repo>-<task>
        [--failed | --stopped | --moved | --dropped | --done [--head <sha>]]
                                     close a session's window, remove its
                                     worktree, kept when --failed or --stopped,
                                     and delete the harness's files for it;
                                     --done runs the repo's dev worktree
                                     release first and deletes the branch once
                                     it is merged; --moved pushes the branch
                                     first and keeps both; --dropped pushes it
                                     and removes both once origin has all of it
  close-pr --repo <owner/repo> --pr <n> --branch <name>
                                     close a dropped task's open PR, only while
                                     its head is that branch, which stays
  final-ci --repo <owner/repo> --pr <n> --head <sha> --plan-branch <name> --plan-tip <sha> --check <name>...
                                     read final PR checks without merging
  merge --repo <owner/repo> --pr <n> --head <sha> --method squash|merge|rebase
        [--plan-branch <name> --plan-tip <sha> --check <name>...]
        [--plan-held-base <sha> --plan-tree <sha>] [--behind-approval <update|rule-json>]
        [--behind-permit <json>]
                                     merge a green PR pinned to its reviewed
                                     head, with this host's gh; a plan's final
                                     PR only from its branch at its tip, with
                                     every named check present and green;
                                     an operator approval or repository rule
                                     lets the head merge behind its base
  ready --repo <owner/repo> [--remote <url>] [--fresh]
                                     whether the repo's sessions can work here:
                                     gh's sign-in and the repo's doctor on its
                                     default branch's head, cached until the
                                     head or hosts.toml changes, or 6 hours pass
  typed --run-id <id> --sha256 <hash>
                                     log the hash of a text about to be typed
                                     into the run's session, so its prompt
                                     hook knows engine typed it
  plan-branch --repo <owner/repo> --branch <name> [--base <sha>]
        [--delete --expected-tip <sha>] [--remote <url>]
                                     create a plan's integration branch on
                                     origin at a commit of its default branch,
                                     never adopting another; delete it, only
                                     from the expected tip; with neither,
                                     read its tip
  integrate --repo <owner/repo> --branch <name> --expected-tip <sha>
        --head <sha> --form task|sync|acceptance-refresh|acceptance-edit
        [--remote <url>] [--refresh-base <sha>] [--prior-tree <sha>
        --tree <sha> --docs-only --verify-only]
                                     fast-forward a plan's integration branch
                                     to a candidate, with a lease from the
                                     expected tip
  diagnose                           run one short-lived diagnosis, with no
                                     window or slot, in an empty scratch
                                     directory on an environment with no
                                     credential; the request is a JSON object
                                     on stdin: harness, prompt, schema,
                                     evidence, timeout_seconds, and model and
                                     effort, else the diagnostician role's
  session-open, session-read, session-type, session-move, session-close
                                     open, observe, type into and close a kept
                                     session, on a named conversation, and move
                                     its worktree to a commit; the request is a
                                     JSON object on stdin
`

// UnknownOp is the refusal of an op this engine does not define, which a
// caller reads to tell a host whose engine predates the op.
func UnknownOp(op string) string { return fmt.Sprintf("unknown op %q", op) }

// Envelope is what every reply carries.
type Envelope struct {
	Protocol int    `json:"protocol"`
	Engine   string `json:"engine"`
	Host     string `json:"host"`
}

// Failure is the reply of an op that failed. Refused means it changed
// nothing, so the caller can read it as a refusal of its own, and Cause is
// the refusal's cause (CauseConfig or CauseTransient). An older host sends no
// cause: its refusals read as transient.
type Failure struct {
	Error   string `json:"error"`
	Refused bool   `json:"refused"`
	Cause   string `json:"cause,omitempty"`
}

// Main runs `engine host <op> --json`, with args after "host", and returns
// the exit code: 0 for a reply, 1 for a failure, which is a reply too, and 2
// for a call without --json, which gets the usage text.
func Main(args []string, d Deps, in io.Reader, out, errOut io.Writer) int {
	if len(args) == 0 || !slices.Contains(args[1:], "--json") {
		fmt.Fprint(errOut, Usage)
		return 2
	}
	if args[0] == "ready" && slices.Contains(args[1:], "--fresh") {
		d.Progress = errOut
	}
	reply, err := dispatch(args[0], args[1:], d, in)
	env := Envelope{Protocol: Protocol, Engine: strings.TrimPrefix(version.Current().String(), "engine "), Host: hostName(d.Home)}
	code := 0
	if err != nil {
		reply, code = failure(err), 1
	}
	if err := writeReply(out, env, reply); err != nil {
		fmt.Fprintln(errOut, "engine host:", err)
		return 1
	}
	return code
}

// hostName is this host's name, or "" when its host file says none.
func hostName(home string) string {
	name, _ := hosts.ReadHostName(filepath.Join(hosts.ConfigDir(home), "host"))
	return name
}

// dispatch parses the op's flags and runs it. A call this engine cannot
// parse is refused: a caller on a different engine may send one.
// An unknown op's refusal carries the envelope, which callers read to check
// the protocol; the op name "protocol" stays undefined for that.
func dispatch(op string, args []string, d Deps, in io.Reader) (any, error) {
	fs := flag.NewFlagSet("engine host "+op, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Bool("json", true, "print one JSON object")
	var req SpawnRequest
	var name string
	var rel releaseFlags
	var merge MergeRequest
	var ready ReadyRequest
	var hash string
	var branch PlanBranchRequest
	var integrate IntegrateRequest
	var times TimesRequest
	var closing ClosePRRequest
	var archive ArchiveRequest
	var audit ReviewAuditRequest
	var diff WorkDiffRequest
	run := map[string]func() (any, error){
		"control-spawn": func() (any, error) {
			r, err := readControl(in)
			if err != nil {
				return nil, err
			}
			return ControlSpawn(d, r)
		},
		"sync-repo": func() (any, error) { return SyncRepo(d, req.Repo) },
		"spawn": func() (any, error) {
			kickoff, err := io.ReadAll(in)
			if err != nil {
				return nil, fmt.Errorf("read the kickoff from stdin: %w", err)
			}
			req.Kickoff = strings.TrimSuffix(string(kickoff), "\n")
			return Spawn(d, req)
		},
		"status":       func() (any, error) { return ReadStatus(d) },
		"collect":      func() (any, error) { return Collect(d, req.RunID) },
		"archive":      func() (any, error) { return Archive(d, archive) },
		"check-work":   func() (any, error) { return CheckWork(d, name, branch.Branch) },
		"unchanged":    func() (any, error) { return Unchanged(d, diff.RunID, diff.Branch, diff.Base) },
		"work-diff":    func() (any, error) { return WorkDiff(d, diff) },
		"release":      func() (any, error) { return release(d, name, rel) },
		"final-ci":     func() (any, error) { pending, err := FinalCI(d, merge); return CIStatus{Pending: pending}, err },
		"merge":        func() (any, error) { return Merge(d, merge) },
		"ready":        func() (any, error) { return Ready(d, ready) },
		"typed":        func() (any, error) { return LogTyped(d, req.RunID, hash) },
		"plan-branch":  func() (any, error) { return PlanBranch(d, branch) },
		"integrate":    func() (any, error) { return Integrate(d, integrate) },
		"review-audit": func() (any, error) { return ReviewAudit(d, audit) },
		"close-pr":     func() (any, error) { return ClosePR(d, closing) },
		"github-times": func() (any, error) {
			return GitHubTimes(d, times)
		},
		"diagnose": func() (any, error) {
			r, err := readDiagnose(in)
			if err != nil {
				return nil, err
			}
			return Diagnose(d, r)
		},
	}[op]
	if run == nil {
		run = keptOp(op, d, in)
	}
	if run == nil {
		return nil, refuse("%s", UnknownOp(op))
	}
	switch op {
	case "sync-repo":
		fs.StringVar(&req.Repo, "repo", "", "")
	case "spawn":
		fs.StringVar(&req.Repo, "repo", "", "")
		fs.IntVar(&req.Task, "task", 0, "")
		fs.StringVar(&req.Feature, "feature", "", "")
		fs.StringVar(&req.Mode, "mode", "", "")
		fs.StringVar(&req.Harness, "harness", "", "")
		fs.StringVar(&req.Tier, "tier", "", "")
		fs.StringVar(&req.Model, "model", "", "")
		fs.StringVar(&req.Effort, "effort", "", "")
		fs.StringVar(&req.RunID, "run-id", "", "")
		fs.BoolVar(&req.Heavy, "heavy", false, "")
		fs.StringVar(&req.APIKeyName, "api-key-name", "", "")
	case "collect":
		fs.StringVar(&req.RunID, "run-id", "", "")
	case "archive":
		fs.StringVar(&archive.RunID, "run-id", "", "")
		fs.BoolVar(&archive.Summary, "summary", false, "")
		fs.BoolVar(&archive.Keyed, "keyed", false, "")
	case "typed":
		fs.StringVar(&req.RunID, "run-id", "", "")
		fs.StringVar(&hash, "sha256", "", "")
	case "check-work":
		fs.StringVar(&name, "run-id", "", "")
		fs.StringVar(&branch.Branch, "branch", "", "")
	case "work-diff", "unchanged":
		fs.StringVar(&diff.RunID, "run-id", "", "")
		fs.StringVar(&diff.Branch, "branch", "", "")
		fs.StringVar(&diff.Base, "base", "", "")
	case "release":
		fs.StringVar(&name, "name", "", "")
		fs.BoolVar(&rel.failed, "failed", false, "")
		fs.BoolVar(&rel.stopped, "stopped", false, "")
		fs.BoolVar(&rel.moved, "moved", false, "")
		fs.BoolVar(&rel.done, "done", false, "")
		fs.BoolVar(&rel.dropped, "dropped", false, "")
		fs.StringVar(&rel.head, "head", "", "")
	case "merge", "final-ci":
		fs.StringVar(&merge.Repo, "repo", "", "")
		fs.IntVar(&merge.PR, "pr", 0, "")
		fs.StringVar(&merge.Head, "head", "", "")
		fs.StringVar(&merge.Method, "method", "", "")
		bindPlanFlags(fs, &merge)
		fs.Func("behind-approval", "", func(v string) error {
			if strings.HasPrefix(v, "{") {
				merge.Behind = &MergeBehind{}
				return json.Unmarshal([]byte(v), merge.Behind)
			}
			n, err := strconv.Atoi(v)
			merge.Behind = &MergeBehind{Approval: n}
			return err
		})
		// A permission an older engine would misread: it refuses this flag,
		// and this one refuses a field it does not know.
		fs.Func("behind-permit", "", func(v string) error {
			merge.Behind = &MergeBehind{}
			dec := json.NewDecoder(strings.NewReader(v))
			dec.DisallowUnknownFields()
			return dec.Decode(merge.Behind)
		})
	case "ready":
		fs.StringVar(&ready.Repo, "repo", "", "")
		fs.StringVar(&ready.Remote, "remote", "", "")
		fs.BoolVar(&ready.Fresh, "fresh", false, "")
	case "plan-branch":
		fs.StringVar(&branch.Repo, "repo", "", "")
		fs.StringVar(&branch.Remote, "remote", "", "")
		fs.StringVar(&branch.Branch, "branch", "", "")
		fs.StringVar(&branch.Base, "base", "", "")
		fs.BoolVar(&branch.Delete, "delete", false, "")
		fs.StringVar(&branch.ExpectedTip, "expected-tip", "", "")
	case "integrate":
		fs.StringVar(&integrate.Repo, "repo", "", "")
		fs.StringVar(&integrate.Remote, "remote", "", "")
		fs.StringVar(&integrate.Branch, "branch", "", "")
		fs.StringVar(&integrate.ExpectedTip, "expected-tip", "", "")
		fs.StringVar(&integrate.Head, "head", "", "")
		fs.StringVar(&integrate.Form, "form", "", "")
		fs.StringVar(&integrate.RefreshBase, "refresh-base", "", "")
		fs.StringVar(&integrate.Tree, "tree", "", "")
		fs.StringVar(&integrate.PriorTree, "prior-tree", "", "")
		fs.BoolVar(&integrate.DocsOnly, "docs-only", false, "")
		fs.BoolVar(&integrate.VerifyOnly, "verify-only", false, "")
	case "close-pr":
		fs.StringVar(&closing.Repo, "repo", "", "")
		fs.IntVar(&closing.PR, "pr", 0, "")
		fs.StringVar(&closing.Branch, "branch", "", "")
	case "review-audit":
		bindReviewAuditFlags(fs, &audit)
	case "github-times":
		fs.StringVar(&times.Repo, "repo", "", "")
		fs.IntVar(&times.PR, "pr", 0, "")
		fs.Func("branch", "", func(b string) error { times.Branches = append(times.Branches, b); return nil })
	}
	if err := fs.Parse(args); err != nil {
		return nil, refuse("engine host %s: %v", op, err)
	}
	if fs.NArg() > 0 {
		return nil, refuse("engine host %s: unexpected %s", op, strings.Join(fs.Args(), " "))
	}
	if op == "merge" && !planFlagged(fs) {
		merge.Plan = nil
	}
	return run()
}

// bindPlanFlags parses a plan's final-PR binding into m.Plan, which is left
// empty when no flag names it.
func bindPlanFlags(fs *flag.FlagSet, m *MergeRequest) {
	m.Plan = &PlanMerge{}
	fs.StringVar(&m.Plan.Branch, "plan-branch", "", "")
	fs.StringVar(&m.Plan.Tip, "plan-tip", "", "")
	// An older server sends plan-base, whose hosts did not check that the
	// head holds the base; this one checks it under either name.
	fs.StringVar(&m.Plan.Base, "plan-base", "", "")
	fs.StringVar(&m.Plan.Base, "plan-held-base", "", "")
	fs.StringVar(&m.Plan.Tree, "plan-tree", "", "")
	fs.Func("check", "", func(name string) error {
		m.Plan.Checks = append(m.Plan.Checks, name)
		return nil
	})
}

// planFlagged reports whether any plan binding flag was given, even empty:
// a binding with empty fields is refused, never merged as a task's PR.
func planFlagged(fs *flag.FlagSet) bool {
	set := false
	fs.Visit(func(f *flag.Flag) {
		set = set || slices.Contains([]string{"plan-branch", "plan-tip", "plan-base", "plan-held-base", "plan-tree", "check"}, f.Name)
	})
	return set
}

// releaseFlags are the release op's outcome flags and the head --done merged.
type releaseFlags struct {
	failed, stopped, moved, done, dropped bool
	head                                  string
}

// release runs the release op for its flags: at most one of --failed,
// --stopped, --moved, --done and --dropped.
func release(d Deps, name string, f releaseFlags) (Released, error) {
	outcome, set := RunEnded, 0
	for o, on := range map[Outcome]bool{RunFailed: f.failed, RunStopped: f.stopped, RunMoved: f.moved, RunDone: f.done, RunDropped: f.dropped} {
		if on {
			outcome, set = o, set+1
		}
	}
	if set > 1 {
		return Released{}, refuse("engine host release: --failed, --stopped, --moved, --done and --dropped are exclusive")
	}
	return Release(d, name, outcome, f.head)
}

// writeReply prints reply as one JSON object, with the envelope's fields added.
func writeReply(out io.Writer, env Envelope, reply any) error {
	fields := map[string]json.RawMessage{}
	for _, part := range []any{reply, env} {
		data, err := json.Marshal(part)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(data, &fields); err != nil {
			return err
		}
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	_, err = out.Write(append(data, '\n'))
	return err
}

// failure is err's reply: a refusal carries its cause.
func failure(err error) Failure {
	var r *RefusedError
	if !errors.As(err, &r) {
		return Failure{Error: err.Error()}
	}
	return Failure{Error: err.Error(), Refused: true, Cause: cmp.Or(r.Cause, CauseTransient)}
}

// isRefusal reports whether err is a refusal.
func isRefusal(err error) bool {
	var r *RefusedError
	return errors.As(err, &r)
}
