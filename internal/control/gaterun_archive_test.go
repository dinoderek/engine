package control

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// An archive upload's gate-runs/<run id>.jsonl files are stored with
// arrival archived and the attempt's task and attempt. A malformed one, one
// named for another run, or one of another repository is logged and
// skipped, and the upload still succeeds; other files are no records.
func TestAnArchiveUploadsGateRunsAreStoredAsArchived(t *testing.T) {
	t.Parallel()
	s := service(t)
	var mu sync.Mutex
	var logged []string
	s.Logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		logged = append(logged, fmt.Sprintf(format, args...))
	}
	repo, plan := archivePlan(t, s)
	at := endedAttempt(t, s, repo.ID, plan.ID, "")
	started := time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC)
	other := gateRecord("other-repo", started)
	other.Run.Repo = "owner/elsewhere"
	files := []ArchiveBlob{
		blobOf(t, "gate-runs/good.jsonl", encoded(t, gateRecord("good", started))),
		blobOf(t, "gate-runs/malformed.jsonl", `{"kind":"run","format":1}`+"\n"),
		blobOf(t, "gate-runs/misnamed.jsonl", encoded(t, gateRecord("someone-else", started))),
		blobOf(t, "gate-runs/other-repo.jsonl", encoded(t, other)),
		blobOf(t, "gate-runs/nested/deep.jsonl", encoded(t, gateRecord("deep", started))),
		blobOf(t, ".test-ai-results/summary.md", "# results\n"),
	}
	if err := s.RecordArchive(at.ID, ArchiveUpload{Files: files}); err != nil {
		t.Fatalf("the upload failed: %v", err)
	}
	events := stored(t, s.Store, at.Item)
	if !slices.ContainsFunc(events, func(e string) bool { return strings.Contains(e, `"kind":"archived"`) }) {
		t.Errorf("the upload is not archived: %v", events)
	}
	got, _, ok := storedGate(t, s, repo.ID, "good")
	if !ok || got.Arrival != ArrivalArchived || got.Task != at.Item || got.Attempt != at.ID {
		t.Errorf("the good record: %+v, %v", got, ok)
	}
	if runs, _ := gateRunCount(t, s); runs != 1 {
		t.Errorf("%d runs stored, want the good one only", runs)
	}
	mu.Lock()
	defer mu.Unlock()
	all := strings.Join(logged, "\n")
	for _, want := range []string{"gate-runs/malformed.jsonl", "gate-runs/misnamed.jsonl", "skipped: the record is of run someone-else",
		"gate-runs/other-repo.jsonl", "of repository owner/elsewhere"} {
		if !strings.Contains(all, want) {
			t.Errorf("the log lacks %q:\n%s", want, all)
		}
	}
	if strings.Contains(all, "deep") || strings.Contains(all, "summary.md") {
		t.Errorf("the log names a file that is no record:\n%s", all)
	}
}

// An upload's gate files are read newest first, until their bytes pass a
// bound; a file past it is skipped.
func TestAnUploadsGateFilesAreReadNewestFirstUpToABound(t *testing.T) {
	t.Parallel()
	files := []ArchiveBlob{{Name: GateRunDir + "20261107T080000Z-a.jsonl"}, {Name: "run.json"}, {Name: GateRunDir + "20261107T090000Z-b.jsonl"},
		{Name: GateRunDir + "x/y.jsonl"}, {Name: GateRunDir + ".jsonl"}, {Name: GateRunDir + "20261107T083000Z-c.jsonl"}}
	var names []string
	for _, f := range gateFiles(files) {
		names = append(names, f.Name)
	}
	if got := strings.Join(names, " "); got != "gate-runs/20261107T090000Z-b.jsonl gate-runs/20261107T083000Z-c.jsonl gate-runs/20261107T080000Z-a.jsonl" {
		t.Errorf("the gate files in order: %s", got)
	}
	good := blobOf(t, GateRunDir+"good.jsonl", encoded(t, gateRecord("good", time.Date(2026, 11, 7, 8, 0, 0, 0, time.UTC))))
	if _, err := archivedRecord(good, Item{Slug: "owner/demo"}, maxArchivedGateBytes); err != nil {
		t.Errorf("a record within the bound: %v", err)
	}
	if _, err := archivedRecord(good, Item{Slug: "owner/demo"}, maxArchivedGateBytes+1); err == nil || !strings.Contains(err.Error(), "past the") {
		t.Errorf("a record past the bound: %v", err)
	}
}
