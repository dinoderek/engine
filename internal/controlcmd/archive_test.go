package controlcmd

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// archived is a server holding one run's archive: a pane log larger than
// one chunk, and its run ID.
func archived(t *testing.T) (Env, string, []byte) {
	t.Helper()
	e, svc := environment(t)
	repo := command(t, e, "repo", "add", "--title", "Demo", "--slug", "x/y", "--remote", "remote").Item
	plan := command(t, e, "plan", "create", "--word", "demo", "--repo", repo.ID, "--title", "Feature").Item
	command(t, e, "plan", "approve", plan.ID, "--version", "1")
	command(t, e, "run", plan.ID)
	task := command(t, e, "task", "create", "--word", "demo", "--repo", repo.ID, "--plan", plan.ID, "--title", "Build").Item
	at, err := svc.Dispatch(*task, "devbox", "claude", "", "dispatch")
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, control.ArchiveChunkSize*3/2)
	_, _ = rand.NewChaCha8([32]byte{7}).Read(raw)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(raw)
	_ = zw.Close()
	sum := sha256.Sum256(raw)
	up := control.ArchiveUpload{Files: []control.ArchiveBlob{{Name: "pane.log", Size: int64(len(raw)), SHA256: hex.EncodeToString(sum[:]), Gzip: buf.Bytes()}}}
	if err := svc.RecordArchive(at.Attempt.ID, up); err != nil {
		t.Fatal(err)
	}
	return e, at.Attempt.RunID, raw
}

// archive runs an engine archive command and returns its exit code, stdout
// and stderr.
func archive(e Env, args ...string) (int, string, string) {
	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	e.Out, e.Err = out, errOut
	code := Main(append([]string{"archive"}, args...), e)
	return code, out.String(), errOut.String()
}

func TestCLIArchiveListAndGetReturnTheOriginalBytes(t *testing.T) {
	e, run, raw := archived(t)
	code, out, errOut := archive(e, "list", run)
	if code != 0 || !strings.Contains(out, "RUN") || !strings.Contains(out, run) || !strings.Contains(out, "pane.log") {
		t.Fatalf("list: %d\n%s%s", code, out, errOut)
	}
	code, out, _ = archive(e, "list", run, "--json")
	var rows []control.ArchiveFile
	if code != 0 || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 1 || rows[0].Size != int64(len(raw)) {
		t.Fatalf("list --json: %d %s", code, out)
	}
	code, out, errOut = archive(e, "get", run, "pane.log")
	if code != 0 || out != string(raw) {
		t.Fatalf("get: %d, %d bytes, %s", code, len(out), errOut)
	}
	path := filepath.Join(t.TempDir(), "pane.log")
	if code, _, errOut = archive(e, "get", run, "pane.log", "--out", path); code != 0 {
		t.Fatalf("get --out: %d %s", code, errOut)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("written %d bytes: %v", len(got), err)
	}
	if code, _, errOut = archive(e, "get", run, "pane.log", "--out", path); code != 1 || !strings.Contains(errOut, "exists") {
		t.Errorf("get over a file: %d %s", code, errOut)
	}
	if code, _, errOut = archive(e, "get", run, "none"); code != 1 || !strings.Contains(errOut, "no archived file") {
		t.Errorf("get of a file not archived: %d %s", code, errOut)
	}
}

func TestCLIArchiveUsage(t *testing.T) {
	e, run, _ := archived(t)
	for _, args := range [][]string{{}, {"list"}, {"get", run}, {"list", run, "extra"}, {"peek", run}, {"list", run, "--bad"}, {"get", run, "f", "--out"}} {
		if code, _, errOut := archive(e, args...); code != 2 || !strings.Contains(errOut, "usage: engine archive") {
			t.Errorf("%v: %d %s", args, code, errOut)
		}
	}
}

func TestHostStatusAllShowsTheArchivesSize(t *testing.T) {
	e, _, _ := archived(t)
	e.Out.(*bytes.Buffer).Reset()
	if code := Main([]string{"host", "status", "--all"}, e); code != 0 {
		t.Fatalf("%d: %s", code, e.Err)
	}
	if out := e.Out.(*bytes.Buffer).String(); !strings.Contains(out, "Run archive: 1 files, 1.5 MiB as archived") {
		t.Fatalf("table:\n%s", out)
	}
}
