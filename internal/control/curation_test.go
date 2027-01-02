package control

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// curationCase is an initiative whose files are marked, edited and hidden.
type curationCase struct{ *searchCase }

func newCurationCase(t *testing.T, files ...string) curationCase {
	t.Helper()
	c := curationCase{newSearchCase(t)}
	for _, name := range files {
		c.put(name, "evidence in "+name, "About "+name, 0)
	}
	drainKnowledge(t, c.s.Store)
	return c
}

func (c curationCase) marking(name string, version int, with string, withVersion int) Request {
	return Request{Op: OpFileSupersede, ID: c.in.ID, Version: version, File: &InitiativeFileRequest{Name: name},
		Supersede: &SupersedeRequest{With: with, WithVersion: withVersion, Why: "It says more"}}
}

func (c curationCase) undoing(name string, mark int) Request {
	return Request{Op: OpFileUnsupersede, ID: c.in.ID, File: &InitiativeFileRequest{Name: name}, Supersede: &SupersedeRequest{Mark: mark, Why: "It does not"}}
}

func (c curationCase) mark(name string, version int, with string, withVersion int) Supersession {
	c.t.Helper()
	return call(c.t, c.s, op, c.marking(name, version, with, withVersion)).Supersessions[0]
}

func (c curationCase) hide(name string) {
	c.t.Helper()
	call(c.t, c.s, op, Request{Op: OpFileRemove, ID: c.in.ID, File: &InitiativeFileRequest{Name: name}})
}

func (c curationCase) unhide(name string) {
	c.t.Helper()
	call(c.t, c.s, op, Request{Op: OpFileRestore, ID: c.in.ID, File: &InitiativeFileRequest{Name: name}})
}

// label is what the exact read of a version of a file is labelled with.
func (c curationCase) label(name string, version int) *Replacement {
	c.t.Helper()
	got := call(c.t, c.s, op, Request{Op: OpFileGet, ID: c.in.ID, Version: version, File: &InitiativeFileRequest{Name: name}}).Files[0]
	if got.Name != name || got.Version != version {
		c.t.Errorf("version %d of %s was read as %+v", version, name, got)
	}
	return got.Superseded
}

// indexed are the labels of the startup index, by file.
func (c curationCase) indexed() map[string]string {
	c.t.Helper()
	out := map[string]string{}
	for _, f := range call(c.t, c.s, op, Request{Op: OpLoad, ID: c.in.ID}).Files {
		out[f.Name] = labelText(f.Superseded)
	}
	return out
}

func labelText(r *Replacement) string {
	if r == nil {
		return ""
	}
	text := fmt.Sprintf("%s@%d/%d", r.Name, r.Version, r.Latest)
	if r.Final != "" {
		text += fmt.Sprintf(" %s@%d", r.Final, r.FinalVersion)
	}
	return text
}

// searched are the sources of a complete search for the files' common word.
func (c curationCase) searched(superseded bool) []string {
	c.t.Helper()
	drainKnowledge(c.t, c.s.Store)
	out := c.search(SearchRequest{Query: "evidence", Limit: MaxSearchLimit, Superseded: superseded})
	if !out.Complete {
		c.t.Error("the index is not complete")
	}
	names := []string{}
	for _, h := range out.Hits {
		if (h.Superseded != nil) != (h.Status == "superseded") || h.Superseded != nil && (!superseded || h.Superseded.Why+h.Superseded.By != "") {
			c.t.Errorf("a hit: %+v", h)
		}
		names = append(names, strings.TrimSpace(h.ID+" "+labelText(h.Superseded)))
	}
	return names
}

func (c curationCase) states() []string {
	c.t.Helper()
	var out []string
	for _, m := range call(c.t, c.s, op, Request{Op: OpFileSuperseded, ID: c.in.ID}).Supersessions {
		out = append(out, fmt.Sprintf("%d %s@%d %s@%d %s", m.ID, m.Name, m.Version, m.With, m.WithVersion, m.State))
	}
	return out
}

func (c curationCase) same(what string, got, want any) {
	c.t.Helper()
	if Encode(got) != Encode(want) {
		c.t.Errorf("%s: %s, want %s", what, Encode(got), Encode(want))
	}
}

// stored is every row of the files, and the findings' text: what curation
// must leave as it was.
func (c curationCase) stored() []string {
	c.t.Helper()
	var out []string
	inTx(c.t, c.s, func(tx *Tx) {
		tx.rows(func(r *sql.Rows) error {
			var row string
			err := r.Scan(&row)
			out = append(out, row)
			return err
		}, "SELECT name||version||hidden||data FROM initiative_files UNION ALL SELECT id||json_extract(data,'$.text') FROM initiative_findings ORDER BY 1")
	})
	return out
}

func (c curationCase) updates() string {
	c.t.Helper()
	var b strings.Builder
	for _, u := range call(c.t, c.s, op, Request{Op: "updates", ID: c.in.ID}).Updates {
		fmt.Fprintf(&b, "%s %s: %s\n", u.Author, u.Kind, u.Body)
	}
	return b.String()
}

func TestAFindingClosesWithWhatSettledIt(t *testing.T) {
	t.Parallel()
	c := newCurationCase(t, "cache.md")
	closing := func(why string, e *SourceRef) Request {
		return Request{Op: OpFindingClose, ID: c.in.ID, After: c.finding("It is slow"), Key: Secret(), Resolution: &Resolution{Why: why, Evidence: e}}
	}
	read := func(r Request) InitiativeFinding {
		t.Helper()
		f := call(t, c.s, op, Request{Op: OpFindingGet, ID: c.in.ID, After: r.After}).Initiative.Findings[0]
		if f.Text != "It is slow" {
			t.Errorf("the finding lost its text: %+v", f)
		}
		return f
	}
	document := closing(" The cache settles it ", &SourceRef{Kind: SourceDocument, Name: "cache.md", Version: 1})
	first := call(t, c.s, op, document).Initiative.Findings[0]
	want := Resolution{By: op.Name, Why: "The cache settles it", Evidence: &SourceRef{Kind: SourceDocument, Name: "cache.md", Version: 1, Latest: 1}}
	c.same("closed", first.Resolution, want)
	c.same("read", read(document).Resolution, want)
	c.same("replayed", call(t, c.s, op, document).Initiative.Findings[0], first)
	again := document
	again.Key, again.Resolution = Secret(), nil
	reject(t, c.s, op, again, 409)
	again.Key = document.Key
	reject(t, c.s, op, again, 409)
	c.same("after the refusals", read(document).Resolution, want)

	// The reference stays at its version, and a hidden file is not named.
	c.put("cache.md", "another text", "", 1)
	want.Evidence.Latest = 2
	c.same("after an edit", read(document).Resolution, want)
	c.hide("cache.md")
	c.same("hidden", read(document).Resolution, Resolution{By: op.Name, Why: want.Why, Evidence: &SourceRef{Kind: SourceDocument, Hidden: true}})
	c.unhide("cache.md")
	c.same("restored", read(document).Resolution, want)

	// A title's edit saves no brief: the one in force at that version counts.
	call(t, c.s, op, Request{Op: "edit", ID: c.in.ID, Version: 1, Set: []string{"title"}, Item: Item{Title: "Goal"}})
	brief := closing("", &SourceRef{Kind: SourceBrief, Version: 2})
	call(t, c.s, op, brief)
	call(t, c.s, op, Request{Op: "edit", ID: c.in.ID, Version: 2, Set: []string{"body"}, Item: Item{Body: "Another brief"}})
	c.same("a brief", read(brief).Resolution, Resolution{By: op.Name, Evidence: &SourceRef{Kind: SourceBrief, Version: 1, Latest: 3}})

	bare := closing("", nil)
	bare.Resolution = nil
	call(t, c.s, op, bare)
	c.same("with nothing", read(bare).Resolution, Resolution{By: op.Name})
	old := c.finding("It is slow")
	storeWrite(t, c.s, func(tx *Tx) {
		f, _ := tx.InitiativeFinding(old)
		f.Closed = c.s.now()
		tx.PutInitiativeFinding(f)
	})
	if f := read(Request{After: old}); f.Resolution != nil || strings.Contains(Encode(f), "resolution") {
		t.Errorf("closed before closes kept a resolution: %+v", f)
	}
	log := c.updates()
	for _, line := range []string{"finding 1 closed, with a file as evidence: The cache settles it\n", "finding 2 closed, with brief version 1 as evidence\n", "finding 3 closed\n"} {
		if !strings.Contains(log, op.Name+" finding-closed: "+line) {
			t.Errorf("the updates lack %q:\n%s", line, log)
		}
	}
	if strings.Contains(log, "cache.md") {
		t.Errorf("an update names a file, which may be hidden later:\n%s", log)
	}
}

func TestAFindingsEvidenceIsSavedVisibleAndItsInitiatives(t *testing.T) {
	t.Parallel()
	c := newCurationCase(t, "cache.md", "hidden.md")
	c.hide("hidden.md")
	other := newInitiative(t, c.s, c.repo.ID)
	call(t, c.s, op, putFileRequest(other.ID, "rival.md", []byte("x")))
	unbriefed := *call(t, c.s, op, Request{Op: "create", Item: Item{Kind: KindInitiative, Repo: c.repo.ID, Word: "goal", Title: "No brief"}}).Item
	id := c.finding("It is slow")
	before := c.updates()
	for name, e := range map[string]struct {
		ref    SourceRef
		status int
	}{
		"no such file":             {SourceRef{Kind: SourceDocument, Name: "none.md", Version: 1}, 404},
		"no such version":          {SourceRef{Kind: SourceDocument, Name: "cache.md", Version: 2}, 404},
		"a hidden file":            {SourceRef{Kind: SourceDocument, Name: "hidden.md", Version: 1}, 404},
		"another initiative's":     {SourceRef{Kind: SourceDocument, Name: "rival.md", Version: 1}, 404},
		"a brief to come":          {SourceRef{Kind: SourceBrief, Version: 2}, 404},
		"a file without a version": {SourceRef{Kind: SourceDocument, Name: "cache.md"}, 400},
		"a file without a name":    {SourceRef{Kind: SourceDocument, Version: 1}, 400},
		"a named brief":            {SourceRef{Kind: SourceBrief, Name: "cache.md", Version: 1}, 400},
		"a plan":                   {SourceRef{Kind: "plan", Name: c.plan.ID, Version: 1}, 400},
		"a claim about now":        {SourceRef{Kind: SourceDocument, Name: "cache.md", Version: 1, Latest: 1}, 400},
	} {
		if got := refusedWith(t, c.s, op, Request{Op: OpFindingClose, ID: c.in.ID, After: id, Resolution: &Resolution{Evidence: &e.ref}}); got != e.status {
			t.Errorf("%s: HTTP %d, want %d", name, got, e.status)
		}
	}
	reject(t, c.s, op, Request{Op: OpFindingClose, ID: c.in.ID, After: id, Resolution: &Resolution{By: "someone"}}, 400)
	reject(t, c.s, op, Request{Op: OpFindingClose, ID: c.in.ID, After: id, Resolution: &Resolution{Why: strings.Repeat("x", FindingMax+1)}}, 400)
	reject(t, c.s, op, Request{Op: OpFindingClose, ID: other.ID, After: id, Resolution: &Resolution{}}, 404)
	reject(t, c.s, op, Request{Op: OpFinding, ID: c.in.ID, Body: "x", Resolution: &Resolution{}}, 400)
	if f := call(t, c.s, op, Request{Op: OpFindingGet, ID: c.in.ID, After: id}).Initiative.Findings[0]; !f.Closed.IsZero() || c.updates() != before {
		t.Errorf("a refused close changed the finding: %+v", f)
	}
	mine := call(t, c.s, op, Request{Op: OpFinding, ID: unbriefed.ID, Body: "x"}).Initiative.Findings[0].ID
	reject(t, c.s, op, Request{Op: OpFindingClose, ID: unbriefed.ID, After: mine, Resolution: &Resolution{Evidence: &SourceRef{Kind: SourceBrief, Version: 1}}}, 404)
}

// Through every change of either file, each read shows what stands then, and
// no cursor crosses one.
func TestASupersededFileIsLabelledWhileItsReplacementIsThere(t *testing.T) {
	t.Parallel()
	c := newCurationCase(t, "a.md", "b.md", "c.md")
	before := c.stored()
	cursor := ""
	step := func(what string, change func()) {
		t.Helper()
		drainKnowledge(t, c.s.Store)
		cursor = c.search(SearchRequest{Query: "evidence", Limit: 1}).Next
		change()
		for _, state := range []string{"before", "after"} {
			_, err := c.s.Execute(op, Request{Op: OpSearch, ID: c.in.ID, Search: &SearchRequest{Query: "evidence", After: cursor}})
			if p := (*Problem)(nil); cursor == "" || !errors.As(err, &p) || p.Reason != ReasonSearchChanged {
				t.Errorf("%s, %s the index caught up: a cursor went on: %v", what, state, err)
			}
			drainKnowledge(t, c.s.Store)
		}
	}
	plain := map[string]string{"a.md": "", "b.md": "", "c.md": ""}
	all := []string{"a.md", "b.md", "c.md"}

	var m Supersession
	step("a mark", func() { m = c.mark("a.md", 1, "b.md", 1) })
	c.same("the mark", m, Supersession{ID: 1, Name: "a.md", Version: 1, With: "b.md", WithVersion: 1, Why: "It says more", By: op.Name, At: c.s.now(), State: MarkCurrent})
	c.same("the index", c.indexed(), map[string]string{"a.md": "b.md@1/1", "b.md": "", "c.md": ""})
	c.same("a search", c.searched(false), []string{"b.md", "c.md"})
	c.same("a search of all", c.searched(true), []string{"b.md", "c.md", "a.md b.md@1/1"})
	c.same("its own read", c.label("a.md", 1), Replacement{Mark: 1, Name: "b.md", Version: 1, Latest: 1, Why: "It says more", By: op.Name})
	if out := c.search(SearchRequest{Query: "evidence"}); !out.Omits || c.search(SearchRequest{Query: "evidence", Superseded: true}).Omits {
		t.Errorf("what was left out is not told: %+v", out)
	}
	for kind, omits := range map[string]bool{"document": true, "finding": false} {
		if out := c.search(SearchRequest{Query: "evidence", Kind: kind}); out.Omits != omits {
			t.Errorf("a search of kind %s: %+v", kind, out)
		}
	}
	c.same("the stored files", c.stored(), before)
	for _, superseded := range []bool{false, true} {
		next := c.search(SearchRequest{Query: "evidence", Limit: 1, Superseded: superseded}).Next
		reject(t, c.s, op, Request{Op: OpSearch, ID: c.in.ID, Search: &SearchRequest{Query: "evidence", After: next, Superseded: !superseded}}, 400)
	}

	step("the replacement's edit", func() { c.put("b.md", "evidence, edited", "", 1) })
	c.same("the index after the edit", c.indexed()["a.md"], "b.md@1/2")
	c.same("a search after the edit", c.searched(true), []string{"b.md", "c.md", "a.md b.md@1/2"})
	if got := call(t, c.s, op, Request{Op: OpFileGet, ID: c.in.ID, Version: 1, File: &InitiativeFileRequest{Name: "b.md"}}); got.Blob.Hash != digest([]byte("evidence in b.md")) {
		t.Error("the version that the mark names reads another text")
	}

	step("hiding the replacement", func() { c.hide("b.md") })
	c.same("the index without it", c.indexed(), map[string]string{"a.md": "", "c.md": ""})
	c.same("a search without it", c.searched(false), []string{"a.md", "c.md"})
	c.same("a search of all without it", c.searched(true), []string{"a.md", "c.md"})
	c.same("the history without it", c.states(), []string{"1 a.md@1 @0 lapsed"})
	if out := c.search(SearchRequest{Query: "evidence"}); out.Omits || c.label("a.md", 1) != nil || strings.Contains(Encode(out)+c.updates(), "b.md") {
		t.Errorf("the hidden file shows: %+v", out)
	}

	step("restoring it", func() { c.unhide("b.md") })
	c.same("the index with it again", c.indexed()["a.md"], "b.md@1/2")
	c.same("a search with it again", c.searched(false), []string{"b.md", "c.md"})

	step("hiding the marked file", func() { c.hide("a.md") })
	c.same("a search of all without the marked file", c.searched(true), []string{"b.md", "c.md"})
	c.same("the history without the marked file", c.states(), []string{"1 @0 b.md@1 lapsed"})
	reject(t, c.s, op, c.undoing("a.md", 1), 404)
	c.unhide("a.md")

	step("undoing the mark", func() { m = call(t, c.s, op, c.undoing("a.md", 1)).Supersessions[0] })
	if m.State != MarkUndone || m.Undone == nil || *m.Undone != (Undoing{Why: "It does not", By: op.Name, At: c.s.now()}) {
		t.Errorf("undone: %+v", m)
	}
	c.same("the index after the undo", c.indexed(), plain)
	c.same("a search after the undo", c.searched(false), all)
	reject(t, c.s, op, c.undoing("a.md", 1), 409)

	// A mark is about one version: the next has none, and the old one keeps it.
	c.mark("a.md", 1, "c.md", 1)
	step("the marked file's edit", func() { c.put("a.md", "evidence, again", "", 1) })
	c.same("the index after its edit", c.indexed(), plain)
	c.same("a search after its edit", c.searched(false), all)
	c.same("the old version", labelText(c.label("a.md", 1)), "c.md@1/1")
	c.same("the new version", c.label("a.md", 2), nil)
	c.same("the history", c.states(), []string{"1 a.md@1 b.md@1 undone", "2 a.md@1 c.md@1 outdated"})
	step("undoing an outdated mark", func() { call(t, c.s, op, c.undoing("a.md", 2)) })
	c.same("the old version after the undo", c.label("a.md", 1), nil)

	// Who undoes a mark of a hidden replacement is not told its name.
	m = c.mark("a.md", 2, "c.md", 1)
	c.hide("c.md")
	if m = call(t, c.s, op, c.undoing("a.md", m.ID)).Supersessions[0]; m.Name != "a.md" || m.With != "" || m.WithVersion != 0 || m.State != MarkUndone {
		t.Errorf("undone while its replacement is hidden: %+v", m)
	}
	c.unhide("c.md")

	log := c.updates()
	for _, line := range []string{"superseded: supersession 1 marked: It says more\n", "supersession-undone: supersession 1 undone: It does not\n", "superseded: supersession 2 marked: It says more\n"} {
		if strings.Count(log, op.Name+" "+line) != 1 {
			t.Errorf("the updates hold %q other than once:\n%s", line, log)
		}
	}
	if strings.Contains(log, ".md") {
		t.Errorf("an update names a file:\n%s", log)
	}
	if now := c.stored(); slices.ContainsFunc(before, func(row string) bool { return !slices.Contains(now, row) }) {
		t.Errorf("curation removed or changed a file:\n%q\n%q", before, now)
	}
}

func TestAMarkNamesTwoCurrentVisibleFilesOfItsInitiative(t *testing.T) {
	t.Parallel()
	c := newCurationCase(t, "a.md", "b.md", "hidden.md")
	c.put("a.md", "evidence, edited", "", 1)
	c.put("b.md", "evidence, edited", "", 1)
	c.hide("hidden.md")
	other := newInitiative(t, c.s, c.repo.ID)
	call(t, c.s, op, putFileRequest(other.ID, "rival.md", []byte("x")))
	change := func(f func(*Request)) Request {
		r := c.marking("a.md", 2, "b.md", 2)
		f(&r)
		return r
	}
	for name, e := range map[string]struct {
		r      Request
		status int
		reason string
	}{
		"an old version":                {c.marking("a.md", 1, "b.md", 2), 409, ReasonFileVersion},
		"no version":                    {c.marking("a.md", 0, "b.md", 2), 409, ReasonFileVersion},
		"a replacement's old version":   {c.marking("a.md", 2, "b.md", 1), 409, ReasonFileVersion},
		"a replacement's later version": {c.marking("a.md", 2, "b.md", 3), 409, ReasonFileVersion},
		"itself":                        {c.marking("a.md", 2, "a.md", 2), 400, ""},
		"no such file":                  {c.marking("none.md", 1, "b.md", 2), 404, ""},
		"no such replacement":           {c.marking("a.md", 2, "none.md", 1), 404, ""},
		"no replacement":                {c.marking("a.md", 2, "", 0), 404, ""},
		"a hidden file":                 {c.marking("hidden.md", 1, "b.md", 2), 404, ""},
		"a hidden replacement":          {c.marking("a.md", 2, "hidden.md", 1), 404, ""},
		"another initiative's":          {c.marking("a.md", 2, "rival.md", 1), 404, ""},
		"in another initiative":         {change(func(r *Request) { r.ID = other.ID }), 404, ""},
		"on a plan":                     {change(func(r *Request) { r.ID = c.plan.ID }), 404, ""},
		"no reason":                     {change(func(r *Request) { r.Supersede.Why = " " }), 400, ""},
		"a long reason":                 {change(func(r *Request) { r.Supersede.Why = strings.Repeat("x", FindingMax+1) }), 400, ""},
		"a mark's number":               {change(func(r *Request) { r.Supersede.Mark = 1 }), 400, ""},
		"no supersession":               {change(func(r *Request) { r.Supersede = nil }), 400, ""},
		"no file":                       {change(func(r *Request) { r.File = nil }), 400, ""},
		"another operation":             {change(func(r *Request) { r.Op = OpFileRemove }), 400, ""},
		"undoing none":                  {c.undoing("a.md", 1), 404, ""},
	} {
		e.r.Key = Secret()
		_, err := c.s.Execute(op, e.r)
		if p := (*Problem)(nil); !errors.As(err, &p) || p.Status != e.status || p.Reason != e.reason {
			t.Errorf("%s: %v, want HTTP %d %s", name, err, e.status, e.reason)
		}
	}
	keyless := c.marking("a.md", 2, "b.md", 2)
	if _, err := c.s.Execute(op, keyless); err == nil || !strings.Contains(err.Error(), "request key") {
		t.Errorf("without a request key: %v", err)
	}
	if got := c.states(); got != nil || strings.Contains(c.updates(), "supersession") {
		t.Errorf("a refusal left %q", got)
	}
	m := c.mark("a.md", 2, "b.md", 2)
	reject(t, c.s, op, c.marking("a.md", 2, "b.md", 2), 409)
	reject(t, c.s, op, c.undoing("b.md", m.ID), 404)
	wrong := c.undoing("a.md", m.ID)
	wrong.ID = other.ID
	reject(t, c.s, op, wrong, 404)
	wrong = c.undoing("a.md", m.ID)
	wrong.Version = 2
	reject(t, c.s, op, wrong, 400)
	if got := call(t, c.s, op, Request{Op: OpFileSuperseded, ID: other.ID}).Supersessions; len(got) != 0 {
		t.Errorf("another initiative has %+v", got)
	}
	// A closed initiative shows its marks and takes none.
	storeWrite(t, c.s, func(tx *Tx) { in := tx.item(c.in.ID); in.State = InitiativeClosed; tx.PutItem(in) })
	c.same("closed", c.states(), []string{"1 a.md@2 b.md@2 current"})
	reject(t, c.s, op, c.undoing("a.md", m.ID), 409)
}

func TestAChainOfMarksEndsAtAFileToRead(t *testing.T) {
	t.Parallel()
	c := newCurationCase(t, "a.md", "b.md", "c.md", "d.md")
	refused := func(what string, r Request, says string) {
		t.Helper()
		r.Key = Secret()
		_, err := c.s.Execute(op, r)
		if p := (*Problem)(nil); !errors.As(err, &p) || p.Status != 409 || !strings.Contains(p.Message, says) {
			t.Errorf("%s: %v", what, err)
		}
	}
	c.mark("a.md", 1, "b.md", 1)
	refused("a pair", c.marking("b.md", 1, "a.md", 1), "supersede each other")
	c.mark("b.md", 1, "c.md", 1)
	refused("a ring", c.marking("c.md", 1, "a.md", 1), "supersede each other")
	refused("a superseded replacement", c.marking("d.md", 1, "b.md", 1), `by "c.md"`)
	c.same("a chain", c.indexed(), map[string]string{"a.md": "b.md@1/1 c.md@1", "b.md": "c.md@1/1", "c.md": "", "d.md": ""})
	c.same("a search", c.searched(false), []string{"c.md", "d.md"})
	c.mark("c.md", 1, "d.md", 1)
	c.put("d.md", "evidence, edited", "", 1)
	c.same("a longer chain", c.searched(true), []string{"d.md", "a.md b.md@1/1 d.md@2", "b.md c.md@1/1 d.md@2", "c.md d.md@1/2"})

	// A hidden link ends the chain before it, and still closes no ring.
	c.hide("b.md")
	c.same("without a link", c.indexed(), map[string]string{"a.md": "", "c.md": "d.md@1/2", "d.md": ""})
	r := c.marking("d.md", 2, "a.md", 1)
	r.Key = Secret()
	_, err := c.s.Execute(op, r)
	if p := (*Problem)(nil); !errors.As(err, &p) || p.Status != 409 || strings.Contains(p.Message, "b.md") {
		t.Errorf("a ring through a hidden file: %v", err)
	}
	c.unhide("b.md")
	c.same("with it again", c.indexed()["a.md"], "b.md@1/1 d.md@2")

	// The edit of a link ends its own mark, so the chain stops there.
	c.put("b.md", "evidence, edited", "", 1)
	c.same("after a link's edit", c.indexed(), map[string]string{"a.md": "b.md@1/2", "b.md": "", "c.md": "d.md@1/2", "d.md": ""})
	c.mark("d.md", 2, "b.md", 2)
	c.same("the other way round", c.indexed(), map[string]string{"a.md": "b.md@1/2", "b.md": "", "c.md": "d.md@1/2 b.md@2", "d.md": "b.md@2/2"})
	// The mark of an old version may lead back to the file as it is now.
	c.put("a.md", "evidence, edited", "", 1)
	c.mark("b.md", 2, "a.md", 2)
	c.same("an old version that leads back", labelText(c.label("a.md", 1)), "b.md@1/2 a.md@2")
}
