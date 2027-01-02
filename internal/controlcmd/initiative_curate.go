package controlcmd

import (
	"cmp"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hosts"
)

const closeUsage = "       engine initiative finding <initiative> --close <finding> [--why <text>] [--file <name> --version <n> | --brief <version>]\n" +
	"         (--why says what settled it, and --file or --brief the saved document or brief that holds it now)\n"

const supersedeUsage = "       engine initiative file supersede <initiative> <name> --version <n> --by <name> --by-version <n> --why <text>\n" +
	"         (marks a document as outdated: the index names the one to read instead, and a search leaves it out.\n" +
	"          Both versions are the latest, as they were read; file get still reads it)\n" +
	"       engine initiative file unsupersede <initiative> <name> --mark <number> --why <text>   (undoes that mark)\n" +
	"       engine initiative file superseded <initiative> [--json]   (every mark it had, with who made or undid it, and why)\n"

// closing reads what closes a finding besides its number: --why, --file with
// --version, and --brief. The function it returns, run after parsing, builds
// the request's resolution.
func closing(fs *flag.FlagSet, r *control.Request) func() error {
	var given control.Resolution
	var file string
	var version, brief int
	fs.StringVar(&given.Why, "why", "", "")
	fs.StringVar(&file, "file", "", "")
	fs.Func("version", "", fromOne("version", &version))
	fs.Func("brief", "", fromOne("brief", &brief))
	return func() error {
		switch {
		case (file == "") != (version == 0):
			return fmt.Errorf("--file and --version name a saved document together")
		case file != "" && brief != 0:
			return fmt.Errorf("a finding closes with one piece of evidence: --file or --brief")
		case file != "":
			given.Evidence = &control.SourceRef{Kind: control.SourceDocument, Name: file, Version: version}
		case brief != 0:
			given.Evidence = &control.SourceRef{Kind: control.SourceBrief, Version: brief}
		}
		if given == (control.Resolution{}) {
			return nil
		}
		if r.Op != control.OpFindingClose {
			return fmt.Errorf("--why, --file, --version and --brief go with --close")
		}
		r.Resolution = &given
		return nil
	}
}

// parseCuration makes c the request of verb, supersede or unsupersede.
func (c *recordCommand) parseCuration(fs *flag.FlagSet, verb string) {
	s := &control.SupersedeRequest{}
	c.req.Supersede = s
	fs.StringVar(&s.Why, "why", "", "")
	if verb == "unsupersede" {
		c.req.Op = control.OpFileUnsupersede
		fs.Func("mark", "", fromOne("mark", &s.Mark))
		return
	}
	c.req.Op = control.OpFileSupersede
	fs.Func("version", "", fromOne("version", &c.req.Version))
	fs.StringVar(&s.With, "by", "", "")
	fs.Func("by-version", "", fromOne("by-version", &s.WithVersion))
}

// curated refuses a command of parseCuration that lacks a flag.
func (c recordCommand) curated() error {
	s := c.req.Supersede
	switch {
	case s == nil:
	case c.req.Op == control.OpFileUnsupersede && (s.Mark == 0 || strings.TrimSpace(s.Why) == ""):
		return fmt.Errorf("unsupersede requires --mark and --why")
	case c.req.Op == control.OpFileSupersede && (c.req.Version == 0 || s.With == "" || s.WithVersion == 0 || strings.TrimSpace(s.Why) == ""):
		return fmt.Errorf("supersede requires --version, --by, --by-version and --why")
	}
	return nil
}

// at is a file's name with the version that was named, and the one it has now
// if that is another.
func at(name string, version, latest int) string {
	out := fmt.Sprintf("%s version %d", summaryText(unordered(name)), version)
	if latest != version {
		out += fmt.Sprintf(" (now version %d)", latest)
	}
	return out
}

// supersededText is the label of a superseded document, "" for any other.
func supersededText(r *control.Replacement) string {
	if r == nil {
		return ""
	}
	out := "superseded by " + at(r.Name, r.Version, r.Latest)
	if r.Final != "" {
		out += fmt.Sprintf(", itself superseded: read %s version %d", summaryText(unordered(r.Final)), r.FinalVersion)
	}
	return out
}

// marksText is `engine initiative file superseded`.
func marksText(marks []control.Supersession) string {
	if len(marks) == 0 {
		return "No document was marked superseded.\n"
	}
	named := func(name string, version int) string {
		if name == "" {
			return "a hidden document"
		}
		return fmt.Sprintf("%s version %d", summaryText(unordered(name)), version)
	}
	who := func(by, item string, at time.Time) string {
		if item != "" {
			by += " of " + item
		}
		return summaryText(by) + ", " + at.UTC().Format("02 Jan 2006")
	}
	var b strings.Builder
	for _, m := range marks {
		fmt.Fprintf(&b, "%d  %s, superseded by %s — %s\n   %s (%s)\n", m.ID, named(m.Name, m.Version), named(m.With, m.WithVersion), markState(m.State),
			summaryText(m.Why), who(m.By, m.Item, m.At))
		if u := m.Undone; u != nil {
			fmt.Fprintf(&b, "   Undone: %s (%s)\n", summaryText(u.Why), who(u.By, u.Item, u.At))
		}
	}
	return b.String()
}

func markState(state string) string {
	switch state {
	case control.MarkOutdated:
		return "outdated: the document has a later version, which is not marked"
	case control.MarkLapsed:
		return "without effect while a document is hidden"
	}
	return state
}

// resolutionText is how finding f was closed, "" for one that is open or was
// closed without a record of it.
func resolutionText(initiative string, r *control.Resolution) string {
	if r == nil {
		return ""
	}
	out := "\nClosed by " + summaryText(r.By)
	if r.Item != "" {
		out += " of " + r.Item
	}
	out += ": " + cmp.Or(summaryText(r.Why), "no reason was given") + "\n"
	e := r.Evidence
	switch {
	case e == nil:
		return out + "Evidence: none was named\n"
	case e.Hidden:
		return out + "Evidence: a document that is hidden now\n"
	case e.Kind == control.SourceBrief:
		return out + fmt.Sprintf("Evidence: %s\n   engine initiative brief %s --version %d\n", at("the brief,", e.Version, e.Latest), initiative, e.Version)
	}
	return out + fmt.Sprintf("Evidence: %s\n   %s\n", at(e.Name, e.Version, e.Latest), readFile(initiative, e.Name, e.Version))
}

// readFile is the command that reads a version of a document. After -- a name
// that looks like a flag is still a name.
func readFile(initiative, name string, version int) string {
	return fmt.Sprintf("engine initiative file get %s --version %d -- %s", initiative, version, hosts.ShellWord(name))
}
