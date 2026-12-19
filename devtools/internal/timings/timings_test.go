package timings

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

func TestDefaultDir(t *testing.T) {
	got, err := DefaultDir(env(map[string]string{"XDG_DATA_HOME": "/x", "HOME": "/h"}))
	if err != nil || got != filepath.Join("/x", "engine", "gate-timings") {
		t.Errorf("XDG: %q, %v", got, err)
	}
	got, err = DefaultDir(env(map[string]string{"HOME": "/h"}))
	if err != nil || got != filepath.Join("/h", ".local", "share", "engine", "gate-timings") {
		t.Errorf("HOME: %q, %v", got, err)
	}
	if _, err := DefaultDir(env(nil)); err == nil {
		t.Error("no HOME: want an error")
	}
}

// historyRows reads every run file under dir, oldest first.
func historyRows(t *testing.T, dir string) []Row {
	t.Helper()
	files, err := runFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	var rows []Row
	for _, f := range files {
		r, _, err := loadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, r...)
	}
	return rows
}

func TestEncodeDecode(t *testing.T) {
	dec := time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)
	rows := []Row{
		{Kind: KindRun, Run: "a", Time: dec, Seconds: 2, Host: "h", Lanes: "unit"},
		{Kind: KindSample, Run: "a", Time: dec, Load1: 1.5, Top: []string{"9% 1 go"}},
	}
	got, err := Decode(append(Encode(rows), '\n'), "x")
	if err != nil || !reflect.DeepEqual(got, rows) {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
	if _, err := Decode([]byte("{\"kind\":\"run\"}\nnot json\n"), "f.jsonl"); err == nil || !strings.Contains(err.Error(), "f.jsonl:2") {
		t.Errorf("bad line: %v", err)
	}
}

func TestWriteAndLoadRuns(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "history")
	if runs, _, err := LoadRuns(dir, Default); err != nil || len(runs) != 0 {
		t.Errorf("missing dir = %v, %v", runs, err)
	}
	if err := Write(dir, nil); err != nil {
		t.Error(err)
	}
	if err := Write(dir, []Row{{Kind: KindRun}}); err == nil {
		t.Error("rows without a run id: want an error")
	}
	// Runs land in their month's directory, one file each.
	for _, n := range []int{2, 0, 1} {
		if err := Write(dir, runRows(n, 10, 1)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "2026-12", "r01.jsonl")); err != nil {
		t.Error(err)
	}
	runs, warnings, err := LoadRuns(dir, Default)
	if err != nil || len(warnings) != 0 || len(runs) != 3 || runs[0].Run != "r00" || runs[2].Run != "r02" {
		t.Fatalf("LoadRuns = %v, %q, %v", runs, warnings, err)
	}

	torn := `{"kind":"run","run":"r03","time":"2026-12-01T12:00:00Z"}` + "\n" + `{"kind":"te` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "2026-12", "r03.jsonl"), []byte(torn), 0o644); err != nil {
		t.Fatal(err)
	}
	runs, warnings, err = LoadRuns(dir, Default)
	if err != nil || len(runs) != 4 || len(warnings) != 1 || !strings.Contains(warnings[0], "r03.jsonl:2") {
		t.Errorf("torn line: %d runs, %q, %v", len(runs), warnings, err)
	}
	if err := os.Mkdir(filepath.Join(dir, "2026-12", "r04.jsonl"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := LoadRuns(dir, Default); err == nil {
		t.Error("unreadable run file: want an error")
	}
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Write(blocked, runRows(0, 1, 1)); err == nil {
		t.Error("history under a file: want an error")
	}
}

func TestLoadRunsReadsOnlyTheNewest(t *testing.T) {
	dir := t.TempDir()
	for n := range MaxRuns + 2 {
		rows := runRows(0, 1, 1)
		for i := range rows {
			rows[i].Run = fmt.Sprintf("r%04d", n)
		}
		if err := Write(dir, rows); err != nil {
			t.Fatal(err)
		}
	}
	runs, _, err := LoadRuns(dir, Default)
	if err != nil || len(runs) != MaxRuns {
		t.Fatalf("LoadRuns read %d runs, %v", len(runs), err)
	}
	for _, r := range runs {
		if r.Run == "r0000" || r.Run == "r0001" {
			t.Errorf("an old run was read: %s", r.Run)
		}
	}
}
