package hostops

import (
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/session"
)

func TestHostStatusDiscardScreensWhenTmuxReusesPaneIDs(t *testing.T) {
	h := newHome(t, "mac")
	keyedHome(t, h)
	tm := privateTmux(t)
	original := *tm
	old := openScreenFixture(t, tm, h.dir, "ordinary screen")
	writeRun(t, h, session.Record{RunID: "r-1-ordinary", Name: "r-1", Harness: Claude,
		Tmux: session.Name + ":" + old.ID, Spawned: fixedNow()})
	restarted := false
	tm.Run = func(name string, args ...string) (string, error) {
		if !slices.Contains(args, "capture-pane") {
			return original.Run(name, args...)
		}
		restarted = true
		replaceScreenFixture(t, &original, old, h)
		out, err := original.Run(name, args...)
		if err != nil || !strings.Contains(out, fixtureKey) {
			t.Fatalf("test capture must reach the replacement pane: %v", err)
		}
		return out, nil
	}
	d := Deps{Tmux: tm, Home: h.dir, Exec: statusFixtureExec(h.dir, agentsFake("[]", nil)), Now: fixedNow}
	st, err := ReadStatus(d)
	if err != nil || !restarted || len(st.Windows) != 1 || st.Windows[0].Screen != "" {
		t.Fatalf("status after tmux replacement: %+v, %v; restarted=%t", st.Windows, err, restarted)
	}
}

func openScreenFixture(t *testing.T, tm *session.Tmux, dir, text string) session.Opened {
	t.Helper()
	w, err := tm.Open(session.Window{Name: "r-1", Dir: dir, Command: "printf '%s\n' '" + text + "'; exec sleep 60"})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "pane output", func() bool {
		got, err := tm.Capture(w.ID, ScreenLines)
		return err == nil && strings.Contains(got, text)
	})
	return w
}

func replaceScreenFixture(t *testing.T, tm *session.Tmux, old session.Opened, h home) {
	t.Helper()
	if _, err := tm.Run(tm.Bin, "-L", tm.Socket, "kill-server"); err != nil {
		t.Fatal(err)
	}
	writeRun(t, h, session.Record{RunID: "r-1-keyed", Name: "r-1", Harness: Codex, APIKeyName: "k", Spawned: fixedNow()})
	newWindow := openScreenFixture(t, tm, h.dir, fixtureKey)
	if newWindow.ID != old.ID || newWindow.PaneID != old.PaneID {
		t.Fatalf("server replacement did not reuse IDs: old %+v, new %+v", old.WindowInfo, newWindow.WindowInfo)
	}
}
