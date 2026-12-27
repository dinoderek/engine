package hostops

import (
	"errors"

	"github.com/dinoderek/engine/internal/session"
)

// MoveSessionRequest moves a kept session's worktree to Commit, or to the
// default branch's head when it is empty.
type MoveSessionRequest struct {
	Name   string `json:"name"`
	Commit string `json:"commit,omitempty"`
}

// MovedSession is session-move's reply: where the worktree is now.
type MovedSession struct {
	Worktree string `json:"worktree"`
	Head     string `json:"head"`
}

// MoveSession fetches the repo and moves the session's own worktree. It
// refuses, leaving the worktree as it is, one that holds changes. It never
// touches the directory of a copy, which is the operator's.
func MoveSession(d Deps, r MoveSessionRequest) (MovedSession, error) {
	var out MovedSession
	err := changeKept(d, r.Name, func(k kept) error {
		clone, err := k.clone(d, true)
		if err != nil {
			return err
		}
		tree, err := k.repos(d).MoveReadTree(clone, k.window(), r.Commit)
		var changed *session.TreeChangedError
		if errors.As(err, &changed) {
			return refuse("the worktree %v", changed)
		}
		out = MovedSession{Worktree: tree.Path, Head: tree.Head}
		return err
	})
	return out, err
}

// clone is engine's clone of k's repo, fetched first when sync is set.
func (k kept) clone(d Deps, sync bool) (session.Clone, error) {
	repo, err := session.ParseRepo(k.Repo)
	if err != nil {
		return session.Clone{}, err
	}
	if sync {
		return k.repos(d).Sync(repo)
	}
	return k.repos(d).Open(repo)
}

// CloseSessionRequest closes a kept session's window.
type CloseSessionRequest struct {
	Name string `json:"name"`
	// Request, when set, is the opening to close: a window that a later
	// request opened stays.
	Request string `json:"request,omitempty"`
	// RemoveWorktree removes the session's own worktree too, unless it holds
	// changes.
	RemoveWorktree bool `json:"remove_worktree,omitempty"`
}

// ClosedSession is session-close's reply.
type ClosedSession struct {
	// WindowClosed is true when this call closed a window, and
	// WorktreeRemoved when it removed the worktree. WorktreeKept says what
	// the worktree holds that kept it.
	WindowClosed    bool   `json:"window_closed"`
	WorktreeRemoved bool   `json:"worktree_removed,omitempty"`
	WorktreeKept    string `json:"worktree_kept,omitempty"`
}

// CloseSession closes the session's window, if it has one. The conversation
// and its record stay, for a resume. A session this host does not know is
// closed already.
func CloseSession(d Deps, r CloseSessionRequest) (ClosedSession, error) {
	var out ClosedSession
	unlock, err := lockKept(d, r.Name)
	if err != nil {
		return out, err
	}
	defer unlock()
	k, ok, err := readKept(d.Home, r.Name)
	if err != nil || !ok {
		return out, err
	}
	if r.Request != "" && r.Request != k.Request {
		return out, refuse("session %s was opened again by request %s", k.Name, k.Request)
	}
	h, err := adapterFor(d, k.Harness)
	if err != nil {
		return out, err
	}
	open, err := d.Tmux.HasWindow(k.window())
	if err != nil {
		return out, err
	}
	if open {
		if err := closeKept(d, k); err != nil {
			return out, err
		}
		out.WindowClosed = true
	}
	k.Closed = true
	if err := k.write(d.Home); err != nil {
		return out, err
	}
	owned := ""
	if r.RemoveWorktree {
		if err := out.removeWorktree(d, k); err != nil {
			return out, err
		}
		if out.WorktreeKept == "" {
			owned = k.Worktree
		}
	}
	return out, h.Session(k.window()).Release(owned)
}

func (out *ClosedSession) removeWorktree(d Deps, k kept) error {
	clone, err := k.clone(d, false)
	if err != nil {
		return err
	}
	out.WorktreeRemoved, err = k.repos(d).RemoveReadTree(clone, k.window())
	var changed *session.TreeChangedError
	if errors.As(err, &changed) {
		out.WorktreeKept = changed.Changes
		return nil
	}
	return err
}
