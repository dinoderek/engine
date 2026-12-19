package timings

import (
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

func TestEncodeDecodeAppendLoad(t *testing.T) {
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

	dir := filepath.Join(t.TempDir(), "history")
	if got, _, err := Load(dir); err != nil || len(got) != 0 {
		t.Errorf("missing dir = %v, %v", got, err)
	}
	if err := Append(dir, nil); err != nil {
		t.Error(err)
	}
	jan := []Row{{Kind: KindRun, Run: "b", Time: dec.Add(2 * time.Hour)}}
	for _, batch := range [][]Row{jan, rows} {
		if err := Append(dir, batch); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"2026-12.jsonl", "2027-01.jsonl"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Error(err)
		}
	}
	all, _, err := Load(dir)
	if err != nil || len(all) != 3 || all[0].Run != "a" || all[2].Run != "b" {
		t.Errorf("Load = %+v, %v", all, err)
	}
	torn := `{"kind":"run","run":"z"}` + "\n" + `{"kind":"te` + "\n"
	if err := os.WriteFile(filepath.Join(dir, "2026-11.jsonl"), []byte(torn), 0o644); err != nil {
		t.Fatal(err)
	}
	all, warnings, err := Load(dir)
	if err != nil || len(all) != 4 || len(warnings) != 1 || !strings.Contains(warnings[0], "2026-11.jsonl:2") {
		t.Errorf("torn line: %d rows, %q, %v", len(all), warnings, err)
	}
	if err := os.Mkdir(filepath.Join(dir, "2027-02.jsonl"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(dir); err == nil {
		t.Error("unreadable file: want an error")
	}
	if err := os.Remove(filepath.Join(dir, "2027-02.jsonl")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "2025-01.jsonl"), []byte("nope\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, warnings, err := Load(dir); err != nil || len(warnings) != 1 {
		t.Errorf("a month beyond the newest %d was read: %q, %v", Months, warnings, err)
	}
}
