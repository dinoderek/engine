package gatewrite

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDataDirHonoursXDGDataHome(t *testing.T) {
	t.Parallel()
	env := func(v string) func(string) string {
		return func(k string) string { return map[string]string{"XDG_DATA_HOME": v}[k] }
	}
	for _, c := range []struct {
		getenv     func(string) string
		home, want string
	}{{env("/x"), "/h", "/x/engine"}, {env(""), "/h", "/h/.local/share/engine"}, {nil, "/h", "/h/.local/share/engine"}} {
		if got, err := DataDir(c.getenv, c.home); err != nil || got != c.want {
			t.Errorf("DataDir(home %s) = %q, %v; want %q", c.home, got, err, c.want)
		}
	}
	if _, err := DataDir(env(""), ""); err == nil {
		t.Error("no XDG_DATA_HOME and no home: want an error")
	}
}

// Kept records list oldest first, each under the worktree it was built
// in; a deleted one is gone with its worktree file.
func TestUnsentKeepsRecordsByWorktree(t *testing.T) {
	t.Parallel()
	u := UnsentIn(t.TempDir())
	if runs, err := u.Runs(); err != nil || runs != nil {
		t.Fatalf("no folder: %v, %v", runs, err)
	}
	wt, other := t.TempDir(), t.TempDir()
	for _, k := range []struct{ run, wt string }{{"20261219T130000Z-b", wt}, {"20261219T120000Z-a", wt + "/."}, {"20261219T125000Z-c", other}} {
		start, _ := RunStarted(k.run)
		if err := u.Keep(k.run, k.wt, []byte(`{"started":"`+start.Format(time.RFC3339)+`","run":"`+k.run+`"}`)); err != nil {
			t.Fatal(err)
		}
	}
	if err := u.Keep("../escape", wt, nil); err == nil {
		t.Error("a run ID that is no file name: want an error")
	}
	runs, err := u.Runs()
	if want := []string{"20261219T120000Z-a", "20261219T125000Z-c", "20261219T130000Z-b"}; err != nil || !slices.Equal(runs, want) {
		t.Errorf("Runs = %v, %v; want %v", runs, err, want)
	}
	mine, err := u.Of(wt, time.Time{}, time.Time{})
	if want := []string{"20261219T120000Z-a", "20261219T130000Z-b"}; err != nil || !slices.Equal(mine, want) {
		t.Errorf("Of = %v, %v; want %v", mine, err, want)
	}
	at := func(h, m, s int) time.Time { return time.Date(2026, 12, 19, h, m, s, 0, time.UTC) }
	for _, c := range []struct {
		from, until time.Time
		want        []string
	}{
		{at(12, 0, 0).Add(500 * time.Millisecond), time.Time{}, []string{"20261219T120000Z-a", "20261219T130000Z-b"}},
		{at(12, 0, 1), time.Time{}, []string{"20261219T130000Z-b"}},
		{time.Time{}, at(13, 0, 0), []string{"20261219T120000Z-a"}},
		{at(12, 30, 0), at(13, 0, 0), nil},
	} {
		if got, err := u.Of(wt, c.from, c.until); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("Of(%s, %s) = %v, %v; want %v", c.from, c.until, got, err, c.want)
		}
	}
	if data, err := u.Read("20261219T120000Z-a"); err != nil || string(data) != `{"started":"2026-12-19T12:00:00Z","run":"20261219T120000Z-a"}` {
		t.Errorf("Read = %q, %v", data, err)
	}
	if err := u.Delete("20261219T120000Z-a"); err != nil {
		t.Fatal(err)
	}
	if err := u.Delete("20261219T120000Z-a"); err != nil {
		t.Errorf("deleting again: %v", err)
	}
	entries, _ := os.ReadDir(u.Dir)
	if len(entries) != 4 {
		t.Errorf("%d files left, want two records and their worktree files", len(entries))
	}
}

// Prune deletes the records, and worktree files, last changed more than
// UnsentAge ago, and keeps the rest.
func TestUnsentPrunesRecordsOlderThan30Days(t *testing.T) {
	t.Parallel()
	u := UnsentIn(t.TempDir())
	now := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	for _, run := range []string{"old", "new"} {
		if err := u.Keep(run, t.TempDir(), []byte("x\n")); err != nil {
			t.Fatal(err)
		}
	}
	old := now.Add(-UnsentAge - time.Minute)
	for _, name := range []string{"old.jsonl", "old.worktree"} {
		if err := os.Chtimes(filepath.Join(u.Dir, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	young := now.Add(-UnsentAge + time.Minute)
	if err := os.Chtimes(u.Path("new"), young, young); err != nil {
		t.Fatal(err)
	}
	n, err := u.Prune(now)
	if runs, _ := u.Runs(); err != nil || n != 1 || !slices.Equal(runs, []string{"new"}) {
		t.Errorf("Prune = %d, %v; left %v, want new only", n, err, runs)
	}
	if _, err := os.Stat(filepath.Join(u.Dir, "old.worktree")); !os.IsNotExist(err) {
		t.Errorf("the old worktree file is left: %v", err)
	}
	if n, err := UnsentIn(t.TempDir()).Prune(now); n != 0 || err != nil {
		t.Errorf("no folder: %d, %v", n, err)
	}
}

// Past MaxUnsent records, Prune deletes the oldest.
func TestUnsentKeepsAtMostMaxUnsent(t *testing.T) {
	t.Parallel()
	u := UnsentIn(t.TempDir())
	start := time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)
	wt := t.TempDir()
	for i := range MaxUnsent + 3 {
		if err := u.Keep(RunID(start.Add(time.Duration(i)*time.Second), "mac", wt), wt, []byte("x\n")); err != nil {
			t.Fatal(err)
		}
	}
	n, err := u.Prune(start)
	runs, _ := u.Runs()
	if err != nil || n != 3 || len(runs) != MaxUnsent || !strings.HasPrefix(runs[0], "20261219T120003Z-") {
		t.Errorf("Prune = %d, %v; %d left from %s", n, err, len(runs), runs[0])
	}
}

// A run ID starts with its run's UTC start, and is the same for the same
// run and another for another host, worktree or start.
func TestRunID(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 19, 21, 15, 0, 250, time.FixedZone("x", 3600))
	id := RunID(start, "mac", "/w")
	if got, ok := RunStarted(id); !ok || !got.Equal(start.Truncate(time.Second)) || !strings.HasPrefix(id, "20261219T201500Z-") {
		t.Errorf("RunID = %s, starting %s, %v", id, got, ok)
	}
	if id != RunID(start, "mac", "/w") || id == RunID(start, "pc", "/w") || id == RunID(start, "mac", "/v") || id == RunID(start.Add(1), "mac", "/w") {
		t.Error("RunID is not one per run")
	}
	if _, ok := RunStarted("old"); ok {
		t.Error("RunStarted(old): want false")
	}
}
