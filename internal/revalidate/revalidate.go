// Package revalidate runs a repository gate for a refreshed pull request.
package revalidate

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/session"
)

// Revalidation is local to the executor. A policy may narrow the gate only
// for the exact automatic merge of the reviewed head and the live base.
type refreshDiff struct {
	old, base, ancestor string
	main                bool
	pr, incoming        []string
	author              string
}

type refreshGate struct {
	command []string
	why     string
}

var refreshSHA = regexp.MustCompile("^[a-f0-9]{40}$")
var refreshURL = regexp.MustCompile("^https://github.com/([a-zA-Z0-9_.-]+/[a-zA-Z0-9_.-]+)/pull/[1-9][0-9]*$")

// Env supplies local reads and a gate runner in the current directory that
// streams a command's output and errors to the writers.
type Env struct {
	Local    session.Runner
	Stream   func(out, errs io.Writer, name string, args ...string) (int, error)
	Out, Err io.Writer
}

// Main runs the local gate and returns its exit code. With a plan tip in
// place of the PR, it revalidates a plan task's refreshed candidate
// (planMain). With --scope, it runs what a merge turn named (scopedMain).
func Main(args []string, e Env) int {
	fs := flag.NewFlagSet("revalidate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var s scopedRefresh
	fs.StringVar(&s.scope, "scope", "", "")
	fs.StringVar(&s.base, "base", "", "")
	fs.StringVar(&s.focused, "focused", "", "")
	fs.StringVar(&s.full, "full", "", "")
	err := fs.Parse(args)
	args = fs.Args()
	if err != nil || !s.valid() || len(args) != 2 || !refreshSHA.MatchString(args[0]) || !refreshURL.MatchString(args[1]) && (s.scope != "" || !refreshSHA.MatchString(args[1])) {
		fmt.Fprintln(e.Err, "usage: engine revalidate <reviewed-sha> <pr-url>|<plan-tip>\n"+
			"       engine revalidate --scope focused --base <sha> --focused <command> [--full <command>] <reviewed-sha> <pr-url>\n"+
			"       engine revalidate --scope full [--full <command>] <reviewed-sha> <pr-url>")
		return 2
	}
	head, ok := cleanHead(e.Local)
	if !ok {
		fmt.Fprintln(e.Err, "engine: run at a clean repository root")
		return 1
	}
	if refreshSHA.MatchString(args[1]) {
		return planMain(e, head, args[0], args[1])
	}
	if s.scope != "" {
		return scopedMain(e, s, head, args[0], args[1])
	}
	gate := refreshPlan(e.Local, head, args[0], args[1])
	if code := runGate(e, head, gate); code != 0 {
		return code
	}
	fmt.Fprintf(e.Out, "Gate passed at %s. Push only this commit and verify CI.\n", head)
	return 0
}

// runGate runs the gate at head and checks the worktree is still clean at
// head afterwards.
func runGate(e Env, head string, gate refreshGate) int {
	if len(gate.command) == 0 {
		fmt.Fprintln(e.Err, "engine: no recognized gate; run the repository's full gate")
		return 1
	}
	fmt.Fprintf(e.Out, "Revalidating %s: %s (%s)\n", head, strings.Join(gate.command, " "), gate.why)
	code, err := e.Stream(e.Out, e.Err, gate.command[0], gate.command[1:]...)
	if err != nil {
		fmt.Fprintln(e.Err, "engine:", err)
		return 1
	}
	if code != 0 {
		return code
	}
	if after, clean := cleanHead(e.Local); !clean || after != head {
		fmt.Fprintln(e.Err, "engine: worktree changed during validation")
		return 1
	}
	return 0
}

func cleanHead(run session.Runner) (string, bool) {
	prefix, err := run("git", "rev-parse", "--show-prefix")
	if err != nil || strings.TrimRight(prefix, "\r\n") != "" {
		return "", false
	}
	status, err := run("git", "status", "--porcelain", "--untracked-files=all")
	if err != nil || status != "" {
		return "", false
	}
	head, err := run("git", "rev-parse", "HEAD")
	head = strings.TrimSpace(head)
	return head, err == nil && refreshSHA.MatchString(head)
}

func refreshPlan(run session.Runner, head, old, url string) refreshGate {
	full := fullGate(run)
	d, ok := verifiedDiff(run, head, old, url, "")
	if !ok {
		return full
	}
	if strings.HasPrefix(url, osPullPrefix) {
		return osRefresh(run, d, full)
	}
	if gate, ok := devScoped(run, d.base, full, append(slices.Clone(d.pr), d.incoming...)); ok {
		return gate
	}
	return full
}

// fullGate is the repository's full gate, by its dev or Make entrypoint.
func fullGate(run session.Runner) refreshGate {
	full := refreshGate{why: "full gate: no applicable policy or unverified refresh"}
	if _, err := run("git", "cat-file", "-e", "HEAD:dev"); err == nil {
		full.command = []string{"./dev", "test"}
	} else if _, err := run("git", "cat-file", "-e", "HEAD:Makefile"); err == nil {
		full.command = []string{"make", "test"}
	}
	return full
}

// devScoped is the dev gate scoped to paths, when base's AGENTS.md opts in
// and no path is one that forces the full gate.
func devScoped(run session.Runner, base string, full refreshGate, paths []string) (refreshGate, bool) {
	if !policyLine(run, base, "Engine refresh: ./dev test for") || len(full.command) == 0 || full.command[0] != "./dev" || len(paths) == 0 {
		return refreshGate{}, false
	}
	for _, p := range paths {
		if strings.HasPrefix(p, "-") || !strings.Contains(p, "/") || strings.HasPrefix(p, "shared/") || strings.HasPrefix(p, "scripts/") || strings.HasPrefix(p, ".github/") {
			return refreshGate{}, false
		}
	}
	return refreshGate{command: append([]string{"./dev", "test", "for"}, paths...), why: "repository lanes for both sides of the merge"}, true
}

// policyLine reports whether AGENTS.md at commit holds line exactly.
func policyLine(run session.Runner, commit, line string) bool {
	policy, err := run("git", "show", commit+":AGENTS.md")
	return err == nil && slices.Contains(strings.Split(policy, "\n"), line)
}

// verifiedDiff is both sides of head, when it is Git's clean merge, with no
// edits, of old, the open PR's head, and base: the PR's live base commit,
// or, when base names one, a commit that live base holds.
func verifiedDiff(run session.Runner, head, old, url, base string) (refreshDiff, bool) {
	var p struct {
		HeadRefOid, BaseRefOid, State, BaseRefName string
		Author                                     struct{ Login string }
	}
	out, err := run("gh", "pr", "view", url, "--json", "headRefOid,baseRefOid,state,baseRefName,author")
	if err != nil || json.Unmarshal([]byte(out), &p) != nil || p.State != "OPEN" || p.HeadRefOid != old || !refreshSHA.MatchString(p.BaseRefOid) {
		return refreshDiff{}, false
	}
	d := refreshDiff{old: old, base: p.BaseRefOid, author: p.Author.Login, main: p.BaseRefName == "main"}
	if base != "" && base != d.base {
		if _, err := run("git", "merge-base", "--is-ancestor", base, d.base); err != nil {
			return d, false
		}
		d.base = base
	}
	parents, err := run("git", "show", "-s", "--format=%P", head)
	if err != nil || strings.TrimSpace(parents) != old+" "+d.base {
		return d, false
	}
	tree, err := run("git", "merge-tree", "--write-tree", old, d.base)
	if err != nil || !refreshSHA.MatchString(strings.TrimSpace(tree)) {
		return d, false
	}
	actual, err := run("git", "rev-parse", head+"^{tree}")
	if err != nil || strings.TrimSpace(actual) != strings.TrimSpace(tree) {
		return d, false
	}
	mb, err := run("git", "merge-base", "--all", old, d.base)
	d.ancestor = strings.TrimSpace(mb)
	if err != nil || !refreshSHA.MatchString(d.ancestor) {
		return d, false
	}
	d.pr = refreshPaths(run, d.ancestor, old)
	d.incoming = refreshPaths(run, d.ancestor, d.base)
	return d, len(d.pr) > 0 && len(d.incoming) > 0
}

func refreshPaths(run session.Runner, from, to string) []string {
	out, err := run("git", "diff", "--name-only", "--no-renames", "-z", from, to, "--")
	if err != nil || !strings.HasSuffix(out, "\x00") {
		return nil
	}
	paths := strings.Split(strings.TrimSuffix(out, "\x00"), "\x00")
	for _, p := range paths {
		if p == "" || strings.ContainsAny(p, "\r\n\t") {
			return nil
		}
	}
	return paths
}
