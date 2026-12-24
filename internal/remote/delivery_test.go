package remote

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
)

var isolatedGit = []string{
	"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
	"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
	"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com",
}

func realGit(dir string, env []string, name string, args ...string) (string, error) {
	return session.RunCommand(dir, append(append([]string{}, env...), isolatedGit...), name, args...)
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := realGit(dir, nil, "git", args...)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out)
}

// unquote splits a ShellJoin command line back into its words.
func unquote(line string) []string {
	var words []string
	for _, w := range strings.Split(line, "' '") {
		words = append(words, strings.ReplaceAll(strings.Trim(w, "'"), `'\''`, "'"))
	}
	return words
}

// inProcess is an ssh that runs `engine host` in this process, on d.
func inProcess(d hostops.Deps) Exec {
	return func(in io.Reader, out, errOut io.Writer, _ string, args ...string) (int, error) {
		words := unquote(args[len(args)-1])
		if len(words) < 2 || words[0] != "engine" || words[1] != "host" {
			return 127, fmt.Errorf("unexpected command %q", words)
		}
		return hostops.Main(words[2:], d, in, out, errOut), nil
	}
}

// The plan branch ops reply the same through SSH as in process.
func TestPlanBranchOpsReplyAlikeOverSSHAndLocally(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	bare, work := filepath.Join(t.TempDir(), "r.git"), t.TempDir()
	gitOut(t, "", "init", "--bare", "--quiet", "--initial-branch=main", bare)
	gitOut(t, work, "init", "--quiet", "--initial-branch=main")
	gitOut(t, work, "commit", "--quiet", "--allow-empty", "-m", "init")
	gitOut(t, work, "push", "--quiet", bare, "HEAD:refs/heads/main")
	main := gitOut(t, work, "rev-parse", "HEAD")
	task := func(msg string) string {
		sha := gitOut(t, work, "commit-tree", main+"^{tree}", "-p", main, "-m", msg)
		gitOut(t, work, "push", "--quiet", bare, sha+":refs/heads/"+msg)
		return sha
	}
	a, b := task("task-a"), task("task-b")
	d := hostops.Deps{Home: t.TempDir(), Run: realGit}
	if err := os.MkdirAll(filepath.Join(d.Home, ".config", "engine"), 0o700); err != nil {
		t.Fatal(err)
	}
	local, ssh := Local{Deps: d}, SSH{Name: "devbox", Address: "devbox", Exec: inProcess(d)}
	branch := hostops.PlanBranchRequest{Repo: "o/r", Remote: bare, Branch: "plan/demo"}
	integrate := hostops.IntegrateRequest{Repo: "o/r", Remote: bare, Branch: "plan/demo", ExpectedTip: main, Head: a, Form: hostops.FormTask}
	alike := func(what string, call func(Client) (any, error)) {
		t.Helper()
		l, lerr := call(local)
		s, serr := call(ssh)
		if !reflect.DeepEqual(l, s) || fmt.Sprint(lerr) != fmt.Sprint(serr) {
			t.Errorf("%s: local %+v, %v; ssh %+v, %v", what, l, lerr, s, serr)
		}
	}
	read := func(c Client) (any, error) { return PlanBranch(c, branch) }
	alike("a missing branch", read)
	if got, err := PlanBranch(local, hostops.PlanBranchRequest{Repo: "o/r", Remote: bare, Branch: "plan/demo", Base: main}); err != nil || got.Code != hostops.BranchCreated {
		t.Fatal(got, err)
	}
	alike("a present branch", read)
	alike("an interrupted creation", func(c Client) (any, error) {
		return PlanBranch(c, hostops.PlanBranchRequest{Repo: "o/r", Remote: bare, Branch: "plan/demo", Base: main})
	})
	alike("a refusal", func(c Client) (any, error) {
		return PlanBranch(c, hostops.PlanBranchRequest{Repo: "o/r", Remote: bare, Branch: "plan/demo", Base: "abc"})
	})
	if got, err := Integrate(ssh, integrate); err != nil || got.Code != hostops.IntegrateDone || got.Tip != a {
		t.Fatal(got, err)
	}
	alike("a lost reply", func(c Client) (any, error) { return Integrate(c, integrate) })
	stale := integrate
	stale.Head = b
	alike("a stale candidate", func(c Client) (any, error) { return Integrate(c, stale) })
	remove := func(tip string) func(Client) (any, error) {
		return func(c Client) (any, error) {
			return PlanBranch(c, hostops.PlanBranchRequest{Repo: "o/r", Remote: bare, Branch: "plan/demo", Delete: true, ExpectedTip: tip})
		}
	}
	alike("a branch kept at another tip", remove(b))
	if got, err := remove(a)(ssh); err != nil || got.(hostops.Branched).Code != hostops.BranchDeleted {
		t.Fatal(got, err)
	}
	alike("a deletion whose reply was lost", remove(a))
}

func TestPlanBranchOpsSendTheirFlags(t *testing.T) {
	var command string
	ssh := SSH{Name: "devbox", Address: "devbox", Exec: func(_ io.Reader, out, _ io.Writer, _ string, args ...string) (int, error) {
		command = args[len(args)-1]
		_, err := io.WriteString(out, `{`+envelope+`,"code":"present","tip":"t","reason":"r"}`)
		return 0, err
	}}
	head, tip := strings.Repeat("a", 40), strings.Repeat("b", 40)
	if got, err := PlanBranch(ssh, hostops.PlanBranchRequest{Repo: "o/r", Branch: "plan/x"}); err != nil || got.Code != "present" {
		t.Fatal(got, err)
	}
	if want := ShellJoin([]string{"engine", "host", "plan-branch", "--json", "--repo", "o/r", "--branch", "plan/x"}); command != want {
		t.Errorf("command %q, want %q", command, want)
	}
	_, _ = PlanBranch(ssh, hostops.PlanBranchRequest{Repo: "o/r", Branch: "plan/x", Base: tip, Remote: "ssh://x/o/r"})
	if want := ShellJoin([]string{"--branch", "plan/x", "--base", tip, "--remote", "ssh://x/o/r"}); !strings.HasSuffix(command, want) {
		t.Errorf("command %q, want suffix %q", command, want)
	}
	_, _ = PlanBranch(ssh, hostops.PlanBranchRequest{Repo: "o/r", Branch: "plan/x", Delete: true, ExpectedTip: tip})
	if want := ShellJoin([]string{"--branch", "plan/x", "--delete", "--expected-tip", tip}); !strings.HasSuffix(command, want) {
		t.Errorf("command %q, want suffix %q", command, want)
	}
	_, _ = Integrate(ssh, hostops.IntegrateRequest{Repo: "o/r", Branch: "plan/x", ExpectedTip: tip, Head: head, Form: "sync"})
	if want := ShellJoin([]string{"engine", "host", "integrate", "--json", "--repo", "o/r", "--branch", "plan/x",
		"--expected-tip", tip, "--head", head, "--form", "sync"}); command != want {
		t.Errorf("command %q, want %q", command, want)
	}
	_, _ = Integrate(ssh, hostops.IntegrateRequest{Repo: "o/r", Branch: "plan/x", ExpectedTip: tip, Head: head, Form: hostops.FormEdit,
		Tree: "t1", PriorTree: "t2", DocsOnly: true, VerifyOnly: true})
	if want := ShellJoin([]string{"--form", hostops.FormEdit, "--tree", "t1", "--prior-tree", "t2", "--docs-only", "--verify-only"}); !strings.HasSuffix(command, want) {
		t.Errorf("command %q, want suffix %q", command, want)
	}
}

// A host whose engine predates the ops is told to run engine setup, whether
// it answers with an unknown op or on another protocol.
func TestAnOlderHostIsToldToRunSetup(t *testing.T) {
	older := func(reply string) SSH {
		return SSH{Name: "mac", Address: "mac", Exec: func(_ io.Reader, out, _ io.Writer, _ string, _ ...string) (int, error) {
			_, err := io.WriteString(out, reply)
			return 1, err
		}}
	}
	unknown := older(`{` + envelope + `,"error":"unknown op \"integrate\"; nothing was changed","refused":true,"cause":"transient"}`)
	_, err := Integrate(unknown, hostops.IntegrateRequest{})
	var outdated *OutdatedError
	if !errors.As(err, &outdated) || outdated.Op != "integrate" || !strings.Contains(err.Error(), "run: engine setup --host mac") {
		t.Errorf("an unknown integrate: %v", err)
	}
	noRefresh := older(`{` + envelope + `,"error":"engine host integrate: flag provided but not defined: -refresh-base; nothing was changed","refused":true}`)
	if _, err := Integrate(noRefresh, hostops.IntegrateRequest{Form: hostops.FormRefresh}); !errors.As(err, &outdated) || outdated.Feature != "focused or documentation-only evidence" {
		t.Errorf("an older host's focused refresh: %v", err)
	}
	for _, reason := range []string{"engine host integrate: flag provided but not defined: -docs-only",
		"integrate needs the full expected tip and head commits, and the form task, sync or acceptance-refresh"} {
		noEdit := older(`{` + envelope + `,"error":"` + reason + `; nothing was changed","refused":true}`)
		if _, err := Integrate(noEdit, hostops.IntegrateRequest{Form: hostops.FormEdit, DocsOnly: true}); !errors.As(err, &outdated) {
			t.Errorf("an older host's acceptance edit, %s: %v", reason, err)
		}
	}
	unknown = older(`{` + envelope + `,"error":"unknown op \"plan-branch\"; nothing was changed","refused":true}`)
	if _, err := PlanBranch(unknown, hostops.PlanBranchRequest{}); !errors.As(err, &outdated) || outdated.Op != "plan-branch" {
		t.Errorf("an unknown plan-branch: %v", err)
	}
	for _, reply := range []string{
		`{` + envelope + `,"error":"engine host plan-branch: flag provided but not defined: -delete; nothing was changed","refused":true}`,
		`{` + envelope + `,"error":"unknown op \"plan-branch\"; nothing was changed","refused":true}`,
	} {
		_, err := PlanBranch(older(reply), hostops.PlanBranchRequest{Delete: true, ExpectedTip: strings.Repeat("a", 40)})
		if !errors.As(err, &outdated) || outdated.Feature != "branch deletion" {
			t.Errorf("an older host's deletion: %v", err)
		}
	}
	// Any other refusal stays a refusal.
	refused := older(`{` + envelope + `,"error":"bad; nothing was changed","refused":true}`)
	var refusal *hostops.RefusedError
	if _, err := Integrate(refused, hostops.IntegrateRequest{}); !errors.As(err, &refusal) {
		t.Errorf("a refusal: %v", err)
	}
	protocol := older(fmt.Sprintf(`{"protocol":%d,"engine":"v0","host":"mac","error":"x"}`, hostops.Protocol-1))
	if _, err := PlanBranch(protocol, hostops.PlanBranchRequest{}); err == nil || !strings.Contains(err.Error(), "run: engine setup --host mac") {
		t.Errorf("another protocol: %v", err)
	}
}

type branchClient struct{ Client }

func (branchClient) PlanBranch(hostops.PlanBranchRequest) (hostops.Branched, error) {
	return hostops.Branched{Code: hostops.BranchPresent}, nil
}

func (branchClient) Integrate(hostops.IntegrateRequest) (hostops.Integrated, error) {
	return hostops.Integrated{Code: hostops.IntegrateDone}, nil
}

func TestPlanBranchOpsOnOtherClients(t *testing.T) {
	if got, err := PlanBranch(branchClient{}, hostops.PlanBranchRequest{}); err != nil || got.Code != hostops.BranchPresent {
		t.Error(got, err)
	}
	if got, err := Integrate(branchClient{}, hostops.IntegrateRequest{}); err != nil || got.Code != hostops.IntegrateDone {
		t.Error(got, err)
	}
	if _, err := PlanBranch(nil, hostops.PlanBranchRequest{}); err == nil {
		t.Error("a client without plan branches answered")
	}
	if _, err := Integrate(nil, hostops.IntegrateRequest{}); err == nil {
		t.Error("a client without integration answered")
	}
}

func TestConversionWorkOverSSHAndLocally(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	bare, work := filepath.Join(t.TempDir(), "r.git"), t.TempDir()
	gitOut(t, "", "init", "--bare", "--quiet", bare)
	gitOut(t, work, "init", "--quiet", "--initial-branch=task")
	gitOut(t, work, "remote", "add", "origin", bare)
	gitOut(t, work, "commit", "--quiet", "--allow-empty", "-m", "init")
	prs := "[]"
	run := func(dir string, env []string, name string, args ...string) (string, error) {
		if name == "gh" {
			if strings.Join(args, " ") != "pr list -R o/r --state all --head task --limit 100 --json url,state,headRefOid" {
				return "", errors.New("wrong PR query")
			}
			return prs, nil
		}
		return realGit(dir, env, name, args...)
	}
	windows := "@1 %1 0 other"
	d := hostops.Deps{Home: t.TempDir(), Run: run, Tmux: &session.Tmux{Run: func(string, ...string) (string, error) { return windows, nil }}}
	dir, err := session.RunDir(d.Home, "demo-run")
	if err != nil {
		t.Fatal(err)
	}
	if err := session.WriteRecord(dir, session.Record{RunID: "demo-run", Tmux: "engine:@2", Repo: "o/r", Name: "demo", Control: true, Branch: "task", Worktree: work}); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		for _, client := range []Client{Local{Deps: d}, SSH{Name: "devbox", Address: "devbox", Exec: inProcess(d)}} {
			got, err := CheckWork(client, "demo-run", "task")
			if err != nil || got.Head != gitOut(t, work, "rev-parse", "HEAD") || got.Problem != want {
				t.Fatalf("%T: %+v %v", client, got, err)
			}
		}
	}
	check("unpublished or divergent branch")
	gitOut(t, work, "push", "--quiet", "origin", "task")
	check("")
	windows = "@2 %2 0 renamed"
	check("window still live")
	windows = "@2 %2 1 renamed"
	check("")
	prs = `[{"url":"open","state":"OPEN"}]`
	check("open PR open")
	prs = fmt.Sprintf(`[{"url":"closed","state":"CLOSED"},{"url":"merged","state":"MERGED","headRefOid":%q}]`, gitOut(t, work, "rev-parse", "HEAD"))
	check("merged PR merged at branch head; verify with engine task complete-external")
	prs = "null"
	check("branch PRs unread")
	prs = "[]"
	if err := os.WriteFile(filepath.Join(work, "new"), []byte("change"), 0600); err != nil {
		t.Fatal(err)
	}
	check("dirty worktree")
}
