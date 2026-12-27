package hostops

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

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
	prev, had, err := readKept(d.Home, r.Name)
	if err != nil {
		return OpenedSession{}, err
	}
	again := had && prev.Request == r.Request
	if again && prev.Digest != o.digest {
		return OpenedSession{}, refuse("request %s opened session %s otherwise", r.Request, r.Name)
	}
	if again && prev.Window != "" {
		return prev.opened(d, true)
	}
	if had && (prev.Repo != o.repo.String() || prev.Remote != r.Remote) {
		return OpenedSession{}, refuse("session %s is of %s at %s", r.Name, prev.Repo, prev.Remote)
	}
	next := kept{Name: r.Name, Attempt: r.Attempt}
	if had {
		next.Window, next.TmuxStart, next.Closed = prev.Window, prev.TmuxStart, prev.Closed
	}
	w, err := next.see(d)
	if err != nil {
		return OpenedSession{}, err
	}
	if again && w.found {
		// An earlier call died between opening the window and recording it.
		prev.Window, prev.TmuxStart = w.ID, w.start
		if err := prev.write(d.Home); err != nil {
			return OpenedSession{}, err
		}
		return prev.opened(d, true)
	}
	if w.alive() {
		return OpenedSession{}, refuse("session %s already has a live window, %s:%s", r.Name, session.Name, w.ID)
	}
	c, err := o.conversation(d, prev, had && !again)
	if err != nil {
		return OpenedSession{}, err
	}
	if err := otherWindow(d, r.Name, c.ID); err != nil {
		return OpenedSession{}, err
	}
	return o.open(d, prev, c)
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
// used is true when another request made prev.
func (o opening) conversation(d Deps, prev kept, used bool) (harness.Conversation, error) {
	if !o.Resume {
		if used && prev.Attempt == o.Attempt {
			return harness.Conversation{}, refuse("attempt %s already holds a conversation of session %s: resume it", o.Attempt, o.Name)
		}
		return harness.Conversation{ID: o.Conversation, From: o.From}, nil
	}
	if prev.Name == "" || prev.Attempt != o.Attempt || prev.Harness != o.h.Name() {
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
// is on: two windows would write one conversation.
func otherWindow(d Deps, name, id string) error {
	all, err := listKept(d.Home)
	if err != nil {
		return err
	}
	for _, k := range all {
		if k.Name == name {
			continue
		}
		c, ok, err := session.ReadConversation(k.runDir(d.Home))
		if err != nil {
			return err
		}
		if !ok || !c.Has(id) {
			continue
		}
		w, err := k.see(d)
		if err != nil {
			return err
		}
		if w.alive() {
			return refuse("conversation %s is open in the window of session %s", id, k.Name)
		}
	}
	return nil
}

// open launches the conversation c. The record is written before the window
// opens, so the same request again finds what an interrupted one did.
func (o opening) open(d Deps, prev kept, c harness.Conversation) (OpenedSession, error) {
	k := kept{Name: o.Name, Repo: o.repo.String(), Remote: o.Remote, Harness: o.h.Name(), Attempt: o.Attempt,
		Title: session.CleanTitle(o.Title), Request: o.Request, Digest: o.digest, Opened: d.Now().UTC(), Typed: prev.Typed}
	if o.From != "" {
		k.Dir, k.Copied = filepath.Clean(o.Dir), true
	} else if o.Resume && prev.Copied {
		k.Dir, k.Copied = prev.Dir, true
	}
	if k.Copied {
		if info, err := os.Stat(k.Dir); err != nil || !info.IsDir() {
			return OpenedSession{}, refuse("the conversation's directory %s is gone", k.Dir)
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
	if err := k.write(d.Home); err != nil {
		return OpenedSession{}, err
	}
	if err := closeKept(d, k); err != nil {
		return OpenedSession{}, err
	}
	opened, err := d.Tmux.Open(window)
	if err != nil {
		return OpenedSession{}, fmt.Errorf("open the tmux window: %w", err)
	}
	k.Window = opened.ID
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
	for _, name := range []string{addressFile, session.StateFile} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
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

// closeKept closes every window of k's name.
func closeKept(d Deps, k kept) error {
	windows, err := d.Tmux.Windows()
	if err != nil {
		return err
	}
	for _, w := range windows {
		if w.Name == k.window() {
			if err := d.Tmux.Kill(w.ID); err != nil {
				return fmt.Errorf("close the window %s: %w", w.Name, err)
			}
		}
	}
	return nil
}
