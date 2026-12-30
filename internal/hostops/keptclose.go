package hostops

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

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
	// request opened stays, and the opening is refused if it comes only then.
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
	if cannotWrite(err) {
		if _, ok, unread := readKept(d.Home, r.Name); !ok && unread == nil {
			return out, nil
		}
	}
	if err != nil {
		return out, err
	}
	defer unlock()
	k, ok, err := readKept(d.Home, r.Name)
	if err == nil && !ok && r.Request != "" {
		if err = endUnopened(d.Home, r); cannotWrite(err) {
			err = nil
		}
	}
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
	w, err := k.see(d)
	if err != nil {
		return out, err
	}
	if out.WindowClosed, err = closeKept(d, k, w); err != nil {
		return out, err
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

// cannotWrite reports whether err says that this host cannot write its records.
// It can then not open a session that has none either: an opening locks the
// session and records it before it opens a window.
func cannotWrite(err error) bool {
	return slices.ContainsFunc([]error{syscall.ENOSPC, syscall.EDQUOT, syscall.EROFS, syscall.EACCES}, func(why error) bool { return errors.Is(err, why) })
}

// unopenedFile holds the key of the last opening of the session called name that
// was closed while this host had no record of the session.
func unopenedFile(home, name string) string {
	return filepath.Join(home, filepath.FromSlash(keptDir), name+".unopened")
}

func endUnopened(home string, r CloseSessionRequest) error {
	if err := session.WriteFile(unopenedFile(home, r.Name), []byte(r.Request), 0o600); err != nil {
		return fmt.Errorf("record that request %s has ended: %w", r.Request, err)
	}
	return nil
}

// previousOpening is readKept of r's session. It refuses r if it was closed
// before it came.
func previousOpening(home string, r OpenSessionRequest) (kept, bool, error) {
	ended, err := os.ReadFile(unopenedFile(home, r.Name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return kept{}, false, fmt.Errorf("read which request for session %s has ended: %w", r.Name, err)
	}
	if strings.TrimSpace(string(ended)) == r.Request {
		return kept{}, false, refuse("request %s has ended: it was closed before it came", r.Request)
	}
	return readKept(home, r.Name)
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
