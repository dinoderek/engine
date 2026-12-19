package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/session"
)

// The review records' acceptance rig, on the operations fleet in
// opsfleet_test.go: a task's session builds it through three review rounds,
// each submitted as its reviewer does, with `engine review submit`, and
// disposed of and attested as its executor does, with `engine review
// dispose`; its PR fails CI once, is fixed under a scoped round, and merges
// through the coordinator's queue, which audits the delivered head. The
// session leaves a gate summary and a transcript naming its reviewers, and
// is released and archived.

// reviewedRun is a task the fleet built that way, and what its session ran.
type reviewedRun struct {
	f    *opsFleet
	s    *opsSession
	task control.Item
	// base is the default branch's head the task started from; first, fix,
	// optional and ciFix are its commits in order.
	base, first, fix, optional, ciFix string
	// rounds are the rounds as submitted, oldest first.
	rounds []control.ReviewRound
	pr     int
	// writes are the review commands the session ran, without request keys,
	// in order, so a test can run each again.
	writes [][]string
	// gate is the gate summary the session left in its worktree;
	// transcript the executor's transcript; kickoff the session's launch
	// line, which carries its kickoff.
	gate, transcript, kickoff string
}

// changesRequested is round 1's report: a must-fix finding and an optional
// one, which the executor defers.
const changesRequested = "Verdict: CHANGES_REQUESTED\n\nThe flag has no test, and the README does not name it.\n\n" +
	"```engine-findings\n[" +
	`{"classification":"must-fix","file":"flag.go","line":1,"explanation":"The flag has no test.","fix":"Add a test of the flag."},` +
	`{"classification":"optional","file":"README.md","explanation":"The README does not name the flag.","fix":"Name the flag in the README."}` +
	"]\n```\n"

// approvedWithOptional is round 2's report: approved, raising the deferred
// README finding again.
const approvedWithOptional = "Verdict: APPROVED\n\nThe test covers the flag. The README still does not name it.\n\n" +
	"```engine-findings\n[" +
	`{"classification":"optional","file":"README.md","line":1,"explanation":"The README still does not name the flag.","fix":"Name the flag in the README."}` +
	"]\n```\n"

// approvedScoped is round 3's report, of the CI fix alone.
const approvedScoped = "Verdict: APPROVED\n\nThe fix makes the check pass and changes nothing else.\n\n```engine-findings\n[]\n```\n"

// reviewAndMerge runs a new task of the fleet's plan through its three
// rounds to its merge and audit; its session is still running.
func reviewAndMerge(f *opsFleet) *reviewedRun {
	f.t.Helper()
	return reviewTaskAndMerge(f, f.task("Add a flag"))
}

// reviewTaskAndMerge is reviewAndMerge of task, once it is dispatched.
func reviewTaskAndMerge(f *opsFleet, task control.Item) *reviewedRun {
	f.t.Helper()
	f.passes(2)
	r := &reviewedRun{f: f, task: task, s: runningSession(f, task)}
	r.kickoff = r.s.h.tmux.window(r.s.name).command
	r.base = r.s.headOf()
	r.first = r.push("flag.go", "Add a flag")
	r.gate = r.gateRun()
	r.round(1, "initial", r.base, r.first, changesRequested)
	r.dispose(0, `{"findings":[{"finding":"%[1]s.1","disposition":"implemented"},`+
		`{"finding":"%[1]s.2","disposition":"deferred","reason":"The README is written last."}]}`, r.rounds[0].ID)
	r.fix = r.push("flag_test.go", "Test the flag")
	r.round(2, "after-changes", r.base, r.fix, approvedWithOptional)
	r.optional = r.push("README.md", "Name the flag")
	r.dispose(1, r.approvalDisposition(false), r.rounds[1].ID, r.rounds[0].ID, r.optional)
	r.pr = f.github.open(r.s.branch, r.optional, task.Title, "Adds the flag.")
	f.github.check(r.pr, "test", "FAILURE", f.clock.now())
	f.github.ran(r.s.branch, r.optional, "failure", f.clock.now())
	f.clock.add(6 * time.Minute)
	r.ciFix = r.push("flag.go", "Fix the failing check")
	f.github.ran(r.s.branch, r.ciFix, "success", f.clock.now())
	r.round(3, "ci-fix", r.optional, r.ciFix, approvedScoped)
	r.dispose(2, `{"findings":[],"attestation":{"commits":[]}}`)
	r.dispose(1, r.approvalDisposition(true), r.rounds[1].ID, r.rounds[0].ID, r.optional, r.ciFix)
	r.merge()
	return r
}

// push commits a file, pushes it as GitHub lists the push, and returns the
// new head, five minutes later.
func (r *reviewedRun) push(file, message string) string {
	before := r.s.headOf()
	r.f.clock.add(5 * time.Minute)
	head := r.s.commit(file, message)
	r.f.github.pushed(r.s.branch, before, head, r.f.clock.now())
	return head
}

// gateRun leaves a gate summary in the worktree, as ./dev test does, of a
// run starting now, and returns it.
func (r *reviewedRun) gateRun() string {
	dir := filepath.Join(r.s.worktree, ".test-ai-results")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		r.f.t.Fatal(err)
	}
	summary := "# Gate summary\n\nRun started: " + r.f.clock.now().Format(time.RFC3339) + "\n\n- PASS unit (120.0s)\n- PASS lint (30.5s)\n"
	writeFile(r.f.t, filepath.Join(dir, "summary.md"), summary)
	r.f.clock.add(3 * time.Minute)
	return summary
}

// round has a reviewer started now submit round n, four minutes later, and
// the executor's transcript record its subagent.
func (r *reviewedRun) round(n int, reason, base, head, report string) {
	f := r.f
	f.t.Helper()
	started := f.clock.now()
	f.clock.add(4 * time.Minute)
	path := filepath.Join(f.t.TempDir(), fmt.Sprintf("round-%d.md", n))
	writeFile(f.t, path, report)
	args := []string{"review", "submit", r.task.ID, "--attempt", f.get(r.task.ID).Attempt, "--round", fmt.Sprint(n), "--reason", reason,
		"--base", base, "--head", head, "--harness", "claude", "--model", "opus", "--effort", "high",
		"--started", started.Format(time.RFC3339), "--report-file", path}
	var got control.ReviewRound
	decode(f, r.write(args), &got)
	r.rounds = append(r.rounds, got)
	r.transcribe(n, started, f.clock.now())
	f.clock.add(time.Minute)
}

// approvalDisposition is round 2's disposition: its finding implemented,
// first raised in round 1, and the optional fix attested; with scoped, the
// CI fix too, under round 3.
func (r *reviewedRun) approvalDisposition(scoped bool) string {
	commits := `{"sha":"%[3]s","covers":"optional-finding","finding":"%[1]s.1"}`
	if scoped {
		commits += `,{"sha":"%[4]s","covers":"round","round":3}`
	}
	return `{"findings":[{"finding":"%[1]s.1","disposition":"implemented","earlier":"%[2]s.2"}],` +
		`"attestation":{"commits":[` + commits + `]}}`
}

// dispose runs engine review dispose on the i'th round, with the
// disposition format filled with args.
func (r *reviewedRun) dispose(i int, format string, args ...any) {
	path := filepath.Join(r.f.t.TempDir(), "disposition.json")
	writeFile(r.f.t, path, fmt.Sprintf(format, args...))
	r.write([]string{"review", "dispose", r.rounds[i].ID, "--file", path})
}

// write runs a review command as the session, with a request key of its
// own, and remembers it.
func (r *reviewedRun) write(args []string) string {
	r.writes = append(r.writes, args)
	return r.s.must(append(args, "--request-key", fmt.Sprintf("write-%d", len(r.writes)))...)
}

// transcribe adds review round n's subagent to the executor's transcript,
// called from started and returning at returned, and has the harness
// state name it.
func (r *reviewedRun) transcribe(n int, started, returned time.Time) {
	f := r.f
	if r.transcript == "" {
		r.transcript = filepath.Join(r.s.h.home, ".claude", "projects", "app", "session.jsonl")
		if err := os.MkdirAll(filepath.Dir(r.transcript), 0o755); err != nil {
			f.t.Fatal(err)
		}
		if err := session.WriteHarnessState(r.s.dir, session.HarnessState{State: session.StateWorking, Event: "PreToolUse",
			At: started, Transcript: r.transcript}); err != nil {
			f.t.Fatal(err)
		}
	}
	call := fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"role":"assistant","content":[`+
		`{"type":"tool_use","id":"toolu_%d","name":"Agent","input":{"description":"Review round %d","prompt":"You are a reviewer."}}]}}`,
		started.Format(time.RFC3339), n, n)
	result := fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"role":"user","content":[`+
		`{"tool_use_id":"toolu_%d","type":"tool_result","content":"Verdict"}]},"toolUseResult":{"status":"completed","agentId":"r%d"}}`,
		returned.Format(time.RFC3339), n, n)
	out, err := os.OpenFile(r.transcript, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	if _, err = fmt.Fprintf(out, "%s\n%s\n", call, result); err != nil {
		f.t.Fatal(err)
	}
}

// merge greens the PR on the CI fix, requests its merge, lets the queue
// merge it and the coordinator audit it.
func (r *reviewedRun) merge() {
	f := r.f
	f.t.Helper()
	f.github.mu.Lock()
	f.github.prs[r.pr].Head = r.ciFix
	f.github.mu.Unlock()
	f.clock.add(2 * time.Minute)
	f.github.check(r.pr, "test", "SUCCESS", f.clock.now())
	r.s.inReview(r.pr)
	r.s.must("task", "merge-ready", r.task.ID, "--pr", f.github.url(r.pr), "--head", r.ciFix, "--method", "squash", "--verdict", "APPROVED")
	f.passes(2)
	if got := f.github.pr(r.pr).State; got != "MERGED" {
		f.t.Fatalf("PR %d is %s; want MERGED\n%s", r.pr, got, f.logs)
	}
	f.audit()
}

// release has the session report its cleanup, idle with its harness state
// waiting, so the coordinator releases and archives it.
func (r *reviewedRun) release() {
	f := r.f
	f.t.Helper()
	f.clock.add(2 * time.Minute)
	if err := session.WriteHarnessState(r.s.dir, session.HarnessState{State: session.StateWaiting, Event: "Stop",
		At: f.clock.now(), Transcript: r.transcript}); err != nil {
		f.t.Fatal(err)
	}
	idleAfterCleanup(f, r.s)
	f.passes(2)
	if r.s.h.tmux.window(r.s.name) != nil {
		f.t.Fatalf("%s was not released\n%s", r.s.name, f.logs)
	}
}

// approve has a reviewer approve head on base as round n of the session's
// task, with no findings, and the executor dispose of it, attesting no
// later commit.
func approve(s *opsSession, n int, reason, base, head string) control.ReviewRound {
	f := s.f
	f.t.Helper()
	started := f.clock.now()
	f.clock.add(time.Minute)
	var got control.ReviewRound
	decode(f, s.must("review", "submit", s.task, "--round", fmt.Sprint(n), "--reason", reason, "--base", base, "--head", head,
		"--harness", "claude", "--model", "opus", "--effort", "high", "--started", started.Format(time.RFC3339),
		"--report-file", reportFile(f, approvedScoped)), &got)
	s.must("review", "dispose", got.ID, "--file", reportFile(f, `{"findings":[],"attestation":{"commits":[]}}`))
	return got
}

// reportFile is a file holding text.
func reportFile(f *opsFleet, text string) string {
	path := filepath.Join(f.t.TempDir(), "report")
	writeFile(f.t, path, text)
	return path
}

// audit runs the coordinator's review audits until none is due.
func (f *opsFleet) audit() {
	f.t.Helper()
	for range 5 {
		f.coord.ReviewAudits(context.Background())
	}
}

// operatorJSON runs an engine command as the operator and decodes its
// output into v.
func (f *opsFleet) operatorJSON(v any, args ...string) {
	f.t.Helper()
	decode(f, f.mustOperator(args...), v)
}

func decode(f *opsFleet, out string, v any) {
	f.t.Helper()
	if err := json.Unmarshal([]byte(out), v); err != nil {
		f.t.Fatalf("%v in %s", err, out)
	}
}

// records are a task's review records as engine review list --json prints
// them.
func (f *opsFleet) records(task string) reviewRecordsJSON {
	f.t.Helper()
	var got reviewRecordsJSON
	f.operatorJSON(&got, "review", "list", task, "--json")
	return got
}

type reviewRecordsJSON struct {
	Reviews []control.ReviewRound `json:"reviews"`
	Audits  []control.ReviewAudit `json:"audits"`
}

// timeline is a task's timeline as engine timeline --json prints it.
func (f *opsFleet) timeline(task string) control.Timeline {
	f.t.Helper()
	var got control.Timeline
	f.operatorJSON(&got, "timeline", task, "--json")
	return got
}

// kinds are the timeline's events as "source kind", in order.
func kinds(tl control.Timeline) []string {
	out := make([]string, 0, len(tl.Events))
	for _, e := range tl.Events {
		out = append(out, e.Source+" "+e.Kind)
	}
	return out
}

// contains reports whether s holds every word.
func contains(s string, words ...string) bool {
	for _, w := range words {
		if !strings.Contains(s, w) {
			return false
		}
	}
	return true
}
