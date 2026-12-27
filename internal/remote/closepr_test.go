package remote

import (
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/hostops"
)

// The close-pr op replies the same through SSH as in process.
func TestClosePRRepliesAlikeOverSSHAndLocally(t *testing.T) {
	t.Parallel()
	d := hostops.Deps{Home: t.TempDir(), Run: func(string, []string, string, ...string) (string, error) {
		return `{"state":"OPEN","headRefName":"task-7"}`, nil
	}}
	r := hostops.ClosePRRequest{Repo: "o/r", PR: 42, Branch: "task-7"}
	local, err := ClosePR(Local{Deps: d}, r)
	if err != nil || local.Code != hostops.PRClosed {
		t.Fatalf("locally %+v, %v", local, err)
	}
	if got, err := ClosePR(SSH{Name: "devbox", Address: "devbox", Exec: inProcess(d)}, r); err != nil || got != local {
		t.Errorf("over SSH %+v, %v; locally %+v", got, err, local)
	}
	if _, err := ClosePR(struct{ Client }{}, r); err == nil {
		t.Error("a client without the op closed a PR")
	}
}

// A host whose engine predates either operation says so, as does no other
// refusal.
func TestACleanupAfterADropNamesAnOutdatedHost(t *testing.T) {
	t.Parallel()
	for reason, outdated := range map[string]bool{
		`unknown op \"close-pr\"`:                                      true,
		`engine host release: flag provided but not defined: -dropped`: true,
		`session name \"-x\": use letters`:                             false,
	} {
		ssh := SSH{Name: "devbox", Address: "devbox", Exec: func(_ io.Reader, out, _ io.Writer, _ string, _ ...string) (int, error) {
			_, err := io.WriteString(out, `{`+envelope+`,"error":"`+reason+`; nothing was changed","refused":true}`)
			return 1, err
		}}
		var err error
		if strings.Contains(reason, "close-pr") {
			_, err = ClosePR(ssh, hostops.ClosePRRequest{Repo: "o/r", PR: 42, Branch: "b"})
		} else {
			_, err = ssh.Release("r-7", hostops.RunDropped, "")
		}
		var old *OutdatedError
		if errors.As(err, &old) != outdated || err == nil || outdated && !strings.Contains(err.Error(), "engine setup --host devbox") {
			t.Errorf("%s: %v", reason, err)
		}
	}
}
