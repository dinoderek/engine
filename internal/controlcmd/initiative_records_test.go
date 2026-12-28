package controlcmd

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

func TestFilePutRetryUsesWholeUploadKey(t *testing.T) {
	t.Parallel()
	e, svc := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "remote").Item
	id := command(t, e, "init", "create", "--repo", repo.ID, "--word", "goal", "--title", "Goal").Item.ID
	handler := control.Handler(svc, e.Client.Token, t.Logf)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= 2 {
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, r)
			if rr.Code != 200 {
				t.Errorf("first part: %d", rr.Code)
			}
			http.Error(w, "lost reply", http.StatusServiceUnavailable)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	e.Client.URL = server.URL
	data := strings.Repeat("x", control.ArchiveChunkSize+1)
	e.In = strings.NewReader(data)
	args := []string{"init", "file", "put", id, "raw"}
	if code := Main(args, e); code != 1 {
		t.Fatal(code)
	}
	_, message, ok := strings.Cut(e.Err.(*bytes.Buffer).String(), "request key ")
	key, _, found := strings.Cut(message, "; retry with the same key")
	if !ok || !found || key == "" {
		t.Fatal(message)
	}
	e.In = strings.NewReader(data)
	if got := command(t, e, append(args, "--request-key", key)...).Files; len(got) != 1 || got[0].Version != 1 {
		t.Fatal(got)
	}
	if got := command(t, e, "init", "file", "list", id, "--json").Files; len(got) != 1 || got[0].Size != int64(len(data)) {
		t.Fatal(got)
	}
}

func TestInitiativeRecordCommands(t *testing.T) {
	t.Parallel()
	e, _ := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "owner/demo", "--remote", "remote").Item
	id := command(t, e, "init", "create", "--repo", repo.ID, "--word", "goal", "--title", "Goal").Item.ID
	run := func(code int, args ...string) string {
		t.Helper()
		out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
		e.Out, e.Err = out, errOut
		if got := Main(append([]string{"init"}, args...), e); got != code {
			t.Fatalf("%v: %d %s", args, got, errOut)
		}
		return out.String()
	}
	for _, args := range [][]string{{"file"}, {"file", "get"}, {"file", "get", id}, {"file", "oops", id, "x"}, {"file", "list", id, "x"}, {"file", "put", id, "x", "--version", "0"}, {"file", "get", id, "x", "--about", "It"}, {"file", "rm", id, "x", "--json"}, {"measure", "add", id, "x"}, {"measure", "add", id, "x", "2", "ms", "--version", "2"}, {"measure", "target", id, "x", "1", "s", "--host", "bench"}, {"measure", "list", id, "x", "y"}} {
		run(2, args...)
	}
	run(1, "file", "put", id, "x", filepath.Join(t.TempDir(), "missing"))
	e.In = strings.NewReader("old")
	run(0, "file", "put", id, "raw", "--request-key", "old")
	e.In = strings.NewReader("new")
	run(0, "file", "put", id, "raw", "--version", "1", "--request-key", "new")
	if got := run(0, "file", "list", id); !strings.Contains(got, "raw  v1") || !strings.Contains(got, "raw  v2") {
		t.Fatal(got)
	}
	if got := run(0, "file", "list", id, "--json"); !strings.Contains(got, `"version": 2`) {
		t.Fatal(got)
	}
	out := filepath.Join(t.TempDir(), "out")
	run(0, "file", "get", id, "raw", "--version", "1", "--out", out)
	if got, err := os.ReadFile(out); err != nil || string(got) != "old" {
		t.Fatal(got, err)
	}
	run(1, "file", "get", id, "raw", "--out", out)
	run(0, "measure", "add", id, "elapsed", "5", "s", "--file", "raw", "--version", "1", "--host", "bench", "--commit", "abc", "--conditions", "cold", "--command", "run")
	run(0, "measure", "target", id, "elapsed", "4", "s")
	if got := run(0, "measure", "list", id, "elapsed"); !strings.Contains(got, "abc  bench  cold  run  raw v1") || !strings.Contains(got, "target") {
		t.Fatal(got)
	}
	if got := run(0, "measure", "list", id, "--json"); !strings.Contains(got, `"file_version": 1`) {
		t.Fatal(got)
	}
	run(0, "file", "rm", id, "raw")
	run(1, "file", "get", id, "raw")
	run(0, "file", "restore", id, "raw")
	if got := run(0, "file", "get", id, "raw"); got != "new" {
		t.Fatal(got)
	}
	e.In = strings.NewReader(strings.Repeat("x", control.InitiativeFileLimit+1))
	run(1, "file", "put", id, "large")
}
