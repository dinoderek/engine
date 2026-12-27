package session

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const dialogScreen = "────\n Bash command\n ❯ 1. Yes\n   2. No\n"

func boxScreen(text string) string {
	return "out\n────\n❯ " + text + "\n────\n  footer\n"
}

// typedInto runs TypeLine in a window that shows screens in turn, the last
// one for good, and returns the keys sent.
func typedInto(text string, before func() error, screens ...string) (string, bool, error) {
	var keys []string
	run := func(_ string, args ...string) (string, error) {
		switch args[0] {
		case "display-message":
			return "0\n", nil
		case "capture-pane":
			got := screens[0]
			screens = screens[min(1, len(screens)-1):]
			return got, nil
		}
		keys = append(keys, strings.Join(args[3:], " "))
		return "", nil
	}
	typed, err := (&Tmux{Run: run, Bin: "tmux", Sleep: func(time.Duration) {}}).TypeLine("%4", text, before)
	return strings.Join(keys, "|"), typed, err
}

func TestTypeLineSendsOnlyWhatTheInputShows(t *testing.T) {
	t.Parallel()
	empty, long := boxScreen(""), strings.Repeat("a long line ", 20)
	for name, tc := range map[string]struct {
		text, keys string
		screens    []string
		err        error
	}{
		"empty input":          {"- go on", "-l -- - go on|Enter", []string{empty, empty, empty, boxScreen("- go on")}, nil},
		"wrapped":              {"go on now", "-l -- go on now|Enter", []string{empty, empty, boxScreen("go on\n  now")}, nil},
		"the end of a long":    {long, "-l -- " + long + "|Enter", []string{empty, empty, boxScreen(long[80:])}, nil},
		"unsent text":          {"go", "", []string{boxScreen("half")}, ErrUnsent},
		"a dialog":             {"go", "", []string{dialogScreen}, ErrNoInput},
		"a dialog as it logs":  {"go", "", []string{empty, dialogScreen}, ErrNoInput},
		"a dialog as it types": {"go", "-l -- go", []string{empty, empty, dialogScreen}, ErrNoInput},
		"a dialog below the line in the conversation": {"go", "-l -- go", []string{empty, empty, "● Type:\n  ────\n  ❯ go\n────\n Trust it?\n ❯ Accept\n   Decline\n"}, ErrNoInput},
		"a passing dialog": {"go", "-l -- go|Enter", []string{empty, empty, dialogScreen, boxScreen("go")}, nil},
	} {
		keys, typed, err := typedInto(tc.text, func() error { return nil }, tc.screens...)
		if keys != tc.keys || typed != (keys != "") || !errors.Is(err, tc.err) {
			t.Errorf("%s: sent %q (%v), %v; want %q, %v", name, keys, typed, err, tc.keys, tc.err)
		}
	}
	if keys, typed, err := typedInto("go", func() error { return nil }, empty, empty, boxScreen("gone")); keys != "-l -- go" || !typed || err == nil {
		t.Errorf("other text in the box: sent %q (%v), %v", keys, typed, err)
	}
	if keys, typed, err := typedInto("go", func() error { return errors.New("not logged") }, empty); keys != "" || typed || err == nil {
		t.Errorf("not logged: sent %q (%v), %v", keys, typed, err)
	}
}

// A session whose last window has just closed may still have its server
// ending: opening one then starts another.
func TestOpenOutlivesAServerThatEnds(t *testing.T) {
	t.Parallel()
	tm, f := newFake(t)
	ended := 0
	tm.Run = func(name string, args ...string) (string, error) {
		if strings.Contains(strings.Join(args, " "), "new-session") && ended == 0 {
			ended++
			return "", fail(1, "server exited unexpectedly")
		}
		return f.run(name, args...)
	}
	if _, err := tm.Open(window(t)); err != nil || ended != 1 {
		t.Errorf("opened after %d endings: %v", ended, err)
	}
}
