package controlcmd

import (
	"cmp"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/dinoderek/engine/internal/control"
)

const pageUsage = "       engine initiative page <initiative> [--version <n>] [--json]   (the text of its page for people without engine)\n" +
	"       engine initiative page <initiative> [--file <path|->] [--version <n>] [--path <path in the repository>]   (sets it; --version is the one it was read at; an empty --path= has no page)\n" +
	"       engine initiative page <initiative> --write   (writes the page into this worktree, and records first what anyone else changed there)\n" +
	"       engine initiative rules <initiative> <text...|->   (where in the permanent docs each lasting rule is)\n" +
	"       engine initiative close <initiative> [--yes]   (operator only: lists what stands in the way; --yes closes in spite of all but open plans)\n" +
	"       engine initiative reopen <initiative>   (operator only)\n"

// pageCommand is one parsed command on an initiative's page, its lasting
// rules or its close.
type pageCommand struct {
	control.Request
	json, write bool
}

// pageMain is `engine initiative page`, `rules`, `close` and `reopen`.
func pageMain(args []string, e Env) int {
	c, err := parsePage(args, e.In)
	if err != nil {
		fmt.Fprintf(e.Err, "engine initiative: %v\n%s", err, pageUsage)
		return 2
	}
	out, code := callServer(e, "engine initiative", c.Request)
	if code != 0 {
		return code
	}
	v := out.Initiative
	switch {
	case v == nil:
		err = fmt.Errorf("the server sent no initiative")
	case c.write:
		err = writePage(e, *v)
	case c.json:
		err = writeJSON(e.Out, v.Page)
	case c.Op == control.OpPage && (v.Page == nil || v.Page.Text == ""):
		err = fmt.Errorf("the page of %s has no text", c.ID)
	case c.Op == control.OpPage:
		_, err = io.WriteString(e.Out, v.Page.Text)
	case c.Op == control.OpRules:
		_, err = fmt.Fprintf(e.Out, "Recorded for %s.\n", v.Item.ID)
	default:
		_, err = io.WriteString(e.Out, changedText(c.Op, *v))
	}
	if err != nil {
		fmt.Fprintln(e.Err, "engine initiative:", err)
		return 1
	}
	return 0
}

func parsePage(args []string, in io.Reader) (pageCommand, error) {
	verb := args[0]
	c := pageCommand{Request: control.Request{Op: map[string]string{"page": control.OpPage, "rules": control.OpRules,
		"close": control.OpClose, "reopen": control.OpInitiativeReopen}[verb]}}
	fs := flag.NewFlagSet("engine initiative "+verb, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&c.Key, "request-key", "", "")
	var change control.InitiativeChange
	var file string
	switch verb {
	case "page":
		fs.BoolVar(&c.json, "json", false, "")
		fs.BoolVar(&c.write, "write", false, "")
		fs.StringVar(&file, "file", "", "")
		fs.Func("path", "", func(v string) error { change.Path = &v; return nil })
		fs.Func("version", "", fromOne("version", &c.Version))
	case "close":
		fs.BoolVar(&change.Yes, "yes", false, "")
	}
	flags, pos := splitFlags(args[1:])
	if err := fs.Parse(flags); err != nil {
		return c, err
	}
	if len(pos) == 0 {
		return c, fmt.Errorf("%s names an initiative", verb)
	}
	c.ID, pos = pos[0], pos[1:]
	if verb == "rules" {
		c.Body, pos = strings.Join(pos, " "), nil
	}
	if len(pos) > 0 {
		return c, fmt.Errorf("unexpected arguments")
	}
	if c.Body == "-" || file != "" {
		text, err := readText(cmp.Or(file, c.Body), in)
		if err != nil {
			return c, err
		}
		if file == "" {
			c.Body = text
		} else {
			change.Text = &text
		}
	}
	return c, c.complete(verb, change)
}

// complete makes a page command that sets something an edit, and gives each
// write its key.
func (c *pageCommand) complete(verb string, change control.InitiativeChange) error {
	sets := change.Path != nil || change.Text != nil
	switch {
	case verb == "rules" && strings.TrimSpace(c.Body) == "":
		return fmt.Errorf("rules says where in the permanent docs each lasting rule is")
	case c.write && (sets || c.json || c.Version != 0):
		return fmt.Errorf("--write goes alone")
	case sets && c.json:
		return fmt.Errorf("--json goes with a read")
	case change.Path != nil && change.Text == nil && c.Version != 0:
		return fmt.Errorf("--version goes with --file or a read")
	case sets:
		c.Op = control.OpPageEdit
	case c.Op == control.OpPage:
		if c.Key != "" {
			return fmt.Errorf("only a write takes --request-key")
		}
		return nil
	}
	if c.Op == control.OpPageEdit || c.Op == control.OpClose {
		c.Change = &change
	}
	c.Key = cmp.Or(c.Key, control.Secret())
	return nil
}

// changedText is what a page's edit, a close or a reopening did.
func changedText(op string, v control.InitiativeView) string {
	var b strings.Builder
	if op != control.OpPageEdit {
		fmt.Fprintf(&b, "%s is %s.\n", cmp.Or(v.Item.Name, v.Item.ID), v.Item.State)
	}
	if op == control.OpClose && v.Closed != nil {
		b.WriteString(spiteText(*v.Closed))
	}
	for _, n := range v.Notes {
		fmt.Fprintln(&b, "   "+summaryText(n))
	}
	if op == control.OpClose && v.Rules != nil {
		fmt.Fprintln(&b, "   "+v.Rules.By+" says of the lasting rules: "+summaryText(v.Rules.Text))
	}
	return b.String()
}

// spiteText is what stood in the way of c, a line each.
func spiteText(c control.Closing) string {
	var b strings.Builder
	for _, s := range c.Spite {
		fmt.Fprintln(&b, "   In spite of: "+summaryText(s))
	}
	return b.String()
}

// pageText is an initiative's page, lasting rules and close as `engine
// initiative show` prints them, or "" when it has none.
func pageText(v control.InitiativeView) string {
	var b strings.Builder
	if p := v.Page; p != nil {
		text := "no text yet"
		if p.Version > 0 {
			text = fmt.Sprintf("version %d, %d words, %s", p.Version, p.Words, p.At.UTC().Format("02 Jan 2006 15:04 UTC"))
		}
		fmt.Fprintf(&b, "\nPage for people without engine\n   %s — %s\n", cmp.Or(p.Path, "no path, so it is written nowhere"), text)
	}
	if r := v.Rules; r != nil {
		fmt.Fprintf(&b, "\nLasting rules, in the permanent docs (%s, %s)\n   %s\n", r.By, r.At.UTC().Format("02 Jan 2006"), summaryText(r.Text))
	}
	if c := v.Closed; c != nil {
		fmt.Fprintf(&b, "\nClosed %s\n", c.At.UTC().Format("02 Jan 2006 15:04 UTC"))
		b.WriteString(spiteText(*c))
		if c.Removal != "" {
			fmt.Fprintf(&b, "   %s removes its page, once you approve and run it\n", c.Removal)
		}
	}
	return b.String()
}
