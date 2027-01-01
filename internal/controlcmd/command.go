// Package controlcmd is the server CLI, shared by operators and execution sessions.
package controlcmd

import (
	"cmp"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
)

// Env is the CLI boundary; tests replace streams, credentials and HTTP.
type Env struct {
	In       io.Reader
	Out, Err io.Writer
	Home     string
	Getenv   func(string) string
	Client   *control.Client
	Context  context.Context
	Attach   func([]string) error
	// Server starts the control server's process; nil is the real tmux,
	// ssh, binary and clock.
	Server *ServerDeps
	// Retry is the clock and sleep of a command's retry of an unreachable
	// server; nil is the real ones.
	Retry *Retry
	// Terminal reports whether In is a terminal an operator can answer a
	// confirmation at; nil checks In.
	Terminal func() bool
	// Harnesses are the adapters that find a conversation on this host; nil
	// is the registry's.
	Harnesses harness.Adapters
}

// Main executes a server command. Serve owns its own signal lifecycle.
func Main(args []string, e Env) int {
	if e.Getenv == nil {
		e.Getenv = func(string) string { return "" }
	}
	if len(args) == 0 {
		fmt.Fprint(e.Err, Usage)
		return 2
	}
	if args[0] == "serve" {
		return serveMain(args[1:], e)
	}
	if args[0] == "lint" {
		return lintMain(args[1:], e)
	}
	if args[0] == "attach" {
		return attachMain(args[1:], e)
	}
	if args[0] == "recovery" {
		return recoveryMain(args[1:], e)
	}
	if args[0] == "review" {
		return reviewMain(args[1:], e)
	}
	if args[0] == "archive" {
		return archiveMain(args[1:], e)
	}
	if args[0] == "timeline" {
		return timelineMain(args[1:], e)
	}
	if args[0] == "queue" {
		return queueMain(args[1:], e)
	}
	if args[0] == "report" {
		return reportMain(args[1:], e)
	}
	if args[0] == "initiative" || args[0] == "init" {
		return initiativeMain(args[1:], e)
	}
	if args[0] == "session" {
		return assignmentMain(args[1:], e)
	}
	if args[0] == "export" {
		return exportMain(args[1:], e)
	}
	if args[0] == "host" && (len(args) < 2 || !slices.Contains([]string{"pause", "resume", "move", "log", "quiet"}, args[1])) {
		return hostMain(args[1:], e)
	}
	req, err := Parse(args, e)
	if err != nil {
		fmt.Fprintf(e.Err, "engine: %v\n%s", err, Usage)
		return 2
	}
	call, err := newCaller(e)
	if err != nil {
		fmt.Fprintf(e.Err, "engine: %v\n", err)
		return 2
	}
	client, err := makeClient(e)
	if err != nil {
		fmt.Fprintln(e.Err, "engine:", err)
		return 1
	}
	return sendCommand(args, e, call, client, req)
}
func sendCommand(args []string, e Env, call caller, client control.Client, req control.Request) int {
	ctx := e.Context
	if ctx == nil {
		ctx = context.Background()
	}
	if req.Op == "unattended" {
		show, err := call(ctx, client, control.Request{Op: "unattended-show", ID: req.ID})
		if err != nil || show.Effective == nil {
			fmt.Fprintln(e.Err, "cannot read setting", err)
			return 1
		}
		req.Version = show.Effective.Version
	}
	out, err := call(ctx, client, req)
	if err != nil {
		send := func(ctx context.Context, r control.Request) (control.Response, error) { return call(ctx, client, r) }
		out, err = confirmMove(ctx, e, send, req, err)
	}
	if err != nil {
		fmt.Fprintln(e.Err, "engine:", err)
		return 1
	}
	if req.Op == "summary" {
		if err := printSummary(e.Out, out.Summary, slices.Contains(args, "--json")); err != nil {
			fmt.Fprintln(e.Err, "engine summary:", err)
			return 1
		}
		return 0
	}
	if req.Op == "get" && out.Item != nil && out.Item.Kind == "repo" && out.Item.BehindMode == "" {
		out.Item.BehindMode = "strict"
	}
	enc := json.NewEncoder(e.Out)
	enc.SetIndent("", "  ")
	if err = enc.Encode(out); err == nil && len(out.Decisions) > 0 {
		seen := control.Request{Op: "decisions-seen", Key: control.Secret()}
		for _, d := range out.Decisions {
			seen.SeenDecisions = append(seen.SeenDecisions, d.ID)
		}
		_, err = call(ctx, client, seen)
	}
	if err != nil {
		fmt.Fprintln(e.Err, "engine:", err)
		return 1
	}
	return 0
}

// Connect builds the operator's control client from the CLI configuration:
// the server origin and credential every server command uses.
func Connect(e Env) (control.Client, error) { return makeClient(e) }

func makeClient(e Env) (control.Client, error) {
	if e.Client != nil {
		return *e.Client, nil
	}
	dir := hosts.ConfigDir(e.Home)
	url := e.Getenv("ENGINE_SERVER_URL")
	if url == "" {
		var err error
		url, err = hosts.ServerOrigin(dir)
		if err != nil {
			return control.Client{}, err
		}
	}
	if url == "" {
		url = "http://devbox:7331"
	}
	if _, err := control.Endpoint(url); err != nil {
		return control.Client{}, err
	}
	path := e.Getenv("ENGINE_SERVER_TOKEN_FILE")
	if path == "" {
		path = filepath.Join(dir, ServerTokenFile)
	}
	token, err := control.ReadCredential(path)
	return control.Client{URL: url, Token: token}, err
}

// Parse converts CLI flags into explicit domain operations.
func Parse(args []string, e Env) (control.Request, error) {
	if len(args) >= 2 && args[0] == "plan" && args[1] == "session" {
		return parsePlanning(args[2:])
	}
	if len(args) > 1 && args[0] == "repo" && args[1] == "behind" {
		return parseBehind(args[2:])
	}
	if len(args) > 1 && args[0] == "host" && args[1] == "quiet" {
		return parseQuiet(args[2:])
	}
	if len(args) > 0 && (args[0] == "follow-up" || len(args) > 1 && args[0] == "repo" && args[1] == "follow-ups") {
		return parseFollowUp(args, e.In)
	}
	if len(args) > 0 && args[0] == "summary" {
		if len(args) > 2 || len(args) == 2 && args[1] != "--json" {
			return control.Request{}, fmt.Errorf("usage: engine summary [--json]")
		}
		return control.Request{Op: "summary"}, nil
	}
	if len(args) > 0 && args[0] == "balance" {
		return parseBalance(args[1:])
	}
	if len(args) > 0 && slices.Contains([]string{"unattended", "decisions", "decide", "overturn"}, args[0]) {
		return parseDecision(args)
	}
	return parseCommand(args, e)
}

// beforeFlag reads --before, the entry host log reads back from; the result
// checks it once the flags are parsed.
func beforeFlag(fs *flag.FlagSet, r *control.Request) func() error {
	fs.IntVar(&r.Before, "before", 0, "")
	return func() error {
		if r.Before != 0 && (r.Op != "host-log" || r.Before < 0) {
			return fmt.Errorf("--before takes an entry's number, and only host log takes it")
		}
		return nil
	}
}

func parseCommand(args []string, e Env) (control.Request, error) {
	r, rest, err := operation(args)
	if err != nil {
		return r, err
	}
	fs := flag.NewFlagSet("engine", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	bodyFile := ""
	fs.StringVar(&r.Key, "request-key", "", "")
	fs.IntVar(&r.Version, "version", 0, "")
	fs.StringVar(&r.Item.Repo, "repo", "", "")
	fs.StringVar(&r.Item.Plan, "plan", "", "")

	fs.StringVar(&r.Item.Title, "title", "", "")
	fs.StringVar(&r.Item.Slug, "slug", "", "")
	fs.StringVar(&r.Item.Remote, "remote", "", "")
	fs.StringVar(&r.Item.Harness, "harness", "", "")
	fs.StringVar(&r.PinReason, "pin-reason", "", "")
	workFlags(fs, &r)
	fs.StringVar(&r.Item.Tier, "tier", "", "")
	fs.StringVar(&r.Item.APIKeyName, "api-key-name", "", "")
	fs.StringVar(&r.Item.PR, "pr", "", "")
	fs.StringVar(&r.State, "state", r.State, "")
	fs.StringVar(&r.Body, "body", "", "")
	fs.StringVar(&bodyFile, "body-file", "", "")
	fs.StringVar(&r.Attempt, "attempt", e.Getenv("ENGINE_ATTEMPT_ID"), "")
	fs.Func("after", "", func(v string) error { return afterFlag(&r, v) })
	fs.BoolVar(&r.Force, "force", false, "")
	toOperator := fs.Bool("operator", false, "")
	fs.Bool("json", true, "")
	fs.Bool("server", true, "")
	var merge control.MergeRequest
	fs.StringVar(&merge.Head, "head", "", "")
	fs.StringVar(&merge.Method, "method", "", "")
	fs.StringVar(&merge.Verdict, "verdict", "", "")
	left := ""
	fs.StringVar(&left, "left", "", "")
	depends := ""
	fs.StringVar(&depends, "depends", "", "")
	repoFlags(fs, &r, e.In)
	questionFlags(fs, &r)
	linkDone := linkFlags(fs, &r)
	deliveryDone, integrateDone, beforeDone := deliveryFlags(fs, &r), integrateFlags(fs, &r, &merge), beforeFlag(fs, &r)
	var why whyFlags
	fs.Func("why", "", why.text)
	fs.Func("why-file", "", why.file)
	var move control.MoveRequest
	fs.StringVar(&move.Host, "host", "", "")
	fs.BoolVar(&move.Confirm, "yes", false, "")
	// Go flag parsing stops at a positional; allow IDs and text before flags.
	flags, position := splitFlags(rest)
	if err = fs.Parse(flags); err != nil {
		return r, err
	}
	if r.Op != "ask" && (r.Choices != nil || r.Recommended != nil || r.Class != "" || r.MergeHead != "") {
		return r, fmt.Errorf("--choice, --recommend, --class and --merge-head are only for ask")
	}
	if err = cmp.Or(quoteFlag(r), linkDone(), deliveryDone(), integrateDone(), beforeDone()); err != nil {
		return r, err
	}
	if *toOperator {
		r.Recipient = "operator"
	}
	switch r.Op {
	case "merge-request", "final-wait":
		merge.PR, r.Item.PR = r.Item.PR, ""
		r.Merge = &merge
	case "merge-approve":
		r.MergeHead = merge.Head
	}
	if err = moveFlags(&r, move); err != nil {
		return r, err
	}
	if left != "" && r.Op != "cleaned" {
		return r, fmt.Errorf("--left is only for task cleaned")
	}
	r.Body = cmp.Or(left, r.Body)
	r.Item.Depends = words(depends)
	if bodyFile != "" {
		body, readErr := readText(bodyFile, e.In)
		if readErr != nil {
			return r, readErr
		}
		r.Item.Body = body
	}
	if r.Op == "create" || r.Op == "edit" {
		if r.Item.Body == "" {
			r.Item.Body = r.Body
		}
		r.Body = ""
	}
	if err = editFlags(fs, &r); err != nil {
		return r, err
	}
	if err = workArgs(&r, position, bodyFile); err != nil {
		return r, err
	}
	if r.Body, err = stdinBody(r.Body, why, e.In); err != nil {
		return r, err
	}
	if err = askParts(&r, why, e.In); err != nil {
		return r, err
	}
	if r.Key == "" {
		r.Key = control.Secret()
	}
	return r, nil
}

// quoteFlag refuses an answered without the operator's words, and them on what
// takes none.
func quoteFlag(r control.Request) error {
	if r.Op == "answered" && r.Quote == "" || r.Quote != "" && r.Op != "answered" && r.Op != "approve" {
		return fmt.Errorf("answered needs --quote with the operator's words, and only it and plan approve take one")
	}
	return nil
}

// questionFlags reads an ask's choices, recommendation, class and merge head, and an
// answered's quote. Each
// --choice is one choice, taken verbatim: commas never split it.
func questionFlags(fs *flag.FlagSet, r *control.Request) {
	if r.Op == "ask" {
		fs.StringVar(&r.Undo, "undo", "", "")
		fs.StringVar(&r.Reserved, "reserved", "", "")
	}

	fs.Func("choice", "", func(v string) error {
		r.Choices = append(r.Choices, v)
		return nil
	})
	fs.Func("recommend", "", func(v string) error {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("--recommend takes the recommended choice's index, from 0")
		}
		r.Recommended = &n
		return nil
	})
	fs.StringVar(&r.Class, "class", "", "")
	fs.StringVar(&r.MergeHead, "merge-head", "", "")
	fs.StringVar(&r.Quote, "quote", "", "")
}

// splitFlags parts args into flags, each with its value, and positionals. A flag
// without a value is one of a few that every command has alike, or of switches.
func splitFlags(args []string, switches ...string) ([]string, []string) {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "--") {
			pos = append(pos, a)
			continue
		}
		flags = append(flags, a)
		if strings.Contains(a, "=") || a == "--operator" || a == "--json" || a == "--server" || a == "--yes" || a == "--force" || a == "--alone" || a == "--idea" ||
			a == "--review" || a == "--unchanged" || a == "--quiet" || a == "--write" || a == "--end" || slices.Contains(switches, a) {
			continue
		}
		if i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return flags, pos
}

func positionals(r *control.Request, pos []string) error {
	if r.Op == "reply" || r.Op == "resolve" || r.Op == "answered" {
		if len(pos) < 1 {
			return fmt.Errorf("update sequence is required")
		}
		n, err := strconv.Atoi(pos[0])
		if err != nil {
			return err
		}
		r.ReplyTo = n
		pos = pos[1:]
	} else if r.Op != "do" && r.Op != "create" && r.Op != "inbox" {
		if len(pos) > 0 {
			r.ID = pos[0]
			pos = pos[1:]
		}
		if r.ID == "" && strings.HasPrefix(r.Op, "host-") {
			return fmt.Errorf("%s requires a host", strings.TrimPrefix(r.Op, "host-"))
		}
		if r.ID == "" && r.Op != "list" && r.Op != "attempts" {
			return fmt.Errorf("item ID is required")
		}
	}
	if len(pos) > 0 {
		if r.Op != "say" && r.Op != control.KindStep && r.Op != "ask" && r.Op != "reply" && r.Op != "resolve" && r.Op != "answered" && r.Op != "attempt-reconcile" {
			return fmt.Errorf("unexpected arguments")
		}
		if r.Op == "attempt-reconcile" && r.Body != "" {
			return fmt.Errorf("give the evidence once, as an argument or with --body")
		}
		r.Body = strings.Join(pos, " ")
	}
	return nil
}

func readText(path string, in io.Reader) (string, error) {
	if path == "-" {
		b, err := io.ReadAll(io.LimitReader(in, 2<<20))
		return string(b), err
	}
	b, err := os.ReadFile(path)
	return string(b), err
}
func words(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	for _, v := range strings.Split(s, ",") {
		out = append(out, strings.TrimSpace(v))
	}
	return out
}

func workFlags(fs *flag.FlagSet, r *control.Request) {
	if r.Op == "edit" && r.Item.Kind == "task" {
		fs.Bool("alone", false, "")
	}
	if r.Op == "do" || r.Op == "create" && r.Item.Kind != "repo" {
		fs.StringVar(&r.Item.Word, "word", "", "")
	}

	if r.Op == "create" && r.Item.Kind == "task" {
		fs.Func("waiters", "", func(v string) error {
			if r.Waiters = words(v); v == "none" {
				r.Waiters = []string{}
			}
			if slices.Contains(r.Waiters, "") || r.Waiters == nil {
				return fmt.Errorf("--waiters names tasks, or none")
			}
			return nil
		})
	}

	if (r.Op == "do" || r.Op == "create" || r.Op == "edit") && r.Item.Kind != "repo" {
		fs.StringVar(&r.Item.Priority, "priority", "", "")
	}
}
