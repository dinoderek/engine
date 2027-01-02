package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// foundPage is what engine initiative search --json prints.
type foundPage struct {
	Complete bool   `json:"complete"`
	Next     string `json:"next"`
	Hits     []struct {
		control.SearchHit
		Read string `json:"read"`
	} `json:"hits"`
}

func (f foundPage) names() []string {
	names := []string{}
	for _, h := range f.Hits {
		names = append(names, h.Kind+" "+h.ID)
	}
	return names
}

// search is one page of the search command's answer.
func (p *serverProcess) search(args ...string) foundPage {
	p.t.Helper()
	var out foundPage
	if err := json.Unmarshal([]byte(p.run("", append([]string{"initiative", "search", "--json"}, args...)...)), &out); err != nil {
		p.t.Fatal(err)
	}
	return out
}

// indexed is search once the server's index has caught up.
func (p *serverProcess) indexed(args ...string) foundPage {
	p.t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if out := p.search(args...); out.Complete {
			return out
		}
	}
	p.t.Fatalf("the index never covered %v; stderr %s", args, p.stderr.String())
	return foundPage{}
}

// refusal is what the engine command says as it fails.
func (p *serverProcess) refusal(args ...string) string {
	p.t.Helper()
	cmd := engineCommand(p.t.Context(), p.t, p.home, args...)
	cmd.Env = append(cmd.Env, "ENGINE_SERVER_URL="+p.url())
	out, err := cmd.CombinedOutput()
	if err == nil {
		p.t.Errorf("engine %s was not refused: %s", strings.Join(args, " "), out)
	}
	return string(out)
}

// reads runs the command a hit names, as a shell would split it.
func (p *serverProcess) reads(command string) string {
	p.t.Helper()
	words := shellWords(command)
	check(p.t, words[0] == "engine", "a hit's command is %s", command)
	return p.run("", words[1:]...)
}

func TestEvidenceIsSearchedAndReadThroughTheCLI(t *testing.T) {
	t.Parallel()
	home, db := serverHome(t), filepath.Join(t.TempDir(), "control.db")
	p := startServer(t, home, db)
	p.made("", "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "git@example.test:owner/demo.git")
	create := func(word string) string {
		return p.made("The quokka goal.\n", "init", "create", "--repo", "demo", "--word", word, "--title", "Speed", "--brief-file", "-")
	}
	id, other := create("speed"), create("other")
	name := "demo-speed-" + id
	plan := p.made("", "plan", "create", "--repo", "demo", "--word", "cache", "--title", "Cache reads", "--initiative", id, "--idea")
	pr := fmt.Sprintf("https://github.com/owner/demo/pull/%d", 7)
	p.run("", "plan", "finish", plan, "--pr", pr, "--result", "A quokka result", "--lesson", "Measure first")
	running := p.made("", "plan", "create", "--repo", "demo", "--word", "index", "--title", "Index", "--initiative", id)
	task := p.made("", "task", "create", "--repo", "demo", "--plan", running, "--word", "index", "--title", "Quokka task")
	p.run("", "task", "complete-external", task, "--version", "1", "--pr", pr)
	p.run("", "init", "finding", id, "An open quokka")
	p.run("", "init", "finding", id, "A settled quokka")
	p.run("", "init", "finding", id, "--close", "2")
	odd := "raw/it's $(odd).md"
	p.run(strings.Repeat("Much else. ", 20000)+"The quokka is deep inside.", "init", "file", "put", id, odd)
	p.run("quokka\x00", "init", "file", "put", id, "photo.png", "--about", "A quokka in a picture")
	p.run("A hidden quokka", "init", "file", "put", id, "hidden.md")
	p.run("", "init", "file", "rm", id, "hidden.md")
	p.run("A rival quokka", "init", "file", "put", other, "rival.md")

	found := p.indexed(name, "QUOKKA")
	want := []string{"task " + task, "document photo.png", "brief " + id, "document " + odd, "finding 1", "plan " + plan, "finding 2"}
	if !slices.Equal(found.names(), want) || found.Next != "" {
		t.Fatalf("found %q, then %q; want %q", found.names(), found.Next, want)
	}
	for i, holds := range []string{"Quokka task", "quokka\x00", "The quokka goal.", "The quokka is deep inside.", "An open quokka", "A quokka result", "A settled quokka"} {
		if got := p.reads(found.Hits[i].Read); !strings.Contains(got, holds) {
			t.Errorf("%s lacks %q", found.Hits[i].Read, holds)
		}
	}
	text := p.run("", "initiative", "search", name, "quokka")
	for _, h := range found.Hits {
		check(t, strings.Contains(text, h.Read+"\n") && strings.Contains(text, h.Excerpt), "the text lacks %s %s", h.Kind, h.ID)
		check(t, len([]rune(h.Excerpt)) <= 240, "a long excerpt of %s", h.ID)
	}
	check(t, strings.Contains(text, "The quokka is deep inside."), "the excerpt is not near the match")
	for _, kind := range control.SearchKinds {
		for _, h := range p.search(id, "quokka", "--kind", kind).Hits {
			check(t, h.Kind == kind, "--kind %s found a %s", kind, h.Kind)
		}
	}
	check(t, strings.Contains(p.run("", "initiative", "search", id, "hidden"), "Nothing holds every word."), "hidden text was found")
	check(t, slices.Equal(p.search(other, "quokka").names(), []string{"brief " + other, "document rival.md"}), "another initiative's evidence was found")

	// A page ends with a cursor, which an edit ends.
	first := p.search(id, "quokka", "--limit", "3")
	second := p.search(id, "quokka", "--limit", "9", "--after", first.Next)
	check(t, len(first.Hits) == 3 && slices.Equal(append(first.names(), second.names()...), want), "the pages are not the list")
	check(t, strings.Contains(p.refusal("initiative", "search", other, "quokka", "--after", first.Next), "another search"), "a cursor of another initiative went on")
	p.run("Now about wombats.", "init", "file", "put", id, odd, "--version", "1")
	check(t, strings.Contains(p.refusal("initiative", "search", id, "quokka", "--after", first.Next), "search-changed: "), "a stale cursor went on")
	check(t, strings.Contains(p.reads(found.Hits[3].Read), "The quokka is deep inside."), "the version found is no longer readable")
	now := p.indexed(id, "wombats")
	check(t, len(now.Hits) == 1 && now.Hits[0].Version == 2 && p.reads(now.Hits[0].Read) == "Now about wombats.", "the new version is not found")
	check(t, !slices.Contains(p.search(id, "quokka").names(), "document "+odd), "the old version is found")

	// The index, and so a search, survives a restart. The log tells nothing of any.
	logged := p.stderr.String()
	p.stop()
	p = startServer(t, home, db)
	check(t, len(p.indexed(id, "wombats").Hits) == 1, "nothing is found after a restart")
	p.run("", "delete", id)
	check(t, strings.Contains(p.refusal("initiative", "search", id, "wombats"), id+" is deleted"), "a deleted initiative is searched")
	logged = strings.ToLower(logged + p.stderr.String())
	check(t, !strings.Contains(logged, "quokka") && !strings.Contains(logged, "wombat"), "the log tells what was searched: %s", logged)
}

// While a document changes, every hit names a version that holds its excerpt.
func TestASearchBesideEditsShowsWhatItsVersionHolds(t *testing.T) {
	t.Parallel()
	p := startServer(t, serverHome(t), filepath.Join(t.TempDir(), "control.db"))
	p.made("", "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "git@example.test:owner/demo.git")
	id := p.made("", "init", "create", "--repo", "demo", "--word", "speed", "--title", "Speed")
	const versions = 8
	done := make(chan error, 1)
	put := func(version int) error {
		args := []string{"init", "file", "put", id, "notes.md"}
		if version > 1 {
			args = append(args, "--version", fmt.Sprint(version-1))
		}
		cmd := engineCommand(t.Context(), t, p.home, args...)
		cmd.Env = append(cmd.Env, "ENGINE_SERVER_URL="+p.url())
		cmd.Stdin = strings.NewReader(fmt.Sprintf("The quokka is number %d.", version))
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("version %d: %w: %s", version, err, out)
		}
		return nil
	}
	if err := put(1); err != nil {
		t.Fatal(err)
	}
	p.indexed(id, "quokka")
	go func() {
		for version := 2; version <= versions; version++ {
			if err := put(version); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for editing := true; editing; {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			editing = false
		default:
		}
		for _, h := range p.search(id, "quokka").Hits {
			if want := fmt.Sprintf("The quokka is number %d.", h.Version); h.Excerpt != want || p.reads(h.Read) != want {
				t.Errorf("version %d: %q", h.Version, h.Excerpt)
			}
		}
	}
	if got := p.indexed(id, "quokka"); len(got.Hits) != 1 || got.Hits[0].Version != versions {
		t.Errorf("at last: %+v", got)
	}
}

// A curator settles a finding and marks a document through the CLI. A later
// reader finds who did it and why, and the original, also after a restart.
func TestCurationKeepsTheEvidenceThroughTheCLI(t *testing.T) {
	t.Parallel()
	home, db := serverHome(t), filepath.Join(t.TempDir(), "control.db")
	p := startServer(t, home, db)
	p.made("", "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "git@example.test:owner/demo.git")
	id := p.made("", "init", "create", "--repo", "demo", "--word", "speed", "--title", "Speed")
	p.run("The quokka takes 9 s.", "init", "file", "put", id, "old.md", "--about", "The first run")
	p.run("The quokka takes 4 s.", "init", "file", "put", id, "new.md", "--about", "The second run")
	p.run("", "init", "finding", id, "The quokka is slow")
	p.run("", "init", "finding", id, "--close", "1", "--file", "new.md", "--version", "1", "--why", "It was measured again")
	p.run("", "init", "file", "supersede", id, "old.md", "--version", "1", "--by", "new.md", "--by-version", "1", "--why", "Its host was busy")
	labelled := func(when string) {
		t.Helper()
		check(t, slices.Equal(p.indexed(id, "quokka").names(), []string{"document new.md", "finding 1"}), "%s: the superseded document is found", when)
		all := p.search(id, "quokka", "--include-superseded")
		check(t, slices.Equal(all.names(), []string{"document new.md", "document old.md", "finding 1"}), "%s: found %q of all", when, all.names())
		old := all.Hits[1]
		check(t, old.Status == "superseded" && old.Superseded != nil && old.Superseded.Name == "new.md", "%s: the hit is %+v", when, old)
		check(t, strings.Contains(p.reads(old.Read), "The quokka takes 9 s."), "%s: the original is not read", when)
		check(t, strings.Contains(p.run("", "init", "load", id), "superseded by new.md version 1\n"), "%s: the index has no label", when)
		shown := p.run("", "init", "finding", id, "--show", "1")
		check(t, strings.Contains(shown, "It was measured again") && strings.Contains(shown, "Evidence: new.md version 1\n"), "%s: the finding reads %s", when, shown)
	}
	labelled("at first")
	check(t, strings.Contains(p.refusal("init", "file", "supersede", id, "new.md", "--version", "1", "--by", "old.md", "--by-version", "1", "--why", "x"), "supersede each other"), "a ring was made")
	p.stop()
	p = startServer(t, home, db)
	labelled("after a restart")

	p.run("", "init", "file", "rm", id, "new.md")
	check(t, slices.Equal(p.indexed(id, "quokka").names(), []string{"document old.md", "finding 1"}), "the document stays superseded by a hidden one")
	seen := p.run("", "init", "load", id) + p.run("", "init", "finding", id, "--show", "1") + p.run("", "init", "file", "superseded", id) + p.run("", "updates", id)
	check(t, !strings.Contains(seen, "new.md"), "a hidden document is named: %s", seen)
	p.run("", "init", "file", "restore", id, "new.md")
	labelled("after the restore")
	p.run("", "init", "file", "unsupersede", id, "old.md", "--mark", "1", "--why", "Its host was idle")
	check(t, len(p.indexed(id, "quokka").Hits) == 3, "the undone mark still counts")
	history := p.run("", "init", "file", "superseded", id) + p.run("", "updates", id)
	for _, why := range []string{"Its host was busy", "Its host was idle"} {
		check(t, strings.Count(history, why) == 2, "the history tells %q other than in both places: %s", why, history)
	}
}
