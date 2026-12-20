package cli

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// The acceptance tests of the task timeline and the run archive, end to
// end on the operations fleet (opsfleet_test.go), with the review rig in
// reviewrun_test.go.

// A task's timeline holds, in order and each with its phase, the events the
// server derives from its own records (its session, state changes, review
// rounds and dispositions, merge request, merge and delivery audit), the
// GitHub times the coordinator fetched once with the host's gh (the PR's
// opening and merge, each push, each CI run), and the run summary its
// release posted (a span per gate lane and per reviewer subagent).
func TestATasksTimelineHoldsItsServerEventsGitHubTimesAndRunSummaryInOrderWithPhases(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac", "box")
	r := reviewAndMerge(f)
	r.release()
	f.passes(3)
	tl := f.timeline(r.task.ID)
	if !sort.SliceIsSorted(tl.Events, func(i, j int) bool { return tl.Events[i].At.Before(tl.Events[j].At) }) {
		t.Errorf("the events are not in time order: %q", kinds(tl))
	}
	inOrder := []string{"attempt dispatch", "update session-start", "github push", "run gate", "review review", "run reviewer",
		"review disposition", "review review", "github pr-opened", "review review", "update merge-request", "update merged",
		"github pr-merged", "review-audit review-audited", "attempt session-end", "archive archived", "run run-summary"}
	if !subsequence(kinds(tl), inOrder) {
		t.Errorf("the timeline does not hold %q in order:\n%q", inOrder, kinds(tl))
	}
	counts := map[string]int{}
	for _, k := range kinds(tl) {
		counts[k]++
	}
	for k, n := range map[string]int{"github push": 4, "github ci": 2, "github github-fetched": 1, "run gate": 2, "run reviewer": 3,
		"review review": 3, "review disposition": 3, "run run-summary": 1} {
		if counts[k] != n {
			t.Errorf("%d %q events; want %d", counts[k], k, n)
		}
	}
	gate, _ := time.Parse(time.RFC3339, strings.Fields(strings.SplitAfter(r.gate, "Run started: ")[1])[0])
	for _, w := range []struct {
		kind, detail string
		at           time.Time
		took         time.Duration
		phase        string
	}{
		{"gate", "unit passed in 120.0s", gate, 2 * time.Minute, "gating"},
		{"reviewer", "Review round 1", r.rounds[0].Started, 4 * time.Minute, "reviewing"},
		{"reviewer", "Review round 3", r.rounds[2].Started, 4 * time.Minute, "reviewing"},
		{"ci", "gates (push) on " + r.optional[:7] + ": failure", r.rounds[1].Finished.Add(6 * time.Minute), 4 * time.Minute, "ci"},
		{"run-summary", "2 gate lanes and 3 reviewers", time.Time{}, 0, "cleanup"},
	} {
		i := slices.IndexFunc(tl.Events, func(e control.TimelineEvent) bool { return e.Kind == w.kind && strings.HasPrefix(e.Detail, w.detail) })
		if i < 0 {
			t.Errorf("no %s event %q in %q", w.kind, w.detail, kinds(tl))
			continue
		}
		e := tl.Events[i]
		if !w.at.IsZero() && (!e.At.Equal(w.at) || e.End.Sub(e.At) != w.took) || e.Phase != w.phase {
			t.Errorf("%s %q: %s to %s in phase %s; want %s for %s in %s", w.kind, w.detail, e.At, e.End, e.Phase, w.at, w.took, w.phase)
		}
	}
	wantPhases(t, r, tl)
	gated := regexp.MustCompile(`unit passed in 120\.0s; gate run summary-` + f.attempts(r.task.ID)[0].ID + `-\S+: (quiet|contended|unjudged)`)
	if out := f.mustOperator("timeline", r.task.ID); !gated.MatchString(out) {
		t.Errorf("engine timeline does not print the gate span's run and verdict:\n%s", out)
	}
}

// wantPhases fails unless each review round is a reviewing phase, the gate
// run a gating one, the failed CI run a ci one, and the time from the merge
// to the session's end cleanup.
func wantPhases(t *testing.T, r *reviewedRun, tl control.Timeline) {
	t.Helper()
	var reviewing []string
	for _, p := range tl.Phases {
		if p.Phase == "reviewing" {
			reviewing = append(reviewing, p.From.Format(time.RFC3339)+" "+p.To.Format(time.RFC3339))
		}
	}
	var rounds []string
	for _, round := range r.rounds {
		rounds = append(rounds, round.Started.Format(time.RFC3339)+" "+round.Finished.Format(time.RFC3339))
	}
	if !slices.Equal(reviewing, rounds) {
		t.Errorf("reviewing phases %q; want the rounds %q", reviewing, rounds)
	}
	var names []string
	for _, p := range tl.Phases {
		if len(names) == 0 || names[len(names)-1] != p.Phase {
			names = append(names, p.Phase)
		}
	}
	want := []string{"working", "gating", "working", "reviewing", "working", "reviewing", "working", "ci", "working", "reviewing", "working", "cleanup"}
	if !slices.Equal(names, want) {
		t.Errorf("phases %q; want %q", names, want)
	}
}

// subsequence reports whether want appears in got in order.
func subsequence(got, want []string) bool {
	i := 0
	for _, g := range got {
		if i < len(want) && g == want[i] {
			i++
		}
	}
	return i == len(want)
}

// A run's raw files reach the server's archive, compressed and unparsed: an
// upload that fails holds up nothing, its session released and its task
// done, and is retried a minute later; the archive then lists every file of
// the run, and each, even one larger than an archive read's chunk, is
// fetched byte for byte.
func TestARunsArchiveIsFetchedByteForByteAndAFailedUploadNeverHoldsRelease(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac", "box")
	r := reviewAndMerge(f)
	large := make([]byte, 3<<19)
	for i := range large {
		large[i] = byte(rand.N(256))
	}
	appendLine(t, r.transcript, fmt.Sprintf(`{"type":"progress","data":%q}`, base64.StdEncoding.EncodeToString(large)))
	var failed atomic.Bool
	f.hostReply = func(_ string, args []string, env Env) int {
		if len(args) > 1 && args[0] == "host" && args[1] == "archive" && failed.CompareAndSwap(false, true) {
			fmt.Fprintln(env.Err, "engine host archive: read run.json: input/output error")
			return 1
		}
		return Run(args, env)
	}
	r.release()
	if at := f.attempts(r.task.ID)[0]; at.State != "ended" || f.get(r.task.ID).State != "done" || !failed.Load() {
		t.Fatalf("with the archive failing: attempt %s, task %s, failed %v; want the release to go ahead", at.State, f.get(r.task.ID).State, failed.Load())
	}
	if got := kinds(f.timeline(r.task.ID)); !slices.Contains(got, "archive archive-failed") || slices.Contains(got, "archive archived") {
		t.Fatalf("after the failed upload the timeline holds %q", got)
	}
	f.clock.add(time.Minute)
	f.pass()
	if got := kinds(f.timeline(r.task.ID)); !slices.Contains(got, "archive archived") {
		t.Fatalf("after the retry the timeline holds %q\n%s", got, f.logs)
	}
	originals := map[string][]byte{".test-ai-results/summary.md": []byte(r.gate), "transcript/session.jsonl": readFile(t, r.transcript)}
	for _, name := range []string{"run.json", "typed.jsonl", "harness-state.json"} {
		originals[name] = readFile(t, filepath.Join(r.s.dir, name))
	}
	var rows []control.ArchiveFile
	f.operatorJSON(&rows, "archive", "list", r.task.ID, "--json")
	var byRun []control.ArchiveFile
	f.operatorJSON(&byRun, "archive", "list", r.s.runID, "--json")
	var names []string
	for _, row := range rows {
		names = append(names, row.File)
		if row.Run != r.s.runID || row.Task != r.task.ID || row.Attempt != f.attempts(r.task.ID)[0].ID || row.Size != int64(len(originals[row.File])) {
			t.Errorf("the index row %+v does not match the run's file", row)
		}
	}
	if want := slices.Sorted(maps.Keys(originals)); !slices.Equal(slices.Sorted(slices.Values(names)), want) || len(byRun) != len(rows) {
		t.Fatalf("archived %q (%d by run); want %q", names, len(byRun), want)
	}
	for name, want := range originals {
		out := filepath.Join(t.TempDir(), "file")
		f.mustOperator("archive", "get", r.s.runID, name, "--out", out)
		if got := readFile(t, out); !bytes.Equal(got, want) {
			t.Errorf("%s came back as %d bytes; want the %d bytes the host had", name, len(got), len(want))
		}
	}
	if row := rows[slices.IndexFunc(rows, func(a control.ArchiveFile) bool { return a.File == "transcript/session.jsonl" })]; row.Stored <= control.ArchiveChunkSize {
		t.Errorf("the transcript is stored in %d bytes; the test needs it larger than a chunk", row.Stored)
	}
}

func appendLine(t *testing.T, path, line string) {
	t.Helper()
	out, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	if _, err = fmt.Fprintln(out, line); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
