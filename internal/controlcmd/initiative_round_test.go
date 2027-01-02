package controlcmd

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func TestRoundCommandsParse(t *testing.T) {
	t.Parallel()
	for args, want := range map[string]control.RoundRequest{
		"round n5 --review":                             {Kind: control.RoundReview},
		"round --review n5":                             {Kind: control.RoundReview},
		"saved --unchanged n5":                          {Unchanged: true},
		"ready --quiet n5 --kind next --summary Faster": {Kind: control.RoundNext, Summary: "Faster", Quiet: true},
		"saved n5":                                      {},
		"saved n5 --unchanged":                          {Unchanged: true},
		"ready n5 --kind next --summary Faster --doc https://docs.example/d1": {Kind: control.RoundNext, Summary: "Faster", Document: "https://docs.example/d1"},
		"ready n5 --kind review --summary Faster --file round.md":             {Kind: control.RoundReview, Summary: "Faster", File: "round.md"},
		"ready n5 --kind next --summary Faster --quiet":                       {Kind: control.RoundNext, Summary: "Faster", Quiet: true},
	} {
		r, err := parseRound(strings.Fields(args))
		if err != nil || r.ID != "n5" || r.Key == "" || r.Op != roundOps[strings.Fields(args)[0]] || *r.Round != want {
			t.Errorf("%s: %+v, %+v, %v", args, r, r.Round, err)
		}
	}
	for _, args := range []string{"round n5", "round --review", "saved", "saved n5 n6", "ready n5 --summary x", "ready n5 --kind other --summary x", "ready n5 --kind next", "round n5 --quiet"} {
		if r, err := parseRound(strings.Fields(args)); err == nil {
			t.Errorf("%s: took %+v", args, r)
		}
	}
}

func TestAnApprovalTakesTheOperatorsWords(t *testing.T) {
	t.Parallel()
	e, _ := environment(t)
	r, err := Parse([]string{"plan", "approve", "p7", "--quote", "go ahead"}, e)
	if err != nil || r.Op != "approve" || r.ID != "p7" || r.Quote != "go ahead" {
		t.Errorf("approve: %+v, %v", r, err)
	}
	if _, err = Parse([]string{"plan", "stop", "p7", "--quote", "go ahead"}, e); err == nil {
		t.Error("a stop took a quote")
	}
}

// The operator asks for a re-evaluation, and show says how far it is.
func TestShowTellsTheRound(t *testing.T) {
	t.Parallel()
	e, _, in, _, _ := keptEnv(t)
	says(t, e, 2, "round", in)
	says(t, e, 0, "round", in, "--review")
	holds(t, "show", says(t, e, 0, "show", in), "Last round\n   1 · review — due since ")
	says(t, e, 1, "round", in, "--review")
	says(t, e, 1, "ready", in, "--kind", "review", "--summary", "x", "--file", "round.md") // the operator prepares none

	at := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	for want, r := range map[string]control.Round{
		"due since 07 Nov 09:00 UTC, saving":     {Step: control.RoundSaving},
		"called off":                             {CalledOff: at},
		"waiting for you since 07 Nov 09:00 UTC": {Ready: at, Summary: "Faster", File: "round.md"},
		"over: the operator is in the session":   {Ready: at, Cleared: at, Why: "the operator is in the session"},
		"done, with no invitation":               {Ready: at, Cleared: at, Quiet: true},
	} {
		r.Number, r.Kind, r.Due = 2, control.RoundNext, at
		holds(t, want, roundText(r), "2 · next — "+want+"\n")
	}
}

func TestTheSummaryTellsApprovalsInASession(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	s := control.WorkSummary{Approved: []control.SessionApproval{{PaneQuote: control.PaneQuote{Text: "go ahead", Message: 41}, Shown: "…go ahead", Plan: "p7", Name: "demo-cache-p7", Initiative: "n5", At: time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)}}}
	if err := printSummary(&buf, &s, false); err != nil || !strings.Contains(buf.String(), "demo-cache-p7 approved on your words in the session of n5, 07 Nov 09:00 UTC: “…go ahead” (message 41)") {
		t.Errorf("%v: %s", err, buf.String())
	}
	buf.Reset()
	s.Approved[0].Initiative, s.Approved[0].Source = "", "t9"
	if err := printSummary(&buf, &s, false); err != nil || !strings.Contains(buf.String(), "session of t9,") {
		t.Errorf("%v: %s", err, buf.String())
	}
}

// The server checks a document's address by the harness of the session, and
// knows how each compacts.
func TestTheAdapterSettlesDocumentsAndCompaction(t *testing.T) {
	t.Parallel()
	if err := documentCheck("claude", "https://claude.ai/public/artifacts/1"); err != nil {
		t.Error(err)
	}
	for _, bad := range [][2]string{{"claude", "https://evil.example/"}, {"codex", "https://claude.ai/x"}, {"nothing", "https://claude.ai/x"}} {
		if documentCheck(bad[0], bad[1]) == nil {
			t.Errorf("took %v", bad)
		}
	}
	l := newSessions("http://control.test", Env{Home: t.TempDir()})
	if l.Compact("claude") == "" || l.Compact("codex") != "" {
		t.Errorf("compacts with %q and %q", l.Compact("claude"), l.Compact("codex"))
	}
}
