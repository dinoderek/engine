package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/reconcile"
)

// savesScript is a session that saves when it is asked to, unless $HOME/unsaved
// is there, and takes each round in quietly.
const savesScript = reactHead + `
case $2 in
*"initiative saved"*) [ -e "$HOME/unsaved" ] || engine initiative saved @IN@ --unchanged;;
*" is due, "*)
  for plan in @PLANS@; do
    version=$(engine plan show "$plan")
    case $version in *'"dropped"'*) ;; *) continue;; esac
    version=${version#*'"version": '}
    engine plan edit "$plan" --version "${version%%,*}" --result "Faster" --lesson "Measure first"
  done
  engine initiative ready @IN@ --kind next --summary "Next" --doc https://claude.ai/public/artifacts/d1;;
*"engine initiative load"*) engine initiative load @IN@;;
esac
`

// A plan ends with no session open: one opens, and starts the round. The
// operator has it go on in a new conversation, in the same window. At the next
// round it never says that it saved, and keeps that conversation.
func TestARoundOpensItsSessionWhichRestartsAndKeepsWhatItDidNotSave(t *testing.T) {
	t.Parallel()
	k := newKeptServer(t)
	k.made("", "repo", "add", "--title", "Demo", "--slug", "o/demo", "--remote", k.remote())
	in := k.made("Be fast.", "init", "create", "--repo", "demo", "--word", "goal", "--title", "Reach the goal", "--brief-file", "-")
	plan := func(word string) string {
		id := k.made("What it does", "plan", "create", "--repo", "demo", "--word", word, "--title", "Do "+word, "--initiative", in, "--body-file", "-")
		k.run("", "plan", "approve", id)
		return id
	}
	first, second := plan("index"), plan("cache")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	writeExec(t, filepath.Join(k.home, "react"), strings.NewReplacer("@ENGINE@", self, "@IN@", in, "@PLANS@", first+" "+second).Replace(savesScript))
	defer func() {
		if t.Failed() {
			t.Logf("typed %q\nreacted %s\nstderr %s", k.lines("typed"), strings.Join(k.lines("reacted"), "\n"), k.stderr.String())
		}
	}()
	// typed waits for n lines, and is the ones after the first from.
	typed := func(what string, from, n int) []string {
		t.Helper()
		k.eventually(what, func() bool {
			if k.session(in).Open {
				k.run("", "initiative", "session", "open", in) // the loop looks at once
			}
			time.Sleep(300 * time.Millisecond)
			return len(k.lines("typed")) >= n
		})
		return k.lines("typed")[from:]
	}

	k.run("", "drop", first, "--why", "done another way")
	if got := typed("the pointer", 0, 1); len(got) != 1 || !strings.Contains(got[0], "Ended: "+first) || !strings.Contains(got[0], "engine initiative load "+in) {
		t.Fatalf("a session with nothing to save was told %q", got)
	}
	k.eventually("the invitation", func() bool { return !k.round(in).Ready.IsZero() })
	opened := k.session(in)

	if text := k.run("", "initiative", "session", "restart", in); !strings.Contains(text, "new conversation once it has saved") {
		t.Errorf("restart says:\n%s", text)
	}
	if got := typed("the restart", 1, 4); !strings.Contains(got[0], "initiative saved") || got[1] != "/clear" || !strings.Contains(got[2], "engine initiative load "+in) {
		t.Errorf("the restart typed %q", got)
	}
	k.eventually("the load", func() bool { return strings.Contains(strings.Join(k.lines("reacted"), "\n"), "Documents") })
	k.eventually("the end of the restart", func() bool { return k.session(in).Restart == nil })

	writeFile(t, filepath.Join(k.home, "unsaved"), "")
	k.run("", "drop", second, "--why", "no longer needed")
	if got := typed("the save", 4, 5); !strings.Contains(got[0], "initiative saved") {
		t.Fatalf("round 2 began with %q", got)
	}
	k.eventually("the wait for the save", func() bool { return k.round(in).Step == control.RoundSaving })
	k.restart(func() { // the time it has to save passes
		store, err := control.Open(k.db)
		if err != nil {
			t.Fatal(err)
		}
		var r control.Round
		if err := store.Read(t.Context(), func(tx *control.Tx) error { all := tx.Rounds(in); r = all[len(all)-1]; return tx.Err() }); err != nil {
			t.Fatal(err)
		}
		if err := (control.Service{Store: store}).RoundStep(opened.Attempt, r, control.RoundSaving, func(r *control.Round) { r.StepAt = r.StepAt.Add(-reconcile.RoundSaves) }); err != nil {
			t.Fatal(err)
		}
		closeStore(t, store, k.db)
	})
	if got := typed("the second pointer", 5, 6); len(got) != 1 || !strings.Contains(got[0], "Ended: "+second) || !strings.Contains(got[0], "nothing was cleared") {
		t.Errorf("round 2 typed %q", got)
	}
	if v := k.session(in); v.Attempt != opened.Attempt || v.Window != opened.Window || len(k.lines("cleared")) != 1 || len(k.lines("launched")) != 1 {
		t.Errorf("the session was %+v, is %+v, cleared %q, launched %q", opened, v, k.lines("cleared"), k.lines("launched"))
	}
}
