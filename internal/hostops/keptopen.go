package hostops

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/dinoderek/engine/internal/harness"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/session"
)

// OpenSessionRequest opens a kept session's window: on a new conversation,
// on a copy of another (From), or on its own again (Resume). It carries the
// session's credential, so it travels on standard input.
type OpenSessionRequest struct {
	// Request is the caller's key for this opening: the same request again
	// opens nothing more.
	Request string `json:"request"`
	// Name is the session's on this host, for good.
	Name string `json:"name"`
	Repo string `json:"repo"`
	// Remote is the repo's registered remote.
	Remote string `json:"remote"`
	// Harness is the harness that holds the conversation; the host's
	// initiative role for it sets the model.
	Harness string `json:"harness"`
	Title   string `json:"title,omitempty"`
	// Conversation is the new conversation's ID. A resume may leave it out:
	// it opens the session's main conversation, which is the one named or
	// the one that followed when the operator cleared it.
	Conversation string `json:"conversation,omitempty"`
	Resume       bool   `json:"resume,omitempty"`
	// From is the conversation to copy, and Dir the directory it runs in,
	// where the copy runs too.
	From string `json:"from,omitempty"`
	Dir  string `json:"dir,omitempty"`
	// Commit is where the session's worktree is made, when it has none yet;
	// empty is the default branch.
	Commit string `json:"commit,omitempty"`
	// Kickoff is the session's first message, or empty for none.
	Kickoff string `json:"kickoff,omitempty"`
	// URL, Credential and Attempt are the session's own on the server. A
	// resume keeps the attempt; a new conversation has a new one.
	URL        string `json:"url"`
	Credential string `json:"credential"`
	Attempt    string `json:"attempt"`
}

// digest identifies the request's content, without its credential.
func (r OpenSessionRequest) digest() (string, error) {
	r.Credential = ""
	data, err := json.Marshal(r)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), err
}

// OpenedSession is session-open's reply.
type OpenedSession struct {
	Name   string `json:"name"`
	Window string `json:"window"`
	// Conversation is the one the window opened on.
	Conversation string `json:"conversation"`
	// Dir is where the conversation runs, and Worktree the session's own
	// worktree, which differs from Dir for a copy.
	Dir      string `json:"dir"`
	Worktree string `json:"worktree"`
	RunDir   string `json:"run_dir"`
	Attach   string `json:"attach"`
	// PaneKey is the public key, in hex, that signs the operator's typed
	// text. It stays the attempt's.
	PaneKey string `json:"pane_key,omitempty"`
	Warning string `json:"warning,omitempty"`
	// Repeated is true when an earlier call with the same request opened it.
	Repeated bool `json:"repeated,omitempty"`
}

// opening is a request that can be launched on this host.
type opening struct {
	OpenSessionRequest
	repo   session.Repo
	digest string
	cfg    *hosts.Config
	host   hosts.Host
	h      harness.Adapter
	names  harness.Conversations
	model  hosts.TierModel
}

// OpenSession opens the kept session's window and starts, copies or resumes
// its conversation there. The first opening makes the session's worktree; a
// later one leaves it where it is. It refuses, opening nothing, while a
// window on the conversation is alive, and when the directory of a copy is
// gone.
func OpenSession(d Deps, r OpenSessionRequest) (OpenedSession, error) {
	o, err := checkOpening(d, r)
	if err != nil {
		return OpenedSession{}, err
	}
	unlock, err := lockKept(d, r.Name)
	if err != nil {
		return OpenedSession{}, err
	}
	defer unlock()
	// Openings on this host take turns, so that two never miss each other's
	// window on one conversation.
	unlockAll, err := session.LockContext(d.Context, filepath.Join(d.Home, filepath.FromSlash(keptDir), "open.lock"))
	if err != nil {
		return OpenedSession{}, err
	}
	defer unlockAll()
	prev, had, err := previousOpening(d.Home, r)
	if err != nil {
		return OpenedSession{}, err
	}
	again := had && prev.Request == r.Request
	if again && prev.Digest != o.digest {
		return OpenedSession{}, refuse("request %s opened session %s otherwise", r.Request, r.Name)
	}
	if again && prev.Closed || slices.Contains(prev.Past, r.Request) {
		return OpenedSession{}, refuse("request %s has ended: session %s was closed or opened again since", r.Request, r.Name)
	}
	if again && prev.Pane != "" {
		return prev.opened(d, true)
	}
	if had && (prev.Repo != o.repo.String() || prev.Remote != r.Remote) {
		return OpenedSession{}, refuse("session %s is of %s at %s", r.Name, prev.Repo, prev.Remote)
	}
	prev.Name = r.Name
	w, err := prev.see(d)
	if err != nil {
		return OpenedSession{}, err
	}
	if again && w.found {
		// An earlier call died between opening the window and recording it.
		prev.Window, prev.Pane, prev.TmuxStart = w.Window, w.ID, w.start
		if err := prev.write(d.Home); err != nil {
			return OpenedSession{}, err
		}
		return prev.opened(d, true)
	}
	if w.alive() {
		return OpenedSession{}, refuse("session %s already has a live window, %s", r.Name, w.Window)
	}
	c, err := o.conversation(d, prev, had, again)
	if err != nil {
		return OpenedSession{}, err
	}
	if err := otherWindow(d, r.Name, c.ID); err != nil {
		return OpenedSession{}, err
	}
	if had && !again {
		prev.Past = remember(prev.Past, prev.Request)
	}
	return o.open(d, prev, w, c)
}

// checkOpening refuses a request that is malformed, or that this host's
// configuration cannot launch. It only reads.
func checkOpening(d Deps, r OpenSessionRequest) (opening, error) {
	o := opening{OpenSessionRequest: r}
	var err error
	if o.repo, err = session.ParseRepo(r.Repo); err != nil {
		return o, refuse("%v", err)
	}
	if o.digest, err = r.digest(); err != nil {
		return o, err
	}
	switch {
	case r.Request == "" || r.Remote == "" || r.URL == "" || r.Credential == "":
		return o, refuse("opening a session requires a request key, a remote, an endpoint and a credential")
	case !keptAttempt.MatchString(r.Attempt):
		return o, refuse("attempt %q: use letters, digits and -", r.Attempt)
	case r.Resume && r.From != "":
		return o, refuse("a session is resumed or copied, not both")
	case (r.From == "") != (r.Dir == ""):
		return o, refuse("a copy needs both the conversation and the directory it runs in")
	case r.Dir != "" && !filepath.IsAbs(r.Dir):
		return o, refuse("the directory %q is not absolute", r.Dir)
	}
	if o.h, err = adapterFor(d, r.Harness); err != nil {
		return o, err
	}
	var ok bool
	if o.names, ok = o.h.Conversations(); !ok {
		return o, refuseConfig("harness %s cannot hold a named conversation", o.h.Name())
	}
	if err := o.checkIDs(); err != nil {
		return o, refuse("%v", err)
	}
	if o.cfg, o.host, err = openHost(d.Home); err != nil {
		return o, err
	}
	if _, err = checkHarness(o.host, o.h.Name(), d.Home); err != nil {
		return o, err
	}
	if o.model, err = o.cfg.Model(o.h.Name(), hosts.Initiative); err != nil {
		return o, refuseConfig("%v", err)
	}
	return o, nil
}

func (o opening) checkIDs() error {
	if o.Conversation != "" || !o.Resume {
		if err := o.names.CheckID(o.Conversation); err != nil {
			return err
		}
	}
	if o.From == "" {
		return nil
	}
	if o.From == o.Conversation {
		return errors.New("a copy needs an ID of its own")
	}
	return o.names.CheckID(o.From)
}

// conversation is what the window opens on, given the session's record prev.
// had is true when there is one, and again when this request made it.
func (o opening) conversation(d Deps, prev kept, had, again bool) (harness.Conversation, error) {
	if !o.Resume {
		if had && !again && prev.Attempt == o.Attempt {
			return harness.Conversation{}, refuse("attempt %s already holds a conversation of session %s: resume it", o.Attempt, o.Name)
		}
		return harness.Conversation{ID: o.Conversation, From: o.From}, nil
	}
	if !had || prev.Attempt != o.Attempt || prev.Harness != o.h.Name() {
		return harness.Conversation{}, refuse("this host has no conversation of session %s, attempt %s, on %s to resume", o.Name, o.Attempt, o.h.Name())
	}
	c, ok, err := session.ReadConversation(prev.runDir(d.Home))
	if err != nil {
		return harness.Conversation{}, err
	}
	if !ok || o.Conversation != "" && !c.Has(o.Conversation) {
		return harness.Conversation{}, refuse("session %s does not hold conversation %s", o.Name, o.Conversation)
	}
	return harness.Conversation{ID: c.Main(), Resume: true}, nil
}

// otherWindow refuses a conversation that another kept session's live window
// is on: two windows would write one conversation. A session whose files
// cannot be read is in the way only while its window is alive.
func otherWindow(d Deps, name, id string) error {
	names, err := keptNames(d.Home)
	if err != nil {
		return err
	}
	for _, other := range names {
		if other == name {
			continue
		}
		k, ok, unreadable := readKept(d.Home, other)
		var c session.Conversation
		if ok {
			c, ok, unreadable = session.ReadConversation(k.runDir(d.Home))
		}
		if unreadable == nil && (!ok || !c.Has(id)) {
			continue
		}
		k.Name = other
		w, err := k.see(d)
		switch {
		case err != nil:
			return err
		case w.alive() && unreadable != nil:
			return fmt.Errorf("the conversation of session %s, whose window is open: %w", other, unreadable)
		case w.alive():
			return refuse("conversation %s is open in the window of session %s", id, other)
		}
	}
	return nil
}

// open launches the conversation c, in place of the dead window w. The record
// is written once no window of the session is left and before the new one
// opens, so a window that the same request finds is one it opened.
func (o opening) open(d Deps, prev kept, w keptWindow, c harness.Conversation) (OpenedSession, error) {
	k := kept{Name: o.Name, Repo: o.repo.String(), Remote: o.Remote, Harness: o.h.Name(), Attempt: o.Attempt,
		Title: session.CleanTitle(o.Title), Request: o.Request, Digest: o.digest, Opened: d.Now().UTC(), Past: prev.Past, Typed: prev.Typed}
	if o.From != "" {
		k.Dir, k.Copied = filepath.Clean(o.Dir), true
	} else if o.Resume && prev.Copied {
		k.Dir, k.Copied = prev.Dir, true
	}
	if k.Copied {
		// Others than the operator read the thread, which shows the reason:
		// it does not name the directory.
		info, err := os.Stat(k.Dir)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return OpenedSession{}, refuse("the conversation's directory cannot be read: %v", errors.Unwrap(err))
		}
		if err != nil || !info.IsDir() {
			return OpenedSession{}, &RefusedError{Reason: "the conversation's directory is gone", Cause: CauseDirGone}
		}
	}
	clone, tree, err := o.tree(k.repos(d))
	if err != nil {
		return OpenedSession{}, err
	}
	k.Worktree = tree.Path
	if !k.Copied {
		k.Dir = tree.Path
	}
	window, err := o.window(d, k, clone, c)
	if err != nil {
		return OpenedSession{}, err
	}
	if _, err := closeKept(d, k, w); err != nil {
		return OpenedSession{}, err
	}
	if err := k.write(d.Home); err != nil {
		return OpenedSession{}, err
	}
	opened, err := d.Tmux.Open(window)
	if err != nil {
		return OpenedSession{}, fmt.Errorf("open the tmux window: %w", err)
	}
	k.Window, k.Pane = opened.ID, opened.PaneID
	if k.TmuxStart, _, err = d.Tmux.ServerStart(); err == nil {
		err = k.write(d.Home)
	}
	if err != nil {
		return OpenedSession{}, fmt.Errorf("the session is running in %s:%s, but its record was not completed: %w", session.Name, opened.ID, err)
	}
	out, err := k.opened(d, false)
	if opened.ScopeErr != nil {
		out.Warning = "the tmux session " + session.Name + " was created without its own systemd scope: " + opened.ScopeErr.Error()
	}
	return out, err
}

// tree is the session's worktree, made if it has none. Only then is the
// remote needed: a session resumes without one.
func (o opening) tree(repos session.Repos) (session.Clone, session.ReadTree, error) {
	clone, err := repos.Open(o.repo)
	if err != nil || !session.HasReadTree(clone, o.Name+keptSuffix) {
		if clone, err = repos.Sync(o.repo); err != nil {
			return clone, session.ReadTree{}, err
		}
	}
	tree, err := repos.OpenReadTree(clone, o.Name+keptSuffix, o.Commit)
	return clone, tree, err
}

// window prepares k's run directory and trust, and is the window to open on
// the conversation c. Only the session's own worktree is trusted: whether the
// directory of a copy is, the operator has decided, and any prompt there is
// theirs to answer.
func (o opening) window(d Deps, k kept, clone session.Clone, c harness.Conversation) (session.Window, error) {
	line, err := o.cfg.LaunchLine(o.host, hosts.Launch{Harness: k.Harness, Name: k.window(), Title: k.Title, Clone: clone.Path, Home: d.Home, Model: o.model})
	if err != nil {
		return session.Window{}, err
	}
	path, err := o.host.PathPrefix(d.Home)
	if err != nil {
		return session.Window{}, err
	}
	l := o.h.Session(k.window())
	if err := l.Trust(k.Worktree, clone.Path, false); err != nil {
		return session.Window{}, err
	}
	dir := k.runDir(d.Home)
	control := &ControlRequest{URL: o.URL, Credential: o.Credential, Attempt: o.Attempt}
	if err := prepareKept(dir, *control); err != nil {
		return session.Window{}, err
	}
	if err := session.OpenConversation(dir, k.Harness, c.ID); err != nil {
		return session.Window{}, err
	}
	if o.Kickoff != "" {
		if err := logTyped(dir, o.Kickoff); err != nil {
			return session.Window{}, err
		}
	}
	run := launch{line: line, dir: k.Dir, runDir: dir, mode: Gated, kickoff: o.Kickoff, control: control, path: path, conversation: c}
	if k.Copied {
		run.reads = []string{k.Worktree}
	}
	return session.Window{Name: k.window(), ScopeID: fmt.Sprintf("%s-%d", k.window(), d.Now().UnixNano()), Dir: k.Dir,
		Command: launchCommand(k.Harness, l, run), Log: filepath.Join(dir, session.PaneLog), LetSleep: true}, nil
}

// prepareKept readies the run directory dir for a new window: its connection
// and pane key, and nothing the window before left that would read as the
// new one's.
func prepareKept(dir string, r ControlRequest) error {
	if err := writeControl(dir, r); err != nil {
		return err
	}
	if _, err := session.PanePublicKey(dir); errors.Is(err, os.ErrNotExist) {
		if _, err := session.NewPaneKey(dir); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	log := filepath.Join(dir, session.PaneLog)
	if err := os.Rename(log, filepath.Join(dir, previousLog)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Remove(filepath.Join(dir, session.StateFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// opened is the reply for k's window.
func (k kept) opened(d Deps, repeated bool) (OpenedSession, error) {
	dir := k.runDir(d.Home)
	c, _, err := session.ReadConversation(dir)
	if err != nil {
		return OpenedSession{}, err
	}
	key, err := session.PanePublicKey(dir)
	return OpenedSession{Name: k.Name, Window: k.Window, Conversation: c.Main(), Dir: k.Dir, Worktree: k.Worktree, RunDir: dir, PaneKey: key,
		Attach: "tmux attach -t '=" + session.Name + ":" + k.Window + "'", Repeated: repeated}, err
}

// closeKept closes every window of k's name, and the harness's pane w where
// the operator renamed its window or moved it to one of their own. It
// reports whether there was any.
func closeKept(d Deps, k kept, w keptWindow) (bool, error) {
	panes, err := d.Tmux.Panes()
	if err != nil {
		return false, err
	}
	closed := map[string]bool{}
	for _, p := range panes {
		id, kill := p.Window, d.Tmux.KillWindow
		if p.Name != k.window() {
			if !w.found || p.ID != w.ID {
				continue
			}
			id, kill = p.ID, d.Tmux.KillPane
		}
		if closed[id] {
			continue
		}
		if err := kill(id); err != nil {
			return len(closed) > 0, fmt.Errorf("close the window %s: %w", p.Name, err)
		}
		closed[id] = true
	}
	return len(closed) > 0, nil
}
