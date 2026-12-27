package remote

import (
	"errors"
	"io"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/harness/harnesstest"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
)

// The kept session ops answer and refuse alike whichever way the host is
// reached.
func TestKeptSessionOpsReplyAlikeOverSSHAndLocally(t *testing.T) {
	t.Parallel()
	noServer := func(string, ...string) (string, error) {
		return "", &session.ExitError{Command: "tmux", Code: 1, Stderr: "no server running on /tmp/tmux-1/default"}
	}
	fake := &harnesstest.Fake{Called: "fake", Named: true}
	d := hostops.Deps{Home: t.TempDir(), Run: realGit, Now: time.Now, Tmux: &session.Tmux{Run: noServer, Bin: "tmux"}, Harnesses: harness.NewAdapters(fake)}
	for _, client := range []Client{Local{Deps: d}, SSH{Name: "devbox", Address: "devbox", Exec: inProcess(d)}} {
		k, err := KeptSessions(client)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := k.ReadSession(hostops.ReadSessionRequest{Name: "n1"}); err != nil || !reflect.DeepEqual(got, hostops.SessionReport{Name: "n1"}) {
			t.Errorf("%T: read %+v, %v", client, got, err)
		}
		if got, err := k.CloseSession(hostops.CloseSessionRequest{Name: "n1"}); err != nil || got.WindowClosed {
			t.Errorf("%T: closed %+v, %v", client, got, err)
		}
		_, open := k.OpenSession(hostops.OpenSessionRequest{Name: "n1", Repo: "o/r"})
		_, typed := k.TypeSession(hostops.TypeSessionRequest{Name: "n1", Request: "t1", Text: "hello"})
		_, moved := k.MoveSession(hostops.MoveSessionRequest{Name: "n1"})
		for want, err := range map[string]error{"requires a request key": open, "no session n1 was opened": typed, "no session n1": moved} {
			var refused *hostops.RefusedError
			if !errors.As(err, &refused) || !strings.Contains(refused.Reason, want) {
				t.Errorf("%T: %v, want a refusal with %q", client, err, want)
			}
		}
	}
	if left, _ := filepath.Glob(filepath.Join(d.Home, ".local/share/engine/kept-sessions/*.json")); len(left) != 0 {
		t.Errorf("a refusal left %v", left)
	}
}

func TestKeptSessionOpsNeedAHostThatHasThem(t *testing.T) {
	t.Parallel()
	old := SSH{Name: "devbox", Address: "devbox", Exec: func(_ io.Reader, out, _ io.Writer, _ string, _ ...string) (int, error) {
		_, err := io.WriteString(out, `{`+envelope+`,"error":"unknown op \"session-read\"; nothing was changed","refused":true}`)
		return 1, err
	}}
	var outdated *OutdatedError
	if _, err := old.ReadSession(hostops.ReadSessionRequest{Name: "n1"}); !errors.As(err, &outdated) || outdated.Op != "session-read" {
		t.Errorf("an older host: %v", err)
	}
	if _, err := KeptSessions(nil); err == nil {
		t.Error("a client without the ops keeps sessions")
	}
}
