package controlcmd

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestAskBuildsChoicesARecommendationAndAClass(t *testing.T) {
	r, err := Parse([]string{"ask", "t7", "Which", "fix?", "--choice", "a, then b", "--choice=b", "--recommend", "1", "--class", "outward or costly"}, Env{Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	if r.Op != "ask" || r.ID != "t7" || r.Lead != "Which fix?" || r.Body != "" || !slices.Equal(r.Choices, []string{"a, then b", "b"}) ||
		r.Recommended == nil || *r.Recommended != 1 || r.Class != "outward or costly" {
		t.Fatalf("request %+v", r)
	}
	plain, err := Parse([]string{"ask", "t7", "Why?"}, Env{Getenv: func(string) string { return "" }})
	if err != nil || plain.Choices != nil || plain.Recommended != nil || plain.Class != "" {
		t.Fatalf("a plain ask: %+v, %v", plain, err)
	}
}

func TestBadQuestionFlagsExitWithUsage(t *testing.T) {
	for _, args := range [][]string{
		{"ask", "t7", "Which?", "--choice", "a", "--recommend", "first"},
		{"tell", "t7", "Note", "--choice", "a"},
		{"reply", "12", "Sure", "--class", "product"},
		{"resolve", "12", "Yes", "--recommend", "0"},
	} {
		var out, errs bytes.Buffer
		code := Main(args, Env{Out: &out, Err: &errs, Getenv: func(string) string { return "" }})
		if code != 2 || !strings.Contains(errs.String(), "engine ask <id> <lead> [--why <text>|--why-file <path|->] [--choice <text>]...") {
			t.Errorf("%v exited %d: %s", args, code, errs.String())
		}
	}
}

func TestCLIAskWithChoicesAndASecondResolveRefused(t *testing.T) {
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "ssh://example.test/demo").Item
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature", "--body", "Requirements").Item
	asked := command(t, e, "ask", plan.ID, "Ship it?", "--choice", "Yes", "--choice", "No", "--recommend", "0", "--class", "product").Updates[0]
	if !slices.Equal(asked.Choices, []string{"Yes", "No"}) || asked.Recommended == nil || *asked.Recommended != 0 || asked.Class != "product" {
		t.Fatalf("question %+v", asked)
	}
	inbox := command(t, e, "inbox").Updates
	if len(inbox) != 1 || !slices.Equal(inbox[0].Choices, asked.Choices) || inbox[0].Class != "product" {
		t.Fatalf("inbox %+v", inbox)
	}
	if code := Main([]string{"ask", plan.ID, "Ship?", "--choice", "Yes", "--recommend", "3"}, e); code != 1 || !strings.Contains(e.Err.(*bytes.Buffer).String(), "recommended 3 is not a choice") {
		t.Fatalf("an out-of-range recommendation exited %d: %s", code, e.Err)
	}
	resolution := command(t, e, "resolve", itoa(asked.ID), "Yes", "--request-key", "answer").Updates[0]
	e.Err.(*bytes.Buffer).Reset()
	if code := Main([]string{"resolve", itoa(asked.ID), "No"}, e); code != 1 ||
		!strings.Contains(e.Err.(*bytes.Buffer).String(), control.ReasonAlreadyResolved+": question "+itoa(asked.ID)+" is already resolved, by update "+itoa(resolution.ID)) {
		t.Fatalf("a second resolve exited %d: %s", code, e.Err)
	}
	if replay := command(t, e, "resolve", itoa(asked.ID), "Yes", "--request-key", "answer").Updates[0]; replay.ID != resolution.ID {
		t.Fatalf("the replay returned update %d, want %d", replay.ID, resolution.ID)
	}
}

func TestCLIAskSendsALeadAndAWhy(t *testing.T) {
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "ssh://example.test/demo").Item
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature", "--body", "Requirements").Item
	asked := command(t, e, "ask", plan.ID, "Drop", "the", "column?", "--why", "Nothing reads it.", "--choice", "Drop it").Updates[0]
	if asked.Lead != "Drop the column?" || asked.Detail != "Nothing reads it." || asked.Body != "Drop the column?\n\nNothing reads it." {
		t.Fatalf("question %+v", asked)
	}
	why := filepath.Join(t.TempDir(), "why.md")
	if err := os.WriteFile(why, []byte("The unit lane fails on main.\n\nSee the log.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fromFile := command(t, e, "ask", plan.ID, "Is main red?", "--why-file", why).Updates[0]
	if fromFile.Lead != "Is main red?" || fromFile.Detail != "The unit lane fails on main.\n\nSee the log." {
		t.Fatalf("question %+v", fromFile)
	}
	e.In = strings.NewReader("From stdin.")
	if piped := command(t, e, "ask", plan.ID, "Piped?", "--why-file", "-").Updates[0]; piped.Detail != "From stdin." {
		t.Fatalf("question %+v", piped)
	}
	long := strings.Repeat("word ", 50)
	if code := Main([]string{"ask", plan.ID, long}, e); code != 1 || !strings.Contains(e.Err.(*bytes.Buffer).String(), "move the rest into the why (`engine ask --why`)") {
		t.Fatalf("a long lead exited %d: %s", code, e.Err)
	}
}

func TestCLITellToTheOperatorOverTheLimitIsRefused(t *testing.T) {
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "ssh://example.test/demo").Item
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature", "--body", "Requirements").Item
	full := strings.Repeat("x", control.MessageRunes)
	if told := command(t, e, "tell", plan.ID, full, "--operator").Updates[0]; told.Body != full {
		t.Fatalf("a message at the limit: %d characters", len(told.Body))
	}
	if code := Main([]string{"tell", plan.ID, full + "x", "--operator"}, e); code != 1 || !strings.Contains(e.Err.(*bytes.Buffer).String(), "has 4001 characters; the limit is 4000") {
		t.Fatalf("a message over the limit exited %d: %s", code, e.Err)
	}
	if told := command(t, e, "tell", plan.ID, full+"x").Updates[0]; told.Recipient != "" {
		t.Fatalf("a long note on the thread: %+v", told.Recipient)
	}
}

func TestBadWhyFlagsExitWithUsage(t *testing.T) {
	for args, want := range map[string][]string{
		"give the why once: --why or --why-file":                                                   {"ask", "t7", "Which?", "--why", "a", "--why-file", "b"},
		"--why and --why-file are only for ask, stop, task move, drop, reopen, delete and restore": {"tell", "t7", "Note", "--why", "a"},
		"standard input gives the lead or the why, not both":                                       {"ask", "t7", "-", "--why-file", "-"},
	} {
		var out, errs bytes.Buffer
		code := Main(want, Env{Out: &out, Err: &errs, Getenv: func(string) string { return "" }})
		if code != 2 || !strings.Contains(errs.String(), args) {
			t.Errorf("%v exited %d: %s", want, code, errs.String())
		}
	}
	var out, errs bytes.Buffer
	if code := Main([]string{"ask", "t7", "Which?", "--why-file", filepath.Join(t.TempDir(), "missing")}, Env{Out: &out, Err: &errs, Getenv: func(string) string { return "" }}); code != 2 || !strings.Contains(errs.String(), "missing") {
		t.Errorf("a missing why file exited %d: %s", code, errs.String())
	}
}

func TestAnsweredTakesTheQuestionTheDecisionAndAQuote(t *testing.T) {
	e := Env{Getenv: func(string) string { return "" }}
	r, err := Parse([]string{"answered", "41", "Drop", "it", "--quote", "sure, drop it"}, e)
	if err != nil || r.Op != "answered" || r.ReplyTo != 41 || r.Body != "Drop it" || r.Quote != "sure, drop it" {
		t.Fatalf("request %+v, %v", r, err)
	}
	for _, args := range [][]string{{"answered", "41", "Drop it"}, {"resolve", "41", "Drop it", "--quote", "sure"}, {"answered", "--quote", "sure"}} {
		if _, err := Parse(args, e); err == nil {
			t.Errorf("%v parsed", args)
		}
	}
}
