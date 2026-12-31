package control

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// OpPage reads an initiative's page, the text it had at the request's version
// or has now, and OpPageEdit sets its text, its path or both.
const (
	OpPage     = "initiative-page"
	OpPageEdit = "initiative-page-edit"
)

// PageBytes is the most a page's text holds.
const PageBytes = 64 << 10

// InitiativePage is the page an initiative keeps in its repository for people
// without engine. The text is kept here; the task that ends one of the
// initiative's plans writes it to Path (LaunchCheck.Page). Without a path, or
// without a text, there is no page.
type InitiativePage struct {
	Path string `json:"path,omitempty"`
	// Version counts the texts it had, from 1, and Text is that version's,
	// in an OpPage's reply only.
	Version int       `json:"version,omitempty"`
	Words   int       `json:"words,omitempty"`
	By      string    `json:"by,omitempty"`
	At      time.Time `json:"at,omitzero"`
	Text    string    `json:"text,omitempty"`
	// Hashes are the SHA-256 of every text it had, the first version's first,
	// in an OpPage's reply only. By them the file's history tells which text
	// was written last, and whether anyone changed it since.
	Hashes []string `json:"hashes,omitempty"`
}

// InitiativeChange is what an OpPageEdit sets, a nil field staying as it is
// and an empty path clearing it, and whether an OpClose closes in spite of
// what stands in the way.
type InitiativeChange struct {
	Path *string `json:"path,omitempty"`
	Text *string `json:"text,omitempty"`
	Yes  bool    `json:"yes,omitempty"`
}

// pageText is one text of a page.
type pageText struct {
	Version int       `json:"version"`
	Hash    string    `json:"hash"`
	By      string    `json:"by"`
	At      time.Time `json:"at"`
	Text    string    `json:"text"`
}

// upkeep is what an initiative has once, beside its item: its page's path,
// what a session says of the lasting rules, and its last close.
type upkeep struct {
	Path   string        `json:"path,omitempty"`
	Rules  *LastingRules `json:"rules,omitempty"`
	Closed *Closing      `json:"closed,omitempty"`
}

const pageSchema = `CREATE TABLE IF NOT EXISTS initiative_pages (initiative TEXT NOT NULL, version INTEGER NOT NULL,
 data TEXT NOT NULL, PRIMARY KEY(initiative, version)) WITHOUT ROWID;
CREATE TABLE IF NOT EXISTS initiative_upkeep (initiative TEXT PRIMARY KEY, data TEXT NOT NULL) WITHOUT ROWID;
`

func (t *Tx) upkeep(initiative string) upkeep {
	u, _ := fetch[upkeep](t, "SELECT data FROM initiative_upkeep WHERE initiative=?", initiative)
	return u
}

func (t *Tx) putUpkeep(initiative string, u upkeep) {
	t.mustWrite()
	t.exec("INSERT OR REPLACE INTO initiative_upkeep(initiative,data) VALUES(?,?)", initiative, t.encode(u))
}

func (t *Tx) putPageText(initiative string, p pageText) {
	t.mustWrite()
	t.exec("INSERT INTO initiative_pages(initiative,version,data) VALUES(?,?,?)", initiative, p.Version, t.encode(p))
}

// pageText is the text initiative's page had at version, or for 0 has now.
func (t *Tx) pageText(initiative string, version int) (pageText, bool) {
	if version == 0 {
		return fetch[pageText](t, "SELECT data FROM initiative_pages WHERE initiative=? ORDER BY version DESC LIMIT 1", initiative)
	}
	return fetch[pageText](t, "SELECT data FROM initiative_pages WHERE initiative=? AND version=?", initiative, version)
}

// pageOf is initiative's page without its text, nil when it has neither a
// path nor a text.
func (t *Tx) pageOf(initiative string) *InitiativePage {
	last, ok := t.pageText(initiative, 0)
	path := t.upkeep(initiative).Path
	if !ok && path == "" {
		return nil
	}
	return last.page(path)
}

// pagesAt are the initiatives whose page has path, deleted ones too.
func (t *Tx) pagesAt(path string) []Item {
	return fetchAll[Item](t, "SELECT i.data FROM items i JOIN initiative_upkeep u ON u.initiative=i.id WHERE json_extract(u.data, '$.path')=? ORDER BY i.id", path)
}

func (p pageText) page(path string) *InitiativePage {
	return &InitiativePage{Path: path, Version: p.Version, Words: len(strings.Fields(p.Text)), By: p.By, At: p.At}
}

// Kept reports whether p is a page the repository is to hold.
func (p *InitiativePage) Kept() bool { return p != nil && p.Path != "" && p.Version > 0 }

func readPage(tx *Tx, item Item, version int) (Response, error) {
	if version < 0 {
		return Response{}, problem(400, "a page's version is 1 or more")
	}
	text, ok := tx.pageText(item.ID, version)
	if !ok && version > 0 {
		return Response{}, problem(404, "the page of %s had no version %d", item.ID, version)
	}
	page := text.page(tx.upkeep(item.ID).Path)
	page.Text = text.Text
	for _, p := range fetchAll[pageText](tx, "SELECT json_remove(data, '$.text') FROM initiative_pages WHERE initiative=? ORDER BY version", item.ID) {
		page.Hashes = append(page.Hashes, p.Hash)
	}
	return Response{Initiative: &InitiativeView{Item: *slim(item), Page: page}}, nil
}

// editPage sets the text of item's page, which takes the version it was read
// at, its path or both.
func (s Service) editPage(tx *Tx, a Actor, item Item, version int, change InitiativeChange) (Response, error) {
	if err := manages(a); err != nil {
		return Response{}, err
	}
	if change.Path == nil && change.Text == nil || change.Yes {
		return Response{}, problem(400, "an edit of a page sets its text, its path or both")
	}
	var said []string
	if change.Text != nil {
		note, err := s.setPageText(tx, a, item, version, *change.Text)
		if err != nil {
			return Response{}, err
		}
		said = append(said, note)
	}
	if change.Path != nil {
		note, err := setPagePath(tx, item, *change.Path)
		if err != nil {
			return Response{}, err
		}
		said = append(said, note)
	}
	tx.AppendUpdate(a, Request{ID: item.ID}, "page", strings.Join(said, "\n"), s.now())
	return Response{Initiative: &InitiativeView{Item: *slim(item), Page: tx.pageOf(item.ID), Notes: said}}, nil
}

func (s Service) setPageText(tx *Tx, a Actor, item Item, version int, text string) (string, error) {
	last, _ := tx.pageText(item.ID, 0)
	if version != last.Version {
		return "", problem(409, "the page of %s is at version %d: read it with engine initiative page %s, then replace that version", item.ID, last.Version, item.ID)
	}
	text = strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n") + "\n"
	switch {
	case strings.TrimSpace(text) == "":
		return "", problem(400, "a page has a text: clear its path to have no page")
	case len(text) > PageBytes:
		return "", problem(400, "the page has %d bytes: at most %d fit", len(text), PageBytes)
	case !utf8.ValidString(text) || strings.ContainsFunc(text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }):
		return "", problem(400, "a page is text, without control characters")
	}
	if found := namesEngine(tx, reachOf(tx, a), text); len(found) > 0 {
		return "", problem(400, "the page is for people without engine, so it holds neither the word engine, whatever it means there, nor the name or ID of a plan, a task or an initiative. It has %s", strings.Join(found, "; "))
	}
	if text == last.Text {
		return fmt.Sprintf("the page stays at version %d: it has this text", last.Version), nil
	}
	next := pageText{Version: last.Version + 1, Hash: digest([]byte(text)), By: a.Name, At: s.now(), Text: text}
	tx.putPageText(item.ID, next)
	return fmt.Sprintf("page replaced: %d words (version %d)", len(strings.Fields(text)), next.Version), nil
}

// maxFound is how many of the words it refuses a refusal names.
const maxFound = 10

// workRef matches, in lower case, the ID of a plan, a task or an initiative.
var workRef = regexp.MustCompile(`^[pt` + initiativePrefix + `][0-9]+$`)

// namesEngine is what in text names engine or its work, each with its line: the
// word engine, and the ID of a plan, a task or an initiative there is, alone or
// at the end of its name. Of work outside reads it says nothing. Letters and digits make a word, so "engineer" and an
// ID no work has are none.
func namesEngine(tx *Tx, reads reach, text string) []string {
	apart := func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }
	var found []string
	for i, line := range strings.Split(text, "\n") {
		for _, name := range strings.FieldsFunc(line, func(r rune) bool { return r != '-' && apart(r) }) {
			for _, word := range strings.FieldsFunc(strings.ToLower(name), apart) {
				what := ""
				if word == "engine" {
					what = "the word engine"
				} else if workRef.MatchString(word) && reads.item(tx.item(word)) {
					what = map[string]string{"plan": "a plan", "task": "a task", KindInitiative: "an initiative"}[tx.item(word).Kind]
				}
				if what == "" {
					continue
				}
				if len(found) == maxFound {
					return append(found, "and more")
				}
				found = append(found, fmt.Sprintf("%q on line %d (%s)", strings.Trim(name, "-"), i+1, what))
			}
		}
	}
	return found
}

// pagePath is what a page's path is made of. It goes in a card and in commands,
// so it holds nothing a shell or a reader could take for something else, and
// no hidden file or directory.
var pagePath = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*(/[A-Za-z0-9_][A-Za-z0-9._-]*)*$`)

// pageKinds are the endings of a file for people to read.
var pageKinds = []string{".md", ".mdx", ".markdown", ".rst", ".adoc", ".txt", ".html"}

func setPagePath(tx *Tx, item Item, to string) (string, error) {
	u := tx.upkeep(item.ID)
	was := u.Path
	if to != "" {
		if len(to) > 200 || !pagePath.MatchString(to) || !slices.Contains(pageKinds, strings.ToLower(path.Ext(to))) {
			return "", problem(400, "a page's path is relative to its repository, of letters, digits, dots, dashes and underscores, none of its parts hidden, and ends in %s", strings.Join(pageKinds, ", "))
		}
		if name, _, _ := strings.Cut(path.Base(to), "."); strings.ToUpper(name) == name && strings.ToLower(name) != name {
			return "", problem(400, "%s has a name in capitals, as a repository's own files for tools, agents and readers have, and closing removes a page: give it a file of its own", path.Base(to))
		}
		if err := pathFree(tx, item, to); err != nil {
			return "", err
		}
	}
	u.Path = to
	tx.putUpkeep(item.ID, u)
	note := "page path: " + to
	if to == "" {
		note = "no page: its path is cleared"
	}
	if was != "" && was != to {
		note += fmt.Sprintf(". What was written to %s stays in the repository, and no one keeps it up", was)
	}
	return note, nil
}

// pathFree refuses the path another open initiative of the repository keeps
// its page at, and one a closed initiative's page is still to be removed from:
// each would undo the other's.
func pathFree(tx *Tx, item Item, path string) error {
	for _, other := range tx.pagesAt(path) {
		if other.ID == item.ID || other.Repo != item.Repo {
			continue
		}
		u := tx.upkeep(other.ID)
		if other.State == InitiativeOpen && other.Deleted == nil {
			return problem(409, "%s keeps its page at %s", other.ID, path)
		}
		if u.Closed != nil && u.Closed.Removal != "" && !Closed(tx.item(u.Closed.Removal).State) {
			return problem(409, "%s is still to remove the page of %s at %s: finish it, or drop it with engine drop %s", u.Closed.Removal, other.ID, path, u.Closed.Removal)
		}
	}
	return nil
}

// pageDue is the initiative whose page task is to write into its PR, or "":
// task ends a plan of an open initiative that keeps a page.
func pageDue(tx *Tx, task Item) string {
	if task.Kind != "task" {
		return ""
	}
	plan := Root(tx, task)
	link := linkOf(tx, plan)
	if link == nil || tx.item(link.ID).State != InitiativeOpen || !tx.pageOf(link.ID).Kept() || !endsPlan(plan, tx.ItemsOfPlan(plan.ID), task.ID) {
		return ""
	}
	return link.ID
}

// endsPlan reports whether task, about to start, is the one that ends plan: in
// plan delivery its acceptance task, and else the last of its tasks to start.
func endsPlan(plan Item, tasks []Item, task string) bool {
	if EffectiveDelivery(plan) == DeliveryPlan {
		final, err := finalTask(plan, tasks)
		return err == nil && final == task
	}
	return !slices.ContainsFunc(tasks, func(t Item) bool { return t.ID != task && (t.State == "todo" || t.State == "failed") })
}
