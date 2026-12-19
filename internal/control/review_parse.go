package control

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// The verdicts a review report's first line gives.
const (
	VerdictApproved         = "APPROVED"
	VerdictChangesRequested = "CHANGES_REQUESTED"
)

// The classifications a finding takes.
const (
	FindingMustFix  = "must-fix"
	FindingOptional = "optional"
)

// FindingsBlock is the info string of the fenced block a review report ends
// with: a JSON array of findings (BlockFinding).
const FindingsBlock = "engine-findings"

// BlockFinding is one finding as a report's findings block gives it. Every
// finding has a classification, an explanation and a fix, and names a file,
// a location, or both; Line, when given, is a line of File.
type BlockFinding struct {
	Classification string `json:"classification"`
	File           string `json:"file,omitempty"`
	Line           int    `json:"line,omitempty"`
	Location       string `json:"location,omitempty"`
	Explanation    string `json:"explanation"`
	Fix            string `json:"fix"`
}

// ReportVerdict is the verdict of a review report: its first non-blank line,
// exactly "Verdict: APPROVED" or "Verdict: CHANGES_REQUESTED".
func ReportVerdict(report string) (string, error) {
	for line := range strings.SplitSeq(report, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		v, ok := strings.CutPrefix(line, "Verdict: ")
		if ok && (v == VerdictApproved || v == VerdictChangesRequested) {
			return v, nil
		}
		return "", fmt.Errorf("the report's first line is %q, not \"Verdict: APPROVED\" or \"Verdict: CHANGES_REQUESTED\"", clip(line, 80))
	}
	return "", fmt.Errorf("the report is empty")
}

// ReportFindings parses the report's one fenced engine-findings block. An
// error says what is wrong with the block, in words a reviewer can act on.
func ReportFindings(report string) ([]BlockFinding, error) {
	blocks, err := findingsBlocks(report)
	if err != nil {
		return nil, err
	}
	switch len(blocks) {
	case 0:
		return nil, fmt.Errorf("the report has no fenced %s block", FindingsBlock)
	case 1:
	default:
		return nil, fmt.Errorf("the report has %d fenced %s blocks; give exactly one", len(blocks), FindingsBlock)
	}
	dec := json.NewDecoder(strings.NewReader(blocks[0]))
	dec.DisallowUnknownFields()
	var findings []BlockFinding
	if err = dec.Decode(&findings); err != nil {
		return nil, fmt.Errorf("the %s block is not a JSON array of findings: %w", FindingsBlock, err)
	}
	if dec.More() {
		return nil, fmt.Errorf("the %s block holds more than one JSON value", FindingsBlock)
	}
	if findings == nil {
		return nil, fmt.Errorf("the %s block is null; give [] for no findings", FindingsBlock)
	}
	for i, f := range findings {
		if err = f.check(); err != nil {
			return nil, fmt.Errorf("finding %d of the %s block: %w", i+1, FindingsBlock, err)
		}
	}
	return findings, nil
}

// check is what is wrong with one finding, or nil.
func (f BlockFinding) check() error {
	switch {
	case !slices.Contains([]string{FindingMustFix, FindingOptional}, f.Classification):
		return fmt.Errorf("classification is %q, not %q or %q", f.Classification, FindingMustFix, FindingOptional)
	case strings.TrimSpace(f.File) == "" && strings.TrimSpace(f.Location) == "":
		return fmt.Errorf("give a file, a location, or both")
	case f.Line < 0 || f.Line > 0 && strings.TrimSpace(f.File) == "":
		return fmt.Errorf("a line is a positive number within a file")
	case strings.TrimSpace(f.Explanation) == "":
		return fmt.Errorf("explanation is required")
	case strings.TrimSpace(f.Fix) == "":
		return fmt.Errorf("fix is required")
	}
	return nil
}

// findingsBlocks are the bodies of the report's fenced blocks whose info
// string is FindingsBlock. A fence is three or more backticks or tildes; it
// closes at a line of at least as many of the same character and nothing
// else. An unclosed findings block is an error.
func findingsBlocks(report string) ([]string, error) {
	var blocks []string
	fence, ours := "", false
	var body bytes.Buffer
	for line := range strings.SplitSeq(report, "\n") {
		trimmed := strings.TrimSpace(line)
		if fence == "" {
			if f, info := openingFence(trimmed); f != "" {
				fence, ours = f, info == FindingsBlock
				body.Reset()
			}
			continue
		}
		if closes(trimmed, fence) {
			if ours {
				blocks = append(blocks, body.String())
			}
			fence = ""
			continue
		}
		body.WriteString(line)
		body.WriteByte('\n')
	}
	if fence != "" && ours {
		return nil, fmt.Errorf("the %s block is never closed", FindingsBlock)
	}
	return blocks, nil
}

// openingFence is the fence a line opens, and its info string, or "".
func openingFence(line string) (string, string) {
	for _, c := range []string{"`", "~"} {
		n := len(line) - len(strings.TrimLeft(line, c))
		if n >= 3 {
			info := strings.TrimSpace(line[n:])
			if c == "`" && strings.Contains(info, "`") {
				return "", ""
			}
			return line[:n], info
		}
	}
	return "", ""
}

// closes reports whether line closes a block opened by fence.
func closes(line, fence string) bool {
	c := fence[:1]
	return len(line) >= len(fence) && strings.Trim(line, c) == ""
}

// clip is s cut to at most n bytes, with an ellipsis when cut.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
