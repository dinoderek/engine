package control

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestAQueryIsItsDistinctWords(t *testing.T) {
	t.Parallel()
	for query, want := range map[string][]string{
		" Cache\tcache  CACHE\nsize ":               {"cache", "size"},
		"ÉCLAIR Größe 東京 ٣":                         {"Éclair", "größe", "東京", "٣"},
		`foo_bar x.y-z "a*" NOT title:b`:            {"foo_bar", "x.y-z", `"a*"`, "not", "title:b"},
		"&& a || ( ) 'b' ; -- \x00 \x1b!":           {"a", "'b'"},
		"":                                          nil,
		"&& ** \"\"":                                nil,
		strings.Repeat("a ", 150):                   {"a"},
		strings.Repeat("a", 301):                    nil,
		strings.Repeat("é", 300):                    {strings.Repeat("é", 300)},
		"1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17": nil,
	} {
		got, err := searchTerms(query)
		var p *Problem
		if !slices.Equal(got, want) || (want == nil) != (errors.As(err, &p) && p.Status == 400) {
			t.Errorf("%q: %q, %v", query, got, err)
		}
	}
}

func TestACursorContinuesOnlyItsSearch(t *testing.T) {
	t.Parallel()
	state := strings.Repeat("s", cursorDigest)
	if offset, got, err := readCursor("20.asked."+state, "asked"); offset != 20 || got != state || err != nil {
		t.Errorf("%d %q %v", offset, got, err)
	}
	for _, cursor := range []string{"x", "20", "0.asked." + state, "-1.asked." + state, "99999999999999999999.asked." + state, "20.asked", "20.asked.short", "20.asked." + state + ".x", "20.other." + state} {
		if _, _, err := readCursor(cursor, "asked"); err == nil {
			t.Errorf("%q was read", cursor)
		}
	}
}

// searchCase is an initiative with evidence of every kind.
type searchCase struct {
	t          *testing.T
	s          Service
	repo, in   Item
	plan, task Item
}

func newSearchCase(t *testing.T) *searchCase {
	t.Helper()
	c := &searchCase{t: t, s: service(t)}
	c.repo, _ = repoPlan(t, c.s)
	c.in = newInitiative(t, c.s, c.repo.ID)
	c.plan = newPlanIn(t, c.s, op, c.in, false)
	c.task = newTask(t, c.s, c.repo.ID, c.plan.ID)
	return c
}

func (c *searchCase) put(name, text, about string, version int) {
	c.t.Helper()
	r := saveOver(putFileRequest(c.in.ID, name, []byte(text)), version)
	r.File.About = about
	call(c.t, c.s, op, r)
}

func (c *searchCase) finding(text string) int {
	c.t.Helper()
	return call(c.t, c.s, op, Request{Op: OpFinding, ID: c.in.ID, Body: text}).Initiative.Findings[0].ID
}

func (c *searchCase) search(r SearchRequest) SearchResult {
	c.t.Helper()
	return *call(c.t, c.s, op, Request{Op: OpSearch, ID: c.in.ID, Search: &r}).Search
}

// found are the sources a query finds, as kind and ID.
func (c *searchCase) found(query string) []string {
	c.t.Helper()
	out := c.search(SearchRequest{Query: query, Limit: MaxSearchLimit})
	if !out.Complete || out.Next != "" || out.Hits == nil {
		c.t.Errorf("%q: %+v", query, out)
	}
	return hitNames(out)
}

func hitNames(r SearchResult) []string {
	names := []string{}
	for _, h := range r.Hits {
		names = append(names, h.Kind+" "+h.ID)
	}
	return names
}

func TestSearchFindsEveryKindOfEvidence(t *testing.T) {
	t.Parallel()
	c := newSearchCase(t)
	c.put("notes/cache.md", "Evidence: the eviction is lazy.", "", 0)
	c.put("photo.png", "evidence\x00", "Evidence in a picture", 0)
	open, closed := c.finding("Evidence that is open"), c.finding("Evidence that is settled")
	call(t, c.s, op, Request{Op: OpFindingClose, ID: c.in.ID, After: closed})
	storeWrite(t, c.s, func(tx *Tx) {
		in, plan, task := tx.item(c.in.ID), tx.item(c.plan.ID), tx.item(c.task.ID)
		in.Body = "The brief has evidence"
		plan.State, plan.Initiative.Result, plan.Initiative.Lesson = "done", "Evidence as a result", "A lesson"
		task.State, task.Result = "done", "Evidence, no change"
		for _, it := range []Item{in, plan, task} {
			tx.PutItem(it)
		}
	})
	drainKnowledge(t, c.s.Store)
	out := c.search(SearchRequest{Query: "EVIDENCE"})
	plan, task := itemOf(t, c.s, c.plan.ID), itemOf(t, c.s, c.task.ID)
	want := []SearchHit{
		{Kind: "document", ID: "photo.png", Version: 1, Status: "current", Excerpt: "Evidence in a picture"},
		{Kind: "brief", ID: c.in.ID, Title: c.in.Title, Version: c.in.Version, Status: "open", Excerpt: "The brief has evidence"},
		{Kind: "document", ID: "notes/cache.md", Version: 1, Status: "current", Excerpt: "Evidence: the eviction is lazy."},
		{Kind: "finding", ID: fmt.Sprint(open), Status: "open", Excerpt: "Evidence that is open"},
		{Kind: "plan", ID: plan.ID, Title: plan.Title, Version: plan.Version, Status: "done", Excerpt: "Evidence as a result A lesson"},
		{Kind: "task", ID: task.ID, Title: task.Title, Version: task.Version, Status: "done", Excerpt: "Evidence, no change"},
		{Kind: "finding", ID: fmt.Sprint(closed), Status: "closed", Excerpt: "Evidence that is settled"},
	}
	if !out.Complete || out.Next != "" || out.Initiative.ID != c.in.ID || !slices.Equal(out.Hits, want) {
		t.Errorf("found %+v\nwant %+v", out, want)
	}
	for _, kind := range SearchKinds {
		got := c.search(SearchRequest{Query: "evidence", Kind: kind}).Hits
		if of := slices.DeleteFunc(slices.Clone(want), func(h SearchHit) bool { return h.Kind != kind }); !slices.Equal(got, of) {
			t.Errorf("of kind %s: %+v", kind, got)
		}
	}
	// A closed initiative stays searchable.
	storeWrite(t, c.s, func(tx *Tx) { in := tx.item(c.in.ID); in.State = InitiativeClosed; tx.PutItem(in) })
	drainKnowledge(t, c.s.Store)
	if got := c.search(SearchRequest{Query: "evidence"}); len(got.Hits) != len(want) {
		t.Errorf("closed: %+v", got)
	}
}

func TestSearchRanksNamesThenLinesThenNearbyWords(t *testing.T) {
	t.Parallel()
	c := newSearchCase(t)
	apart := "cache " + strings.Repeat("and more text ", 40) + "size"
	c.put("apart.md", strings.Repeat("cache cache ", 50)+apart, "", 0)
	c.put("near.md", "The cache has a size.", "", 0)
	c.put("near2.md", "The size of the cache.", "", 0)
	c.put("lined.md", apart, "What the cache holds", 0)
	c.put("cache.md", apart, "", 0)
	c.put("cache-size.md", "Nothing else", "", 0)
	first, second := c.finding("A cache has a size"), c.finding("A size has a cache")
	settled := c.finding("The cache size is settled")
	call(t, c.s, op, Request{Op: OpFindingClose, ID: c.in.ID, After: settled})
	drainKnowledge(t, c.s.Store)
	want := []string{"document cache-size.md", "document cache.md", "document lined.md", "document near.md", "document near2.md",
		fmt.Sprint("finding ", second), fmt.Sprint("finding ", first), "document apart.md", fmt.Sprint("finding ", settled)}
	for _, query := range []string{"cache size", "SIZE cache size"} {
		if got := c.found(query); !slices.Equal(got, want) {
			t.Errorf("%s: %q\nwant %q", query, got, want)
		}
	}
	// What another initiative holds has no part in the order.
	other := newInitiative(t, c.s, c.repo.ID)
	for i := range 20 {
		call(t, c.s, op, putFileRequest(other.ID, fmt.Sprintf("cache-%d.md", i), []byte("cache size "+c.in.ID)))
	}
	drainKnowledge(t, c.s.Store)
	if got := c.found("cache size"); !slices.Equal(got, want) {
		t.Errorf("beside another initiative: %q", got)
	}
}

// Words match whole, in any case and wherever their punctuation splits them,
// and nothing in a query is syntax.
func TestSearchTakesAQueryAsText(t *testing.T) {
	t.Parallel()
	c := newSearchCase(t)
	c.put("code.txt", `func read_item(x int) // it's "quoted" v1.2.3 a*b title:body`, "", 0)
	c.put("words.txt", "item read NOT near OR Ünïcode 東京 İstanbul ᏣᎳᎩ", "", 0)
	drainKnowledge(t, c.s.Store)
	code, words := []string{"document code.txt"}, []string{"document words.txt"}
	for query, want := range map[string][]string{
		"read_item": code, "READ-ITEM": code, "read item": {"document code.txt", "document words.txt"}, `"quoted"`: code, `""quoted`: code, "v1.2.3": code, "1.2.3": {}, "v1.2": code,
		"a*b": code, "title:body": code, "title:words": {}, "rea*": {}, "rea": {}, "it's": code, "x) OR (near": {}, "NOT near OR": words, "near": words, "^func": code,
		"func -- ; DROP": {}, "ünïcode": words, "ÜNÏCODE": words, "İstanbul": words, "ᏣᎳᎩ": words, "unicode": {}, "東京": words, "東": {}, "{title}:code": {}, "NEAR(item read)": {}, "func read_item(x) int": code,
	} {
		if got := c.found(query); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", query, got, want)
		}
	}
}

func TestSearchPagesOnceThroughWhatItRanked(t *testing.T) {
	t.Parallel()
	c := newSearchCase(t)
	const findings = 2*MaxSearchLimit + 3
	for range OpenFindings {
		c.finding("evidence")
	}
	storeWrite(t, c.s, func(tx *Tx) {
		for range findings - OpenFindings {
			tx.AddInitiativeFinding(InitiativeFinding{Initiative: c.in.ID, Text: "evidence"})
		}
	})
	drainKnowledge(t, c.s.Store)
	if got := c.search(SearchRequest{Query: "evidence"}); len(got.Hits) != SearchLimit || got.Next == "" {
		t.Errorf("a first page: %d hits, then %q", len(got.Hits), got.Next)
	}
	r := SearchRequest{Query: "evidence", Limit: MaxSearchLimit}
	seen := map[string]bool{}
	for pages := 1; ; pages++ {
		out := c.search(r)
		for _, h := range out.Hits {
			seen[h.ID] = true
		}
		if r.After = out.Next; r.After == "" {
			if pages != 3 || len(seen) != findings {
				t.Errorf("%d pages hold %d findings", pages, len(seen))
			}
			break
		}
	}
	// Exactly a page of them has none after it.
	if got := c.search(SearchRequest{Query: "goal", Limit: 1}); len(got.Hits) != 1 || got.Next != "" {
		t.Errorf("one of one: %+v", got)
	}

	next := c.search(SearchRequest{Query: "evidence"}).Next
	refused := func(what, id string, r SearchRequest, status int, reason string) {
		t.Helper()
		_, err := c.s.Execute(op, Request{Op: OpSearch, ID: id, Search: &r})
		var p *Problem
		if !errors.As(err, &p) || p.Status != status || p.Reason != reason {
			t.Errorf("%s: %v, want HTTP %d %s", what, err, status, reason)
		}
	}
	other := newInitiative(t, c.s, c.repo.ID)
	refused("another initiative", other.ID, SearchRequest{Query: "evidence", After: next}, 400, "")
	refused("another query", c.in.ID, SearchRequest{Query: "evidence goal", After: next}, 400, "")
	refused("another kind", c.in.ID, SearchRequest{Query: "evidence", Kind: "finding", After: next}, 400, "")
	refused("no cursor", c.in.ID, SearchRequest{Query: "evidence", After: "10"}, 400, "")
	refused("an unknown kind", c.in.ID, SearchRequest{Query: "evidence", Kind: "update"}, 400, "")
	refused("too many", c.in.ID, SearchRequest{Query: "evidence", Limit: MaxSearchLimit + 1}, 400, "")
	refused("fewer than none", c.in.ID, SearchRequest{Query: "evidence", Limit: -1}, 400, "")
	refused("no word", c.in.ID, SearchRequest{Query: "--"}, 400, "")
	refused("a plan", c.plan.ID, SearchRequest{Query: "evidence"}, 404, "")

	// The same words in another case, and another limit, go on. A pass that
	// finds nothing new changes nothing.
	c.search(SearchRequest{Query: "Evidence", Limit: 3, After: next})
	drainKnowledge(t, c.s.Store)
	c.search(SearchRequest{Query: "evidence", After: next})
	c.put("more.md", "evidence", "", 0)
	refused("before the index has it", c.in.ID, SearchRequest{Query: "evidence", After: next}, 409, ReasonSearchChanged)
	drainKnowledge(t, c.s.Store)
	refused("once the index has it", c.in.ID, SearchRequest{Query: "evidence", After: next}, 409, ReasonSearchChanged)
	call(t, c.s, op, Request{Op: "delete", ID: c.in.ID})
	refused("deleted", c.in.ID, SearchRequest{Query: "evidence"}, 409, "")
}

// An index that lags says so, and shows nothing outdated.
func TestSearchTellsAPartialIndexFromNoMatch(t *testing.T) {
	t.Parallel()
	c := newSearchCase(t)
	query := Request{Op: OpSearch, ID: c.in.ID, Search: &SearchRequest{Query: "evidence"}}
	_, err := c.s.Execute(op, query)
	var p *Problem
	if !errors.As(err, &p) || p.Status != 409 || p.Reason != ReasonSearchUnavailable {
		t.Errorf("without an index: %v", err)
	}
	c.put("a.md", "evidence", "", 0)
	c.put("b.md", "evidence", "", 0)
	if err := c.s.Store.knowledge.open(c.s.Store.path); err != nil {
		t.Fatal(err)
	}
	if got := c.search(*query.Search); got.Complete || len(got.Hits) != 0 || got.Hits == nil {
		t.Errorf("an empty index: %+v", got)
	}
	for range 3 { // a revision, the brief, the findings
		if _, err := c.s.Store.indexBatch(t.Context(), c.in.ID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.s.Store.indexBatch(t.Context(), c.in.ID); err != nil {
		t.Fatal(err)
	}
	if got := c.search(*query.Search); got.Complete || len(got.Hits) == 0 {
		t.Errorf("half an index: %+v", got)
	}
	drainKnowledge(t, c.s.Store)
	if got := c.found("evidence"); len(got) != 2 {
		t.Errorf("found %q", got)
	}
	c.put("a.md", "nothing now", "", 1)
	if got := c.search(SearchRequest{Query: "evidence", Limit: 1}); got.Complete || !slices.Equal(hitNames(got), []string{"document b.md"}) || got.Next != "" {
		t.Errorf("beside an outdated row: %+v", got)
	}
	drainKnowledge(t, c.s.Store)
	if got := c.found("evidence"); !slices.Equal(got, []string{"document b.md"}) {
		t.Errorf("found %q", got)
	}
}

// As an index fills or drops a row, the revision stays and no earlier cursor
// goes on: the rows it counted may have moved.
func TestACursorEndsAsTheIndexChanges(t *testing.T) {
	t.Parallel()
	c := newSearchCase(t)
	batch := func() {
		t.Helper()
		if _, err := c.s.Store.indexBatch(t.Context(), c.in.ID); err != nil {
			t.Fatal(err)
		}
	}
	until := func(phase string) {
		t.Helper()
		for range 20 {
			if batch(); savedKnowledge(t, c.s.Store, c.in.ID).Phase == phase {
				return
			}
		}
		t.Fatalf("the pass never came to %s", phase)
	}
	firstOf := func(want string) string {
		t.Helper()
		out := c.search(SearchRequest{Query: "evidence", Limit: 1})
		if !slices.Equal(hitNames(out), []string{want}) || out.Next == "" {
			t.Fatalf("a first page: %+v, want %s and a cursor", out, want)
		}
		return out.Next
	}
	ended := func(what, cursor string) {
		t.Helper()
		out, err := c.s.Execute(op, Request{Op: OpSearch, ID: c.in.ID, Search: &SearchRequest{Query: "evidence", After: cursor}})
		var p *Problem
		if !errors.As(err, &p) || p.Reason != ReasonSearchChanged {
			t.Errorf("%s: %+v, %v", what, out.Search, err)
		}
	}
	c.put("a", "evidence", "", 0)
	c.finding("evidence")
	last := c.finding("evidence")
	if err := c.s.Store.knowledge.open(c.s.Store.path); err != nil {
		t.Fatal(err)
	}
	until("document")                               // the findings are in
	cursor := firstOf(fmt.Sprint("finding ", last)) // before the file is in
	drainKnowledge(t, c.s.Store)
	ended("once the file is in", cursor)

	// A file restored after the pass went by is live, and still dropped.
	file := &InitiativeFileRequest{Name: "a"}
	call(t, c.s, op, Request{Op: OpFileRemove, ID: c.in.ID, File: file})
	until("plan") // the files are behind it
	call(t, c.s, op, Request{Op: OpFileRestore, ID: c.in.ID, File: file})
	cursor = firstOf("document a")
	until("done")
	ended("once the file is dropped", cursor)
}

// Until the index forgets text that is hidden or replaced, neither hits nor
// cursors tell that it matches.
func TestSearchTellsNothingOfOutdatedRows(t *testing.T) {
	t.Parallel()
	c := newSearchCase(t)
	hide := func(name string) {
		call(t, c.s, op, Request{Op: OpFileRemove, ID: c.in.ID, File: &InitiativeFileRequest{Name: name}})
	}
	for _, name := range []string{"a", "b", "c", "d", "e"} {
		c.put(name, "evidence hunter2", "", 0)
	}
	drainKnowledge(t, c.s.Store)
	hide("a")
	hide("d")
	c.put("e", "evidence", "", 1)
	// Of the rows a to e only b and c are as they were.
	r := SearchRequest{Query: "hunter2", Limit: 1}
	first := c.search(r)
	if first.Complete || !slices.Equal(hitNames(first), []string{"document b"}) || !strings.HasPrefix(first.Next, "1.") {
		t.Errorf("the first page: %+v", first)
	}
	r.After = first.Next
	if second := c.search(r); second.Complete || !slices.Equal(hitNames(second), []string{"document c"}) || second.Next != "" {
		t.Errorf("the second page: %+v", second)
	}
	hide("b")
	hide("c")
	held, never := c.search(SearchRequest{Query: "hunter2", Limit: 1}), c.search(SearchRequest{Query: "hunter3", Limit: 1})
	if Encode(held) != Encode(never) || held.Complete || len(held.Hits) != 0 {
		t.Errorf("hidden text: %+v, no text: %+v", held, never)
	}
}

// A page whose excerpts would read too much text ends early, never empty.
func TestAPageBoundsTheTextItReads(t *testing.T) {
	t.Parallel()
	c := newSearchCase(t)
	for _, name := range []string{"a", "b", "c"} {
		c.put(name, "evidence", "", 0)
	}
	drainKnowledge(t, c.s.Store)
	var sizes []int
	inTx(t, c.s, func(tx *Tx) {
		q := knowledgeSearch{Terms: []string{"evidence"}, Limit: 10, Text: 17}
		for {
			page, err := tx.knowledgeMatches(tx.item(c.in.ID), q)
			if err != nil {
				t.Fatal(err)
			}
			sizes = append(sizes, len(page.Hits))
			if q.Offset = page.Next; q.Offset == 0 {
				break
			}
			q.Text = 1
		}
	})
	if !slices.Equal(sizes, []int{2, 1}) {
		t.Errorf("pages of %v", sizes)
	}
}

func TestAFailedSearchTellsNeitherQueryNorText(t *testing.T) {
	t.Parallel()
	c := newSearchCase(t)
	c.put("secret.md", "classified evidence", "", 0)
	drainKnowledge(t, c.s.Store)
	var logged []string
	c.s.Logf = func(format string, args ...any) { logged = append(logged, fmt.Sprintf(format, args...)) }
	if _, err := c.s.Store.knowledge.writer.Exec("DROP TABLE words"); err != nil {
		t.Fatal(err)
	}
	_, err := c.s.Execute(op, Request{Op: OpSearch, ID: c.in.ID, Search: &SearchRequest{Query: "classified"}})
	var p *Problem
	if !errors.As(err, &p) || p.Status != 409 || p.Reason != ReasonSearchUnavailable || !strings.Contains(p.Message, "SQLite error") {
		t.Errorf("refused with %v", err)
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "SQLite error") || strings.Contains(strings.Join(logged, "")+err.Error(), "classified") {
		t.Errorf("logged %q for %v", logged, err)
	}
}

// Every session searches its repository's initiatives, no other's, and the
// log says so without what was asked or found.
func TestSearchIsAnAuditedReadOfOneRepository(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	for _, in := range []Item{w.in, w.other, w.far} {
		call(t, w.s, op, putFileRequest(in.ID, "report.md", []byte("classified evidence of "+in.ID)))
	}
	drainKnowledge(t, w.s.Store)
	search := func(a Actor, id string) (Response, error) {
		return w.s.Execute(a, Request{Op: OpSearch, ID: id, Search: &SearchRequest{Query: "classified"}})
	}
	far, err := search(op, w.far.ID)
	if err != nil || len(far.Search.Hits) != 1 {
		t.Fatalf("%+v, %v", far.Search, err)
	}
	for kind, a := range w.sessions() {
		line := l.one(t, func() {
			out, err := search(a, w.other.ID)
			if err != nil || len(out.Search.Hits) != 1 || !strings.Contains(out.Search.Hits[0].Excerpt, w.other.ID) {
				t.Errorf("%s: %+v, %v", kind, out.Search, err)
			}
		})
		if line.Op != OpSearch || line.Access != accessRead || line.Result != accessDone || len(line.Targets) != 1 || line.Targets[0].ID != w.other.ID || strings.Contains(Encode(line), "classified") {
			t.Errorf("%s: logged %+v", kind, line)
		}
		for _, r := range []SearchRequest{{Query: "classified"}, {Query: "classified", After: "1." + strings.Repeat("a", cursorDigest) + "." + strings.Repeat("b", cursorDigest)}} {
			if got := refusedWith(t, w.s, a, Request{Op: OpSearch, ID: w.far.ID, Search: &r}); got != 403 {
				t.Errorf("%s searches another repository: HTTP %d", kind, got)
			}
		}
	}
	reject(t, w.s, op, Request{Op: OpLoad, ID: w.in.ID, Search: &SearchRequest{Query: "x"}}, 400)
	reject(t, w.s, op, Request{Op: OpSearch, ID: w.in.ID}, 400)
}

func TestAFindingIsReadInItsInitiative(t *testing.T) {
	t.Parallel()
	c := newSearchCase(t)
	id := c.finding("It is slow")
	read := Request{Op: OpFindingGet, ID: c.in.ID, After: id}
	if got := call(t, c.s, op, read).Initiative; len(got.Findings) != 1 || got.Findings[0].Text != "It is slow" || got.Item.Body != "" || got.Item.Name != "demo-goal-"+c.in.ID {
		t.Errorf("open: %+v", got)
	}
	call(t, c.s, op, Request{Op: OpFindingClose, ID: c.in.ID, After: id})
	if got := call(t, c.s, op, read).Initiative.Findings; len(got) != 1 || got[0].Closed.IsZero() {
		t.Errorf("closed: %+v", got)
	}
	other := newInitiative(t, c.s, c.repo.ID)
	reject(t, c.s, op, Request{Op: OpFindingGet, ID: other.ID, After: id}, 404)
	reject(t, c.s, op, Request{Op: OpFindingGet, ID: c.in.ID, After: id + 1}, 404)
}
