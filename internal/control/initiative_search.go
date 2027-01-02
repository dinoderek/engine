package control

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"modernc.org/sqlite"
)

// OpSearch ranks an initiative's evidence for a query, a page at a time, and
// OpFindingGet reads the finding that the request's After numbers.
const (
	OpSearch     = "initiative-search"
	OpFindingGet = "initiative-finding-get"
)

// The bounds of a search and its reply.
const (
	SearchLimit     = 10
	MaxSearchLimit  = 50
	searchQueryMax  = 300 // characters
	searchTermsMax  = 16
	searchExcerpt   = 240 // characters, as a title's
	cursorDigest    = 12
	searchOffsetMax = 1 << 30
	// searchTextMax bounds the text that one page's excerpts are cut from.
	searchTextMax = 64 << 20
)

// Why a search is refused with HTTP 409. The first asks for it again without
// its cursor, and the second later.
const (
	ReasonSearchChanged     = "search-changed"
	ReasonSearchUnavailable = "search-unavailable"
)

// SearchKinds are the kinds of evidence a search finds.
var SearchKinds = []string{"brief", "document", "finding", "plan", "task"}

// SearchRequest is an OpSearch's. Every word of Query must match, as text.
type SearchRequest struct {
	Query string `json:"query"`
	// Kind keeps one of SearchKinds; "" is all.
	Kind string `json:"kind,omitempty"`
	// Limit is the most hits of the page; 0 is SearchLimit.
	Limit int `json:"limit,omitempty"`
	// Superseded includes the files that another supersedes, last.
	Superseded bool `json:"superseded,omitempty"`
	// After is the Next of the page before, for the same query, kind and choice.
	After string `json:"after,omitempty"`
}

// SearchResult is one page of hits, the best first.
type SearchResult struct {
	Initiative InitiativeRef `json:"initiative"`
	// Complete is false while the index lacks evidence or its latest text, so
	// that a hit may be missing.
	Complete bool `json:"complete"`
	// Omits says that the initiative has superseded files, which a search for
	// files left out.
	Omits bool        `json:"omits_superseded,omitempty"`
	Hits  []SearchHit `json:"hits"`
	// Next reads the next page; "" says there is none.
	Next string `json:"next,omitempty"`
}

// SearchHit is one source. ID is an item's, a file's name or a finding's
// number. Version is the one that matched, of a brief, a file or an item.
type SearchHit struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Title   string `json:"title,omitempty"`
	Version int    `json:"version,omitempty"`
	Status  string `json:"status"`
	// Excerpt is one line of plain text, near a match when the text has one.
	Excerpt string `json:"excerpt,omitempty"`
	// Superseded names what to read instead of a superseded file.
	Superseded *Replacement `json:"superseded,omitempty"`
}

// searchField refuses a search on any other operation, and OpSearch without one.
func searchField(r Request) error {
	if (r.Search != nil) != (r.Op == OpSearch) {
		return problem(400, "%s takes a query, and no other operation does", OpSearch)
	}
	return nil
}

// searchTerms are the distinct words of a query. What holds no letter or digit
// is no word: the index keeps none. Only ASCII is in lower case: of the rest,
// the index alone knows which letters it holds for one.
func searchTerms(query string) ([]string, error) {
	if n := utf8.RuneCountInString(query); n > searchQueryMax {
		return nil, problem(400, "a search has %d characters: at most %d fit", n, searchQueryMax)
	}
	var terms []string
	for _, word := range strings.FieldsFunc(query, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		word = strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' {
				r += 'a' - 'A'
			}
			return r
		}, word)
		if strings.ContainsFunc(word, func(r rune) bool { return unicode.In(r, unicode.L, unicode.N, unicode.Co) }) && !slices.Contains(terms, word) {
			terms = append(terms, word)
		}
	}
	if len(terms) == 0 || len(terms) > searchTermsMax {
		return nil, problem(400, "a search takes 1–%d different words with a letter or a digit, not %d", searchTermsMax, len(terms))
	}
	return terms, nil
}

func (s Service) searchInitiative(tx *Tx, in Item, r SearchRequest) (Response, error) {
	terms, err := searchTerms(r.Query)
	if err != nil {
		return Response{}, err
	}
	if r.Kind != "" && !slices.Contains(SearchKinds, r.Kind) {
		return Response{}, problem(400, "a search's kind is one of %s", strings.Join(SearchKinds, ", "))
	}
	if r.Limit < 0 || r.Limit > MaxSearchLimit {
		return Response{}, problem(400, "a search returns 1–%d hits", MaxSearchLimit)
	}
	q := knowledgeSearch{Terms: terms, Kind: r.Kind, Limit: cmp.Or(r.Limit, SearchLimit), Text: searchTextMax, Superseded: r.Superseded}
	asked := fingerprint([]any{in.ID, terms, r.Kind, r.Superseded})[:cursorDigest]
	if r.After != "" {
		if q.Offset, q.State, err = readCursor(r.After, asked); err != nil {
			return Response{}, err
		}
	}
	page, err := tx.knowledgeMatches(in, q)
	if err != nil {
		return Response{}, s.searchProblem(err)
	}
	out := SearchResult{Initiative: *refTo(tx, in), Complete: page.Complete, Omits: page.Omits, Hits: []SearchHit{}}
	for _, h := range page.Hits {
		hit := SearchHit{Kind: h.Kind, ID: h.Name, Title: shorten(plain(h.Title)), Version: h.Version, Status: cmp.Or(h.Status, "current"), Excerpt: h.Excerpt, Superseded: h.Superseded}
		if h.Kind == "document" {
			hit.Title = "" // its name
		}
		out.Hits = append(out.Hits, hit)
	}
	if page.Next > 0 {
		out.Next = fmt.Sprintf("%d.%s.%s", page.Next, asked, page.State)
	}
	return Response{Search: &out}, nil
}

// readCursor is the offset and the state in a cursor that the search asked
// wrote.
func readCursor(cursor, asked string) (int, string, error) {
	parts := strings.Split(cursor, ".")
	offset, err := strconv.Atoi(parts[0])
	if err != nil || len(parts) != 3 || offset < 1 || offset > searchOffsetMax || len(parts[2]) != cursorDigest {
		return 0, "", problem(400, "not a cursor of a search: leave it out to start again")
	}
	if parts[1] != asked {
		return 0, "", problem(400, "this cursor is of another search: it continues only the same words, kind and --include-superseded in the same initiative")
	}
	return offset, parts[2], nil
}

// searchProblem is what the caller learns of err. Neither it nor the log
// repeats an index error's text, which can quote the query or a source.
func (s Service) searchProblem(err error) error {
	switch {
	case errors.Is(err, errKnowledgeMoved):
		return &Problem{Status: 409, Reason: ReasonSearchChanged, Message: "the evidence changed since that page: search again without the cursor"}
	case errors.Is(err, errKnowledgeOffline):
		return &Problem{Status: 409, Reason: ReasonSearchUnavailable, Message: "the server has no search index open yet: search again in a minute"}
	case !errors.Is(err, errKnowledgeSearch):
		return err
	}
	cause := "no SQLite error"
	if e, ok := errors.AsType[*sqlite.Error](err); ok {
		cause = fmt.Sprintf("SQLite error %d", e.Code())
	}
	s.logf("knowledge search failed: %s", cause)
	return &Problem{Status: 409, Reason: ReasonSearchUnavailable, Message: "the search index cannot be read (" + cause + "): nothing was searched"}
}

// readFinding is the finding id of item, closed ones too.
func readFinding(tx *Tx, item Item, id int) (Response, error) {
	f, ok := tx.InitiativeFinding(id)
	if !ok || f.Initiative != item.ID {
		return Response{}, problem(404, "%s has no finding %d", item.ID, id)
	}
	return Response{Initiative: &InitiativeView{Item: unbriefed(tx, item), Findings: []InitiativeFinding{tx.resolved(item, f)}}}, nil
}
