package controlcmd

import (
	"fmt"
	"slices"
	"strings"
)

const (
	// diffContext is how many equal lines a difference shows around a change,
	// and diffLines the most lines it shows.
	diffContext = 2
	diffLines   = 400
	// diffWidth is how much of a line it shows, and diffBytes the most text
	// it compares.
	diffWidth = 300
	diffBytes = 1 << 20
	// diffCells bounds the table that finds the lines two texts share. Larger
	// changes are shown as one block that went and one that came.
	diffCells = 4 << 20
)

// diffLine is a line of a difference: equal (' '), gone ('-') or new ('+'). At
// is its number in the new text, or that of the new line after a gone one.
type diffLine struct {
	mark byte
	text string
	at   int
}

// difference is what is changed since was, by line, with a little around each
// change.
func difference(was, is string) string {
	if len(was)+len(is) > diffBytes {
		return fmt.Sprintf("Too much to compare: %d bytes then, %d now. Read both versions.\n", len(was), len(is))
	}
	lines := diffOf(splitLines(was), splitLines(is))
	shown := make([]bool, len(lines))
	changed := false
	for i, l := range lines {
		if l.mark == ' ' {
			continue
		}
		changed = true
		for j := max(0, i-diffContext); j < min(len(lines), i+diffContext+1); j++ {
			shown[j] = true
		}
	}
	if !changed {
		return "No line of its text.\n"
	}
	var b strings.Builder
	n := 0
	for i, l := range lines {
		if !shown[i] {
			continue
		}
		if n++; n > diffLines {
			b.WriteString("… and more: read both versions.\n")
			break
		}
		if i == 0 || !shown[i-1] {
			fmt.Fprintf(&b, "@@ line %d\n", l.at)
		}
		b.WriteString(strings.TrimSuffix(markdownText(string(l.mark)+" "+cutLine(l.text)), "\n") + "\n")
	}
	return b.String()
}

// cutLine is the start of a long line.
func cutLine(line string) string {
	if runes := []rune(line); len(runes) > diffWidth {
		return string(runes[:diffWidth]) + "…"
	}
	return line
}

// diffOf turns a into b with the fewest lines gone and new, unless what lies
// between their common start and end is too large to compare.
func diffOf(a, b []string) []diffLine {
	var head, tail []diffLine
	for len(a) > 0 && len(b) > 0 && a[0] == b[0] {
		head = append(head, diffLine{' ', b[0], len(head) + 1})
		a, b = a[1:], b[1:]
	}
	for len(a) > 0 && len(b) > 0 && a[len(a)-1] == b[len(b)-1] {
		tail = append(tail, diffLine{' ', b[len(b)-1], len(head) + len(b)})
		a, b = a[:len(a)-1], b[:len(b)-1]
	}
	slices.Reverse(tail)
	return slices.Concat(head, middle(a, b, len(head)+1), tail)
}

// middle is diffOf for a and b, which starts at line at of the new text.
func middle(a, b []string, at int) []diffLine {
	var out []diffLine
	i, j := 0, 0
	gone := func() { out = append(out, diffLine{'-', a[i], at + j}); i++ }
	came := func() { out = append(out, diffLine{'+', b[j], at + j}); j++ }
	if (len(a)+1)*(len(b)+1) <= diffCells {
		// common[i][j] is how many lines a[i:] and b[j:] share, in order.
		common := make([][]int32, len(a)+1)
		for i := range common {
			common[i] = make([]int32, len(b)+1)
		}
		for i := len(a) - 1; i >= 0; i-- {
			for j := len(b) - 1; j >= 0; j-- {
				if common[i][j] = max(common[i+1][j], common[i][j+1]); a[i] == b[j] {
					common[i][j] = common[i+1][j+1] + 1
				}
			}
		}
		for i < len(a) && j < len(b) {
			switch {
			case a[i] == b[j]:
				out = append(out, diffLine{' ', b[j], at + j})
				i, j = i+1, j+1
			case common[i+1][j] >= common[i][j+1]:
				gone()
			default:
				came()
			}
		}
	}
	for i < len(a) {
		gone()
	}
	for j < len(b) {
		came()
	}
	return out
}
