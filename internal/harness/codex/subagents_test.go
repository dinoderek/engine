package codex

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSubagentsReadsSpawnsAndFinalAnswers(t *testing.T) {
	t.Parallel()
	got, err := Adapter{}.Subagents(filepath.Join("testdata", "subagents.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	ts := func(s string) time.Time { v, _ := time.Parse(time.RFC3339Nano, s); return v }
	if len(got) != 2 {
		t.Fatalf("got %+v, want two subagents", got)
	}
	first, second := got[0], got[1]
	if first.ID != "call_1" || first.Name != "review" || first.Prompt != "x" || !first.Started.Equal(ts("2026-12-18T18:44:16.750Z")) ||
		!first.Returned.Equal(ts("2026-12-18T18:45:03.653Z")) || first.Transcript != "" {
		t.Errorf("first = %+v", first)
	}
	if second.ID != "call_3" || !second.Returned.IsZero() {
		t.Errorf("second = %+v, want one still running", second)
	}
}

func TestSubagentsOfAMissingRolloutFails(t *testing.T) {
	t.Parallel()
	if _, err := (Adapter{}).Subagents(filepath.Join(t.TempDir(), "none.jsonl")); err == nil {
		t.Fatal("a missing rollout read")
	}
}
