package revalidate

import (
	"bytes"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// FullGateRequired opens the line a registered focused command prints when
// it cannot cover the change since TASK_BASE. It is output, not an exit
// code, because make replaces its recipe's code with its own.
const FullGateRequired = "engine: full gate required"

// The scopes a merge turn names.
const (
	scopeFocused = "focused"
	scopeFull    = "full"
)

// scopedRefresh is a refresh whose scope the merge turn named: the base it
// takes in when focused, and the registered commands.
type scopedRefresh struct {
	scope, base, focused, full string
}

func (s scopedRefresh) valid() bool {
	switch s.scope {
	case "":
		return s == scopedRefresh{}
	case scopeFull:
		return s.base == "" && s.focused == ""
	case scopeFocused:
		return refreshSHA.MatchString(s.base)
	}
	return false
}

// scopedMain runs the scope the merge turn named for head, the refresh of
// old, the previously tested head of the PR at url. The focused command runs
// only on Git's clean merge of old and the base judged; anything else, and
// a change that command cannot cover, runs the full one.
func scopedMain(e Env, s scopedRefresh, head, old, url string) int {
	full := fullGate(e.Local)
	full.why = "full gate: the merge turn asks for it"
	if s.full != "" {
		full.command = []string{"sh", "-c", s.full}
	}
	note := ""
	if s.scope == scopeFocused {
		gate, why := focusedGate(e, s, head, old, url)
		if why == "" {
			code, covered := runFocused(e, head, gate)
			if covered {
				if code == 0 {
					fmt.Fprintf(e.Out, "Focused gate passed at %s with TASK_BASE=%s: it is not the full gate. Push only this commit and verify CI.\n", head, old)
				}
				return code
			}
			why = "the focused command cannot cover the change"
		} else {
			note = " Unless this is Git's clean merge with no edits, get a fresh review."
		}
		full.why = "full gate: " + why
	}
	if code := runGate(e, head, full); code != 0 {
		return code
	}
	fmt.Fprintf(e.Out, "Full gate passed at %s. Push only this commit and verify CI.%s\n", head, note)
	return 0
}

// focusedGate is the registered focused command for head, or why it may not
// run.
func focusedGate(e Env, s scopedRefresh, head, old, url string) (refreshGate, string) {
	if s.focused == "" {
		return refreshGate{}, "no focused command is registered"
	}
	d, ok := verifiedDiff(e.Local, head, old, url, s.base)
	if !ok {
		return refreshGate{}, "this is not verified as Git's clean merge of the tested head " + old + " and " + s.base
	}
	if strings.HasPrefix(url, osPullPrefix) && !osNarrows(e.Local, d) {
		return refreshGate{}, "the repository narrows a gate only for a named contributor off the gate box, from a green head"
	}
	command, ok := fillPaths(s.focused, append(slices.Clone(d.pr), d.incoming...))
	if !ok {
		return refreshGate{}, "the focused command has a placeholder that cannot be filled in"
	}
	return refreshGate{command: []string{"env", "TASK_BASE=" + old, "sh", "-c", command}, why: "affected tests on Git's clean merge of " + s.base}, ""
}

var placeholder = regexp.MustCompile(`<[a-z][a-z _-]*>`)

// fillPaths puts paths, both sides' changes, in place of command's <paths>,
// each one shell word. It fails on a path that reads as a flag and on any
// other placeholder.
func fillPaths(command string, paths []string) (string, bool) {
	if placeholder.MatchString(strings.ReplaceAll(command, "<paths>", "")) {
		return "", false
	}
	if !strings.Contains(command, "<paths>") {
		return command, true
	}
	slices.Sort(paths)
	var words []string
	for _, p := range slices.Compact(paths) {
		if strings.HasPrefix(p, "-") {
			return "", false
		}
		words = append(words, "'"+strings.ReplaceAll(p, "'", `'\''`)+"'")
	}
	return strings.ReplaceAll(command, "<paths>", strings.Join(words, " ")), true
}

// runFocused runs gate as runGate does, and reports whether it covered the
// change: it did not when it printed FullGateRequired, whatever its code.
func runFocused(e Env, head string, gate refreshGate) (int, bool) {
	out, errs := &lineWatch{to: e.Out}, &lineWatch{to: e.Err}
	watched := e
	watched.Out, watched.Err = out, errs
	code := runGate(watched, head, gate)
	return code, !out.seen() && !errs.seen()
}

// lineWatch passes what is written on, and notes a line that opens with
// FullGateRequired.
type lineWatch struct {
	to    io.Writer
	line  []byte
	found bool
}

func (w *lineWatch) Write(p []byte) (int, error) {
	w.line = append(w.line, p...)
	for {
		i := bytes.IndexByte(w.line, '\n')
		if i < 0 {
			break
		}
		w.check(w.line[:i])
		w.line = w.line[i+1:]
	}
	return w.to.Write(p)
}

func (w *lineWatch) check(line []byte) {
	w.found = w.found || bytes.HasPrefix(bytes.TrimSpace(line), []byte(FullGateRequired))
}

// seen reports whether the line was written, a last one without its newline
// included.
func (w *lineWatch) seen() bool {
	w.check(w.line)
	return w.found
}
