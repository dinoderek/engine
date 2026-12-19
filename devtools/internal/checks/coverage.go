package checks

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// fileCoverage counts statements in one source file.
type fileCoverage struct {
	File           string
	Covered, Total int
}

func (c fileCoverage) percent() float64 {
	if c.Total == 0 {
		return 100
	}
	return 100 * float64(c.Covered) / float64(c.Total)
}

// block is one cover-profile block: the lines it spans in a file, named by
// import path, its statement count and whether any test ran it.
type block struct {
	File       string
	Start, End int
	Stmts      int
	Covered    bool
}

// parseBlocks reads a cover profile. Under -coverpkg each test binary repeats
// every block; the repeats merge into one, covered when any binary ran it.
// Blocks come back in profile order.
func parseBlocks(text string) ([]block, error) {
	index := map[string]int{}
	var blocks []block
	for i, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if i == 0 && strings.HasPrefix(line, "mode:") {
			continue
		}
		b, err := parseBlock(line)
		if err != nil {
			return nil, fmt.Errorf("cover profile line %d: %q", i+1, line)
		}
		pos := strings.Fields(line)[0]
		if at, seen := index[pos]; seen {
			blocks[at].Covered = blocks[at].Covered || b.Covered
			continue
		}
		index[pos] = len(blocks)
		blocks = append(blocks, b)
	}
	return blocks, nil
}

// parseBlock reads "file:line.col,line.col statements count".
func parseBlock(line string) (block, error) {
	f := strings.Fields(line)
	if len(f) != 3 {
		return block{}, fmt.Errorf("want 3 fields")
	}
	colon := strings.LastIndex(f[0], ":")
	from, to, ok := strings.Cut(f[0][colon+1:], ",")
	start, err1 := strconv.Atoi(strings.Split(from, ".")[0])
	end, err2 := strconv.Atoi(strings.Split(to, ".")[0])
	stmts, err3 := strconv.Atoi(f[1])
	count, err4 := strconv.Atoi(f[2])
	if colon < 0 || !ok {
		return block{}, fmt.Errorf("no position")
	}
	for _, err := range []error{err1, err2, err3, err4} {
		if err != nil {
			return block{}, err
		}
	}
	return block{File: f[0][:colon], Start: start, End: end, Stmts: stmts, Covered: count > 0}, nil
}

// fileTotals returns per-file counts, lowest coverage first, plus the total.
func fileTotals(blocks []block) ([]fileCoverage, fileCoverage) {
	perFile := map[string]*fileCoverage{}
	var total fileCoverage
	for _, b := range blocks {
		fc := perFile[b.File]
		if fc == nil {
			fc = &fileCoverage{File: b.File}
			perFile[b.File] = fc
		}
		fc.Total += b.Stmts
		total.Total += b.Stmts
		if b.Covered {
			fc.Covered += b.Stmts
			total.Covered += b.Stmts
		}
	}
	files := make([]fileCoverage, 0, len(perFile))
	for _, fc := range perFile {
		files = append(files, *fc)
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].percent() != files[j].percent() {
			return files[i].percent() < files[j].percent()
		}
		return files[i].File < files[j].File
	})
	return files, total
}
