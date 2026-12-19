package hostops

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	h := newHome(t, "mac")
	for _, id := range []string{"../x", "r-9-none"} {
		if _, err := Archive(Deps{Home: h.dir}, ArchiveRequest{RunID: id}); !isRefusal(err) {
			t.Errorf("%s: %v, want a refusal", id, err)
		}
	}
}

func TestArchiveOpParsesItsFlags(t *testing.T) {
	t.Parallel()
	r := newArchiveRig(t, "")
	var out, errOut bytes.Buffer
	code := Main([]string{"archive", "--json", "--run-id", "r-7-a", "--summary"}, r.d, nil, &out, &errOut)
	if code != 0 || !strings.Contains(out.String(), `"lane":"unit"`) || !strings.Contains(out.String(), `"protocol"`) {
		t.Errorf("exit %d: %s %s", code, out.String(), errOut.String())
	}
}

func TestParseGateSummary(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

// skippedHas reports whether a skipped or unread line names prefix.
func skippedHas(a Archived, prefix string) bool {
	for _, s := range append(append([]string{}, a.Skipped...), a.Unread...) {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}
	return false
}

func TestArchiveNeverSendsTheRunsCredentials(t *testing.T) {
	t.Parallel()
	cases := map[string]func(t *testing.T, r archiveRig){
		"a symbolic link": func(t *testing.T, r archiveRig) {
			if err := os.Symlink(filepath.Join(r.dir, "server-token"), filepath.Join(r.dir, session.QuotaFile)); err != nil {
				t.Fatal(err)
			}
		},
		"a hard link in the results": func(t *testing.T, r archiveRig) {
			if err := os.Link(filepath.Join(r.dir, "server-token"), filepath.Join(r.d.Home, "wt", GateResults, "x.txt")); err != nil {
				t.Fatal(err)
			}
		},
		"a results directory linked to the run directory": func(t *testing.T, r archiveRig) {
			if err := os.Symlink(r.dir, filepath.Join(r.d.Home, "wt", GateResults, "sub")); err != nil {
				t.Fatal(err)
			}
		},
		"a transcript path naming it": func(t *testing.T, r archiveRig) {
			write(t, filepath.Join(r.dir, session.StateFile), `{"state":"waiting","transcript":"`+filepath.Join(r.dir, "server-token")+`"}`, 0o644)
		},
		"a .jsonl transcript in the run directory": func(t *testing.T, r archiveRig) {
			path := filepath.Join(r.dir, "t.jsonl")
			write(t, path, "secret\n", 0o600)
			write(t, filepath.Join(r.dir, session.StateFile), `{"state":"waiting","transcript":"`+path+`"}`, 0o644)
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			r := newArchiveRig(t, "")
			setup(t, r)
			got, err := Archive(r.d, ArchiveRequest{RunID: "r-7-a"})
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range got.Files {
				data, _ := gunzip(f.Gzip)
				if strings.Contains(string(data), "secret") {
					t.Fatalf("archived %s holding the run's credential", f.Name)
				}
			}
			// A walk passes a symbolic link by without reading it.
			if len(got.Skipped) == 0 && !strings.Contains(name, "linked") {
				t.Errorf("nothing said skipped: %v", names(got))
			}
		})
	}
}

func TestArchiveFailsClosedOnAKeyedRun(t *testing.T) {
	t.Parallel()
	for name, req := range map[string]ArchiveRequest{"run.json unreadable": {RunID: "r-7-a"}, "keyed by the server": {RunID: "r-7-a", Keyed: true}} {
		t.Run(name, func(t *testing.T) {
			r := newArchiveRig(t, "")
			if !req.Keyed {
				write(t, filepath.Join(r.dir, session.RecordFile), "{", 0o644)
			}
			got, err := Archive(r.d, req)
			if err != nil {
				t.Fatal(err)
			}
			if slices.ContainsFunc(names(got), func(n string) bool { return n == session.PaneLog || strings.HasPrefix(n, "transcript/") }) {
				t.Errorf("archived %v", names(got))
			}
		})
	}
}

func TestArchiveBoundsItsReplyAndItsResults(t *testing.T) {
	t.Parallel()
	r := newArchiveRig(t, "")
	for i := range maxResultFiles + 50 {
		write(t, filepath.Join(r.d.Home, "wt", GateResults, fmt.Sprintf("lane-%03d.txt", i)), "x\n", 0o644)
	}
	got, err := Archive(r.d, ArchiveRequest{RunID: "r-7-a"})
	if err != nil {
		t.Fatal(err)
	}
	results := slices.DeleteFunc(names(got), func(n string) bool { return !strings.HasPrefix(n, GateResults) })
	if len(results) != maxResultFiles || len(got.Skipped) != 1 {
		t.Errorf("%d result files, skipped %v", len(results), got.Skipped)
	}
	a := Archived{sent: MaxArchiveReply - 10}
	a.add("pane.log", filepath.Join(r.dir, session.PaneLog), false)
	if len(a.Files) != 0 || !skippedHas(a, "pane.log: not archived: the reply would pass") {
		t.Errorf("over the reply's bound: files %v, skipped %v", names(a), a.Skipped)
	}
}

func TestReviewersAreNamedOrPromptedInReviewMode(t *testing.T) {
	t.Parallel()
	got := reviewersOf([]harness.Subagent{{ID: "1", Name: "Scoped review"}, {ID: "2", Name: "Check", Prompt: "You are a reviewer in the build skill's `review` mode."},
		{ID: "3", Name: "Explore the store", Prompt: "Find the store."}, {ID: "4", Name: "Preview the dashboard"}})
	if len(got) != 2 || got[0].ID != "1" || got[1].ID != "2" {
		t.Errorf("reviewers %+v", got)
	}
}

func TestIsNoRun(t *testing.T) {
	t.Parallel()
	h := newHome(t, "mac")
	_, err := Archive(Deps{Home: h.dir}, ArchiveRequest{RunID: "r-9-none"})
	if !IsNoRun(err) || IsNoRun(errors.New("no run")) {
		t.Errorf("IsNoRun(%v) is wrong", err)
	}
}

func TestArchiveStopsAResultsWalkOfManyDirectories(t *testing.T) {
	t.Parallel()
	r := newArchiveRig(t, "")
	for i := range maxResultFiles + 50 {
		if err := os.MkdirAll(filepath.Join(r.d.Home, "wt", GateResults, fmt.Sprintf("d-%03d", i)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Archive(r.d, ArchiveRequest{RunID: "r-7-a"})
	if err != nil {
		t.Fatal(err)
	}
	if !skippedHas(got, GateResults+": more than") {
		t.Errorf("a walk of %d directories did not stop: skipped %v", maxResultFiles+50, got.Skipped)
	}
}
