package cli

import (
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// The acceptance tests of durable, idempotent review records, timelines and
// archives, end to end on the operations fleet (opsfleet_test.go), with the
// review rig in reviewrun_test.go.

// durable is what a task's records read as: its review records, timeline
// and archive.
type durable struct {
	Records  reviewRecordsJSON
	Timeline control.Timeline
	Archive  []control.ArchiveFile
}

func (f *opsFleet) durable(task string) durable {
	f.t.Helper()
	d := durable{Records: f.records(task), Timeline: f.timeline(task)}
	f.operatorJSON(&d.Archive, "archive", "list", task, "--json")
	return d
}

func (f *opsFleet) metrics() control.ReviewMetrics {
	f.t.Helper()
	var m control.ReviewMetrics
	f.operatorJSON(&m, "review", "metrics", "--json")
	return m
}

// Resubmitting every record changes nothing: each review submit and
// disposition the session ran, run again under a new request key, returns
// what is stored, an earlier disposition superseded by its appended
// attestation is refused, and an archive upload retried after a partial one
// keeps the rows and summary it stored. A task's records, timeline and
// archive then read the same after another task's session moves host and
// the plan completes, and after the server restarts on the store it
// closed; the moved task keeps the round its first host's session
// submitted, both sessions and both runs' archives.
func TestRecordsChangeNothingOnResubmissionAndSurviveAMoveAPlansCompletionAndARestart(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac", "box")
	flag := f.task("Add a flag")
	docs := f.task("Document the flag", flag.ID)
	r := reviewTaskAndMerge(f, flag)
	before, metrics := f.durable(r.task.ID), f.metrics()
	// Round 2's first disposition is superseded by its last, which appended
	// the CI fix's attestation.
	first := slices.IndexFunc(r.writes, func(args []string) bool { return args[1] == "dispose" && args[2] == r.rounds[1].ID })
	for i, args := range r.writes {
		code, out, errOut := r.s.engine(append(args, "--request-key", fmt.Sprintf("again-%d", i))...)
		if superseded := i == first; (code != 0) != superseded || superseded && !strings.Contains(errOut, "already has a different disposition") {
			t.Errorf("engine %s again: exit %d: %s%s", strings.Join(args, " "), code, out, errOut)
		}
	}
	if after := f.durable(r.task.ID); !reflect.DeepEqual(after, before) || !reflect.DeepEqual(f.metrics(), metrics) {
		t.Fatalf("resubmitting changed the records:\n%+v\nwant\n%+v", after, before)
	}
	partial := partialThenWhole(f, r)
	settled := f.durable(r.task.ID)
	for _, row := range partial {
		if i := slices.IndexFunc(settled.Archive, func(a control.ArchiveFile) bool { return a.File == row.File }); i < 0 || settled.Archive[i] != row {
			t.Errorf("the retried upload changed %s's row %+v", row.File, row)
		}
	}
	moved := moveAndFinish(f, docs)
	if plan := f.get(f.plan.ID); plan.State != "done" {
		t.Fatalf("the plan is %s with every task done; want it done\n%s", plan.State, f.logs)
	}
	movedRecords := f.durable(moved.ID)
	if got := f.durable(r.task.ID); !reflect.DeepEqual(got, settled) {
		t.Errorf("after a move and the plan's completion the records read:\n%+v\nwant\n%+v", got, settled)
	}
	f.stop()
	f.start()
	for task, want := range map[string]durable{r.task.ID: settled, moved.ID: movedRecords} {
		if got := f.durable(task); !reflect.DeepEqual(got, want) {
			t.Errorf("after a restart %s's records read:\n%+v\nwant\n%+v", task, got, want)
		}
	}
}

// partialThenWhole releases the session while its transcript is away, so
// its run's upload is partial, then puts the transcript back for the
// retry a minute later; it returns the rows the partial upload stored.
func partialThenWhole(f *opsFleet, r *reviewedRun) []control.ArchiveFile {
	f.t.Helper()
	away := r.transcript + ".away"
	if err := os.Rename(r.transcript, away); err != nil {
		f.t.Fatal(err)
	}
	r.release()
	var partial []control.ArchiveFile
	f.operatorJSON(&partial, "archive", "list", r.task.ID, "--json")
	if got := kinds(f.timeline(r.task.ID)); !slices.Contains(got, "archive archive-partial") || len(partial) == 0 {
		f.t.Fatalf("with the transcript away: %q, %d files stored", got, len(partial))
	}
	if err := os.Rename(away, r.transcript); err != nil {
		f.t.Fatal(err)
	}
	f.clock.add(time.Minute)
	f.pass()
	tl := kinds(f.timeline(r.task.ID))
	counts := map[string]int{}
	for _, k := range tl {
		counts[k]++
	}
	if counts["archive archived"] != 1 || counts["run run-summary"] != 1 || counts["run gate"] != 2 {
		f.t.Fatalf("after the retry the timeline holds %q", tl)
	}
	return partial
}

// moveAndFinish has the task's session, once dispatched, submit a round on
// its host, the operator move it to the other host, and its new session submit
// the approving round there and merge; it returns the task.
func moveAndFinish(f *opsFleet, task control.Item) control.Item {
	t := f.t
	t.Helper()
	f.passes(2)
	first := runningSession(f, task)
	base := first.headOf()
	head := first.commit("docs.txt", "Document the flag")
	first.must("review", "submit", task.ID, "--round", "1", "--reason", "initial", "--base", base, "--head", head, "--harness", "claude",
		"--model", "opus", "--started", f.clock.now().Format(time.RFC3339), "--report-file", reportFile(f, changesRequested))
	dest := "mac"
	if first.h.name == dest {
		dest = "box"
	}
	f.mustOperator("task", "move", task.ID, "--host", dest)
	f.passes(2)
	second := f.session(task)
	if second.h.name != dest || second.headOf() != head {
		t.Fatalf("the moved session runs on %s at %s; want %s at %s", second.h.name, second.headOf(), dest, head)
	}
	fix := second.commit("docs_test.txt", "Test the docs")
	approve(second, 2, "after-changes", base, fix)
	n := second.review(fix, "Document the flag", "Documents the flag.")
	f.passes(2)
	f.audit()
	idleAfterCleanup(f, second)
	f.passes(2)
	got := f.durable(task.ID)
	attempts := f.attempts(task.ID)
	if f.github.pr(n).State != "MERGED" || len(attempts) != 2 || len(got.Records.Reviews) != 2 || len(got.Records.Audits) != 1 {
		t.Fatalf("the moved task: PR %s, %d attempts, %d rounds, %d audits", f.github.pr(n).State, len(attempts), len(got.Records.Reviews), len(got.Records.Audits))
	}
	if a, b := got.Records.Reviews[0].Attempt, got.Records.Reviews[1].Attempt; a != attempts[0].ID || b != attempts[1].ID {
		t.Errorf("the rounds were submitted by %s and %s; want the first host's %s and the second's %s", a, b, attempts[0].ID, attempts[1].ID)
	}
	runs := map[string]bool{}
	for _, row := range got.Archive {
		runs[row.Run] = true
	}
	if !slices.Contains(kinds(got.Timeline), "attempt move") || len(runs) != 2 {
		t.Errorf("the moved task's timeline %q, archived runs %v; want its move and both runs", kinds(got.Timeline), runs)
	}
	return task
}
