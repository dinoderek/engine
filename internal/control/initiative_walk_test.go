package control

import (
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// How each operation takes an initiative. A new operation must be listed in
// one of the three: refusedOps refuse one, however they name it; namelessOps
// name no plan or task, and a read among them leaves initiatives out of its
// answer, but for the list of them; initiativeOps, the code's own list, take one.
var (
	refusedOps = []string{OpPlanningOpen, OpPlanningClose, "unattended", "unattended-show", "decide", "overturn", "conversion-preview", "delivery", "gates", "plan-view", "plan-detail",
		"review-submit", "review-dispose", "reviews", "timeline", "timeline-floor", "attempts", "inbox", "ask", "resolve", "do", "task-cancel",
		"repo-short", "create", "priority", "complete-external", KindOverride, "approve", "run", "stop", "state", "cancel", "drop", "reopen", OpPlanFinish, OpChangePreview,
		"claim", "task-stop", OpTaskFinish, "follow-up", "repo-behind", "repo-follow-ups", "task-wait", "task-resume", "task-move", "merge-extend",
		"merge-approve", "merge-request", "merge-queue", "integrate-request", "final-turn", "checkpoint", "final-wait", "final-extend", "final-release", "cleaned", "answered",
		"list", "gate-runs", "gate-report", "review-metrics", "review-export", "timeline-export",
		OpAssignmentGet, OpAssignmentShow, OpAssignmentStop, OpAssignmentRetry, OpAssignmentClaim, OpAssignmentCheckpoint, OpAssignmentWait, OpAssignmentResume, OpAssignmentFinish, OpAssignmentFail}
	namelessOps = []string{"decisions", "decisions-seen", "session-view", "summary", "overview", "balance-show", "balance-change", "host-status", "host-log",
		OpStatus, OpFleetQueue, OpProgress, OpReportSettings, OpReportSettingsChange, OpInitiativeSettings, OpInitiativeSettingsChange, OpInitiatives, "archive-list", "archive-get", "gate-submit", "gate-adoption", "recovery-status",
		OpDeleted, "attempt-reconcile", "host-pause", "host-resume", "host-move", OpHostQuiet, OpHostQuietEnd, OpHostQuietShow, "pane-input", "upgrade", "outage-report",
		"recovery-restart", "recovery-move", "recovery-hold", "recovery-pause", "recovery-unpause",
		OpAssistStart, OpAssistClose, OpAssists}
)

// servedOps are the operations Service.apply answers, read from its source.
func servedOps(t *testing.T) []string {
	t.Helper()
	consts, apply := applySource(t)
	var out []string
	ast.Inspect(apply, func(n ast.Node) bool {
		c, ok := n.(*ast.CaseClause)
		if !ok {
			return true
		}
		for _, e := range c.List {
			name := ""
			switch e := e.(type) {
			case *ast.BasicLit:
				name, _ = strconv.Unquote(e.Value)
			case *ast.Ident:
				name = consts[e.Name]
			}
			if name == "" {
				t.Fatalf("service.go: cannot read an operation of apply: %#v", e)
			}
			out = append(out, name)
		}
		return true
	})
	return out
}

// applySource is the package's string constants and Service.apply.
func applySource(t *testing.T) (map[string]string, *ast.FuncDecl) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	consts := map[string]string{}
	var apply *ast.FuncDecl
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				if d.Name.Name == "apply" && name == "service.go" {
					apply = d
				}
			case *ast.GenDecl:
				stringConsts(d, consts)
			}
		}
	}
	return consts, apply
}

func stringConsts(d *ast.GenDecl, into map[string]string) {
	for _, spec := range d.Specs {
		v, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for i, value := range v.Values {
			if lit, ok := value.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				into[v.Names[i].Name], _ = strconv.Unquote(lit.Value)
			}
		}
	}
}

// newInitiative is a new initiative in repo with the brief "The goal".
func newInitiative(t *testing.T, s Service, repo string) Item {
	t.Helper()
	return *call(t, s, op, Request{Op: "create", Item: Item{Kind: KindInitiative, Repo: repo, Word: "goal", Title: "Reach the goal", Body: "The goal"}}).Item
}

func TestEveryOperationIsClassifiedForAnInitiative(t *testing.T) {
	t.Parallel()
	served := servedOps(t)
	if len(served) < 80 {
		t.Fatalf("read only %d operations from the source: %v", len(served), served)
	}
	lists := map[string][]string{"refusedOps": refusedOps, "namelessOps": namelessOps, "initiativeOps": initiativeOps}
	for _, name := range served {
		var in []string
		for list, ops := range lists {
			if slices.Contains(ops, name) {
				in = append(in, list)
			}
		}
		if len(in) != 1 {
			t.Errorf("%s is in %v: classify how it takes an initiative in exactly one of %v", name, in, slices.Sorted(maps.Keys(lists)))
		}
	}
	for list, ops := range lists {
		for _, name := range ops {
			if !slices.Contains(served, name) {
				t.Errorf("%s lists %s, which is no operation", list, name)
			}
		}
	}
}

func TestOperationsForPlansAndTasksRefuseAnInitiative(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	said := call(t, s, op, Request{Op: "say", ID: in.ID, Body: "Look"}).Updates[0].ID
	refuses := func(a Actor, r Request) {
		t.Helper()
		r.Key = Secret()
		_, err := s.Execute(a, r)
		var p *Problem
		if !errors.As(err, &p) || p.Status != 400 || !strings.Contains(p.Message, in.ID+" is an initiative") {
			t.Errorf("%s by the %s on an initiative: %v, want its refusal", r.Op, a.Role, err)
		}
	}
	for _, name := range refusedOps {
		for _, id := range []string{in.ID, strings.ToUpper(in.ID), "demo-goal-" + in.ID} {
			if id != in.ID && slices.Contains([]string{"timeline-floor", "gate-report", "gate-runs", "repo-short", "repo-follow-ups", "repo-behind", "gates"}, name) {
				continue // they take a repository, by its ID or short name
			}
			refuses(op, Request{Op: name, ID: id, State: map[string]string{OpChangePreview: "delete"}[name]})
		}
		if !slices.Contains([]string{"do", "task-cancel", "repo-short", "cancel", "drop", "reopen"}, name) { // the operator's alone
			refuses(coordinatorActor, Request{Op: name, ID: in.ID})
		}
	}
	for _, r := range []Request{
		{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: in.ID, Title: "Build"}},
		{Op: "create", Item: Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "Build", Depends: []string{in.ID}}},
		{Op: "do", Item: Item{Kind: "task", Repo: repo.ID, Title: "Build", Body: "## Outcome\nWorks\n## Tests\nProve it", After: []string{in.ID}}},
		{Op: "run", ID: plan.ID, Item: Item{After: []string{in.ID}}},
		{Op: "drop", IDs: []string{plan.ID, in.ID}},
		{Op: "review-metrics", Filter: &ReviewFilter{Plan: in.ID}},
		{Op: "resolve", ReplyTo: said, Body: "Yes"},
	} {
		refuses(op, r)
	}
	incident := Request{Op: "incident-open", Incident: &IncidentRequest{IncidentKey: IncidentKey{Target: in.ID, Class: "session", Cause: "session-stalled", Generation: "1"}}}
	refuses(coordinatorActor, incident)
	if got := itemOf(t, s, in.ID); got.Version != in.Version || got.State != InitiativeOpen {
		t.Errorf("a refused operation changed the initiative: %+v", got)
	}
}

// Every list leaves an initiative out, whatever records it has, but the list
// of initiatives and the feed of every update, which holds a repository's too.
func TestNoListOfPlansTasksOrSessionsShowsAnInitiative(t *testing.T) {
	t.Parallel()
	s := service(t)
	now := s.now()
	repo, plan := repoPlan(t, s)
	approve(t, s, plan)
	runPlan(t, s, plan.ID)
	in := newInitiative(t, s, repo.ID)
	call(t, s, op, Request{Op: OpFinding, ID: in.ID, Body: "It is slow"})
	call(t, s, op, Request{Op: "say", ID: in.ID, Body: "Look at " + in.ID, Recipient: "operator"})
	shows := regexp.MustCompile(`\b(` + in.ID + `|a91)\b`)
	for _, state := range []string{"running", "dispatching", "ended"} {
		storeWrite(t, s, func(tx *Tx) {
			it := tx.item(in.ID)
			it.Attempt = "a91"
			tx.PutItem(it)
			at := Attempt{ID: "a91", Item: in.ID, Host: "devbox", Harness: "claude", Window: "w-" + in.ID, State: state, Started: now}
			if state == "ended" {
				at.Ended, at.Reason = now, EndStopped
			}
			tx.PutAttempt(at)
		})
		for name, r := range listReads(repo.ID, plan.ID) {
			b, err := json.Marshal(call(t, s, op, r))
			if err != nil {
				t.Fatal(err)
			}
			if name != "updates" && shows.Match(b) {
				t.Errorf("%s shows the initiative, whose attempt is %s: %s", name, state, b)
			}
		}
		storeWrite(t, s, func(tx *Tx) { storeListsLeaveOut(t, tx, tx.item(in.ID), "a91") })
	}
	call(t, s, op, Request{Op: "delete", ID: in.ID})
	if got := call(t, s, op, Request{Op: OpDeleted}).Items; len(got) != 0 {
		t.Errorf("the list of deleted plans and tasks shows %v", idsOf(got))
	}
	if got := call(t, s, op, Request{Op: "list", State: KindInitiative}).Items; len(got) != 0 {
		t.Errorf("the list of initiatives shows deleted %v", idsOf(got))
	}
}

// storeListsLeaveOut checks that no list the coordinator's passes read holds
// the initiative in or its attempt.
func storeListsLeaveOut(t *testing.T, tx *Tx, in Item, attempt string) {
	t.Helper()
	for name, ats := range map[string][]Attempt{"AttemptsFor": tx.AttemptsFor(""), "SessionAttempts": tx.SessionAttempts(), "UnendedAttempts": tx.UnendedAttempts(),
		"AttemptsOnHost": tx.AttemptsOnHost("devbox"), "ActiveAttempts": tx.ActiveAttempts(), "DispatchingAttempts": tx.DispatchingAttempts(),
		"UncoordinatedLeft": tx.UncoordinatedLeft(), "HostedTaskAttemptsOf": tx.HostedTaskAttemptsOf("devbox", "claude"), "attemptsSince": tx.attemptsSince(time.Time{}.AddDate(2000, 0, 0))} {
		if slices.Contains(attemptIDs(ats), attempt) {
			t.Errorf("%s holds the initiative's attempt", name)
		}
	}
	for name, items := range map[string][]Item{"ItemsByKindUnder": tx.ItemsByKindUnder("", ""), "ItemsByKindUnder its repository": tx.ItemsByKindUnder("", in.Repo),
		"CoordinatedItems": tx.CoordinatedItems(), "unfinishedPlans": tx.unfinishedPlans(), "WaitingPlans": tx.WaitingPlans()} {
		if slices.Contains(itemIDs(items), in.ID) {
			t.Errorf("%s holds the initiative", name)
		}
	}
	if Vanished(tx, in) || Root(tx, in).ID != "" {
		t.Errorf("the initiative has vanished, or has a plan that coordinates it")
	}
}

// A repository whose short name looks like an initiative's ID keeps it where
// an operation takes a repository or a plan.
func TestARepositoryKeepsAShortNameThatLooksLikeAnInitiative(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, _ := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	repo = *call(t, s, op, Request{Op: "repo-short", ID: repo.ID, Version: repo.Version, Item: Item{Short: in.ID}}).Item
	if got := call(t, s, op, Request{Op: "unattended-show", ID: in.ID}); got.Effective == nil {
		t.Errorf("the setting of repository %s: %+v", in.ID, got)
	}
	call(t, s, op, Request{Op: "merge-queue", ID: in.ID})
	if got := idsOf(call(t, s, op, Request{Op: "list", State: KindInitiative, ID: in.ID}).Items); !slices.Equal(got, []string{in.ID}) {
		t.Errorf("the repository's initiatives: %v", got)
	}
}
