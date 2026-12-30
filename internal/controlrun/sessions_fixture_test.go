package controlrun

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// keeper is a host that keeps sessions, with hostops' rules: a request opens
// one window however often it is asked, a live one is never doubled, and a
// conversation is resumed only by the attempt that holds it.
type keeper struct {
	*host
	mu sync.Mutex
	t  *testing.T
	// err fails every operation, and lose the next open's reply only.
	err  error
	lose bool
	// loseTyped loses the next line's reply only.
	loseTyped bool
	// refuse is why the host refuses to open.
	refuse *hostops.RefusedError
	// kept are its sessions by name; dies has every window end at once.
	kept   map[string]*hostops.SessionReport
	dies   bool
	opened []hostops.OpenSessionRequest
	closed []hostops.CloseSessionRequest
	typed  []hostops.TypeSessionRequest
	moved  []hostops.MoveSessionRequest
	// stuck fails every move of a worktree, and unsent refuses every line, as
	// an input that holds unsent text does.
	stuck  error
	unsent bool
	// left is what a closed session's worktree holds.
	left string
	// opening is a session it still opens: only its close, which waits, sees it.
	opening string
	// blocks, when set, holds every read until it is closed, and says so in
	// reading.
	blocks  chan struct{}
	reading chan struct{}
}

func (h *keeper) OpenSession(r hostops.OpenSessionRequest) (hostops.OpenedSession, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return hostops.OpenedSession{}, h.err
	}
	if h.refuse != nil {
		return hostops.OpenedSession{}, h.refuse
	}
	was := h.kept[r.Name]
	out := hostops.OpenedSession{Name: r.Name, Window: "@" + r.Attempt, PaneKey: "key-" + r.Attempt}
	if n := len(h.opened); n > 0 && h.opened[n-1].Request == r.Request {
		if h.opened[n-1] != r {
			h.t.Errorf("request %s was asked for otherwise: %+v, then %+v", r.Request, h.opened[n-1], r)
		}
		return out, nil
	}
	switch {
	case was != nil && was.Alive:
		h.t.Errorf("a second window for %s was asked for: %+v", r.Name, r)
	case r.Resume != (was != nil && was.Attempt == r.Attempt):
		h.t.Errorf("a new conversation has a new attempt, and a resume its own: %+v on %+v", r, was)
	}
	conversation := r.Conversation
	if r.Resume {
		conversation = was.Conversation
	}
	h.opened = append(h.opened, r)
	h.kept[r.Name] = &hostops.SessionReport{Known: true, Attempt: r.Attempt, Alive: !h.dies, Conversation: conversation, Window: out.Window, PaneKey: out.PaneKey,
		State: session.StateWaiting, Address: "https://apps.example/" + r.Attempt, Dir: r.Dir}
	if h.lose {
		h.lose = false
		return hostops.OpenedSession{}, errors.New("the reply was lost")
	}
	return out, nil
}

func (h *keeper) ReadSession(r hostops.ReadSessionRequest) (hostops.SessionReport, error) {
	h.mu.Lock()
	blocks := h.blocks
	h.mu.Unlock()
	if blocks != nil {
		select {
		case h.reading <- struct{}{}:
		default:
		}
		<-blocks
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return hostops.SessionReport{}, h.err
	}
	if k := h.kept[r.Name]; k != nil {
		return *k, nil
	}
	return hostops.SessionReport{}, nil
}

func (h *keeper) TypeSession(r hostops.TypeSessionRequest) (hostops.TypedSession, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return hostops.TypedSession{}, h.err
	}
	if h.unsent {
		return hostops.TypedSession{}, &hostops.RefusedError{Reason: "the input holds unsent text"}
	}
	h.typed = append(h.typed, r)
	if h.loseTyped {
		h.loseTyped = false
		return hostops.TypedSession{}, errors.New("the reply was lost")
	}
	return hostops.TypedSession{}, nil
}

func (h *keeper) MoveSession(r hostops.MoveSessionRequest) (hostops.MovedSession, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.moved = append(h.moved, r)
	return hostops.MovedSession{}, cmp.Or(h.err, h.stuck)
}

func (h *keeper) CloseSession(r hostops.CloseSessionRequest) (hostops.ClosedSession, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return hostops.ClosedSession{}, h.err
	}
	h.closed = append(h.closed, r)
	out := hostops.ClosedSession{WorktreeKept: h.left, WindowClosed: h.opening == r.Name}
	if k := h.kept[r.Name]; k != nil {
		out.WindowClosed, k.Alive = k.Alive || out.WindowClosed, false
	}
	return out, nil
}

// waitRead waits until a read is held.
func (h *keeper) waitRead() { <-h.reading }

// set changes the host, or a session of it, between passes.
func (h *keeper) set(change func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	change()
}

// keptLoop is the session loop on two hosts, devbox, the server's own, and
// mac, with one open initiative in, beside a plan ready to run.
type keptLoop struct {
	*Sessions
	t   *testing.T
	c   *Coordinator
	in  control.Item
	dev *keeper
	mac *keeper
	now time.Time
}

func newKeptLoop(t *testing.T) *keptLoop {
	t.Helper()
	c, h, repo, _, _ := setup(t)
	k := &keptLoop{t: t, c: c, now: fixtureTime()}
	c.Service.Now = func() time.Time { return k.now }
	c.Config.Hosts["mac"] = hosts.Host{Name: "mac", Harnesses: []string{"claude"}, MaxSessions: 1}
	k.dev = &keeper{host: h, t: t, reading: make(chan struct{}, 1), kept: map[string]*hostops.SessionReport{}}
	k.mac = &keeper{host: &host{}, t: t, kept: map[string]*hostops.SessionReport{}}
	k.restart()
	k.in = execute(t, c.Service, control.Request{Op: "create", Item: control.Item{Kind: control.KindInitiative, Repo: repo.ID, Word: "goal", Title: "Reach the goal", Body: "Be fast"}})
	return k
}

// restart is a server that starts again: nothing but the store remains.
func (k *keptLoop) restart() {
	k.Sessions = NewSessions()
	k.URL, k.Service, k.Now, k.Logf = "http://control.test", k.c.Service, func() time.Time { return k.now }, k.t.Logf
	k.Config = func() (*hosts.Config, hosts.Host, error) { return k.c.Config, k.c.Host, nil }
	k.Harness = func(*hosts.Config, hosts.Host) string { return "claude" }
	k.Compact = func(string) string { return "/compact" }
	k.Clear = func(string) string { return "/clear" }
	k.Client = func(h hosts.Host) remote.Client {
		if h.Name == "mac" {
			return k.mac
		}
		return k.dev
	}
	k.c.Service.Sight = k.Sight
	k.Service.Sight = k.Sight
}

// pass runs the loop until it asks for nothing more at once.
func (k *keptLoop) pass() {
	k.t.Helper()
	for range 10 {
		if err := k.Pass(); err != nil {
			k.t.Fatal(err)
		}
		k.Settle()
		select {
		case <-k.kicked:
		default:
			return
		}
	}
	k.t.Fatal("the loop does not settle")
}

func (k *keptLoop) do(r control.Request) *control.SessionView {
	k.t.Helper()
	r.ID, r.Key = k.in.ID, control.Secret()
	out, err := k.c.Service.Execute(control.Actor{Name: "operator", Role: "operator"}, r)
	if err != nil {
		k.t.Fatal(r.Op, err)
	}
	if out.Initiative == nil {
		return nil
	}
	return out.Initiative.Kept
}

func (k *keptLoop) shown() control.SessionView {
	k.t.Helper()
	return *k.do(control.Request{Op: control.OpInitiative})
}

// open opens the session, and is its attempt.
func (k *keptLoop) open() string {
	k.t.Helper()
	k.do(control.Request{Op: control.OpSessionOpen})
	k.pass()
	v := k.shown()
	if v.Attempt == "" || v.Pending || v.Waiting != "" || v.Window != "@"+v.Attempt {
		k.t.Fatalf("the session did not open: %+v", v)
	}
	return v.Attempt
}

// kill ends the window of the session on h, after d.
func (k *keptLoop) kill(h *keeper, d time.Duration) {
	k.now = k.now.Add(d)
	h.set(func() { h.kept[k.shown().Name].Alive = false })
}

// told are the operator's notices on the initiative.
func (k *keptLoop) told() []string {
	k.t.Helper()
	var out []string
	st, err := snapshotOf(k.c.Service.Store)
	if err != nil {
		k.t.Fatal(err)
	}
	for _, u := range st.Updates {
		if u.Item == k.in.ID && u.Recipient == "operator" {
			out = append(out, u.Body)
		}
	}
	return out
}

func (k *keptLoop) wantTold(what string, want ...string) {
	k.t.Helper()
	got := k.told()
	if len(got) != len(want) || slices.ContainsFunc(want, func(w string) bool {
		return !slices.ContainsFunc(got, func(g string) bool { return strings.Contains(g, w) })
	}) {
		k.t.Errorf("%s: the operator was told %q, want %q", what, got, want)
	}
}
