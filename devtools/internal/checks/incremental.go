package checks

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// changeCoverage counts the statements in profile blocks that overlap a
// changed line, and the changed lines inside blocks no test ran.
type changeCoverage struct {
	Total, Uncovered int
	Lines            map[string][]int // repository path → uncovered changed lines, ascending
}

func (c changeCoverage) percent() float64 {
	return fileCoverage{Covered: c.Total - c.Uncovered, Total: c.Total}.percent()
}

// passes reports whether the change's coverage meets minimum percent, or
// leaves at most allow statements uncovered. No changed statements pass.
func (c changeCoverage) passes(minimum float64, allow int) bool {
	return c.Uncovered <= allow || c.percent() >= minimum
}

// coverChanges maps changed lines onto the profile's blocks. A block counts
// when any line it spans was added or edited; module prefixes the profile's
// file names. Files in skip are left out.
func coverChanges(blocks []block, changed changes, module string, skip map[string]bool) changeCoverage {
	c := changeCoverage{Lines: map[string][]int{}}
	uncovered := map[string]map[int]bool{}
	for _, b := range blocks {
		file, ok := strings.CutPrefix(b.File, module+"/")
		if !ok || skip[file] || changed[file] == nil {
			continue
		}
		var hit []int
		for l := b.Start; l <= b.End; l++ {
			if changed[file][l] {
				hit = append(hit, l)
			}
		}
		if len(hit) == 0 {
			continue
		}
		c.Total += b.Stmts
		if b.Covered {
			continue
		}
		c.Uncovered += b.Stmts
		if uncovered[file] == nil {
			uncovered[file] = map[int]bool{}
		}
		for _, l := range hit {
			uncovered[file][l] = true
		}
	}
	for file, set := range uncovered {
		for l := range set {
			c.Lines[file] = append(c.Lines[file], l)
		}
		sort.Ints(c.Lines[file])
	}
	return c
}

// lineRanges renders ascending line numbers as runs: 3-5,9.
func lineRanges(lines []int) string {
	var parts []string
	for i := 0; i < len(lines); {
		j := i
		for j+1 < len(lines) && lines[j+1] == lines[j]+1 {
			j++
		}
		part := strconv.Itoa(lines[i])
		if j > i {
			part += "-" + strconv.Itoa(lines[j])
		}
		parts = append(parts, part)
		i = j + 1
	}
	return strings.Join(parts, ",")
}

// judgeChanges judges the change's incremental coverage against -base. It
// lists every uncovered changed line, and returns the lane's problems and its
// summary.
func (e Env) judgeChanges(lane string, f unitFlags, blocks []block) ([]string, string, error) {
	base, unknown, err := e.changeBase(f.base)
	if err != nil {
		return nil, "", err
	}
	if unknown != "" {
		fmt.Fprintf(e.Out, "%s: cannot judge incremental coverage: %s; judging whole-module coverage only\n", lane, unknown)
		return nil, "incremental coverage not judged", nil
	}
	changed, err := e.changedLines(base)
	if err != nil {
		return nil, "", err
	}
	module, err := e.modulePath()
	if err != nil {
		return nil, "", err
	}
	c := coverChanges(blocks, changed, module, f.skip)
	files := make([]string, 0, len(c.Lines))
	for file := range c.Lines {
		files = append(files, file)
	}
	sort.Strings(files)
	for _, file := range files {
		fmt.Fprintf(e.Out, "%s: changed lines no test ran: %s:%s\n", lane, file, lineRanges(c.Lines[file]))
	}
	short := base
	if len(short) > 12 {
		short = short[:12]
	}
	summary := fmt.Sprintf("%.1f%% of %d changed statements since %s covered (minimum %.0f%%, or at most %d not covered)",
		c.percent(), c.Total, short, f.changedMin, f.changedAllow)
	if !c.passes(f.changedMin, f.changedAllow) {
		return []string{summary + "; add tests for the lines above"}, "", nil
	}
	return nil, summary, nil
}

// modulePath reads the module path from go.mod.
func (e Env) modulePath() (string, error) {
	data, err := os.ReadFile(filepath.Join(e.Root, "go.mod"))
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(string(data), "\n") {
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), "module "); ok {
			return strings.Trim(strings.TrimSpace(path), `"`), nil
		}
	}
	return "", fmt.Errorf("go.mod names no module")
}
