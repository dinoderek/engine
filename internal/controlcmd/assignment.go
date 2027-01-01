package controlcmd

import (
	"context"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/control"
)

const assignmentUsage = "usage: engine session spawn research|planning --objective <text|-> [--deliverable <text>] [--constraints <text>] [--brief-file <path|->]\n" +
	"                            [--for <work>,…] [--initiative <initiative>|none] [--repo <repo>] [--collaborative] [--quote <words>]\n" +
	"         (gives one problem to a session of its own, and returns its ID at once. It works alone, in the caller's initiative unless\n" +
	"         --initiative says another, or none. --for names the plans, tasks, initiatives or sessions it is for. --quote passes on a\n" +
	"         request of the operator's, in their own words: they then hear of its end too)\n" +
	"       engine session list [<plan, task, initiative, session or repo>] [--state <state>] [--after <session>]\n" +
	"       engine session show <session> [--full]   (where it stands, for a fresh reader; --full is its own record instead, every text whole)\n" +
	"       engine session checkpoint <session> --version <n> <text...|-> | --file <path|->\n" +
	"       engine session wait <session> --version <n> --for <session or question>,… [--why <text>]   (or --why alone; save a checkpoint first.\n" +
	"         It does not begin when that needs no more waiting)\n" +
	"       engine session resume <session> --version <n>\n" +
	"       engine session finish <session> --version <n> <text...|-> | --file <path|->   (keeps the result and tells who asked for it)\n" +
	"       engine session fail <session> --version <n> --why <text>\n" +
	"       engine session stop <session> [--tree] [--why <text>] [--version <n>]   (for good, a failed one too. --tree stops all below it too; without it they go on)\n" +
	"       engine session retry <session> --version <n>   (a failed one: the same session, from its checkpoint, in a new attempt)\n" +
	"       engine session attach <session>   (the operator's: joins its window)\n" +
	"       engine session file put|get|list|rm|restore <session> …   (its evidence, as engine initiative file keeps an initiative's)\n" +
	"A session's ID is s<n>. --version is the one show gives. Every write takes --request-key <key>, and the same key with the same\n" +
	"request finds what it did. Every command but attach and file takes --json.\n" +
	"Talk to one with engine tell <session> <text>. What it asks (engine ask <session> <text>) goes to who asked for it, who answers with\n" +
	"engine reply <question> <text>; with --class or --operator it goes to the operator.\n"

// assignmentCommand is one parsed `engine session` command.
type assignmentCommand struct {
	control.Request
	asJSON, full bool
}

// assignmentOps are the request ops of its verbs, and the flags each takes
// besides --json and, for a write, --request-key.
var assignmentOps = map[string]struct {
	op    string
	flags []string
}{
	"spawn": {control.OpAssignmentSpawn, []string{"objective", "deliverable", "constraints", "brief-file", "for", "initiative", "repo", "collaborative", "quote"}},
	"list":  {control.OpAssignmentList, []string{"state", "after"}}, "show": {control.OpAssignmentShow, []string{"full"}},
	"checkpoint": {control.OpAssignmentCheckpoint, []string{"version", "file"}}, "finish": {control.OpAssignmentFinish, []string{"version", "file"}},
	"wait": {control.OpAssignmentWait, []string{"version", "for", "why"}}, "resume": {control.OpAssignmentResume, []string{"version"}},
	"fail": {control.OpAssignmentFail, []string{"version", "why"}}, "stop": {control.OpAssignmentStop, []string{"version", "why", "tree"}},
	"retry": {control.OpAssignmentRetry, []string{"version"}},
}

// assignmentReads are the verbs that change nothing.
var assignmentReads = []string{"list", "show"}

// assignmentMain is `engine session`: the work that a session gives to another.
func assignmentMain(args []string, e Env) int {
	if len(args) > 0 {
		switch args[0] {
		case "--help", "help":
			fmt.Fprint(e.Out, assignmentUsage)
			return 0
		case "file":
			return recordMain(recordsOf{"engine session", "a session", assignmentUsage}, args, e)
		case "attach":
			return attachMain(args[1:], e)
		}
	}
	c, err := parseAssignment(args, e.In)
	if err != nil {
		fmt.Fprintf(e.Err, "engine session: %v\n%s", err, assignmentUsage)
		return 2
	}
	out, code := callServer(e, "engine session", c.Request)
	if code != 0 {
		return code
	}
	if c.asJSON {
		err = writeJSON(e.Out, out)
	} else {
		_, err = io.WriteString(e.Out, assignmentAnswer(c, out))
	}
	if err != nil {
		fmt.Fprintln(e.Err, "engine session:", err)
		return 1
	}
	return 0
}

// assignmentFlags are the values of its flags that are not the request's as
// given.
type assignmentFlags struct {
	objective, brief, file, why, work, initiative string
	spawn                                         control.AssignmentRequest
	after                                         string
}

func parseAssignment(args []string, in io.Reader) (assignmentCommand, error) {
	var c assignmentCommand
	if len(args) == 0 || assignmentOps[args[0]].op == "" {
		return c, fmt.Errorf("it supports spawn, list, show, checkpoint, wait, resume, finish, fail, stop, retry, attach or file")
	}
	verb, spec := args[0], assignmentOps[args[0]]
	c.Op = spec.op
	var f assignmentFlags
	fs := flag.NewFlagSet("engine session", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&c.asJSON, "json", false, "")
	if !slices.Contains(assignmentReads, verb) {
		fs.StringVar(&c.Key, "request-key", "", "")
	}
	texts := map[string]*string{"objective": &f.objective, "deliverable": &f.spawn.Deliverable, "constraints": &f.spawn.Constraints, "brief-file": &f.brief,
		"for": &f.work, "initiative": &f.initiative, "repo": &f.spawn.Repo, "quote": &f.spawn.Quote, "file": &f.file, "why": &f.why, "state": &c.State, "after": &f.after}
	switches := map[string]*bool{"collaborative": &f.spawn.Collaborative, "tree": &c.Tree, "full": &c.full}
	for _, name := range spec.flags {
		switch {
		case texts[name] != nil:
			fs.StringVar(texts[name], name, "", "")
		case switches[name] != nil:
			fs.BoolVar(switches[name], name, false, "")
		default:
			fs.Func(name, "", fromOne(name, &c.Version))
		}
	}
	flags, pos := splitFlags(args[1:], "--collaborative", "--tree", "--full")
	if err := fs.Parse(flags); err != nil {
		return c, err
	}
	if slices.Contains(spec.flags, "version") && c.Version == 0 && verb != "stop" {
		return c, fmt.Errorf("%s requires --version, which engine session show gives", verb)
	}
	placed := false
	fs.Visit(func(given *flag.Flag) { placed = placed || given.Name == "initiative" })
	pos, err := c.target(verb, pos)
	if err != nil {
		return c, err
	}
	if verb == "spawn" {
		err = c.spawning(f, placed, in)
	} else {
		err = c.saying(verb, f, pos, in)
	}
	if c.Key == "" && !slices.Contains(assignmentReads, verb) {
		c.Key = control.Secret()
	}
	return c, err
}

// target takes what verb is about from pos, and returns the rest, which only a
// text may use.
func (c *assignmentCommand) target(verb string, pos []string) ([]string, error) {
	switch {
	case verb == "list" && len(pos) == 0:
		return nil, nil
	case len(pos) == 0 && verb == "spawn":
		return nil, fmt.Errorf("spawn says what the session is for: %s or %s", control.RoleResearch, control.RolePlanning)
	case len(pos) == 0:
		return nil, fmt.Errorf("%s names a session, s<n>", verb)
	}
	c.ID = pos[0]
	if len(pos) > 1 && verb != "checkpoint" && verb != "finish" {
		return nil, fmt.Errorf("unexpected arguments")
	}
	return pos[1:], nil
}

// spawning makes c the spawn that f describes. placed says that --initiative was
// given: an empty one is none, and not the caller's own.
func (c *assignmentCommand) spawning(f assignmentFlags, placed bool, in io.Reader) error {
	q := f.spawn
	q.Role, c.ID, q.Work = c.ID, "", words(f.work)
	if f.objective == "-" && f.brief == "-" {
		return fmt.Errorf("standard input gives the objective or the brief, not both")
	}
	var err error
	if q.Objective, err = stdinBody(f.objective, whyFlags{}, in); err != nil {
		return err
	}
	if strings.TrimSpace(q.Objective) == "" {
		return fmt.Errorf("spawn requires --objective: the one problem to solve")
	}
	if f.brief != "" {
		if q.Brief, err = readText(f.brief, in); err != nil {
			return err
		}
	}
	if placed {
		if f.initiative == "none" {
			f.initiative = ""
		}
		q.Initiative = &f.initiative
	}
	c.Assignment = &q
	return nil
}

// saying gives every other verb its text: a checkpoint's or a result's, from
// the arguments or a file, or a why.
func (c *assignmentCommand) saying(verb string, f assignmentFlags, pos []string, in io.Reader) error {
	c.Body = strings.TrimSpace(f.why)
	c.WaitFor = words(f.work)
	switch verb {
	case "list":
		if f.after == "" {
			return nil
		}
		if !control.IsAssignment(f.after) {
			return fmt.Errorf("--after takes the last session of the page before, s<n>")
		}
		c.After = control.Number(f.after)
	case "checkpoint", "finish":
		text := strings.Join(pos, " ")
		if (text == "") == (f.file == "") {
			return fmt.Errorf("%s takes its text once: as an argument, or with --file", verb)
		}
		if text == "-" {
			f.file = "-"
		}
		if f.file != "" {
			var err error
			if text, err = readText(f.file, in); err != nil {
				return err
			}
		}
		if c.Body = strings.TrimSpace(text); c.Body == "" {
			return fmt.Errorf("the text of the %s is empty", verb)
		}
	case "wait":
		if len(c.WaitFor) == 0 && c.Body == "" {
			return fmt.Errorf("wait says what it is for: --for <session or question>,… or --why <text>")
		}
	case "fail":
		if c.Body == "" {
			return fmt.Errorf("fail requires --why")
		}
	case "show":
		if c.full {
			c.Op = control.OpAssignmentGet
		}
	}
	return nil
}

// attachAssignment attaches to the window of the assignment id's session.
func attachAssignment(ctx context.Context, client control.Client, id string, e Env) error {
	out, err := client.Call(ctx, control.Request{Op: control.OpAssignmentGet, ID: id})
	if err != nil {
		return err
	}
	if out.Assignment == nil {
		return fmt.Errorf("the server sent no session")
	}
	as := *out.Assignment
	for _, at := range out.Attempts {
		if at.ID == as.Attempt && at.State != "ended" && at.Window != "" {
			return attachWindow(e, at.Host, at.Window)
		}
	}
	return fmt.Errorf("%s is %s and has no window to join: engine session show %s says where it stands", as.ID, as.State, as.ID)
}
