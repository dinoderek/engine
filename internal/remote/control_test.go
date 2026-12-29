package remote

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
)

func TestControlDispatchCarriesCredentialsOnlyOnStdin(t *testing.T) {
	r := hostops.ControlRequest{URL: "http://server", Credential: "private-token", Attempt: "a1", TaskPlan: 8, Branch: "engine/p8-t7-2"}
	ssh := SSH{Name: "devbox", Address: "devbox", Exec: func(in io.Reader, out, errOut io.Writer, name string, args ...string) (int, error) {
		command := strings.Join(args, " ")
		if strings.Contains(command, r.Credential) || !strings.Contains(command, "control-spawn") {
			t.Fatal(command)
		}
		b, err := io.ReadAll(in)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), r.Credential) {
			t.Fatal("missing stdin credential")
		}
		if !strings.Contains(string(b), `"task_plan":8`) || !strings.Contains(string(b), `"branch":"engine/p8-t7-2"`) {
			t.Fatal("missing stdin branch selection")
		}
		_, err = io.WriteString(out, `{`+envelope+`,"name":"demo-1","window":"@1","branch":"engine/p8-t7-2"}`)
		return 0, err
	}}
	got, err := ControlSpawn(ssh, r)
	if err != nil || got.Window != "@1" || got.Branch != r.Branch {
		t.Fatal(got, err)
	}
}

func TestControlMergeRunsTheHostsMergeOp(t *testing.T) {
	head := strings.Repeat("a", 40)
	var command string
	ssh := SSH{Name: "devbox", Address: "devbox", Exec: func(_ io.Reader, out, _ io.Writer, _ string, args ...string) (int, error) {
		command = strings.Join(args, " ")
		_, err := io.WriteString(out, `{`+envelope+`,"outcome":"merged","reason":"merged at `+head+`"}`)
		return 0, err
	}}
	got, err := ControlMerge(ssh, hostops.MergeRequest{Repo: "o/r", PR: 42, Head: head, Method: "squash"})
	if err != nil || got.Outcome != hostops.MergeDone {
		t.Fatal(got, err)
	}
	if want := ShellJoin([]string{"engine", "host", "merge", "--json", "--repo", "o/r", "--pr", "42", "--head", head, "--method", "squash"}); !strings.HasSuffix(command, want) {
		t.Errorf("command %q, want suffix %q", command, want)
	}
	local, err := ControlMerge(Local{Deps: hostops.Deps{Run: func(string, []string, string, ...string) (string, error) {
		return `{"state":"MERGED","headRefOid":"` + head + `"}`, nil
	}}}, hostops.MergeRequest{Repo: "o/r", PR: 42, Head: head, Method: "squash"})
	if err != nil || local.Outcome != hostops.MergeDone {
		t.Fatal(local, err)
	}
	if _, err := ControlMerge(nil, hostops.MergeRequest{}); err == nil {
		t.Fatal("a client without merges merged")
	}
}

// An approval reaches the host as a flag, which only an approved merge
// sends; a host that predates it is told to run engine setup.
func TestAnApprovedMergeSendsItsApproval(t *testing.T) {
	head := strings.Repeat("a", 40)
	var command string
	answer, code := `"outcome":"merged","code":"merged","behind":{"base":"b","commits":2,"parent":"p","approval":17}`, 0
	ssh := SSH{Name: "mac", Address: "mac", Exec: func(_ io.Reader, out, _ io.Writer, _ string, args ...string) (int, error) {
		command = strings.Join(args, " ")
		_, err := io.WriteString(out, `{`+envelope+`,`+answer+`}`)
		return code, err
	}}
	r := hostops.MergeRequest{Repo: "o/r", PR: 42, Head: head, Method: "squash", Behind: &hostops.MergeBehind{Approval: 17}}
	got, err := ControlMerge(ssh, r)
	if want := (hostops.LandedBehind{Base: "b", Commits: 2, Parent: "p", Approval: 17}); err != nil || got.Behind == nil || *got.Behind != want {
		t.Fatalf("reply %+v (%+v), %v", got, got.Behind, err)
	}
	if !strings.HasSuffix(command, ShellJoin([]string{"--method", "squash", "--behind-approval", "17"})) {
		t.Errorf("command %q", command)
	}
	answer, code = `"error":"engine host merge: flag provided but not defined: -behind-approval; nothing was changed","refused":true`, 1
	var outdated *OutdatedError
	if _, err = ControlMerge(ssh, r); !errors.As(err, &outdated) || !strings.Contains(err.Error(), "run: engine setup --host mac") {
		t.Errorf("an older host: %v", err)
	}
}

// What an older engine would misread goes under a flag it refuses: a plan's
// permission, and a map that says what a refresh must test.
func TestANewerPermissionIsRefusedByAnOlderHost(t *testing.T) {
	head := strings.Repeat("a", 40)
	var command string
	answer, code := `"outcome":"refused","code":"behind","refresh":{"scope":"focused","base":"b"}`, 0
	ssh := SSH{Name: "mac", Address: "mac", Exec: func(_ io.Reader, out, _ io.Writer, _ string, args ...string) (int, error) {
		command = strings.Join(args, " ")
		_, err := io.WriteString(out, `{`+envelope+`,`+answer+`}`)
		return code, err
	}}
	plan := &hostops.PlanMerge{Branch: "plan/demo", Tip: head, Checks: []string{"test"}}
	rule := &hostops.MergeRule{Version: 3, Paths: map[string][]string{"a": {"x"}}, Checks: []string{"test"}}
	scoped := *rule
	scoped.Full = []string{"x"}
	empty := hostops.MergeRule{Version: 3, Unlisted: hostops.UnlistedOrdinary, Checks: []string{"test"}}
	requests := map[string]struct {
		r    hostops.MergeRequest
		flag string
	}{
		"an old map":       {hostops.MergeRequest{Behind: &hostops.MergeBehind{Rule: rule}}, "--behind-approval"},
		"a new map":        {hostops.MergeRequest{Behind: &hostops.MergeBehind{Rule: &scoped}}, "--behind-permit"},
		"no exceptions":    {hostops.MergeRequest{Behind: &hostops.MergeBehind{Rule: &empty}}, "--behind-permit"},
		"a plan, approved": {hostops.MergeRequest{Plan: plan, Behind: &hostops.MergeBehind{Approval: 17}}, "--behind-permit"},
		"a plan, read back": {hostops.MergeRequest{Plan: plan,
			Behind: &hostops.MergeBehind{Readback: &hostops.LandedBehind{Approval: 17}}}, "--behind-permit"},
	}
	for name, c := range requests {
		c.r.Repo, c.r.PR, c.r.Head, c.r.Method = "o/r", 42, head, "squash"
		got, err := ControlMerge(ssh, c.r)
		if err != nil || got.Refresh == nil || got.Refresh.Scope != hostops.RefreshFocused || !strings.Contains(command, c.flag) {
			t.Errorf("%s: %+v, %v from %q", name, got, err, command)
		}
	}
	for _, reason := range []string{"flag provided but not defined: -behind-permit", `invalid value for flag -behind-permit: unknown field \"unlisted\"`} {
		answer, code = `"error":"engine host merge: `+reason+`; nothing was changed","refused":true`, 1
		for name, c := range requests {
			c.r.Repo, c.r.PR, c.r.Head, c.r.Method = "o/r", 42, head, "squash"
			var outdated *OutdatedError
			if got, err := ControlMerge(ssh, c.r); !errors.As(err, &outdated) || got.Outcome != "" {
				t.Errorf("%s on an older host: %+v, %v", name, got, err)
			}
		}
	}
}

func TestReadyRunsTheHostsReadyOp(t *testing.T) {
	var command string
	ssh := SSH{Name: "devbox", Address: "devbox", Exec: func(_ io.Reader, out, _ io.Writer, _ string, args ...string) (int, error) {
		command = strings.Join(args, " ")
		_, err := io.WriteString(out, `{`+envelope+`,"probed_on":"devbox","repo":"o/r","head":"abc","checks":[{"name":"gh auth status","ok":false,"output":"X Failed"}]}`)
		return 0, err
	}}
	got, err := Ready(ssh, hostops.ReadyRequest{Repo: "o/r", Remote: "ssh://x/o/r", Fresh: true})
	if err != nil || got.OK() || got.Checks[0].Output != "X Failed" {
		t.Fatal(got, err)
	}
	if want := ShellJoin([]string{"engine", "host", "ready", "--json", "--repo", "o/r", "--remote", "ssh://x/o/r", "--fresh"}); !strings.HasSuffix(command, want) {
		t.Errorf("command %q, want suffix %q", command, want)
	}
	var out strings.Builder
	if ok, err := RunReady(ssh, "o/r", &out); ok || err != nil || !strings.Contains(out.String(), "FAIL o/r: gh auth status at abc") {
		t.Errorf("run ready %v, %v:\n%s", ok, err, out.String())
	}
	if !strings.HasSuffix(command, ShellJoin([]string{"--repo", "o/r", "--fresh"})) {
		t.Errorf("setup's probe is not fresh: %q", command)
	}
	if _, err := Ready(nil, hostops.ReadyRequest{}); err == nil {
		t.Fatal("a client without the probe answered")
	}
	if _, err := RunReady(nil, "o/r", &out); err == nil {
		t.Fatal("RunReady without the probe answered")
	}
}

func TestTypedLogsTheTextsHashOnTheHost(t *testing.T) {
	hash := session.TextHash("continue")
	var command string
	ssh := SSH{Name: "devbox", Address: "devbox", Exec: func(_ io.Reader, out, _ io.Writer, _ string, args ...string) (int, error) {
		command = strings.Join(args, " ")
		_, err := io.WriteString(out, `{`+envelope+`,"sha256":"`+hash+`"}`)
		return 0, err
	}}
	if err := Typed(ssh, "r-7-1", "continue"); err != nil {
		t.Fatal(err)
	}
	if want := ShellJoin([]string{"engine", "host", "typed", "--json", "--run-id", "r-7-1", "--sha256", hash}); !strings.HasSuffix(command, want) {
		t.Errorf("command %q, want suffix %q", command, want)
	}
	home := t.TempDir()
	dir, _ := session.RunDir(home, "r-7-1")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Typed(Local{Deps: hostops.Deps{Home: home}}, "r-7-1", "continue"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, session.TypedLog)); !strings.Contains(string(data), hash) {
		t.Errorf("local typed-text log %q", data)
	}
	if err := Typed(nil, "r-7-1", "continue"); err == nil {
		t.Fatal("a client without the typed op logged")
	}
}

func TestTypedOnAHostThatPredatesTheOpGoesAhead(t *testing.T) {
	reply := func(failure string) SSH {
		return SSH{Name: "devbox", Address: "devbox", Exec: func(_ io.Reader, out, _ io.Writer, _ string, _ ...string) (int, error) {
			_, err := io.WriteString(out, `{`+envelope+`,`+failure+`}`)
			return 1, err
		}}
	}
	if err := Typed(reply(`"error":"unknown op \"typed\"; nothing was changed","refused":true`), "r-7-1", "continue"); err != nil {
		t.Errorf("an engine with no typed op, and so no prompt hook: %v", err)
	}
	if err := Typed(reply(`"error":"no run directory /x; nothing was changed","refused":true`), "r-7-1", "continue"); err == nil {
		t.Error("a host that refused to log the text let it be typed")
	}
}

func TestRunReadyStreamsOnlyValidatedProgress(t *testing.T) {
	t.Parallel()
	var report strings.Builder
	begin := "begin \"git fetch\" host=\"box\" repo=\"o/r\"\n"
	end := "end \"git fetch\" host=\"box\" repo=\"o/r\" elapsed=1s outcome=ok\n"
	client := SSH{Name: "box", Address: "box", Exec: func(_ io.Reader, out, stderr io.Writer, _ string, _ ...string) (int, error) {
		_, _ = io.WriteString(stderr, "private shell configuration\n"+begin[:12])
		_, _ = io.WriteString(stderr, begin[12:])
		if report.String() != begin {
			t.Fatalf("start was not streamed: %q", report.String())
		}
		_, _ = io.WriteString(stderr, strings.Repeat("x", 1024)+"\n"+
			"begin \"private-operation\" host=\"box\" repo=\"o/r\"\n"+
			"begin \"git fetch\" host=\"box\" repo=\"private/repo\"\n"+
			"end \"git fetch\" host=\"box\" repo=\"o/r\" elapsed=1s outcome=private\n"+end)
		_, err := io.WriteString(out, `{`+envelope+`,"probed_on":"box","repo":"o/r","head":"abc","checks":[{"name":"gh auth status","ok":true}]}`)
		return 0, err
	}}
	if ok, err := RunReady(client, "o/r", &report); !ok || err != nil ||
		!strings.HasPrefix(report.String(), begin+end+"ok") || strings.Contains(report.String(), "private") {
		t.Fatalf("ok %v, err %v, report %q", ok, err, report.String())
	}
}

func TestFinalCIUsesOnlyTheReadOperation(t *testing.T) {
	t.Parallel()
	ssh := SSH{Name: "devbox", Address: "devbox", Exec: func(_ io.Reader, out, _ io.Writer, _ string, args ...string) (int, error) {
		command := strings.Join(args, " ")
		for _, arg := range []string{"final-ci", "--head", "--plan-tip", "--plan-branch", "--check", "gates"} {
			if !strings.Contains(command, arg) || strings.Contains(command, "merge") {
				t.Fatal(command)
			}
		}
		_, err := io.WriteString(out, `{`+envelope+`,"pending":true}`)
		return 0, err
	}}
	head := strings.Repeat("a", 40)
	got, err := FinalCI(ssh, hostops.MergeRequest{Repo: "org/repo", PR: 42, Head: head, Plan: &hostops.PlanMerge{Branch: "candidate", Tip: head, Checks: []string{"gates"}}})
	if !got || err != nil {
		t.Fatal(got, err)
	}
}
