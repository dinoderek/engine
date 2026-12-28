package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
)

func TestPromptsAreTheTranscriptsSubmittedPrompts(t *testing.T) {
	h := New(harness.Env{}).Hooks()
	got, err := h.Prompts(filepath.Join("testdata", "transcript.jsonl"))
	want := []harness.Prompt{
		{Text: "Use the engine skill's server executor mode for t7."},
		{Text: "<system-reminder>skill loaded</system-reminder>", Injected: true},
		{Text: "Yes, drop the column.\nKeep the index."},
		{Text: "<agent-message from=\"a1\">\n[Subagent hand-back] Verdict: APPROVED\n</agent-message>", Injected: true},
		{Text: "<task-notification>\n<task-id>b1</task-id>\n<status>completed</status>\n</task-notification>", Injected: true},
		{Text: "<task-notification>\n<task-id>b2</task-id>\n<status>completed</status>\n</task-notification>", Injected: true},
		{Text: "Also keep the old name."},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("prompts %+v, %v;\nwant %+v: no tool result or tool call; a meta, peer or task-notification turn, or queued command, injected; a hand-back without its frame; a person's queued command typed", got, err, want)
	}
	if _, err := h.Prompts(filepath.Join(t.TempDir(), "missing.jsonl")); err == nil {
		t.Error("read a missing transcript")
	}
}

func TestAPromptEventCarriesItsTextAndTranscript(t *testing.T) {
	ev, err := New(harness.Env{}).Hooks().Event([]byte(claudeEvent("UserPromptSubmit", `,"prompt":"Yes, drop it"`)))
	if err != nil || ev.Prompt != "Yes, drop it" || ev.Transcript != "/home/u/.claude/projects/p/"+claudeSession+".jsonl" {
		t.Errorf("event %+v, %v", ev, err)
	}
}

func TestAPeersTurnIsItsAgentMessage(t *testing.T) {
	for _, tc := range []struct{ name, text, want string }{
		{"framed", "Another Claude session sent a message:\n<agent-message from=\"a\">\nhi\n</agent-message>\n\nA note.", "<agent-message from=\"a\">\nhi\n</agent-message>"},
		{"bare", "<agent-message>hi</agent-message>", "<agent-message>hi</agent-message>"},
		{"none", "<system-reminder>x</system-reminder>", "<system-reminder>x</system-reminder>"},
		{"unclosed", "note\n<agent-message>hi", "note\n<agent-message>hi"},
		{"closed before opened", "</agent-message> then <agent-message>", "</agent-message> then <agent-message>"},
	} {
		if got := agentMessage(tc.text); got != tc.want {
			t.Errorf("%s: agentMessage(%q) = %q, want %q", tc.name, tc.text, got, tc.want)
		}
	}
}

// Text entered during a turn waits in a queue, as an app's always does, and
// its turn is dated when it left it.
func TestAPromptIsDatedWhenItWasEntered(t *testing.T) {
	at := func(minute int) string { return time.Date(2026, 11, 7, 9, minute, 0, 0, time.UTC).Format(time.RFC3339) }
	user := func(text, source string, minute int) string {
		return fmt.Sprintf(`{"type":"user","timestamp":%q,"promptSource":%q,"origin":{"kind":"human"},"message":{"role":"user","content":%q}}`, at(minute), source, text)
	}
	op := func(what string, minute int) string {
		return fmt.Sprintf(`{"type":"queue-operation","operation":%q,"timestamp":%q}`, what, at(minute))
	}
	sourceless := func(text string, minute int) string {
		return fmt.Sprintf(`{"type":"user","timestamp":%q,"message":{"role":"user","content":%q}}`, at(minute), text)
	}
	notice := func(what string, minute int) string {
		return fmt.Sprintf(`{"type":"queue-operation","operation":%q,"timestamp":%q,"content":"<task-notification>done"}`, what, at(minute))
	}
	lines := []string{
		user("unknown", "queued", 1),
		user("at rest", "typed", 2),
		op("enqueue", 3), op("dequeue", 3), user("from an app", "queued", 3),
		op("enqueue", 4), op("dequeue", 9), user("after the turn", "queued", 9),
		// A notice that never leaves the queue dates no one's text, nor does
		// what enters between a text's leaving it and its turn's record.
		notice("enqueue", 5), op("enqueue", 6), op("dequeue", 7), op("enqueue", 8), user("beside a notice", "queued", 8),
		notice("remove", 9), op("dequeue", 9), user("entered in between", "queued", 9),
		// Which of two is removed is not said, so the other counts as the older.
		op("enqueue", 10), op("enqueue", 12), op("dequeue", 14), user("first", "queued", 14), op("remove", 15),
		`{"type":"attachment","timestamp":"` + at(15) + `","attachment":{"type":"queued_command","prompt":"in the turn","timestamp":"` + at(12) + `","origin":{"kind":"human"}}}`,
		op("enqueue", 16), user("at rest, whatever waited", "typed", 17),
		op("enqueue", 18), op("dequeue", 18), user("again", "queued", 18),
		// Records of no source did not wait, and take no one's entry.
		op("enqueue", 20), op("enqueue", 22), op("dequeue", 23), sourceless("a summary", 23), user("across a compaction", "queued", 23),
		sourceless("[Request interrupted by user]", 24), op("dequeue", 24), user("across an interruption", "sdk", 24),
		// What enters before a typed turn's record is written still waits.
		op("enqueue", 26), user("typed, written late", "typed", 25), op("enqueue", 28), user("beside a typed turn", "queued", 29), user("the last", "queued", 29),
		`{"type":"user","timestamp":"soon","promptSource":"typed","message":{"role":"user","content":"undated"}}`,
	}
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := New(harness.Env{}).Hooks().Prompts(path)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"at rest": 2, "from an app": 3, "after the turn": 4, "beside a notice": 6, "entered in between": 8, "first": 10, "in the turn": 12, "at rest, whatever waited": 17, "again": 18, "a summary": -1, "across a compaction": 20, "[Request interrupted by user]": -1, "across an interruption": 22, "typed, written late": 25, "beside a typed turn": 26, "the last": 28, "unknown": -1, "undated": -1}
	if len(got) != len(want) {
		t.Fatalf("prompts %+v", got)
	}
	for _, p := range got {
		switch minute, ok := want[p.Text]; {
		case !ok || minute < 0 && !p.Entered.IsZero(), minute >= 0 && (p.Entered.IsZero() || p.Entered.Minute() != minute):
			t.Errorf("%q was entered at %s, want minute %d", p.Text, p.Entered, minute)
		}
	}
}
