package checks

import (
	"reflect"
	"testing"
)

func TestParseBlocksMergesRepeats(t *testing.T) {
	blocks, err := parseBlocks("mode: set\n" +
		"m/a.go:3.10,5.2 2 0\n" +
		"m/a.go:7.1,7.20 1 0\n" +
		"m/a.go:3.10,5.2 2 1\n") // the first block again, from a second test binary
	want := []block{
		{File: "m/a.go", Start: 3, End: 5, Stmts: 2, Covered: true},
		{File: "m/a.go", Start: 7, End: 7, Stmts: 1},
	}
	if err != nil || !reflect.DeepEqual(blocks, want) {
		t.Errorf("parseBlocks = %+v, %v\nwant %+v", blocks, err, want)
	}
}

func TestParseBlocksRejectsGarbage(t *testing.T) {
	for _, bad := range []string{
		"mode: set\nm/a.go:1.1,2.1 x 1\n",
		"mode: set\nonly two\n",
		"mode: set\nm/a.go 1 1\n",
		"mode: set\nm/a.go:1.1 1 1\n",
		"mode: set\nm/a.go:x.1,2.1 1 1\n",
		"mode: set\nm/a.go:1.1,y.1 1 1\n",
		"mode: set\nm/a.go:1.1,2.1 1 z\n",
	} {
		if _, err := parseBlocks(bad); err == nil {
			t.Errorf("parseBlocks(%q): want an error", bad)
		}
	}
	blocks, err := parseBlocks("mode: set\n")
	files, total := fileTotals(blocks)
	if err != nil || len(files) != 0 || total.percent() != 100 {
		t.Errorf("empty profile: %v %v %v", files, total, err)
	}
}

// changeProfile has, in m/a.go, a covered block on lines 3-5, an uncovered
// one on 7-9 and an uncovered one on 11; and an uncovered block in m/b.go.
var changeProfile = []block{
	{File: "m/a.go", Start: 3, End: 5, Stmts: 2, Covered: true},
	{File: "m/a.go", Start: 7, End: 9, Stmts: 3},
	{File: "m/a.go", Start: 11, End: 11, Stmts: 1},
	{File: "m/b.go", Start: 1, End: 4, Stmts: 4},
	{File: "other/c.go", Start: 1, End: 4, Stmts: 4},
}

func TestCoverChangesCountsOverlappingBlocks(t *testing.T) {
	changed := changes{}
	changed.add("a.go", 4, 1)  // inside the covered block
	changed.add("a.go", 8, 2)  // inside the uncovered 7-9 block, and the line after it
	changed.add("a.go", 10, 1) // between blocks: beside the uncovered line 11, not in it
	changed.add("b.go", 0, 0)  // a deletion: nothing
	got := coverChanges(changeProfile, changed, "m", nil)
	want := changeCoverage{Total: 5, Uncovered: 3, Lines: map[string][]int{"a.go": {8, 9}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("coverChanges = %+v\nwant %+v", got, want)
	}

	changed.add("b.go", 2, 1)
	got = coverChanges(changeProfile, changed, "m", map[string]bool{"a.go": true})
	want = changeCoverage{Total: 4, Uncovered: 4, Lines: map[string][]int{"b.go": {2}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("a.go skipped: coverChanges = %+v\nwant %+v", got, want)
	}

	// A block from outside the module, under a path that matches a change.
	changed = changes{}
	changed.add("c.go", 1, 4)
	if got := coverChanges(changeProfile, changed, "m", nil); got.Total != 0 {
		t.Errorf("outside the module: %+v", got)
	}
}

func TestChangeCoverageJudgement(t *testing.T) {
	for _, tc := range []struct {
		name             string
		total, uncovered int
		want             bool
	}{
		{"80% passes", 20, 4, true},
		{"under 80% fails", 20, 5, false},
		{"three uncovered pass at any percentage", 3, 3, true},
		{"four uncovered and under 80% fail", 4, 4, false},
		{"no changed statements pass", 0, 0, true},
	} {
		c := changeCoverage{Total: tc.total, Uncovered: tc.uncovered}
		if got := c.passes(80, 3); got != tc.want {
			t.Errorf("%s: passes = %v (%.1f%%)", tc.name, got, c.percent())
		}
	}
}

func TestLineRanges(t *testing.T) {
	for _, tc := range []struct {
		lines []int
		want  string
	}{
		{nil, ""},
		{[]int{4}, "4"},
		{[]int{3, 4, 5, 9, 11, 12}, "3-5,9,11-12"},
	} {
		if got := lineRanges(tc.lines); got != tc.want {
			t.Errorf("lineRanges(%v) = %q, want %q", tc.lines, got, tc.want)
		}
	}
}

func TestParseDiff(t *testing.T) {
	diff := "diff --git a/edit.go b/edit.go\n" +
		"index 1..2 100644\n" +
		"--- a/edit.go\n" +
		"+++ b/edit.go\n" +
		"@@ -3 +3 @@ func f() {\n" + // one edited line
		"-\told()\n" +
		"+\tnew()\n" +
		"@@ -9,0 +10,2 @@\n" + // two added lines
		"++++ not a header\n" +
		"+\tadded()\n" +
		"@@ -20,3 +21,0 @@\n" + // a deletion
		"-gone\n" +
		"diff --git a/gone.go b/gone.go\n" +
		"deleted file mode 100644\n" +
		"--- a/gone.go\n" +
		"+++ /dev/null\n" +
		"@@ -1,4 +0,0 @@\n" +
		"-package x\n" +
		"diff --git \"a/sp ace.go\" \"b/sp ace.go\"\n" +
		"--- /dev/null\n" +
		"+++ \"b/sp ace.go\"\n" +
		"@@ -0,0 +1 @@\n" +
		"+package x\n"
	got, err := parseDiff(diff)
	want := changes{
		"edit.go":   {3: true, 10: true, 11: true},
		"sp ace.go": {1: true},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("parseDiff = %v, %v\nwant %v", got, err, want)
	}
	for _, bad := range []string{"@@ -1 @@\n", "@@ -1 +x @@\n", "@@ -1 +1,y @@\n"} {
		if _, err := parseDiff("diff --git a/a.go b/a.go\n+++ b/a.go\n" + bad); err == nil {
			t.Errorf("parseDiff(%q): want an error", bad)
		}
	}
}

func TestModulePath(t *testing.T) {
	for _, tc := range []struct {
		files map[string]string
		want  string
	}{
		{map[string]string{"go.mod": "// c\nmodule \"example.com/m\"\n\ngo 1.27\n"}, "example.com/m"},
		{map[string]string{"go.mod": "go 1.27\n"}, ""},
		{nil, ""},
	} {
		e, _ := tree(t, tc.files, nil)
		if got, err := e.modulePath(); got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("modulePath(%v) = %q, %v; want %q", tc.files, got, err, tc.want)
		}
	}
}
