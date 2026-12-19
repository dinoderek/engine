package remote

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
)

// The archive op replies the same through SSH as in process, the files'
// compressed bytes included.
func TestArchiveRepliesAlikeOverSSHAndLocally(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, session.RunsDir, "r-7-a")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, session.PermissionLog), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d := hostops.Deps{Home: home}
	r := hostops.ArchiveRequest{RunID: "r-7-a"}
	local, err := Archive(Local{Deps: d}, r)
	if err != nil {
		t.Fatal(err)
	}
	remote, err := Archive(SSH{Name: "devbox", Address: "devbox", Exec: inProcess(d)}, r)
	if err != nil || len(remote.Files) != 1 || len(local.Files) != 1 || string(remote.Files[0].Gzip) != string(local.Files[0].Gzip) {
		t.Fatalf("over SSH %+v, locally %+v: %v", remote, local, err)
	}
}

func TestArchiveSendsItsFlagsAndNamesAnOutdatedHost(t *testing.T) {
	var command string
	reply := `{` + envelope + `,"run_id":"r-7-a","files":[]}`
	ssh := SSH{Name: "devbox", Address: "devbox", Exec: func(_ io.Reader, out, _ io.Writer, _ string, args ...string) (int, error) {
		command = args[len(args)-1]
		_, err := io.WriteString(out, reply)
		if strings.Contains(reply, `"refused":true`) {
			return 1, err
		}
		return 0, err
	}}
	if _, err := Archive(ssh, hostops.ArchiveRequest{RunID: "r-7-a", Summary: true, Keyed: true}); err != nil {
		t.Fatal(err)
	}
	if want := ShellJoin([]string{"engine", "host", "archive", "--json", "--run-id", "r-7-a", "--summary", "--keyed"}); command != want {
		t.Errorf("command %q, want %q", command, want)
	}
	reply = `{` + envelope + `,"error":"unknown op \"archive\"; nothing was changed","refused":true}`
	_, err := Archive(ssh, hostops.ArchiveRequest{RunID: "r-7-a"})
	if outdated := new(OutdatedError); !errors.As(err, &outdated) || outdated.Op != "archive" {
		t.Errorf("an older host: %v", err)
	}
}

// archiveClient archives runs itself, in process.
type archiveClient struct{ Client }

func (archiveClient) Archive(r hostops.ArchiveRequest) (hostops.Archived, error) {
	return hostops.Archived{RunID: r.RunID}, nil
}

func TestArchiveUsesAClientThatArchivesItself(t *testing.T) {
	if got, err := Archive(archiveClient{}, hostops.ArchiveRequest{RunID: "x"}); err != nil || got.RunID != "x" {
		t.Fatalf("%+v, %v", got, err)
	}
	if _, err := Archive(nil, hostops.ArchiveRequest{RunID: "x"}); err == nil {
		t.Fatal("a client without the op archived")
	}
}
