package cli

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// unindexed makes the database of a stopped server one from before there was
// an index: its records have no revision, and no index lies beside it.
func unindexed(t *testing.T, db string) {
	t.Helper()
	execSQL(t, db, "DELETE FROM knowledge_revision")
	index, err := filepath.Glob(db + ".knowledge-*")
	if err != nil || len(index) == 0 {
		t.Fatalf("no index beside %s: %v", db, err)
	}
	for _, path := range index {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}

// building is an answer from an index that has begun and is not complete. A
// file that cannot be read keeps it so, however fast the server builds it.
func (p *serverProcess) building(id, word string) control.SearchResult {
	p.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		out, err := p.operator().Call(p.t.Context(), control.Request{Op: control.OpSearch, ID: id, Search: &control.SearchRequest{Query: word, Limit: control.MaxSearchLimit}})
		if err != nil {
			continue // it has not opened the index yet
		}
		if out.Search.Complete {
			p.t.Fatal("an index that lacks a file says that it is complete")
		}
		if len(out.Search.Hits) > 0 {
			return *out.Search
		}
	}
	p.t.Fatalf("the index never began; stderr %s", p.stderr.String())
	return control.SearchResult{}
}

// An installation from before the index gets one. The server stops twice while
// it builds, a file is damaged, and documents are edited and hidden meanwhile.
// No answer then holds an old, hidden or foreign text or calls itself complete,
// and the last has everything.
func TestAnEarlierInstallationIsIndexedThroughRestartsAndEdits(t *testing.T) {
	t.Parallel()
	home, db := serverHome(t), filepath.Join(t.TempDir(), "control.db")
	p := startServer(t, home, db)
	initiative := func(repo string) string {
		p.made("", "repo", "add", "--title", repo, "--slug", "owner/"+repo, "--remote", "git@example.test:owner/"+repo+".git")
		return p.made("The goal.", "init", "create", "--repo", repo, "--word", "speed", "--title", "Speed", "--brief-file", "-")
	}
	id, far := initiative("demo"), initiative("far")
	p.run("A foreign quokka.", "init", "file", "put", far, "foreign.md")
	const documents = 40
	want := []string{}
	hash := ""
	for i := range documents {
		name, text := fmt.Sprintf("notes/%02d.md", i), fmt.Sprintf("Quokka number %d.", i)
		p.run(text, "init", "file", "put", id, name)
		hash = fmt.Sprintf("%x", sha256.Sum256([]byte(text))) // the last is the damaged one
		want = append(want, "document "+name)
	}
	p.run("A hidden quokka.", "init", "file", "put", id, "hidden.md")
	p.run("", "init", "file", "rm", id, "hidden.md")
	p.indexed(id, "quokka") // the index file is there
	p.stop()

	unindexed(t, db)
	blob := filepath.Join(filepath.Dir(db), control.ArchiveDirName, hash[:2], hash+".gz")
	if err := os.Rename(blob, blob+".away"); err != nil {
		t.Fatal(err)
	}
	sound := func(when string, hits []control.SearchHit) {
		t.Helper()
		for _, h := range hits {
			if !slices.Contains(want, "document "+h.ID) || !strings.Contains(h.Excerpt, "uokka") {
				t.Errorf("%s: found %+v", when, h)
			}
		}
	}
	p = startServer(t, home, db)
	sound("at first", p.building(id, "quokka").Hits)
	p.stop()
	p = startServer(t, home, db)
	sound("after a restart", p.building(id, "quokka").Hits)
	p.run("Now a wombat.", "init", "file", "put", id, "notes/00.md", "--version", "1")
	p.run("", "init", "file", "rm", id, "notes/01.md")
	want = want[2:]
	sound("after the edits", p.building(id, "quokka").Hits)
	p.stop()

	if err := os.Rename(blob+".away", blob); err != nil {
		t.Fatal(err)
	}
	p = startServer(t, home, db)
	p.run("Another quokka.", "init", "file", "put", id, "notes/new.md") // which also ends the wait for the damaged file
	want = append(want, "document notes/new.md")
	got := p.indexed(id, "quokka", "--limit", fmt.Sprint(control.MaxSearchLimit)).names()
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("found %q, want %q", got, want)
	}
	check(t, slices.Equal(p.indexed(id, "wombat").names(), []string{"document notes/00.md"}), "the edit is not found")
	check(t, slices.Equal(p.indexed(far, "quokka").names(), []string{"document foreign.md"}), "the other repository's initiative has other evidence")
}
