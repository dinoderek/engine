package hostops

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/session"
)

// A call that died after its window opened is finished, not repeated, by the
// same request.
func TestAnInterruptedOpeningIsAdopted(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	first := k.open(k.request())
	rec, _, err := readKept(k.Home, "n1")
	if err != nil {
		t.Fatal(err)
	}
	rec.Window, rec.TmuxStart = "", 0
	if err := rec.write(k.Home); err != nil {
		t.Fatal(err)
	}
	if got := k.open(k.request()); got.Window != first.Window || !got.Repeated || !k.read("n1").Alive {
		t.Errorf("adopted %+v, want window %s", got, first.Window)
	}
	k.launches(1)
}

// A resume that fails to close the dead window has opened nothing, and the
// same request again opens one.
func TestARetriedOpeningNeverAdoptsTheWindowBefore(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	first := k.open(k.request())
	k.screen(first.Window, "❯")
	if _, err := k.typeLine("t1", "bye"); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the window to die", func() bool { return !k.read("n1").Alive })
	resume := k.request()
	resume.Request, resume.Resume, resume.Kickoff = "open-2", true, ""
	run := k.Tmux.Run
	k.Tmux.Run = func(name string, args ...string) (string, error) {
		if strings.Contains(strings.Join(args, " "), "kill-window") {
			return "", errors.New("tmux is busy")
		}
		return run(name, args...)
	}
	if _, err := OpenSession(k.Deps, resume); err == nil {
		t.Fatal("opened beside the window before")
	}
	k.Tmux.Run = run
	if got := k.open(resume); got.Repeated || !k.read("n1").Alive {
		t.Errorf("opened %+v", got)
	}
	k.launches(2)
}

// A request that a close or a later opening ended opens nothing again.
func TestAnEndedOpeningIsNotReplayed(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	k.open(k.request())
	closeIt := func() {
		t.Helper()
		if _, err := CloseSession(k.Deps, CloseSessionRequest{Name: "n1"}); err != nil {
			t.Fatal(err)
		}
	}
	closeIt()
	resume := k.request()
	resume.Request, resume.Resume, resume.Kickoff = "open-2", true, ""
	k.open(resume)
	rec, _, err := readKept(k.Home, "n1")
	if err != nil {
		t.Fatal(err)
	}
	rec.Window, rec.TmuxStart = "", 0 // it died before it recorded the window
	if err := rec.write(k.Home); err != nil {
		t.Fatal(err)
	}
	closeIt()
	for _, r := range []OpenSessionRequest{k.request(), resume} {
		_, err = OpenSession(k.Deps, r)
		refused(t, r.Request, err, "has ended")
	}
	k.launches(2)
}

// The window is known by its ID: the operator may rename it.
func TestARenamedWindowIsStillTheSessions(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	opened := k.open(k.request())
	if _, err := k.Tmux.Run(k.Tmux.Bin, "-L", k.Tmux.Socket, "rename-window", "-t", "=engine:"+opened.Window, "mine"); err != nil {
		t.Fatal(err)
	}
	resume := k.request()
	resume.Request, resume.Resume = "open-2", true
	_, err := OpenSession(k.Deps, resume)
	refused(t, "opening beside it", err, "already has a live window")
	if got, err := CloseSession(k.Deps, CloseSessionRequest{Name: "n1"}); err != nil || !got.WindowClosed || k.read("n1").Alive {
		t.Errorf("closed %+v, %v", got, err)
	}
}

// A session whose files cannot be read stops others only while its window
// may be on their conversation.
func TestAnUnreadableSessionBlocksOnlyWhileItsWindowLives(t *testing.T) {
	t.Parallel()
	k := newKeptHost(t)
	opened := k.open(k.request())
	r := k.request()
	r.Request, r.Name, r.Attempt, r.Conversation = "open-5", "n2", "a8", conv2
	file := filepath.Join(opened.RunDir, session.ConversationFile)
	was, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	write(t, file, "{", 0o600)
	if _, err := OpenSession(k.Deps, r); err == nil || !strings.Contains(err.Error(), "session n1") {
		t.Errorf("beside a live window: %v", err)
	}
	write(t, file, string(was), 0o600)
	if _, err := CloseSession(k.Deps, CloseSessionRequest{Name: "n1"}); err != nil {
		t.Fatal(err)
	}
	write(t, keptFile(k.Home, "n1"), "{", 0o600)
	k.open(r)
}
