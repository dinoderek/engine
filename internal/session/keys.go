package session

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// enterDelay is how long Type waits before Enter: an input box can swallow
// a newline that arrives with the text.
const enterDelay = 500 * time.Millisecond

// Type types text into the window with id, then presses Enter as a
// separate key, after a pause. A pane in copy or view mode, as after a
// scroll with the mouse, would take the keys as its own commands, so Type
// leaves the mode first.
func (t *Tmux) Type(id, text string) error {
	target := sessionTarget + id
	if err := t.leaveMode(target); err != nil {
		return err
	}
	if _, err := t.tmux("send-keys", "-t", target, "-l", "--", text); err != nil {
		return err
	}
	t.wait(enterDelay)
	_, err := t.tmux("send-keys", "-t", target, "Enter")
	return err
}

func (t *Tmux) wait(d time.Duration) {
	if t.Sleep != nil {
		t.Sleep(d)
		return
	}
	time.Sleep(d)
}

// What stops TypeLine: the screen shows no input box, as when a dialog has
// taken its place, the box holds text that was not sent, or the operator has
// other panes, such as a shell's, take the same keys.
var (
	ErrNoInput = errors.New("the window shows no input box")
	ErrUnsent  = errors.New("the input box holds unsent text")
	ErrShared  = errors.New("tmux sends the pane's keys to others too (synchronize-panes)")
)

// inputChecks is how often TypeLine looks for its text in the input box.
const inputChecks = 10

// TypeLine types text into the pane's input box and sends it. Unlike Type, it
// types only into an empty box, after before, and presses Enter only once
// that box holds the text: a dialog that opens meanwhile, whose default Enter
// would take, gets none, and the text stays unsent. A dialog that opens in
// the moment between a look and the keys after it still gets them. typed is
// true once any key may have reached the pane.
func (t *Tmux) TypeLine(pane, text string, before func() error) (typed bool, err error) {
	if err := t.leaveMode(pane); err != nil {
		return false, err
	}
	shared, err := t.tmux("display-message", "-p", "-t", pane, "#{pane_synchronized}")
	if err == nil && strings.TrimSpace(shared) == "1" {
		err = ErrShared
	}
	if err != nil {
		return false, err
	}
	for _, step := range []func() error{before, func() error { return nil }} {
		box, err := t.input(pane)
		if err == nil && box != "" {
			err = ErrUnsent
		}
		if err == nil {
			err = step()
		}
		if err != nil {
			return false, err
		}
	}
	if _, err := t.tmux("send-keys", "-t", pane, "-l", "--", text); err != nil {
		return true, err
	}
	var box string
	for range inputChecks {
		t.wait(enterDelay)
		box, err = t.input(pane)
		if err == nil && showsText(box, text) {
			_, err = t.tmux("send-keys", "-t", pane, "Enter")
			return true, err
		}
		if err != nil && !errors.Is(err, ErrNoInput) {
			return true, err
		}
	}
	return true, errors.Join(errors.New("the input box does not show the typed line, so it was not sent"), err)
}

// input is the text in the pane's input box, or ErrNoInput.
func (t *Tmux) input(pane string) (string, error) {
	screen, err := t.PaneScreen(pane)
	if err != nil {
		return "", err
	}
	text, ok := InputText(screen)
	if !ok {
		return "", ErrNoInput
	}
	return text, nil
}

// showsText reports whether box, what an input box shows, is text, wrapped
// anyhow. A box too small for a long text shows its end.
func showsText(box, text string) bool {
	box, text = strings.Join(strings.Fields(box), ""), strings.Join(strings.Fields(text), "")
	return box == text || len(box) >= 40 && strings.HasSuffix(text, box)
}

// Submit sends text as Type does, unless the window's input line already
// holds text, as when the harness typed its own continue and never sent it:
// then it presses Enter alone, which sends that. A screen whose input line
// it cannot find is typed into as before. Before it sends anything, it
// passes what it will submit to before, when set; an error sends nothing.
func (t *Tmux) Submit(id, text string, before func(string) error) error {
	target := sessionTarget + id
	screen, err := t.Screen(id)
	if err != nil {
		return err
	}
	unsent, ok := InputLine(screen)
	typing := !ok || unsent == ""
	if typing {
		unsent = text
	}
	if before != nil {
		if err := before(unsent); err != nil {
			return err
		}
	}
	if typing {
		return t.Type(id, text)
	}
	if err := t.leaveMode(target); err != nil {
		return err
	}
	_, err = t.tmux("send-keys", "-t", target, "Enter")
	return err
}

// Resend sends text again after a try whose outcome is unknown. It looks at the
// input box first: one that still holds text gets Enter alone, an empty one,
// or a screen with none it can find, is typed into as Type does, and one that
// holds anything else is left alone, with ErrUnsent. Before it sends, it calls
// before; an error sends nothing.
func (t *Tmux) Resend(id, text string, before func(string) error) error {
	screen, err := t.Screen(id)
	if err != nil {
		return err
	}
	box, _ := InputLine(screen)
	if whole, ok := InputText(screen); ok {
		box = whole
	}
	if box != "" && !showsText(box, text) {
		return ErrUnsent
	}
	if err := before(text); err != nil {
		return err
	}
	if box == "" {
		return t.Type(id, text)
	}
	target := sessionTarget + id
	if err := t.leaveMode(target); err != nil {
		return err
	}
	_, err = t.tmux("send-keys", "-t", target, "Enter")
	return err
}

// leaveMode takes the pane out of copy or view mode, if it is in one.
func (t *Tmux) leaveMode(target string) error {
	mode, err := t.tmux("display-message", "-p", "-t", target, "#{pane_in_mode}")
	if err != nil {
		return err
	}
	if strings.TrimSpace(mode) == "1" {
		_, err = t.tmux("send-keys", "-X", "-t", target, "cancel")
	}
	return err
}

// promptMarks are the marks an input line starts with: the agent CLIs draw
// their input box as a rule, then the prompt mark and what is typed.
var promptMarks = []string{"❯", ">", "›"}

// InputLine is the text on the input line of a screen, the visible pane
// captured with its escape sequences: the lowest line that starts, inside
// any box border, with a prompt mark and sits right under a rule. Faint
// text, such as a placeholder or a suggestion, is not typed text and is
// dropped. It reports false when no line does.
func InputLine(screen string) (string, bool) {
	_, text, ok := inputBox(typedLines(screen))
	return text, ok
}

// InputText is all the text in the input box InputLine finds: its first line
// and those below it, to the rule that closes the box. It reports false when
// the screen does not end in an input box and its footer, as when a dialog
// has taken its place. The box is drawn from the first column, where the
// conversation's own text, which may show another, never starts, and a
// dialog below it draws a rule or numbered options.
func InputText(screen string) (string, bool) {
	lines := typedLines(screen)
	at, text, ok := inputBox(lines)
	if !ok || indented(lines[at-1]) || indented(lines[at]) {
		return "", false
	}
	closed := false
	for _, line := range lines[at+1:] {
		rule := strings.HasPrefix(line, "─") || strings.HasPrefix(line, "╰")
		line = strings.TrimSpace(line)
		switch {
		case closed && (strings.HasPrefix(line, "─") || strings.HasPrefix(line, "╭") || dialogOption.MatchString(line)):
			return "", false
		case !closed && !rule:
			text += "\n" + strings.TrimSpace(strings.Trim(line, "│"))
		}
		closed = closed || rule
	}
	if !closed {
		return "", false
	}
	return strings.TrimSpace(text), true
}

func indented(line string) bool { return strings.TrimLeftFunc(line, unicode.IsSpace) != line }

// dialogOption is the selected one of a dialog's numbered options.
var dialogOption = regexp.MustCompile(`^│?\s*[❯>›]\s*\d+\.`)

// typedLines are a captured screen's lines, as typed reads each.
func typedLines(screen string) []string {
	lines := strings.Split(strings.TrimRight(screen, "\n"), "\n")
	for i, line := range lines {
		lines[i] = typed(line)
	}
	return lines
}

// inputBox finds the input line among lines: its index, and its text.
func inputBox(lines []string) (int, string, bool) {
	for i := len(lines) - 1; i > 0; i-- {
		above := strings.TrimSpace(lines[i-1])
		if !strings.HasPrefix(above, "─") && !strings.HasPrefix(above, "╭") {
			continue
		}
		line := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lines[i]), "│"))
		for _, mark := range promptMarks {
			if rest, ok := strings.CutPrefix(line, mark); ok {
				return i, strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(rest), "│")), true
			}
		}
	}
	return 0, "", false
}

// PaneRunID reads the Engine run identity written on the pane's window.
func (t *Tmux) PaneRunID(pane string) (string, error) {
	out, err := t.tmux("display-message", "-p", "-t", pane, "#{@engine-run-id}")
	return strings.TrimSpace(out), err
}

// Screen is the visible screen of the window with id, with its escape
// sequences, as InputLine and InputText read it.
func (t *Tmux) Screen(id string) (string, error) {
	return t.PaneScreen(sessionTarget + id)
}

// Capture returns the last n lines of the screen of the window with id,
// trailing blank lines dropped.
func (t *Tmux) Capture(id string, n int) (string, error) {
	return t.CapturePane(sessionTarget+id, n)
}

// CapturePane captures the named pane target, including a literal pane ID.
func (t *Tmux) CapturePane(target string, n int) (string, error) {
	out, err := t.tmux("capture-pane", "-p", "-t", target, "-S", "-"+strconv.Itoa(n))
	return strings.TrimRight(out, "\n "), err
}

// Kill closes the window with id.
func (t *Tmux) Kill(id string) error {
	_, err := t.tmux("kill-window", "-t", sessionTarget+id)
	return err
}

// typed is a captured line without its escape sequences and without the
// text they render faint (SGR 2, until 0 or 22).
func typed(line string) string {
	var b strings.Builder
	faint := false
	for i := 0; i < len(line); i++ {
		if line[i] != 0x1b {
			if !faint {
				b.WriteByte(line[i])
			}
			continue
		}
		if i+1 < len(line) && strings.IndexByte("()*+#", line[i+1]) >= 0 {
			i += 2 // a character set designation, such as ESC ( B
			continue
		}
		if i+1 >= len(line) || line[i+1] != '[' {
			i++ // a two-byte escape
			continue
		}
		end := i + 2
		for end < len(line) && (line[end] < 0x40 || line[end] > 0x7e) {
			end++
		}
		if end < len(line) && line[end] == 'm' {
			faint = sgrFaint(line[i+2:end], faint)
		}
		i = end
	}
	return b.String()
}

// sgrFaint is whether text is faint after the SGR parameters params, given
// whether it was before. Colour arguments (38;5;n, 38;2;r;g;b) are skipped.
func sgrFaint(params string, faint bool) bool {
	ps := strings.Split(params, ";")
	for i := 0; i < len(ps); i++ {
		switch ps[i] {
		case "", "0", "22":
			faint = false
		case "2":
			faint = true
		case "38", "48", "58":
			if i+1 < len(ps) && ps[i+1] == "5" {
				i += 2
			} else if i+1 < len(ps) && ps[i+1] == "2" {
				i += 4
			}
		}
	}
	return faint
}
