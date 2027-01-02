package control

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// listReads are requests that together run every read operation that lists
// items or records of items, keyed by a name that starts with the operation.
func listReads(repo, plan string) map[string]Request {
	report := func(view string) Request {
		return Request{Op: "gate-report", ID: repo, Report: &GateReportRequest{View: view}}
	}
	return map[string]Request{
		"list":                 {Op: "list"},
		"list plans":           {Op: "list", State: "plan"},
		"list tasks":           {Op: "list", State: "task"},
		"list a plan's tasks":  {Op: "list", State: "task", ID: plan},
		"attempts":             {Op: "attempts"},
		"sessions on a host":   {Op: OpHostQuietShow, ID: "devbox"},
		"plan-view":            {Op: "plan-view", ID: plan},
		"plan-detail":          {Op: "plan-detail", ID: plan},
		"updates":              {Op: "updates"},
		"inbox":                {Op: "inbox"},
		"inbox of messages":    {Op: "inbox", Recipient: "operator"},
		"merge-queue":          {Op: "merge-queue", ID: repo},
		"session-view":         {Op: "session-view"},
		"host-log":             {Op: "host-log", ID: "devbox"},
		"recovery-status":      {Op: "recovery-status"},
		"overview":             {Op: "overview"},
		"summary":              {Op: "summary"},
		"decisions":            {Op: "decisions"},
		"review-metrics":       {Op: "review-metrics"},
		"review-export":        {Op: "review-export"},
		"timeline-export":      {Op: "timeline-export"},
		"gate-runs":            {Op: "gate-runs", ID: repo},
		"gate-report runs":     report(ReportRuns),
		"gate-report coverage": report(ReportCoverage),
		"gate-adoption":        {Op: "gate-adoption"},
		OpProgress:             {Op: OpProgress},
		OpStatus:               {Op: OpStatus},
		OpFleetQueue:           {Op: OpFleetQueue},
		OpAssists:              {Op: OpAssists},
	}
}

// oneItemReads are the read operations that answer about the one item, run
// or setting they name, a deleted one's too, and host-status, which shows the
// windows a host has open, the list of initiatives, which names a plan only
// while it runs (TestTheListOfInitiativesSaysWhatRunsAndWaits), and that of
// assignments, which outlive the work they are for.
var oneItemReads = []string{"host-status", "unattended-show", "conversion-preview", "get", "reviews", "timeline", "timeline-floor", "archive-list", "archive-get", "balance-show", OpReportSettings, OpChangePreview, OpInitiative, OpBrief, OpLoad, OpOutcomes, OpPage, OpFileGet, OpFileList, OpFileSuperseded, OpMeasureList, OpSearch, OpFindingGet, OpInitiativeSettings, OpInitiatives, OpAssignmentGet, OpAssignmentShow, OpAssignmentList}

// recorded gives task a record of every kind a list may show.
func recorded(t *testing.T, s Service, task Item, a Actor, now time.Time) {
	t.Helper()
	call(t, s, a, Request{Op: "say", ID: task.ID, Body: "Look at " + task.ID, Recipient: "operator"})
	call(t, s, a, Request{Op: "ask", ID: task.ID, Body: "Which way for " + task.ID + "?"})
	storeWrite(t, s, func(tx *Tx) {
		at := tx.item(task.ID).Attempt
		q := tx.AppendUpdate(op, Request{ID: task.ID, Recipient: "operator", RequiresReply: true}, "ask", "Ship "+task.ID+"?", now)
		s.recordDecision(tx, q, DeciderRecommendation, Request{Body: "Yes", DecisionWhy: "It works", Undo: "None"})
		u := tx.AppendUpdate(coordinatorActor, Request{ID: task.ID}, "say", "On devbox: "+task.ID, now)
		u.Host = "devbox"
		tx.PutUpdate(u)
		n := Number(task.ID)
		tx.PutReview(ReviewRound{ID: "v" + task.ID[1:], Repo: task.Repo, Plan: task.Plan, Task: task.ID, Attempt: at, Round: 1, Reason: "initial",
			Head: head, Verdict: VerdictChangesRequested, FindingsState: FindingsParsed, Started: now, Finished: now})
		tx.PutFinding(Finding{ID: findingID("v"+task.ID[1:], 1), Review: "v" + task.ID[1:], Task: task.ID,
			BlockFinding: BlockFinding{Classification: FindingMustFix, File: "a.go", Explanation: "e", Fix: "f"}})
		tx.AppendTimeline(TimelineEvent{Task: task.ID, Source: SourceGitHub, SourceID: "ci/1/1", At: now, Kind: EventCI, Detail: "gates: success"})
		for i, state := range []string{"open", "closed"} {
			inc := Incident{ID: "i" + strings.Repeat("9", i+1) + task.ID[1:], State: state, Opened: now,
				IncidentKey: IncidentKey{Target: task.ID, Cause: "session-stalled", Class: "session", Generation: state}}
			if state == "closed" {
				inc.Closed = now
			}
			tx.PutIncident(inc)
		}
		tx.putAssist(Assist{ID: "h" + task.ID[1:], Intervention: task.ID + "/blocked", Generation: "g" + task.ID[1:], Item: task.ID, Name: "demo-" + task.ID, Closed: now})
		tx.putCauses(task.Plan, []Cause{{Item: task.ID, Reason: StuckBlocked, Key: "k", Text: "No host can run it."}}, now)
		rec := gate.Record{Run: gate.Run{Run: "run-" + task.ID, Branch: "main", Started: now.Add(time.Duration(n) * time.Second), Result: "passed"},
			Coverage: []gate.Coverage{{Lane: "unit", Scope: gate.ScopeTotal, Unit: gate.UnitStatements, Covered: 8, Total: 9}}}
		tx.PutGateRun(StoredGateRun{RepoID: task.Repo, Task: task.ID, Run: rec.Run, Arrival: ArrivalSubmitted, Stored: now}, rec, now.Add(time.Hour))
	})
}

// No list, report or message source names a deleted plan or task, whatever
// records it left, but the list of deleted ones
// (TestTheDeletedListShowsWhatCanBeRestored). A new read operation must be listed here.
func TestNoListShowsADeletedPlanOrTask(t *testing.T) {
	t.Parallel()
	s := service(t)
	now := s.now()
	repo, kept := repoPlan(t, s)
	approve(t, s, kept)
	runPlan(t, s, kept.ID)
	stays := newTask(t, s, repo.ID, kept.ID)
	alone := newTask(t, s, repo.ID, kept.ID)
	gone := approvedPlan(t, s, repo.ID, "Gone")
	runPlan(t, s, gone.ID)
	within := newTask(t, s, repo.ID, gone.ID)
	waiting := approvedPlan(t, s, repo.ID, "Gone too")
	runPlan(t, s, waiting.ID, kept.ID)
	for _, task := range []Item{alone, within} {
		recorded(t, s, task, queued(t, s, task), now)
	}

	s.Now = func() time.Time { return now.Add(time.Hour) }
	hidden := regexp.MustCompile(`\b(` + strings.Join([]string{alone.ID, gone.ID, within.ID, waiting.ID}, "|") + `)\b`)
	read := func() map[string][]string {
		out := map[string][]string{}
		for name, r := range listReads(repo.ID, kept.ID) {
			b, err := json.Marshal(call(t, s, op, r))
			if err != nil {
				t.Fatal(err)
			}
			found := hidden.FindAllString(string(b), -1)
			slices.Sort(found)
			out[name] = slices.Compact(found)
		}
		return out
	}
	before := read()
	for name := range listReads("", "") {
		// These two show no item of this kind of record: a rate, a count.
		if len(before[name]) == 0 && name != "gate-adoption" && name != "review-metrics" {
			t.Errorf("%s shows none of the items before they are deleted, so proves nothing", name)
		}
	}
	call(t, s, op, Request{Op: "delete", IDs: []string{alone.ID, gone.ID, waiting.ID}})
	for name, found := range read() {
		if len(found) > 0 {
			t.Errorf("%s shows deleted %v", name, found)
		}
	}
	if got := call(t, s, op, Request{Op: "review-metrics"}).Metrics; got.Tasks != 0 {
		t.Errorf("review metrics count %d deleted tasks", got.Tasks)
	}
	if got := idsOf(call(t, s, op, Request{Op: "list", State: "task"}).Items); !slices.Equal(got, []string{stays.ID}) {
		t.Errorf("tasks listed: %v", got)
	}

	call(t, s, op, Request{Op: "restore", IDs: []string{alone.ID, gone.ID, waiting.ID}})
	if after := read(); !slices.Equal(after["list"], before["list"]) || !slices.Equal(after["updates"], before["updates"]) {
		t.Errorf("after the restore list shows %v and updates %v, want %v and %v", after["list"], after["updates"], before["list"], before["updates"])
	}
	for _, name := range readOps {
		covered := func(r Request) bool { return r.Op == name }
		if name != OpDeleted && !slices.Contains(oneItemReads, name) && !slices.ContainsFunc(slices.Collect(maps.Values(listReads("", ""))), covered) {
			t.Errorf("the %s read is in neither listReads nor oneItemReads", name)
		}
	}
}
