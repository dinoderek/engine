package cli

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestInitiativeFileSurvivesBackupAndRestore(t *testing.T) {
	t.Parallel()
	home, db := serverHome(t), filepath.Join(t.TempDir(), "control.db")
	p := startServer(t, home, db)
	repo := p.made("", "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "git@example.test:owner/demo.git")
	id := p.made("", "init", "create", "--repo", repo, "--word", "speed", "--title", "Speed")
	data := make([]byte, 20<<20)
	_, _ = rand.NewChaCha8([32]byte{9}).Read(data)
	p.call(t, control.Request{Op: control.OpFilePut, ID: id, File: &control.InitiativeFileRequest{
		Name: "unfinished", Size: int64(len(data)), Hash: fmt.Sprintf("%x", sha256.Sum256(data)), Upload: "interrupted", Data: data[:control.ArchiveChunkSize],
	}})
	check(t, p.run("", "init", "file", "list", id) == "", "interrupted upload listed")
	input := filepath.Join(t.TempDir(), "input")
	if err := os.WriteFile(input, data, 0o600); err != nil {
		t.Fatal(err)
	}
	p.run("", "init", "file", "put", id, "raw/bench", input)
	p.run("", "init", "measure", "add", id, "time", "20", "ms", "--file", "raw/bench", "--command", "bench")
	p.run("", "init", "measure", "target", id, "time", "10", "ms")
	check(t, strings.Contains(p.run("", "init", "show", id), "start 20  now 20 ("), "reading missing")
	read := func(p *serverProcess) {
		t.Helper()
		check(t, p.run("", "init", "file", "get", id, "raw/bench") == string(data), "file bytes changed")
		check(t, !strings.Contains(p.run("", "init", "file", "list", id), "unfinished"), "interrupted upload listed")
	}
	read(p)
	p.stop()
	dir := t.TempDir()
	backup := filepath.Join(dir, "restored.db")
	cmd := engineCommand(t.Context(), t, home, "serve", "--backup", backup, "--db", db)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("backup: %v %s", err, out)
	}
	if err := os.Rename(control.BackupArchive(backup), filepath.Join(dir, control.ArchiveDirName)); err != nil {
		t.Fatal(err)
	}
	p = startServer(t, home, backup)
	read(p)
	check(t, strings.Contains(p.run("", "init", "measure", "list", id), "raw/bench v1"), "measurement lost")
	p.stop()
}

// run runs the engine command against p as the operator, with stdin, and
// returns what it printed.
func (p *serverProcess) run(stdin string, args ...string) string {
	p.t.Helper()
	cmd := engineCommand(p.t.Context(), p.t, p.home, args...)
	cmd.Env = append(cmd.Env, "ENGINE_SERVER_URL="+p.url())
	cmd.Stdin = strings.NewReader(stdin)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		p.t.Fatalf("engine %s: %v: %s", strings.Join(args, " "), err, stderr.String())
	}
	return string(out)
}

// made is the ID of the item a create printed.
func (p *serverProcess) made(stdin string, args ...string) string {
	p.t.Helper()
	var out control.Response
	if err := json.Unmarshal([]byte(p.run(stdin, args...)), &out); err != nil || out.Item == nil {
		p.t.Fatalf("engine %s printed no item: %v", strings.Join(args, " "), err)
	}
	return out.Item.ID
}

// An initiative is created, filled and read through the CLI against a real
// server, whose database a server without initiatives wrote, and is all
// there after a restart.
func TestAnInitiativeIsKeptThroughTheCLIOnAnEarlierDatabase(t *testing.T) {
	t.Parallel()
	home, db := serverHome(t), filepath.Join(t.TempDir(), "control.db")
	p := startServer(t, home, db)
	repo := p.made("", "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "git@example.test:owner/demo.git")
	old := p.made("What was agreed", "plan", "create", "--repo", "demo", "--word", "old", "--title", "An old plan", "--body-file", "-")
	p.stop()
	execSQL(t, db, "DROP TABLE initiative_briefs; DROP TABLE initiative_findings; DROP INDEX items_initiative;")

	p = startServer(t, home, db)
	in := p.made("Be twice as fast.", "init", "create", "--repo", repo, "--word", "speed", "--title", "Speed", "--brief-file", "-")
	name := "demo-speed-" + in
	idea := func(word, title string) string {
		return p.made("", "plan", "create", "--repo", "demo", "--word", word, "--title", title, "--initiative", name, "--idea")
	}
	cache, index := idea("cache", "Cache reads"), idea("index", "Add an index")
	p.run("", "plan", "edit", index, "--idea=false", "--order", "1")
	pr := fmt.Sprintf("https://github.com/owner/demo/pull/%d", 7)
	p.run("", "plan", "finish", "demo-cache-"+cache, "--pr", pr, "--result", "Half the time", "--lesson", "Caches help")
	p.run("", "plan", "edit", old, "--initiative", in)
	p.run("", "initiative", "finding", name, "Writes", "are", "slow")
	p.run("Be three times as fast.\n", "initiative", "brief", name, "--file", "-", "--version", "1")
	p.run("", "tell", name, "Mind the cost")
	p.stop()

	p = startServer(t, home, db)
	text := p.run("", "initiative", "show", name)
	for _, want := range []string{name + "  Speed — open (version 2)", "Be three times as fast.", "1. demo-index-" + index + "  Add an index — prepare",
		"2. demo-cache-" + cache + "  Cache reads — done\n      Result: Half the time\n      Lesson: Caches help\n      PR: " + pr,
		"3. demo-old-" + old + "  An old plan — prepare", "awaiting approval", "Writes are slow"} {
		if !strings.Contains(text, want) {
			t.Errorf("show lacks %q:\n%s", want, text)
		}
	}
	var shown control.Response
	if err := json.Unmarshal([]byte(p.run("", "initiative", "show", in, "--json")), &shown); err != nil || shown.Initiative == nil || len(shown.Initiative.Plans) != 3 || len(shown.Initiative.Findings) != 1 {
		t.Errorf("show --json: %+v, %v", shown.Initiative, err)
	}
	check(t, p.run("", "initiative", "brief", in, "--version", "1") == "Be twice as fast.\n", "the first brief is not readable")
	check(t, p.run("", "initiative", "list", "--repo", "demo") == name+"  Speed — open\n", "the list does not hold it")
	var thread control.Response
	if err := json.Unmarshal([]byte(p.run("", "updates", name)), &thread); err != nil || !slices.ContainsFunc(thread.Updates, func(u control.Update) bool { return u.Body == "Mind the cost" }) {
		t.Errorf("its thread lacks the message: %+v, %v", thread.Updates, err)
	}
	p.run("", "delete", name)
	check(t, p.run("", "initiative", "list") == "No initiatives.\n", "a deleted initiative is listed")
	p.run("", "restore", name)
	check(t, strings.Contains(p.run("", "initiative", "show", name), "demo-cache-"+cache), "its plans are not linked again after the restore")
}
