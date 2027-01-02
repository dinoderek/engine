package controlcmd

import (
	"cmp"
	"flag"
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/dinoderek/engine/internal/control"
)

const searchUsage = "       engine initiative search <initiative> <word...> [--kind brief|document|finding|plan|task] [--limit <n>] [--after <cursor>] [--include-superseded] [--json]\n" +
	"         (its evidence that holds every word, the best first, 10 hits or --limit up to 50, each with the command that reads it;\n" +
	"          --after takes the cursor a page ends with, for the same words, kind and --include-superseded, which adds the\n" +
	"          documents that another supersedes, last; -- goes before a word that starts with --)\n"

const searchExample = "For example: engine initiative search n5 cache eviction --kind document\n"

// searchHit is a hit with the command that reads its source.
type searchHit struct {
	control.SearchHit
	Read string `json:"read"`
}

// searchPage is what `engine initiative search` prints, as JSON or as text.
type searchPage struct {
	control.SearchResult
	Hits []searchHit `json:"hits"`
}

// searchMain is `engine initiative search`: one page, never the ones after it.
func searchMain(args []string, e Env) int {
	if len(args) == 1 && args[0] == "--help" {
		fmt.Fprint(e.Out, "usage:\n"+searchUsage+searchExample)
		return 0
	}
	r, asJSON, err := parseSearch(args)
	if err != nil {
		fmt.Fprintf(e.Err, "engine initiative search: %v\nusage:\n%s", err, searchUsage)
		return 2
	}
	out, code := callServer(e, "engine initiative search", r)
	if code != 0 {
		return code
	}
	if out.Search == nil {
		fmt.Fprintln(e.Err, "engine initiative search: the server sent no result")
		return 1
	}
	page := searchPage{SearchResult: *out.Search, Hits: []searchHit{}}
	for _, h := range out.Search.Hits {
		page.Hits = append(page.Hits, searchHit{h, readCommand(page.Initiative.ID, h)})
	}
	if asJSON {
		err = writeJSON(e.Out, page)
	} else {
		_, err = io.WriteString(e.Out, searchText(page))
	}
	if err != nil {
		fmt.Fprintln(e.Err, "engine initiative search:", err)
		return 1
	}
	return 0
}

func parseSearch(args []string) (control.Request, bool, error) {
	s := &control.SearchRequest{}
	r := control.Request{Op: control.OpSearch, Search: s}
	fs := flag.NewFlagSet("engine initiative search", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	fs.StringVar(&s.Kind, "kind", "", "")
	fs.StringVar(&s.After, "after", "", "")
	fs.Func("limit", "", fromOne("limit", &s.Limit))
	fs.BoolVar(&s.Superseded, "include-superseded", false, "")
	flags, pos := splitFlags(args, "--include-superseded")
	if err := fs.Parse(flags); err != nil {
		return r, false, err
	}
	if len(pos) < 2 {
		return r, false, fmt.Errorf("it takes an initiative and the words to find")
	}
	r.ID, s.Query = pos[0], strings.Join(pos[1:], " ")
	return r, *asJSON, nil
}

// readCommand is the command that prints the source of h, at the version that
// matched where it has versions, as one safe shell line.
func readCommand(initiative string, h control.SearchHit) string {
	switch h.Kind {
	case "brief":
		if h.Excerpt == "" { // it has no text yet
			return "engine initiative load " + initiative
		}
		return fmt.Sprintf("engine initiative brief %s --version %d", initiative, h.Version)
	case "document":
		return readFile(initiative, h.ID, h.Version)
	case "finding":
		return fmt.Sprintf("engine initiative finding %s --show %s", initiative, h.ID)
	}
	return fmt.Sprintf("engine %s show %s", h.Kind, h.ID)
}

// unordered is a file name without the marks that reorder what a terminal
// shows. The command that reads the file needs them.
func unordered(name string) string {
	return strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, name)
}

func searchText(p searchPage) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  %s\n", cmp.Or(p.Initiative.Name, p.Initiative.ID), summaryText(p.Initiative.Title))
	for _, h := range p.Hits {
		fmt.Fprintf(&b, "\n%s %s", h.Kind, summaryText(unordered(h.ID)))
		if h.Title != "" {
			fmt.Fprintf(&b, "  %s", summaryText(h.Title))
		}
		version := ""
		if h.Version > 0 {
			version = fmt.Sprintf(", version %d", h.Version)
		}
		fmt.Fprintf(&b, " — %s%s\n", h.Status, version)
		if h.Superseded != nil {
			fmt.Fprintf(&b, "   %s\n", supersededText(h.Superseded))
		}
		if h.Excerpt != "" {
			fmt.Fprintf(&b, "   %s\n", summaryText(h.Excerpt))
		}
		fmt.Fprintf(&b, "   %s\n", h.Read)
	}
	switch {
	case len(p.Hits) > 0:
	case p.Complete:
		b.WriteString("\nNothing holds every word.\n")
	default:
		b.WriteString("\nNothing found so far.\n")
	}
	if len(p.Hits) == 0 && p.Omits {
		b.WriteString("Superseded documents were left out: --include-superseded searches them too.\n")
	}
	if p.Next != "" {
		fmt.Fprintf(&b, "\nMore: the same search with --after %s\n", p.Next)
	}
	if !p.Complete {
		b.WriteString("\nIncomplete: the index is catching up or cannot read a file, so evidence may be missing. Search again in a minute.\n")
	}
	return b.String()
}

// findingText is `engine initiative finding --show`.
func findingText(v control.InitiativeView) (string, error) {
	if len(v.Findings) != 1 {
		return "", fmt.Errorf("the server sent no finding")
	}
	f := v.Findings[0]
	state := "open"
	if !f.Closed.IsZero() {
		state = "closed " + f.Closed.UTC().Format("02 Jan 2006")
	}
	return fmt.Sprintf("Finding %d of %s — %s (%s, %s)\n\n%s%s", f.ID, cmp.Or(v.Item.Name, v.Item.ID), state,
		summaryText(cmp.Or(f.Item, f.By)), f.At.UTC().Format("02 Jan 2006"), markdownText(f.Text),
		resolutionText(v.Item.ID, f.Resolution)), nil
}
