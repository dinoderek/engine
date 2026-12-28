package controlcmd

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/session"
)

// gitLimit bounds each git command on a page's file.
const gitLimit = 30 * time.Second

// pageFile is a page's file in the worktree at root, as its last commit and
// that commit's history hold it.
type pageFile struct {
	git  session.Runner
	root string
	path string
}

// writePage writes v's page into the worktree the command runs in. What
// anyone else changed there since the page was last written is recorded as a
// finding first, so none of it goes without a trace.
func writePage(e Env, v control.InitiativeView) error {
	p := v.Page
	if !p.Kept() {
		_, err := fmt.Fprintf(e.Out, "%s keeps no page: nothing to write.\n", v.Item.ID)
		return err
	}
	ctx := e.Context
	if ctx == nil {
		ctx = context.Background()
	}
	f := pageFile{git: session.ExecContext(ctx, gitLimit), path: p.Path}
	root, err := f.git("git", "rev-parse", "--show-toplevel")
	if err != nil {
		return err
	}
	f.root = strings.TrimSuffix(root, "\n")
	dir, err := os.OpenRoot(f.root)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	held, committed, err := f.at("HEAD")
	if err != nil {
		return err
	}
	now, err := f.worktree(dir, held, committed, p.Hashes)
	if err != nil {
		return err
	}
	written, err := f.lastWritten(p.Hashes)
	if err != nil {
		return err
	}
	if changedSince(held, committed, written, *p) {
		if err := f.record(e, v, held, committed, written); err != nil {
			return err
		}
	}
	if now == p.Text {
		_, err = fmt.Fprintf(e.Out, "%s holds the page already (version %d).\n", p.Path, p.Version)
		return err
	}
	if err := dir.MkdirAll(path.Dir(p.Path), 0o755); err != nil {
		return err
	}
	if err := dir.WriteFile(p.Path, []byte(p.Text), 0o644); err != nil {
		return err
	}
	_, err = fmt.Fprintf(e.Out, "Wrote %s (version %d of the page). Commit it.\n", p.Path, p.Version)
	return err
}

// changedSince reports whether the committed file, held, is neither what the
// page's version written left there nor what the page now says. Version 0 is a
// page never written, whose file is then someone else's.
func changedSince(held string, committed bool, written int, p control.InitiativePage) bool {
	if committed && held == p.Text {
		return false
	}
	if written == 0 {
		return committed
	}
	return !committed || hashOf(held) != p.Hashes[written-1]
}

func hashOf(text string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(text))) }

// at is the file as commit holds it, and whether it does.
func (f pageFile) at(commit string) (string, bool, error) {
	listed, err := f.git("git", "-C", f.root, "ls-tree", "--name-only", commit, "--", f.path)
	if err != nil || listed == "" {
		return "", false, err
	}
	text, err := f.git("git", "-C", f.root, "cat-file", "blob", commit+":"+f.path)
	return text, err == nil, err
}

// worktree is the file as it lies in the worktree. A change to it that no
// commit holds, and that is no text of the page's, is refused: writing over it
// would lose it.
func (f pageFile) worktree(dir *os.Root, held string, committed bool, hashes []string) (string, error) {
	// git does not look through a link to a directory.
	for up := path.Dir(f.path); up != "."; up = path.Dir(up) {
		if info, err := dir.Lstat(up); err == nil && !info.IsDir() {
			return "", fmt.Errorf("%s is a link or a file, not a directory: engine does not write through it, so give the page another path", up)
		}
	}
	info, err := dir.Lstat(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is no regular file: engine does not write there", f.path)
	}
	data, err := dir.ReadFile(f.path)
	if err != nil {
		return "", err
	}
	text := string(data)
	if (!committed || text != held) && !slices.Contains(hashes, hashOf(text)) {
		return "", fmt.Errorf("%s has changes that are not committed: commit or discard them, then run this again", f.path)
	}
	return text, nil
}

// lastWritten is the newest version of the page, whose texts hash to hashes,
// that a commit up to HEAD left in the file, or 0. A merged PR that carried the
// page is such a commit. The newest version, not the newest commit: someone who
// brought an earlier text back changed the page too. Of a merge that took one
// side's file, only that side counts: what this branch wrote and gave up for
// the base's is not what the base's was changed from. Texts are written in the
// order of their versions, so one that several versions share is the first of
// them that is no older than what was written before it.
func (f pageFile) lastWritten(hashes []string) (int, error) {
	log, err := f.git("git", "-C", f.root, "log", "--topo-order", "--reverse", "--format=%H", "HEAD", "--", f.path)
	if err != nil {
		return 0, err
	}
	newest := 0
	for _, commit := range strings.Fields(log) {
		text, held, err := f.at(commit)
		if err != nil {
			return 0, err
		}
		if !held {
			continue
		}
		from := max(newest-1, 0)
		if at := slices.Index(hashes[from:], hashOf(text)); at >= 0 {
			newest = from + at + 1
		}
	}
	return newest, nil
}

// record adds the finding that someone else changed the page, with what the
// lines were and are. It adds none that is open already, as when another
// session of the task recorded it.
func (f pageFile) record(e Env, v control.InitiativeView, held string, committed bool, written int) error {
	commit, err := f.git("git", "-C", f.root, "log", "-1", "--format=%h", "HEAD", "--", f.path)
	if err != nil {
		return err
	}
	commit = strings.TrimSpace(commit)
	var text string
	switch {
	case !committed:
		text = fmt.Sprintf("The page %s was removed in commit %s. It is written again.", f.path, commit)
	case written == 0:
		text = fmt.Sprintf("%s was there before the page was first written, and the page replaces it. Read it with git show %s:%s.\n%s", f.path, commit, f.path, changedLines("", held))
	default:
		call, code := callServer(e, "engine initiative", control.Request{Op: control.OpPage, ID: v.Item.ID, Version: written})
		if code != 0 || call.Initiative == nil || call.Initiative.Page == nil {
			return fmt.Errorf("cannot read version %d of the page", written)
		}
		text = fmt.Sprintf("Someone else changed the page %s, last in commit %s, since version %d of it was written. The page is written over that: take in what should stay. Read it with git show %s:%s.\n%s",
			f.path, commit, written, commit, f.path, changedLines(call.Initiative.Page.Text, held))
	}
	text = cut(text, control.FindingMax)
	shown, code := callServer(e, "engine initiative", control.Request{Op: control.OpInitiative, ID: v.Item.ID})
	if code != 0 || shown.Initiative == nil {
		return fmt.Errorf("cannot read the findings, so the page is not written")
	}
	for _, open := range shown.Initiative.Findings {
		if open.Text == text {
			_, err = fmt.Fprintf(e.Out, "The change to %s is recorded already, as finding %d.\n", f.path, open.ID)
			return err
		}
	}
	key := "page-changed/" + hashOf(strings.Join([]string{v.Item.ID, f.path, commit, held}, "\x00"))
	out, code := callServer(e, "engine initiative", control.Request{Op: control.OpFinding, ID: v.Item.ID, Key: key, Body: text})
	if code != 0 || out.Initiative == nil || len(out.Initiative.Findings) != 1 {
		return fmt.Errorf("the change to %s is not recorded, so the page is not written", f.path)
	}
	_, err = fmt.Fprintf(e.Out, "%s had changed since it was written: recorded as finding %d.\n", f.path, out.Initiative.Findings[0].ID)
	return err
}

// changedLines are the lines that differ between was and is, from the first to
// the last that does: those that went, then those that came.
func changedLines(was, is string) string {
	a, b := splitLines(was), splitLines(is)
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	var out strings.Builder
	for _, l := range a {
		out.WriteString("- " + l + "\n")
	}
	for _, l := range b {
		out.WriteString("+ " + l + "\n")
	}
	return out.String()
}

func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(strings.ToValidUTF8(text, "?"), "\n"), "\n")
}

// cut is text of at most limit characters, its end marked when it was longer.
func cut(text string, limit int) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit-1]) + "…"
}
