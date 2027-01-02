package controlcmd

import (
	"cmp"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/dinoderek/engine/internal/control"
)

const initiativeUsage = "usage: engine initiative load <initiative> [--json]   (its brief and the index of its documents, for any session of its repository)\n" +
	"       engine initiative outcomes <initiative> [--json]   (what its plans and their tasks gave)\n" +
	"       engine initiative create --repo <repo> --word <word> --title <text> [--brief-file <path|->]\n" +
	"       engine initiative show <initiative> [--json]\n" +
	"       engine initiative list [--repo <repo>] [--json]\n" +
	"       engine initiative edit <initiative> [--title <text>] [--host <host>] [--version <n>]\n" +
	"       engine initiative brief <initiative> [--version <n>] [--json]   (the brief it has, or had at a version)\n" +
	"       engine initiative brief <initiative> --file <path|-> --version <n>   (replaces it; the version it was read at)\n" +
	"       engine initiative finding <initiative> <text...|->\n" +
	closeUsage +
	"       engine initiative finding <initiative> --show <finding> [--json]   (an open or a closed one)\n" +
	searchUsage +
	recordUsage +
	sessionUsage +
	roundUsage +
	pageUsage +
	"init is short for initiative. Every write takes --request-key <key>.\n" +
	"Any session of the repository may switch a plan's delivery with engine plan preview and engine plan delivery.\n" +
	"Link plans with engine plan create|edit --initiative, --idea, --order, --result and --lesson.\n"

// initiativeCommand is one parsed `engine initiative` command: its request,
// and whether it prints the server's answer as text.
type initiativeCommand struct {
	control.Request
	text bool
}

// initiativeMain is `engine initiative`: an initiative's records.
func initiativeMain(args []string, e Env) int {
	if len(args) == 1 && args[0] == "--help" {
		fmt.Fprint(e.Out, initiativeUsage)
		return 0
	}
	if len(args) > 0 {
		switch args[0] {
		case "session":
			return sessionMain(args[1:], e)
		case "settings":
			return initiativeSettings(args[1:], e)
		case "search":
			return searchMain(args[1:], e)
		case "file", "measure":
			return recordMain(recordsOf{"engine initiative", "an initiative", recordUsage}, args, e)
		case "round", "saved", "ready":
			return roundMain(args, e)
		case "page", "rules", "close", "reopen":
			return pageMain(args, e)
		case "say":
			return Main(append([]string{"tell"}, args[1:]...), e)
		}
	}
	c, err := parseInitiative(args, e.In)
	if err != nil {
		fmt.Fprintf(e.Err, "engine initiative: %v\n%s", err, initiativeUsage)
		return 2
	}
	out, code := callServer(e, "engine initiative", c.Request)
	if code != 0 {
		return code
	}
	switch {
	case !c.text:
		err = writeJSON(e.Out, out)
	case c.Op == "list":
		_, err = io.WriteString(e.Out, initiativeList(out.Items))
	case out.Initiative == nil:
		err = fmt.Errorf("the server sent no initiative")
	case c.Op == control.OpLoad:
		_, err = io.WriteString(e.Out, loadText(out))
	case c.Op == control.OpOutcomes:
		_, err = io.WriteString(e.Out, outcomesText(*out.Initiative))
	case c.Op == control.OpFindingGet:
		var text string
		if text, err = findingText(*out.Initiative); err == nil {
			_, err = io.WriteString(e.Out, text)
		}
	case c.Op == control.OpBrief:
		err = printBrief(e.Out, out.Initiative.Brief)
	default:
		_, err = io.WriteString(e.Out, initiativeText(*out.Initiative))
	}
	if err != nil {
		fmt.Fprintln(e.Err, "engine initiative:", err)
		return 1
	}
	return 0
}

// initiativeFlags are the flags each command takes besides --request-key,
// which only a write does, and --json.
var initiativeFlags = map[string][]string{
	"create": {"repo", "word", "title", "brief-file"}, "show": {}, "load": {}, "outcomes": {}, "list": {"repo"}, "edit": {"title", "host", "version"},
	"brief": {"file", "version"}, "finding": {"close", "show"},
}

func parseInitiative(args []string, in io.Reader) (initiativeCommand, error) {
	var c initiativeCommand
	if len(args) == 0 || initiativeFlags[args[0]] == nil {
		return c, fmt.Errorf("it supports load, outcomes, search, create, show, list, edit, brief, finding, file, measure, say, session, round, saved, ready, page, rules, close, reopen or settings")
	}
	verb := args[0]
	fs := flag.NewFlagSet("engine initiative", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	fs.StringVar(&c.Key, "request-key", "", "")
	c.Item.Kind = control.KindInitiative
	var file *string
	closes := func() error { return nil }
	if verb == "finding" {
		closes = closing(fs, &c.Request)
	}
	for _, name := range initiativeFlags[verb] {
		switch name {
		case "repo":
			fs.StringVar(&c.Item.Repo, name, "", "")
		case "word":
			fs.StringVar(&c.Item.Word, name, "", "")
		case "title":
			fs.StringVar(&c.Item.Title, name, "", "")
		case "host":
			fs.Func(name, "", func(v string) error { c.Item.Host = v; c.Set = append(c.Set, name); return nil })
		case "version":
			fs.Func(name, "", fromOne("version", &c.Version))
		case "close", "show":
			fs.Func(name, "", func(v string) error {
				if c.Op != "" {
					return fmt.Errorf("--close and --show name one finding")
				}
				c.Op = map[string]string{"close": control.OpFindingClose, "show": control.OpFindingGet}[name]
				return fromOne(name, &c.After)(v)
			})
		default:
			fs.Func(name, "", func(v string) error { file = &v; return nil })
		}
	}
	flags, pos := splitFlags(args[1:])
	if err := cmp.Or(fs.Parse(flags), closes()); err != nil {
		return c, err
	}
	if verb != "create" && verb != "list" {
		if len(pos) == 0 {
			return c, fmt.Errorf("%s names an initiative", verb)
		}
		c.ID, pos = pos[0], pos[1:]
	}
	if file != nil {
		body, err := readText(*file, in)
		if err != nil {
			return c, err
		}
		c.Item.Body = body
	}
	if err := c.operation(verb, file != nil, &pos, in); err != nil {
		return c, err
	}
	if len(pos) > 0 {
		return c, fmt.Errorf("unexpected arguments")
	}
	return c, c.key(*asJSON)
}

// fromOne reads a flag that takes a number from 1.
func fromOne(name string, into *int) func(string) error {
	return func(v string) error {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return fmt.Errorf("--%s takes a number, from 1", name)
		}
		*into = n
		return nil
	}
}

// key gives a write its request key, and says whether a read prints text.
func (c *initiativeCommand) key(asJSON bool) error {
	if !slices.Contains([]string{"list", control.OpInitiative, control.OpBrief, control.OpLoad, control.OpOutcomes, control.OpFindingGet}, c.Op) {
		c.Key = cmp.Or(c.Key, control.Secret())
		return nil
	}
	c.text = !asJSON
	if c.Key != "" {
		return fmt.Errorf("only a write takes --request-key")
	}
	return nil
}

// operation makes c the request of verb, taking a finding's text from pos.
func (c *initiativeCommand) operation(verb string, replaces bool, pos *[]string, in io.Reader) error {
	switch verb {
	case "create":
		c.Op = "create"
		if c.Item.Repo == "" || c.Item.Word == "" || c.Item.Title == "" {
			return fmt.Errorf("create requires --repo, --word and --title")
		}
	case "show":
		c.Op, c.Item = control.OpInitiative, control.Item{}
	case "load":
		c.Op, c.Item = control.OpLoad, control.Item{}
	case "outcomes":
		c.Op, c.Item = control.OpOutcomes, control.Item{}
	case "list":
		c.Op, c.State, c.ID, c.Item = "list", control.KindInitiative, c.Item.Repo, control.Item{}
	case "edit":
		c.Op = "edit"
		if c.Item.Title != "" {
			c.Set = append(c.Set, "title")
		}
		if len(c.Set) == 0 {
			return fmt.Errorf("edit requires --title or --host; engine initiative brief changes the brief")
		}
	case "brief":
		c.Op = control.OpBrief
		if !replaces {
			c.Item = control.Item{}
			return nil
		}
		c.Op, c.Set = "edit", []string{"body"}
		if c.Version == 0 {
			return fmt.Errorf("replacing the brief requires --version, the version it was read at")
		}
	case "finding":
		c.Item = control.Item{}
		if c.Op != "" { // --close or --show
			return nil
		}
		c.Op = control.OpFinding
		text := strings.Join(*pos, " ")
		*pos = nil
		if text == "-" {
			var err error
			if text, err = readText("-", in); err != nil {
				return err
			}
		}
		if c.Body = strings.TrimSpace(text); c.Body == "" {
			return fmt.Errorf("a finding says what was found")
		}
	}
	return nil
}

// linkFlags reads a plan's place in an initiative: --initiative, --idea,
// --order, --result and --lesson, on plan create, edit and finish. The
// function it returns, run after parsing, builds the request's link, and
// takes --result over from the requests of integrateFlags.
func linkFlags(fs *flag.FlagSet, r *control.Request) func() error {
	var link control.InitiativeLink
	plan := r.Item.Kind == "plan" && (r.Op == "create" || r.Op == "edit")
	if plan {
		fs.StringVar(&link.ID, "initiative", "", "")
		fs.BoolVar(&link.Idea, "idea", false, "")
		fs.Func("order", "", fromOne("order", &link.Order))
	}
	if plan || r.Op == control.OpPlanFinish {
		fs.StringVar(&link.Lesson, "lesson", "", "")
	}
	return func() error {
		if !plan && r.Op != control.OpPlanFinish {
			return nil
		}
		link.Result, r.Result = r.Result, ""
		set := false
		fs.Visit(func(f *flag.Flag) { set = set || linkFlagFields[f.Name] })
		if !set {
			return nil
		}
		if r.Op == "create" && link.ID == "" {
			return fmt.Errorf("--idea, --order, --result and --lesson go with --initiative")
		}
		r.Item.Initiative = &link
		return nil
	}
}

// linkFlagFields are linkFlags' flags, each named as the field it sets.
var linkFlagFields = map[string]bool{"initiative": true, "idea": true, "order": true, "result": true, "lesson": true}

// initiativeList is `engine initiative list`: the open ones first.
func initiativeList(items []control.Item) string {
	if len(items) == 0 {
		return "No initiatives.\n"
	}
	items = slices.Clone(items)
	slices.SortStableFunc(items, func(a, b control.Item) int {
		return cmp.Compare(btoi(a.State == control.InitiativeClosed), btoi(b.State == control.InitiativeClosed))
	})
	var b strings.Builder
	for _, it := range items {
		fmt.Fprintf(&b, "%s  %s — %s\n", cmp.Or(it.Name, it.ID), summaryText(it.Title), it.State)
	}
	return b.String()
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

func printBrief(w io.Writer, b *control.Brief) error {
	if b == nil {
		return fmt.Errorf("the server sent no brief")
	}
	_, err := io.WriteString(w, markdownText(b.Body))
	return err
}

// markdownText keeps a brief's lines, out of the terminal's control
// sequences, and ends it with one line break.
func markdownText(body string) string {
	return strings.TrimRight(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, body), "\n") + "\n"
}

// initiativeText is `engine initiative show`.
func initiativeText(v control.InitiativeView) string {
	var b strings.Builder
	state := v.Item.State
	if v.Item.Deleted != nil {
		state += ", deleted"
	}
	fmt.Fprintf(&b, "%s  %s — %s (version %d)\n\nBrief", cmp.Or(v.Item.Name, v.Item.ID), summaryText(v.Item.Title), state, v.Item.Version)
	if n := len(v.Briefs); n > 0 && v.Item.Body != "" {
		at := v.Briefs[n-1]
		fmt.Fprintf(&b, " (%d words, since version %d, %s)\n\n%s", at.Words, at.Version, at.At.UTC().Format("02 Jan 2006 15:04 UTC"), markdownText(v.Item.Body))
	} else {
		b.WriteString("\n   None.\n")
	}
	printMeasures(&b, v)
	b.WriteString("\nPlans, in order\n")
	names := map[string]string{}
	for _, p := range v.Plans {
		names[p.ID] = cmp.Or(p.Name, p.ID)
		printInitiativePlan(&b, p)
	}
	if len(v.Plans) == 0 {
		b.WriteString("   None.\n")
	}
	b.WriteString("\nRunning\n")
	printPlanRows(&b, v.Running)
	b.WriteString("\nWaiting\n")
	printPlanRows(&b, v.Waiting)
	if len(v.Unrecorded) > 0 {
		b.WriteString("\nEnded without a result or a lesson\n")
		for _, id := range v.Unrecorded {
			fmt.Fprintf(&b, "   %s — record them with engine plan edit %s --result <text> --lesson <text>\n", names[id], id)
		}
	}
	b.WriteString("\nOpen findings\n")
	for _, f := range v.Findings {
		fmt.Fprintf(&b, "   %d  %s (%s, %s)\n", f.ID, summaryText(f.Text), cmp.Or(f.Item, f.By), f.At.UTC().Format("02 Jan 2006"))
	}
	if len(v.Findings) == 0 {
		b.WriteString("   None.\n")
	}
	b.WriteString(pageText(v))
	if v.Round != nil {
		b.WriteString("\nLast round\n" + roundText(*v.Round))
	}
	for _, k := range v.Planning {
		b.WriteString("\nPlanning " + k.Plan + "\n" + sessionText(k))
	}
	if v.Kept != nil {
		b.WriteString("\nSession\n" + sessionText(*v.Kept))
	}
	return b.String()
}

func printInitiativePlan(b *strings.Builder, p control.InitiativePlan) {
	state := cmp.Or(p.Status, p.State)
	switch {
	case p.Idea:
		state = "idea"
	case p.State == control.StateCancelled:
		state = control.StateWord(p.State)
	}
	fmt.Fprintf(b, "   %d. %s  %s — %s\n", p.Order, cmp.Or(p.Name, p.ID), summaryText(p.Title), state)
	for _, line := range [][2]string{{"Dropped", p.Dropped}, {"Result", p.Result}, {"Lesson", p.Lesson}, {"PR", p.PR}} {
		if line[1] != "" {
			fmt.Fprintf(b, "      %s: %s\n", line[0], summaryText(line[1]))
		}
	}
}
