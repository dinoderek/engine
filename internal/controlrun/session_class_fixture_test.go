package controlrun

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// sessionRig is a recovery rig with the session class registered, its
// task's session running on devbox, which every pass reads, claimed when
// asked, and the texts typed into sessions recorded.
type sessionRig struct {
	*recoveryRig
	woke []string
}

func newSessionRig(t *testing.T, mode recovery.Mode, claimed bool) *sessionRig {
	t.Helper()
	path := t.TempDir() + "/db"
	c, h, _, plan, task := setupAt(t, path)
	for range 3 {
		pass(t, c)
	}
	if claimed {
		claim(t, c, task)
		pass(t, c)
	} else {
		// The server claims a task as it dispatches it: only a task the
		// operator failed then retried has a live session that has not.
		setState(t, c, task.ID, "failed", "todo")
	}
	r := sessionOn(&recoveryRig{c: c, h: &diagHost{host: h}, task: task, plan: plan, path: path}, mode)
	r.seen(t)
	return r
}

// setState moves item id through states, as the operator.
func setState(t *testing.T, c *Coordinator, id string, states ...string) {
	t.Helper()
	for _, state := range states {
		st, _ := snapshotOf(c.Service.Store)
		execute(t, c.Service, control.Request{Op: "state", ID: id, Version: st.Items[id].Version, State: state})
	}
}

// seen marks every update so far seen by the task's session, so the only
// pointer typed into it is recovery's wake.
func (r *sessionRig) seen(t *testing.T) {
	t.Helper()
	st, _ := snapshotOf(r.c.Service.Store)
	last := 0
	for _, u := range st.Updates {
		last = max(last, u.ID)
	}
	mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
		at, _ := tx.Attempt(st.Items[r.task.ID].Attempt)
		at.Seen = last
		tx.PutAttempt(at)
		return nil
	})
}

// newPlannerSessionRig is newSessionRig with a planner running on the
// plan, which has written one card.
func newPlannerSessionRig(t *testing.T, mode recovery.Mode) *sessionRig {
	t.Helper()
	path := t.TempDir() + "/db"
	c, h, repo, plan, task := setupAt(t, path)
	mutate(t, c.Service.Store, func(tx *control.Tx) error { tx.DeleteItem(task.ID); return nil })
	pass(t, c)
	execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Title: "Card", Repo: repo.ID, Plan: plan.ID, Body: "## Outcome\nWorks\n## Tests\nProve it"}})
	return sessionOn(&recoveryRig{c: c, h: &diagHost{host: h}, task: plan, plan: plan, path: path}, mode)
}

// sessionOn completes r, of a coordinator, its host, plan, task and
// database path, as a session rig in mode.
func sessionOn(r *recoveryRig, mode recovery.Mode) *sessionRig {
	c := r.c
	r.h.answer, r.h.head, r.now = decide(recovery.Wait, 5), "head1", c.Service.Now()
	c.Service.Now = func() time.Time { return r.now }
	c.Client = func(hosts.Host) remote.Client { return r.h }
	c.Service.Hosts = readHosts(c, "devbox")
	c.Recovery = []RecoveryClass{SessionRecovery()}
	r.policy(recovery.Settings{Mode: mode})
	s := &sessionRig{recoveryRig: r}
	// Typed text lands in the session's transcript, as the harness's, so
	// a wake moves the window's last activity by itself, after the wake
	// was applied.
	c.Wake = func(_ reconcile.Session, text string) error {
		s.woke = append(s.woke, text)
		s.window().LastActivity = r.now.Unix() + 1
		return nil
	}
	return s
}

// window is the first session window on devbox.
func (r *sessionRig) window() *hostops.Window { return &r.h.status.Windows[0] }

// waits makes the session wait for input from now, with no activity since.
func (r *sessionRig) waits() {
	w := r.window()
	w.State, w.Dialog, w.LastActivity, w.Screen = session.StateWaiting, false, r.now.Unix(), "waiting screen"
}

// works makes the session work in a turn, last active now.
func (r *sessionRig) works() {
	w := r.window()
	w.State, w.LastActivity, w.Screen = session.StateWorking, r.now.Unix(), "working screen"
}

// tells has the task's session write an update to the server.
func (r *sessionRig) tells(t *testing.T) {
	t.Helper()
	at := r.current(t)
	if _, err := r.c.Service.Execute(control.Actor{Name: at.ID, Role: "worker", Attempt: at.ID},
		control.Request{Op: "say", ID: r.task.ID, Body: "carrying on", Key: control.Secret()}); err != nil {
		t.Fatal(err)
	}
}

// run runs passes no more than four minutes apart, within OutageGap, for
// d, calling each, when set, before each pass.
func (r *sessionRig) run(t *testing.T, d time.Duration, each func()) {
	t.Helper()
	for end := r.now.Add(d); r.now.Before(end); {
		r.advance(min(4*time.Minute, end.Sub(r.now)))
		if each != nil {
			each()
		}
		r.pass(t)
	}
}

// recoverySays are the coordinator's messages to item id's session, not
// the operator, holding text.
func (r *sessionRig) recoverySays(t *testing.T, id, text string) int {
	t.Helper()
	st, err := snapshotOf(r.c.Service.Store)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, u := range st.Updates {
		if u.Item == id && u.Kind == "say" && u.Author == "coordinator" && u.Recipient == "" && strings.Contains(u.Body, text) {
			n++
		}
	}
	return n
}

// typedPointers counts the update pointers typed into sessions.
func (r *sessionRig) typedPointers() int {
	n := 0
	for _, text := range r.woke {
		if strings.HasPrefix(text, "Read the new task") {
			n++
		}
	}
	return n
}

// The legacy notices' texts.
const (
	claimNotice = "has not claimed the task"
	waitNotice  = "has waited for input"
	quietText   = "has shown no activity"
)
