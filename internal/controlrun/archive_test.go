package controlrun

import (
	"bytes"
	"compress/gzip"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	gaterecord "github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
)

// archiver is a merging host that archives runs: it sends one file and a
// summary, or fails while fail is set, and records each request.
type archiver struct {
	*merger
	fail  *error
	calls *[]hostops.ArchiveRequest
}

func (a archiver) Archive(r hostops.ArchiveRequest) (hostops.Archived, error) {
	*a.calls = append(*a.calls, r)
	if *a.fail != nil {
		return hostops.Archived{}, *a.fail
	}
	start := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
	out := hostops.Archived{RunID: r.RunID, Files: []hostops.ArchivedFile{{Name: "run.json", Size: 2,
		SHA256: "44136fa355b3678a1146ad16f7e8649e94fb4fc21fe77e8310c060f61caaff8a", Gzip: gz("{}")}}}
	if r.Summary {
		out.Summary = &hostops.RunSummary{Gates: gaterecord.Summary{Started: start, Lanes: []gaterecord.SummaryLane{{Lane: "unit", Passed: true, Seconds: 90}}},
			Reviewers: []hostops.Reviewer{{ID: "c1", Name: "Review", Started: start.Add(10 * time.Minute), Returned: start.Add(20 * time.Minute)}}}
	}
	return out, nil
}

// archiveRig is a merged task whose session reported its cleanup, on an
// archiving host, before the pass that releases it.
func archiveRig(t *testing.T) (*Coordinator, string, *error, *[]hostops.ArchiveRequest) {
	c, m, task, worker := merged(t)
	var fail error
	var calls []hostops.ArchiveRequest
	c.Client = func(hosts.Host) remote.Client { return archiver{merger: m, fail: &fail, calls: &calls} }
	reportCleaned(t, c, worker, task.ID, "")
	return c, task.ID, &fail, &calls
}

func TestADoneSessionIsArchivedWithItsSummaryBeforeItsRelease(t *testing.T) {
	t.Parallel()
	c, task, _, calls := archiveRig(t)
	pass(t, c)
	if len(*calls) != 1 || !(*calls)[0].Summary {
		t.Fatalf("archive calls %+v, want one with the summary", *calls)
	}
	stored := storedEvents(t, c, task)
	for _, want := range []string{"archive:a", "run:a"} {
		if !slices.ContainsFunc(stored, func(e string) bool { return strings.HasPrefix(e, want) }) {
			t.Errorf("no stored %s in %v", want, stored)
		}
	}
	tl := timelineOf(t, c, task)
	phases := map[string]string{}
	for _, e := range tl.Events {
		phases[e.Kind] = e.Phase
	}
	if phases[control.EventGate] != control.PhaseGating || phases[control.EventReviewer] != control.PhaseReviewing {
		t.Errorf("phases %v", phases)
	}
}

func TestAFailedArchiveNeverHoldsTheReleaseAndIsRetriedBySweep(t *testing.T) {
	t.Parallel()
	c, task, fail, calls := archiveRig(t)
	*fail = errors.New("ssh: connection reset")
	now := c.Service.Now()
	c.Service.Now = func() time.Time { return now }
	pass(t, c)
	if len(*calls) != 1 || !slices.ContainsFunc(storedEvents(t, c, task), func(e string) bool { return strings.Contains(e, "/failed/1") }) {
		t.Fatalf("calls %+v, stored %v", *calls, storedEvents(t, c, task))
	}
	var item control.Item
	mutate(t, c.Service.Store, func(tx *control.Tx) error { item, _ = tx.Item(task); return nil })
	if item.State != "done" {
		t.Fatalf("task %s after a failed archive", item.State)
	}
	*fail = nil
	now = now.Add(time.Hour)
	pass(t, c)
	if len(*calls) != 2 || !slices.ContainsFunc(storedEvents(t, c, task), func(e string) bool { return strings.HasPrefix(e, "archive:a") && !strings.Contains(e, "/") }) {
		t.Fatalf("calls %+v, stored %v", *calls, storedEvents(t, c, task))
	}
	pass(t, c)
	if len(*calls) != 2 {
		t.Fatalf("archived again: %+v", *calls)
	}
}

func TestSummaryEventsAreGateAndReviewerSpans(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
	got := summaryEvents("a4", hostops.RunSummary{Gates: gaterecord.Summary{Started: start, Lanes: []gaterecord.SummaryLane{{Lane: "lint", Seconds: 1.5}}},
		Reviewers: []hostops.Reviewer{{ID: "c9", Name: "Scoped review", Started: start}}, Problems: []string{"no transcript"}}, start.Add(time.Hour))
	var lines []string
	for _, e := range got {
		lines = append(lines, e.SourceID+" "+e.Kind+" "+e.Detail+" "+e.End.Sub(e.At).String())
	}
	want := []string{"a4/gate/lint gate lint failed in 1.5s 1.5s", "a4/reviewer/c9 reviewer Scoped review, which never returned " + (time.Time{}).Sub(start).String(),
		"a4/summary run-summary 1 gate lanes and 1 reviewers; no transcript " + (time.Time{}).Sub(start.Add(time.Hour)).String()}
	if !slices.Equal(lines, want) {
		t.Fatalf("events\n got %q\nwant %q", lines, want)
	}
}

// gz is content compressed with gzip.
func gz(content string) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte(content))
	_ = zw.Close()
	return buf.Bytes()
}

func TestTheSweepArchivesADeadSessionsRunOnceWithoutASummary(t *testing.T) {
	t.Parallel()
	c, m, task, _ := merged(t)
	var fail error
	var calls []hostops.ArchiveRequest
	c.Client = func(hosts.Host) remote.Client { return archiver{merger: m, fail: &fail, calls: &calls} }
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(task.ID)
		at, _ := tx.Attempt(item.Attempt)
		at.State, at.Reason = "ended", control.EndVanished
		tx.PutAttempt(at)
		return nil
	})
	pass(t, c)
	pass(t, c)
	if len(calls) != 1 || calls[0].Summary {
		t.Fatalf("archive calls %+v, want one without the summary", calls)
	}
	if slices.ContainsFunc(storedEvents(t, c, task.ID), func(e string) bool { return strings.HasPrefix(e, "run:") }) {
		t.Errorf("a dead session posted a summary: %v", storedEvents(t, c, task.ID))
	}
}

func TestARunItsHostNeverHadIsToldOnceAndNotRetried(t *testing.T) {
	t.Parallel()
	c, task, fail, calls := archiveRig(t)
	*fail = &hostops.RefusedError{Reason: hostops.NoRun + "demo-3-a4 on this host", Cause: hostops.CauseTransient}
	now := c.Service.Now()
	c.Service.Now = func() time.Time { return now }
	pass(t, c)
	now = now.Add(2 * time.Hour)
	pass(t, c)
	if len(*calls) != 1 || !slices.ContainsFunc(storedEvents(t, c, task), func(e string) bool { return strings.HasSuffix(e, "/missing") }) {
		t.Fatalf("calls %+v, stored %v", *calls, storedEvents(t, c, task))
	}
}
