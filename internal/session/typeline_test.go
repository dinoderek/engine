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
func typedInto(text string, before func() error, screens ...string) (string, error) {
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
	err := (&Tmux{Run: run, Bin: "tmux", Sleep: func(time.Duration) {}}).TypeLine("@4", text, before)
	return strings.Join(keys, "|"), err
}

func TestTypeLineSendsOnlyWhatTheInputShows(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a long line ", 20)
	for name, tc := range map[string]struct {
		text, keys string
		screens    []string
		err        error
	}{
		"empty input":          {"- go on", "-l -- - go on|Enter", []string{boxScreen(""), boxScreen(""), boxScreen("- go on")}, nil},
		"wrapped":              {"go on now", "-l -- go on now|Enter", []string{boxScreen(""), boxScreen("go on\n  now")}, nil},
		"the end of a long":    {long, "-l -- " + long + "|Enter", []string{boxScreen(""), boxScreen(long[80:])}, nil},
		"unsent text":          {"go", "", []string{boxScreen("half")}, ErrUnsent},
		"a dialog":             {"go", "", []string{dialogScreen}, ErrNoInput},
		"a dialog as it types": {"go", "-l -- go", []string{boxScreen(""), dialogScreen}, ErrNoInput},
		"a passing dialog":     {"go", "-l -- go|Enter", []string{boxScreen(""), dialogScreen, boxScreen("go")}, nil},
	} {
		keys, err := typedInto(tc.text, func() error { return nil }, tc.screens...)
		if keys != tc.keys || !errors.Is(err, tc.err) {
			t.Errorf("%s: sent %q, %v; want %q, %v", name, keys, err, tc.keys, tc.err)
		}
	}
	if keys, err := typedInto("go", func() error { return nil }, boxScreen(""), boxScreen("gone")); keys != "-l -- go" || err == nil {
		t.Errorf("other text in the box: sent %q, %v", keys, err)
	}
	if keys, err := typedInto("go", func() error { return errors.New("not logged") }, boxScreen("")); keys != "" || err == nil {
		t.Errorf("not logged: sent %q, %v", keys, err)
	}
}
