package controlcmd

import (
	"fmt"
	"strings"
	"testing"
)

func TestDifferenceShowsEachChangeWithALittleAround(t *testing.T) {
	t.Parallel()
	numbered := func(n int, change map[int]string) string {
		var b strings.Builder
		for i := 1; i <= n; i++ {
			if line, ok := change[i]; !ok {
				fmt.Fprintf(&b, "line %d\n", i)
			} else if line != "" {
				b.WriteString(line + "\n")
			}
		}
		return b.String()
	}
	for name, c := range map[string]struct{ was, is, want string }{
		"the same":           {"a\nb\n", "a\nb\n", "No line of its text.\n"},
		"only its last end":  {"a", "a\n", "No line of its text.\n"},
		"from nothing":       {"", "a\nb\n", "@@ line 1\n+ a\n+ b\n"},
		"to nothing":         {"a\n", "", "@@ line 1\n- a\n"},
		"one line of many":   {numbered(9, nil), numbered(9, map[int]string{5: "new"}), "@@ line 3\n  line 3\n  line 4\n- line 5\n+ new\n  line 6\n  line 7\n"},
		"two apart":          {numbered(12, nil), numbered(12, map[int]string{2: "", 11: "new"}), "@@ line 1\n  line 1\n- line 2\n  line 3\n  line 4\n@@ line 8\n  line 9\n  line 10\n- line 11\n+ new\n  line 12\n"},
		"a line put between": {"a\nb\n", "a\nx\nb\n", "@@ line 1\n  a\n+ x\n  b\n"},
		"no terminal codes":  {"a\n", "\x1b[2Jb\n", "@@ line 1\n- a\n+ [2Jb\n"},
	} {
		if got := difference(c.was, c.is); got != c.want {
			t.Errorf("%s:\n%s\nwant\n%s", name, got, c.want)
		}
	}
}

func TestDifferenceIsBounded(t *testing.T) {
	t.Parallel()
	// Too many lines to compare are shown as what went and what came.
	was, is := strings.Repeat("a\nb\n", 1500), strings.Repeat("b\nc\n", 1500)
	got := difference(was, is)
	if n := strings.Count(got, "\n"); n != diffLines+2 || !strings.HasPrefix(got, "@@ line 1\n- a\n- b\n") || !strings.HasSuffix(got, "read both versions.\n") {
		t.Errorf("%d lines: %.80q … %q", n, got, got[len(got)-60:])
	}
	long := strings.Repeat("é", diffWidth+1)
	if got, want := difference("a\n", long+"\n"), "@@ line 1\n- a\n+ "+strings.Repeat("é", diffWidth)+"…\n"; got != want {
		t.Errorf("a long line: %q", got)
	}
	if got := difference(strings.Repeat("\n", diffBytes), "a\n"); got != "Too much to compare: 1048576 bytes then, 2 now. Read both versions.\n" {
		t.Errorf("a large text: %.200q", got)
	}
}
