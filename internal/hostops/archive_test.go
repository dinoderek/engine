package hostops

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/harnesstest"
	"github.com/dinoderek/engine/internal/session"
)

const gateSummary = "# Quality gate results\n\nRun started: 2026-12-19T12:00:00Z\n\n" +
	"- PASS format (0.4s) — .test-ai-results/format.txt\n- FAIL unit (61.5s) — .test-ai-results/unit.txt\n\nOverall: FAIL\n"

// archiveRig is a run on a host, with its worktree, transcript and a
// reviewer subagent's transcript.
type archiveRig struct {
	d          Deps
	dir, trans string
}

func newArchiveRig(t *testing.T, key string) archiveRig {
	h := newHome(t, "mac")
	wt := filepath.Join(h.dir, "wt")
	dir := writeRun(t, h, session.Record{RunID: "r-7-a", Name: "r-7", Harness: "fake", Worktree: wt, APIKeyName: key, Spawned: fixedNow()})
	trans := filepath.Join(h.dir, "t", "s.jsonl")
	sub := filepath.Join(h.dir, "t", "s", "subagents", "agent-1.jsonl")
	write(t, trans, "main\n", 0o644)
	write(t, sub, "sub\n", 0o644)
	write(t, filepath.Join(dir, session.PaneLog), "screen\n", 0o644)
	write(t, filepath.Join(dir, session.StateFile), `{"state":"waiting","transcript":"`+trans+`"}`, 0o644)
	write(t, filepath.Join(dir, "server-token"), "secret\n", 0o600)
	write(t, filepath.Join(dir, session.PaneKeyFile), "key\n", 0o600)
	write(t, filepath.Join(wt, GateResults, "summary.md"), gateSummary, 0o644)
	write(t, filepath.Join(wt, GateResults, "unit.txt"), "# lane: unit\n", 0o644)
	start := time.Date(2026, 12, 19, 12, 5, 0, 0, time.UTC)
	fake := &harnesstest.Fake{Called: "fake", Agents: []harness.Subagent{
		{ID: "c1", Name: "Review the diff", Started: start, Returned: start.Add(9 * time.Minute), Transcript: sub},
		{ID: "c2", Name: "Explore", Started: start, Returned: start.Add(time.Minute), Transcript: filepath.Join(h.dir, "nope")},
	}}
	return archiveRig{d: Deps{Home: h.dir, Harnesses: harness.NewAdapters(fake)}, dir: dir, trans: trans}
}

func names(a Archived) []string {
	var out []string
	for _, f := range a.Files {
		out = append(out, f.Name)
	}
	return out
}

func TestArchiveSendsTheRunsFilesCompressedAndNeverItsCredentials(t *testing.T) {
	r := newArchiveRig(t, "")
	got, err := Archive(r.d, ArchiveRequest{RunID: "r-7-a"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"run.json", "pane.log", "harness-state.json", "transcript/s.jsonl", "transcript/subagents/agent-1.jsonl",
		".test-ai-results/summary.md", ".test-ai-results/unit.txt"}
	if !slices.Equal(names(got), want) || len(got.Unread) > 0 || len(got.Skipped) > 0 || got.Summary != nil {
		t.Fatalf("archived %v (unread %v, skipped %v, summary %v), want %v", names(got), got.Unread, got.Skipped, got.Summary, want)
	}
	f := got.Files[1]
	zr, err := gzip.NewReader(bytes.NewReader(f.Gzip))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(zr)
	sum := sha256.Sum256(data)
	if string(data) != "screen\n" || f.Size != 7 || f.SHA256 != hex.EncodeToString(sum[:]) {
		t.Errorf("pane.log arrived as %q, size %d, hash %s", data, f.Size, f.SHA256)
	}
}

func TestArchiveOfAKeyedRunSkipsItsPaneLogAndTranscripts(t *testing.T) {
	r := newArchiveRig(t, "team")
	got, err := Archive(r.d, ArchiveRequest{RunID: "r-7-a", Summary: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names(got) {
		if n == session.PaneLog || strings.HasPrefix(n, "transcript/") {
			t.Errorf("a keyed run archived %s", n)
		}
	}
	if len(got.Skipped) != 2 || got.Summary == nil || len(got.Summary.Reviewers) != 1 {
		t.Errorf("skipped %v, summary %+v", got.Skipped, got.Summary)
	}
}

func TestArchiveSummaryReadsGateLanesAndReviewers(t *testing.T) {
	r := newArchiveRig(t, "")
	got, err := Archive(r.d, ArchiveRequest{RunID: "r-7-a", Summary: true})
	if err != nil {
		t.Fatal(err)
	}
	s := got.Summary
	if s == nil || len(s.Problems) > 0 {
		t.Fatalf("summary %+v", s)
	}
	if !s.Gates.Started.Equal(time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)) ||
		!slices.Equal(s.Gates.Lanes, []GateLane{{"format", true, 0.4}, {"unit", false, 61.5}}) {
		t.Errorf("gates %+v", s.Gates)
	}
	if len(s.Reviewers) != 1 || s.Reviewers[0].ID != "c1" || s.Reviewers[0].Returned.Sub(s.Reviewers[0].Started) != 9*time.Minute {
		t.Errorf("reviewers %+v", s.Reviewers)
	}
}

func TestArchiveSaysWhatItCouldNotRead(t *testing.T) {
	r := newArchiveRig(t, "")
	if err := os.Remove(r.trans); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(r.d.Home, "wt")); err != nil {
		t.Fatal(err)
	}
	got, err := Archive(r.d, ArchiveRequest{RunID: "r-7-a", Summary: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Unread) != 1 || !strings.HasPrefix(got.Unread[0], "transcript/s.jsonl:") {
		t.Errorf("unread %v, want the transcript", got.Unread)
	}
	if s := got.Summary; s == nil || len(s.Problems) != 2 || len(s.Gates.Lanes) != 0 {
		t.Errorf("summary %+v, want two problems", s)
	}
}

func TestArchiveSkipsAFileTooLarge(t *testing.T) {
	r := newArchiveRig(t, "")
	f, err := os.Create(filepath.Join(r.dir, session.PaneLog))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxArchiveFile + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	got, err := Archive(r.d, ArchiveRequest{RunID: "r-7-a"})
	if err != nil || slices.Contains(names(got), session.PaneLog) || len(got.Skipped) != 1 || !strings.Contains(got.Skipped[0], "larger than") {
		t.Errorf("archived %v, skipped %v: %v", names(got), got.Skipped, err)
	}
}

func TestArchiveRefusesAnUnknownRun(t *testing.T) {
	h := newHome(t, "mac")
	for _, id := range []string{"../x", "r-9-none"} {
		if _, err := Archive(Deps{Home: h.dir}, ArchiveRequest{RunID: id}); !isRefusal(err) {
			t.Errorf("%s: %v, want a refusal", id, err)
		}
	}
}

func TestArchiveOpParsesItsFlags(t *testing.T) {
	r := newArchiveRig(t, "")
	var out, errOut bytes.Buffer
	code := Main([]string{"archive", "--json", "--run-id", "r-7-a", "--summary"}, r.d, nil, &out, &errOut)
	if code != 0 || !strings.Contains(out.String(), `"lane":"unit"`) || !strings.Contains(out.String(), `"protocol"`) {
		t.Errorf("exit %d: %s %s", code, out.String(), errOut.String())
	}
}

func TestParseGateSummary(t *testing.T) {
	for name, text := range map[string]string{
		"no start":   "- PASS unit (1.0s)\n",
		"bad start":  "Run started: yesterday\n- PASS unit (1.0s)\n",
		"no lane":    "Run started: 2026-12-19T12:00:00Z\n",
		"empty file": "",
	} {
		if _, err := ParseGateSummary(text); err == nil {
			t.Errorf("%s parsed", name)
		}
	}
}

func TestReadSubagentsWithoutAReader(t *testing.T) {
	d := Deps{Harnesses: harness.NewAdapters(noReader{&harnesstest.Fake{Called: "plain"}})}
	if _, err := readSubagents(d, "plain", "/t.jsonl"); err == nil || !strings.Contains(err.Error(), "reads no subagents") {
		t.Errorf("err %v", err)
	}
	if _, err := readSubagents(d, "other", "/t.jsonl"); err == nil {
		t.Error("an unknown harness read subagents")
	}
}

// noReader is an adapter that reads no subagents.
type noReader struct{ harness.Adapter }
