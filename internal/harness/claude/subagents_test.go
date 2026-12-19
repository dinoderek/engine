package claude

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
)

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestSubagentsReadsCallsReturnsAndTranscripts(t *testing.T) {
	path := filepath.Join("testdata", "subagents", "session.jsonl")
	got, err := Adapter{}.Subagents(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []harness.Subagent{
		{ID: "toolu_r1", Name: "Review the diff", Started: at("2026-12-19T12:10:00Z"), Returned: at("2026-12-19T12:25:00Z"),
			Transcript: filepath.Join("testdata", "subagents", "session", "subagents", "agent-a1.jsonl")},
		{ID: "toolu_x", Name: "Explore the store", Started: at("2026-12-19T12:11:00Z"), Returned: at("2026-12-19T12:12:30Z")},
		{ID: "toolu_r2", Name: "Scoped review of the fix", Started: at("2026-12-19T12:30:00Z")},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d subagents, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		g, w := got[i], want[i]
		if g.ID != w.ID || g.Name != w.Name || !g.Started.Equal(w.Started) || !g.Returned.Equal(w.Returned) || g.Transcript != w.Transcript {
			t.Errorf("subagent %d = %+v, want %+v", i, g, w)
		}
	}
}

func TestSubagentsOfAMissingTranscriptFails(t *testing.T) {
	if _, err := (Adapter{}).Subagents(filepath.Join(t.TempDir(), "none.jsonl")); err == nil {
		t.Fatal("a missing transcript read")
	}
}
