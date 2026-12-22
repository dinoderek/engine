package gatecmd

import (
	"bytes"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
	"github.com/dinoderek/engine/internal/gatewrite"
)

// served points a marked session's rig at a real control server, on whose
// one task it runs, and whose disk has free bytes left.
func served(t *testing.T, free uint64) (*recordRig, *control.Store) {
	t.Helper()
	g := markedRig(t, unitMarker)
	store, err := control.Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := control.Service{Store: store, Now: g.env.Now, Logf: t.Logf, FreeSpace: func(string) (uint64, error) { return free, nil }}
	operator := control.Actor{Name: "operator", Role: "operator"}
	do := func(r control.Request) control.Response {
		t.Helper()
		r.Key = control.Secret()
		out, err := svc.Execute(operator, r)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	repo := do(control.Request{Op: "create", Item: control.Item{Kind: "repo", Title: "Demo", Slug: "owner/demo", Remote: "git@example.test:owner/demo.git"}}).Item
	plan := do(control.Request{Op: "create", Item: control.Item{Kind: "plan", Repo: repo.ID, Title: "A feature", Body: "Agreed requirements"}}).Item
	task := do(control.Request{Op: "create", Item: control.Item{Kind: "task", Repo: repo.ID, Plan: plan.ID, Title: "Build", Body: "## Outcome\nWorks\n## Tests\nProve it"}}).Item
	do(control.Request{Op: "approve", ID: plan.ID, Version: plan.Version})
	claimed := do(control.Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude"})
	server := httptest.NewServer(control.Handler(svc, control.Secret(), t.Logf))
	t.Cleanup(server.Close)
	dir := filepath.Dir(g.vars["ENGINE_SERVER_TOKEN_FILE"])
	writeFile(t, filepath.Join(dir, "server-session.json"), `{"Attempt":"`+claimed.Attempt.ID+`","URL":"`+server.URL+`"}`)
	g.vars["ENGINE_ATTEMPT_ID"], g.vars["ENGINE_SERVER_URL"] = claimed.Attempt.ID, server.URL
	g.env.Connect = func() (control.Client, error) {
		return control.Client{URL: server.URL, Token: claimed.Credential}, nil
	}
	return g, store
}

// storedRuns is the repository's stored runs with every row, their worktree's
// own run ID left out, and the names of the kept observations.
func storedRuns(t *testing.T, store *control.Store) (string, []os.DirEntry) {
	t.Helper()
	var out bytes.Buffer
	if err := store.Read(t.Context(), func(tx *control.Tx) error {
		repo, _ := tx.RepoBySlug("owner/demo")
		for _, run := range tx.GateRunsOf(repo.ID, 10) {
			text := control.Encode(run) + control.Encode(tx.GateRecordOf(repo.ID, run.Run.Run)) + "\n"
			out.WriteString(strings.ReplaceAll(text, run.Run.Run, "RUN"))
		}
		return tx.Err()
	}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(store.ObservationDir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return out.String(), entries
}

// From a marked capture to a real server: the observations are kept as
// built. On a server short of disk they are dropped with a reason, and the
// run, its judgement and what is kept unsent are the same either way.
func TestACaptureReachesTheObservationCache(t *testing.T) {
	t.Parallel()
	g, store := served(t, 100<<30)
	line, warnings := g.captured()
	healthy, entries := storedRuns(t, store)
	if warnings != "" || len(entries) != 1 || !strings.HasPrefix(line, "gate run ") {
		t.Fatalf("printed %q, warned %q, kept %v", line, warnings, entries)
	}
	data, err := os.ReadFile(filepath.Join(store.ObservationDir(), entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if set, err := gate.DecodeObservations(data, nil); err != nil || set.Cases != 2 || !strings.Contains(line, set.Run) {
		t.Errorf("kept %+v, %v", set, err)
	}
	if _, warnings = g.captured(); warnings != "" {
		t.Errorf("the same capture again: %q", warnings)
	}
	if again, entries := storedRuns(t, store); again != healthy || len(entries) != 1 {
		t.Errorf("the same capture again stored %s and %d files", again, len(entries))
	}

	full, fullStore := served(t, 1<<30)
	fullLine, warnings := full.captured()
	if warnings != "engine gate record: test observations dropped: the server's disk is low on space\n" {
		t.Errorf("a full disk: warned %q", warnings)
	}
	failed, entries := storedRuns(t, fullStore)
	if failed != healthy || len(entries) != 0 || len(g.unsent())+len(full.unsent()) != 0 {
		t.Errorf("a full disk stored\n%s, want\n%s; kept %v", failed, healthy, entries)
	}
	if judged := func(s string) string { _, after, _ := strings.Cut(s, ": "); return after }; judged(fullLine) != judged(line) {
		t.Errorf("a full disk printed %q, not %q", fullLine, line)
	}
	// An unmarked capture stores the same run and no observations.
	plain, plainStore := served(t, 100<<30)
	if err := os.Remove(filepath.Join(plain.root, gatewrite.MarkerPath)); err != nil {
		t.Fatal(err)
	}
	plain.captured()
	if unmarked, entries := storedRuns(t, plainStore); unmarked != healthy || len(entries) != 0 {
		t.Errorf("unmarked stored\n%s, want\n%s; kept %v", unmarked, healthy, entries)
	}
}
