package hostops

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gatewrite"
	"github.com/dinoderek/engine/internal/session"
)

// keepUnsent keeps a record of the run that started at started, built in
// worktree, in the rig's data directory, and returns its run ID.
func keepUnsent(t *testing.T, d Deps, started time.Time, worktree string) string {
	t.Helper()
	data, err := gatewrite.DataDir(d.Getenv, d.Home)
	if err != nil {
		t.Fatal(err)
	}
	run := gatewrite.RunID(started, "mac", worktree)
	if err := gatewrite.UnsentIn(data).Keep(run, worktree, []byte(`{"kind":"run","started":"`+started.Format(time.RFC3339Nano)+`","run":"`+run+`"}`+"\n")); err != nil {
		t.Fatal(err)
	}
	return run
}

func gateNames(a Archived) []string {
	var out []string
	for _, n := range names(a) {
		if strings.HasPrefix(n, GateRunDir) {
			out = append(out, n)
		}
	}
	return out
}

// The archive returns the unsent records of its own run, newest first, as
// gate-runs/<run id>.jsonl: built in its worktree, after it spawned and
// before a later run of that worktree spawned; never another worktree's or
// another attempt's.
func TestArchiveReturnsOnlyItsOwnUnsentGateRecords(t *testing.T) {
	t.Parallel()
	r := newArchiveRig(t, "")
	data := t.TempDir()
	r.d.Getenv = func(k string) string { return map[string]string{"XDG_DATA_HOME": data}[k] }
	wt, spawned := filepath.Join(r.d.Home, "wt"), fixedNow()
	first := keepUnsent(t, r.d, spawned.Add(time.Minute), wt)
	second := keepUnsent(t, r.d, spawned.Add(time.Hour), wt+"/")
	keepUnsent(t, r.d, spawned.Add(2*time.Minute), filepath.Join(r.d.Home, "other"))
	keepUnsent(t, r.d, spawned.Add(-time.Minute), wt)
	got, err := Archive(r.d, ArchiveRequest{RunID: "r-7-a"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{GateRunDir + second + ".jsonl", GateRunDir + first + ".jsonl"}; !slices.Equal(gateNames(got), want) || len(got.Skipped) > 0 || len(got.Unread) > 0 {
		t.Fatalf("gate records %v (skipped %v, unread %v), want %v", gateNames(got), got.Skipped, got.Unread, want)
	}
	writeRun(t, home{dir: r.d.Home}, session.Record{RunID: "r-7-b", Name: "r-7", Harness: "fake", Worktree: wt, Spawned: spawned.Add(30 * time.Minute)})
	if got, err = Archive(r.d, ArchiveRequest{RunID: "r-7-a"}); err != nil || !slices.Equal(gateNames(got), []string{GateRunDir + first + ".jsonl"}) {
		t.Errorf("after the worktree's next run spawned, the first run archived %v, %v", gateNames(got), err)
	}
	if got, err = Archive(r.d, ArchiveRequest{RunID: "r-7-b"}); err != nil || !slices.Equal(gateNames(got), []string{GateRunDir + second + ".jsonl"}) {
		t.Errorf("the next run archived %v, %v", gateNames(got), err)
	}
	if _, err := os.Stat(filepath.Join(data, "engine", gatewrite.UnsentDir, first+".jsonl")); err != nil {
		t.Errorf("the archive changed the unsent records: %v", err)
	}
}

// The archive takes at most maxResultFiles unsent records, newest first,
// and never a symbolic link, and names what it left.
func TestArchiveBoundsItsUnsentGateRecords(t *testing.T) {
	t.Parallel()
	r := newArchiveRig(t, "")
	wt := filepath.Join(r.d.Home, "wt")
	var runs []string
	for i := range maxResultFiles + 2 {
		runs = append(runs, keepUnsent(t, r.d, fixedNow().Add(time.Duration(i+1)*time.Second), wt))
	}
	data, _ := gatewrite.DataDir(r.d.Getenv, r.d.Home)
	u := gatewrite.UnsentIn(data)
	link := keepUnsent(t, r.d, fixedNow().Add(time.Hour), wt)
	if err := os.Remove(u.Path(link)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(u.Path(runs[0]), u.Path(link)); err != nil {
		t.Fatal(err)
	}
	got, err := Archive(r.d, ArchiveRequest{RunID: "r-7-a"})
	if err != nil {
		t.Fatal(err)
	}
	gate := gateNames(got)
	if len(gate) != maxResultFiles || slices.Contains(gate, GateRunDir+runs[1]+".jsonl") || slices.Contains(gate, GateRunDir+link+".jsonl") {
		t.Errorf("%d unsent records archived, want the %d newest regular files", len(gate), maxResultFiles)
	}
	want := []string{fmt.Sprintf("%s: more than %d unsent records; the 2 oldest are left", GateRunDir, maxResultFiles)}
	if !slices.Equal(got.Skipped, want) {
		t.Errorf("skipped %q, want %q", got.Skipped, want)
	}
}

func TestArchivePartitionsOneSecondBetweenAttempts(t *testing.T) {
	t.Parallel()
	r := newArchiveRig(t, "")
	wt := filepath.Join(r.d.Home, "wt")
	next := fixedNow().Add(time.Second + 500*time.Millisecond)
	writeRun(t, home{dir: r.d.Home}, session.Record{RunID: "r-7-b", Name: "r-7", Harness: "fake", Worktree: wt, Spawned: next})
	before := keepUnsent(t, r.d, next.Add(-time.Nanosecond), wt)
	after := keepUnsent(t, r.d, next.Add(time.Nanosecond), wt)
	for attempt, run := range map[string]string{"r-7-a": before, "r-7-b": after} {
		got, err := Archive(r.d, ArchiveRequest{RunID: attempt})
		if err != nil || !slices.Equal(gateNames(got), []string{GateRunDir + run + ".jsonl"}) {
			t.Errorf("%s archived %v, %v", attempt, gateNames(got), err)
		}
	}
}
