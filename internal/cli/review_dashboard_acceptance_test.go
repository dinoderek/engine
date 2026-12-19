package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func TestReviewDashboardInBrowser(t *testing.T) {
	t.Parallel()
	path, ok := findBrowser()
	if !ok {
		t.Skip("no Chromium-family browser is installed")
	}
	s := newControlStack(t, "devbox")
	task, legacy := seedDashboardReviews(t, s)
	d := startDashboard(t, s)
	b := launchBrowser(t, path)
	b.viewport(390, 844, true)
	b.navigate(d.base + "/#/plans/" + task.Plan + "?state=all")
	opener := fmt.Sprintf(`a[data-key="open-%s"]`, task.ID)
	b.waitFor("task list", "document.querySelector('"+opener+"') !== null")
	b.tabTo(opener, 60)
	b.press("Enter")
	b.waitFor("opened task panel", "!document.querySelector('#panel').hidden && "+focused("panel-title"))
	b.tabTo("#tab-description", 12)
	b.press("ArrowRight")
	b.waitFor("Communications tab focused", "document.activeElement.id === 'tab-communications'")
	b.press("ArrowRight")
	b.waitFor("Reviews tab focused with rendered report", "document.activeElement.id === 'tab-reviews' && document.querySelector('#view-reviews strong')")
	checkReviewPanel(t, b)

	b.press("End")
	b.waitFor("Timeline tab focused with a phase gap", "document.activeElement.id === 'tab-timeline' && document.querySelector('#view-timeline').innerText.includes('Gap')")
	events := text(b, "#view-timeline")
	first, later := strings.Index(events, "First gate"), strings.Index(events, "Later gate")
	if first < 0 || later <= first || !strings.Contains(events, "Review audited") {
		t.Errorf("timeline lost audit or event ordering: %s", events)
	}
	b.press("Home")
	b.waitFor("Description tab focused", "document.activeElement.id === 'tab-description'")

	visit(b, "#/plans/"+task.Plan+"?panel="+legacy.ID+"&tab=reviews",
		"document.querySelector('#view-reviews').innerText.includes('No reviews recorded.')")
	tap(b, "#tab-timeline")
	b.waitFor("empty timeline", "document.querySelector('#view-timeline').innerText.includes('No timeline events recorded.')")
	tap(b, "#panel-close")
	tap(b, "#tab-metrics")
	checkReviewMetrics(t, s, b, task)
	fitsAPhone(t, b, "review metrics")
}

func seedDashboardReviews(t *testing.T, s *controlStack) (control.Item, control.Item) {
	t.Helper()
	sd := &seeder{t: t, s: s, op: s.operator(), w: &world{attempts: map[string]control.Attempt{}, windows: map[string]string{}}, workers: map[string]control.Client{}}
	repo := sd.repo("Example", "owner/example")
	plan := sd.plan(repo, "Review dashboard", "Agreed requirements")
	sd.call(sd.op, control.Request{Op: "approve", ID: plan.ID, Version: plan.Version})
	sd.state(sd.op, plan.ID, "planned")
	task := sd.task(plan, "Reviewed task", "Description")
	sd.run(task, "devbox", "@1")
	start := s.clock.now()
	legacy := control.Item{ID: "t999", Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "Legacy task", State: "done", Version: 1}
	if err := s.service.Store.Write(context.Background(), func(tx *control.Tx) error {
		tx.PutItem(legacy)
		for i, detail := range []string{"First gate", "Later gate"} {
			at := start.Add(time.Duration(i*2-4) * time.Minute)
			tx.AppendTimeline(control.TimelineEvent{Task: task.ID, Source: "fixture", SourceID: fmt.Sprint(i),
				Kind: "gate", At: at, End: at.Add(time.Minute), Detail: detail})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	worker := sd.workers[task.ID]
	s.clock.add(2 * time.Minute)
	sub := control.ReviewSubmission{Round: 1, Reason: "initial", Harness: "test-harness", Model: "fixture-model", Effort: "medium",
		Started: start, Base: sha('a'), Head: sha('b'), Report: "Verdict: CHANGES_REQUESTED\n\n**Full report** <b>literal HTML</b>\n\n" +
			"```engine-findings\n[{\"classification\":\"must-fix\",\"file\":\"main.go\",\"line\":3,\"explanation\":\"Missing case\",\"fix\":\"Handle the case\"}]\n```\n"}
	first := sd.call(worker, control.Request{Op: "review-submit", ID: task.ID, Review: &sub}).Review
	sd.call(worker, control.Request{Op: "review-dispose", ID: first.ID, Disposition: &control.ReviewDisposition{
		Findings: []control.FindingDisposition{{Finding: first.ID + ".1", Disposition: "implemented"}},
	}})
	s.clock.add(time.Minute)
	sub.Round, sub.Reason, sub.Head, sub.Started = 2, "after-changes", sha('c'), s.clock.now()
	sub.Report = "Verdict: APPROVED\n\nCorrection confirmed.\n\n```engine-findings\n[]\n```\n"
	s.clock.add(time.Minute)
	second := sd.call(worker, control.Request{Op: "review-submit", ID: task.ID, Review: &sub}).Review
	sd.call(worker, control.Request{Op: "review-dispose", ID: second.ID, Disposition: &control.ReviewDisposition{
		Attestation: &control.Attestation{Commits: []control.AttestedCommit{{SHA: sha('d'), Covers: "refresh"}}},
	}})
	seedDashboardAudit(t, sd, task, worker)
	return task, legacy
}

func seedDashboardAudit(t *testing.T, sd *seeder, task control.Item, worker control.Client) {
	t.Helper()
	pr := fmt.Sprintf("https://github.com/owner/example/pull/%d", 1)
	current := sd.call(sd.op, control.Request{Op: "get", ID: task.ID}).Item
	sd.call(worker, control.Request{Op: "state", ID: task.ID, Version: current.Version, State: "in-review", Item: control.Item{PR: pr}})
	req := sd.call(worker, control.Request{Op: "merge-request", ID: task.ID,
		Merge: &control.MergeRequest{PR: pr, Head: sha('e'), Method: "squash", Verdict: "APPROVED"}}).Updates[0]
	sd.s.clock.add(time.Minute)
	if err := sd.s.service.RecordMerged(task.ID, pr, "Merged", req.ID); err != nil {
		t.Fatal(err)
	}
	due := control.ReviewAudit{Task: task.ID, Request: req.ID}
	if err := sd.s.service.RecordReviewAudit(due, control.AuditEvidence{Head: sha('e'), Landed: sha('f'), Commits: []string{sha('d'), sha('e')}}, false); err != nil {
		t.Fatal(err)
	}
}

func checkReviewPanel(t *testing.T, b *browser) {
	t.Helper()
	content := text(b, "#view-reviews")
	for _, want := range []string{"Round 1 · Changes requested", "test-harness · fixture-model · medium · Initial", "Full report", "<b>literal HTML</b>",
		"Round 2 · Approved", "main.go:3", "Missing case", "Handle the case", "Implemented", "Attestation", sha('d') + " · Refresh", "Merged · Uncovered"} {
		if !strings.Contains(content, want) {
			t.Errorf("the review panel lacks %q: %s", want, content)
		}
	}
	b.waitFor("Markdown emphasis and inert HTML", "document.querySelector('#view-reviews .markdown strong').innerText === 'Full report' && !document.querySelector('#view-reviews .markdown b')")
}

func cliReviewMetrics(t *testing.T, s *controlStack, filters ...string) control.ReviewMetrics {
	t.Helper()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(s.token), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	vars := map[string]string{"ENGINE_SERVER_URL": s.url(), "ENGINE_SERVER_TOKEN_FILE": token}
	env := Env{Out: &out, Err: &errOut, Home: t.TempDir(), Getenv: func(k string) string { return vars[k] }}
	if code := Run(append([]string{"review", "metrics", "--json"}, filters...), env); code != 0 {
		t.Fatalf("review metrics exit %d: %s", code, &errOut)
	}
	var got control.ReviewMetrics
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("review metrics: %v in %s", err, &out)
	}
	return got
}

func checkReviewMetrics(t *testing.T, s *controlStack, b *browser, task control.Item) {
	t.Helper()
	b.waitFor("review metrics", "document.querySelector('.metrics-table')")
	m := cliReviewMetrics(t, s)
	want := map[string]int{"Reviewed tasks": 1, "Rounds": 2, "First-round approvals": 0, "Approved within two rounds": 1, "Must-fix findings": 1, "Uncovered": 1}
	fromCLI := map[string]int{"Reviewed tasks": m.Tasks, "Rounds": m.Rounds, "First-round approvals": m.FirstRoundApproved,
		"Approved within two rounds": m.ApprovedWithinTwo, "Must-fix findings": m.MustFix, "Uncovered": m.Audits.Uncovered}
	var rows map[string]string
	b.value("Object.fromEntries([...document.querySelectorAll('.metrics-table tr')].map(r => [r.cells[0].innerText, r.cells[1].innerText]))", &rows)
	for key, n := range want {
		if rows[key] != fmt.Sprint(n) || fromCLI[key] != n {
			t.Errorf("%s: dashboard %q, CLI %d, hand count %d", key, rows[key], fromCLI[key], n)
		}
	}
	today := s.clock.now().Format(time.DateOnly)
	tomorrow := s.clock.now().AddDate(0, 0, 1).Format(time.DateOnly)
	b.value(fmt.Sprintf(`(['repo', 'plan', 'model', 'since', 'until'].forEach((k, i) => {
		document.querySelector('#metrics-' + k).value = [%q, %q, 'other-model', %q, %q][i]
	}), true)`, task.Repo, task.Plan, today, tomorrow), new(bool))
	tap(b, "#metrics-filters button")
	b.waitFor("filtered metrics", "[...document.querySelectorAll('.metrics-table tr')].some(r => r.cells[0].innerText === 'Rounds' && r.cells[1].innerText === '0')")
	if filtered := cliReviewMetrics(t, s, "--repo", task.Repo, "--plan", task.Plan, "--model", "other-model", "--since", today, "--until", tomorrow); filtered.Rounds != 0 {
		t.Fatalf("filtered CLI has %d rounds, want zero", filtered.Rounds)
	}
}
