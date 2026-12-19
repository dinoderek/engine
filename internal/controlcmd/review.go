package controlcmd

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/dinoderek/engine/internal/control"
)

// reviewUsage is `engine review`'s usage text.
const reviewUsage = "usage: engine review submit <task-id> --round <n> --reason <reason> --base <sha> --head <sha> " +
	"--harness <name> --model <id> [--effort <level>] --started <time> --report-file <path|-> [--attempt <id>]\n" +
	"       engine review dispose <round-id> --file <path|->\n" +
	"       engine review list <task-id>\n" +
	"All writes accept --request-key <key>. Output is JSON.\n"

// reviewMain is `engine review`: a reviewer's submit of its round, the
// builder's disposition of a round's findings, and a task's rounds. A
// submit whose findings block did not parse stores the round, prints it,
// and exits 1 saying what to fix.
func reviewMain(args []string, e Env) int {
	r, err := parseReview(args, e)
	if err != nil {
		fmt.Fprintf(e.Err, "engine review: %v\n%s", err, reviewUsage)
		return 2
	}
	call, err := newCaller(e)
	if err != nil {
		fmt.Fprintf(e.Err, "engine review: %v\n", err)
		return 2
	}
	client, err := makeClient(e)
	if err != nil {
		fmt.Fprintln(e.Err, "engine review:", err)
		return 1
	}
	ctx := e.Context
	if ctx == nil {
		ctx = context.Background()
	}
	out, err := call(ctx, client, r)
	if err != nil {
		fmt.Fprintln(e.Err, "engine review:", err)
		return 1
	}
	enc := json.NewEncoder(e.Out)
	enc.SetIndent("", "  ")
	if r.Op == "reviews" {
		err = enc.Encode(append([]control.ReviewRound{}, out.Reviews...))
	} else {
		err = enc.Encode(out.Review)
	}
	if err != nil {
		fmt.Fprintln(e.Err, "engine review:", err)
		return 1
	}
	if out.Review != nil && out.Review.FindingsState == control.FindingsUnparsed {
		fmt.Fprintf(e.Err, "engine review: round %s is stored, but its findings are unparsed: %s\n", out.Review.ID, out.Review.FindingsProblem)
		return 1
	}
	return 0
}

// reviewOps are the request ops of review's subcommands.
var reviewOps = map[string]string{"submit": "review-submit", "dispose": "review-dispose", "list": "reviews"}

// parseReview reads a review subcommand into its request.
func parseReview(args []string, e Env) (control.Request, error) {
	var r control.Request
	if len(args) == 0 || reviewOps[args[0]] == "" {
		return r, fmt.Errorf("review supports submit, dispose or list")
	}
	r.Op = reviewOps[args[0]]
	fs := flag.NewFlagSet("engine review", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&r.Key, "request-key", "", "")
	var sub control.ReviewSubmission
	var started, report, file string
	if r.Op == "review-submit" {
		fs.StringVar(&sub.Attempt, "attempt", e.Getenv("ENGINE_ATTEMPT_ID"), "")
		fs.IntVar(&sub.Round, "round", 0, "")
		fs.StringVar(&sub.Reason, "reason", "", "")
		fs.StringVar(&sub.Base, "base", "", "")
		fs.StringVar(&sub.Head, "head", "", "")
		fs.StringVar(&sub.Harness, "harness", "", "")
		fs.StringVar(&sub.Model, "model", "", "")
		fs.StringVar(&sub.Effort, "effort", "", "")
		fs.StringVar(&started, "started", "", "")
		fs.StringVar(&report, "report-file", "", "")
	}
	if r.Op == "review-dispose" {
		fs.StringVar(&file, "file", "", "")
	}
	flags, pos := splitFlags(args[1:])
	if err := fs.Parse(flags); err != nil {
		return r, err
	}
	if len(pos) != 1 {
		what := "task ID"
		if r.Op == "review-dispose" {
			what = "round ID"
		}
		return r, fmt.Errorf("review %s takes one %s", args[0], what)
	}
	r.ID = pos[0]
	var err error
	switch r.Op {
	case "review-submit":
		r.Review, err = submission(sub, started, report, e)
	case "review-dispose":
		r.Disposition, err = disposition(file, e)
	}
	if r.Key == "" {
		r.Key = control.Secret()
	}
	return r, err
}

// submission is a submit's round, with its start and its report read.
func submission(sub control.ReviewSubmission, started, report string, e Env) (*control.ReviewSubmission, error) {
	var err error
	if sub.Started, err = gateTime("--started", started); err != nil {
		return nil, err
	}
	if report == "" {
		return nil, fmt.Errorf("--report-file is required")
	}
	if sub.Report, err = readText(report, e.In); err != nil {
		return nil, err
	}
	return &sub, nil
}

// disposition is a dispose's record, read from --file as JSON.
func disposition(path string, e Env) (*control.ReviewDisposition, error) {
	if path == "" {
		return nil, fmt.Errorf("--file is required")
	}
	text, err := readText(path, e.In)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.DisallowUnknownFields()
	var d control.ReviewDisposition
	if err = dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("--file is not a disposition: %w", err)
	}
	return &d, nil
}
