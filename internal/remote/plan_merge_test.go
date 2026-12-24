package remote

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/hostops"
)

// A plan's final-PR binding reaches a host over SSH as it does in process.
func TestPlanMergeRepliesAlikeOverSSHAndLocally(t *testing.T) {
	head, commit := strings.Repeat("a", 40), strings.Repeat("c", 40)
	var calls []string
	gh := func(_ string, _ []string, name string, args ...string) (string, error) {
		line := name + " " + strings.Join(args, " ")
		calls = append(calls, line)
		switch {
		case strings.Contains(line, "state,headRefOid,mergeCommit"):
			return `{"state":"MERGED","headRefOid":"` + head + `","mergeCommit":{"oid":"` + commit + `"}}`, nil
		case strings.Contains(line, "pr view"):
			return `{"state":"OPEN","headRefOid":"` + head + `","baseRefName":"main","mergeable":"MERGEABLE","headRefName":"plan/demo",` +
				`"headRepository":{"name":"r"},"headRepositoryOwner":{"login":"o"},"statusCheckRollup":[` +
				`{"__typename":"CheckRun","name":"gates","status":"COMPLETED","conclusion":"SUCCESS"},` +
				`{"__typename":"StatusContext","context":"local/gate","state":"SUCCESS"}]}`, nil
		case strings.Contains(line, "repo view"):
			return "main\n", nil
		case strings.Contains(line, "compare"):
			if strings.Contains(line, "behind: .behind_by") {
				return `{"base":"` + commit + `","behind":0}`, nil
			}
			return "0\n", nil
		}
		return "", nil
	}
	d := hostops.Deps{Run: gh, Home: t.TempDir()}
	r := hostops.MergeRequest{Repo: "o/r", PR: 7, Head: head, Method: "merge",
		Plan: &hostops.PlanMerge{Branch: "plan/demo", Tip: head, Checks: []string{"gates", "local/gate"}}}
	local, err := ControlMerge(Local{Deps: d}, r)
	if err != nil || local.Code != hostops.CodeMerged || local.Head != head || local.Commit != commit {
		t.Fatalf("local: %+v, %v", local, err)
	}
	localCalls := calls
	calls = nil
	remote, err := ControlMerge(SSH{Name: "devbox", Address: "devbox", Exec: inProcess(d)}, r)
	if err != nil || remote != local || strings.Join(calls, "\n") != strings.Join(localCalls, "\n") {
		t.Fatalf("ssh %+v, %v; local %+v\nssh calls %v\nlocal calls %v", remote, err, local, calls, localCalls)
	}
	// An empty binding is refused on both paths, never merged as a task's PR.
	r.Plan = &hostops.PlanMerge{}
	var refused *hostops.RefusedError
	for name, client := range map[string]Client{"local": Local{Deps: d}, "ssh": SSH{Name: "devbox", Address: "devbox", Exec: inProcess(d)}} {
		if m, err := ControlMerge(client, r); !errors.As(err, &refused) {
			t.Errorf("%s: an empty plan binding gave %+v, %v", name, m, err)
		}
	}
}

// A host whose engine predates a plan's merge binding or task base is told
// to run engine setup; the same refusal of a task's request stays one.
func TestAnOlderHostRefusingPlanFieldsIsToldToRunSetup(t *testing.T) {
	older := func(reason string) SSH {
		return SSH{Name: "mac", Address: "mac", Exec: func(_ io.Reader, out, _ io.Writer, _ string, _ ...string) (int, error) {
			_, err := io.WriteString(out, `{`+envelope+`,"error":"`+reason+`; nothing was changed","refused":true}`)
			return 1, err
		}}
	}
	head := strings.Repeat("a", 40)
	flagged := older("engine host merge: flag provided but not defined: -plan-branch")
	var outdated *OutdatedError
	_, err := ControlMerge(flagged, hostops.MergeRequest{Repo: "o/r", PR: 7, Head: head, Method: "merge",
		Plan: &hostops.PlanMerge{Branch: "plan/demo", Tip: head, Checks: []string{"gates"}}})
	if !errors.As(err, &outdated) || outdated.Op != "merge" || !strings.Contains(err.Error(), "predates the merge op's plan binding; run: engine setup --host mac") {
		t.Errorf("an older host's plan merge: %v", err)
	}
	// A host that would not check that the head holds the base refuses it.
	var command string
	unheld := SSH{Name: "mac", Address: "mac", Exec: func(_ io.Reader, out, _ io.Writer, _ string, args ...string) (int, error) {
		command = strings.Join(args, " ")
		_, err := io.WriteString(out, `{`+envelope+`,"error":"engine host merge: flag provided but not defined: -plan-held-base; nothing was changed","refused":true}`)
		return 1, err
	}}
	_, err = ControlMerge(unheld, hostops.MergeRequest{Repo: "o/r", PR: 7, Head: head, Method: "squash",
		Plan: &hostops.PlanMerge{Branch: "plan/demo", Tip: head, Checks: []string{"gates"}, Base: strings.Repeat("b", 40), Tree: head}})
	if !errors.As(err, &outdated) || !strings.Contains(command, "--plan-held-base") || strings.Contains(command, "--plan-base") {
		t.Errorf("a host that does not check the held base: %v from %q", err, command)
	}
	var refused *hostops.RefusedError
	if _, err := ControlMerge(flagged, hostops.MergeRequest{Repo: "o/r", PR: 7, Head: head, Method: "merge"}); !errors.As(err, &refused) || errors.As(err, &outdated) {
		t.Errorf("a task merge's refusal: %v", err)
	}
	unknown := older(`control dispatch JSON: json: unknown field \"base_branch\"`)
	base := hostops.ControlRequest{TaskPlan: 3, BaseBranch: "plan/demo", BaseTip: head}
	if _, err := ControlSpawn(unknown, base); !errors.As(err, &outdated) || outdated.Feature != "plan task base" {
		t.Errorf("an older host's plan spawn: %v", err)
	}
	if _, err := ControlSpawn(older("bad"), base); !errors.As(err, &refused) || errors.As(err, &outdated) {
		t.Errorf("another refusal of a plan spawn: %v", err)
	}
	continues := older(`control dispatch JSON: json: unknown field \"contains\"`)
	if _, err := ControlSpawn(continues, hostops.ControlRequest{TaskPlan: 3, Contains: head}); !errors.As(err, &outdated) || outdated.Feature != "branch continuity" {
		t.Errorf("an older host's continuity check: %v", err)
	}
}
