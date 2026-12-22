package gatewrite

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// MarkerPath is the file, from the repo root, by which a gate asks for its
// JUnit cases to be observed.
const MarkerPath = "build/engine-capture/observations.json"

const (
	maxMarker     = 16 << 10
	maxSuiteDepth = 64
)

// Why a marked capture has no observations, beside the reasons of
// internal/gate.
const (
	MarkerUnsafe    gate.ObservationProblem = "the marker is not a regular file reached without links"
	MarkerTooLarge  gate.ObservationProblem = "the marker is too large"
	MarkerStale     gate.ObservationProblem = "the marker was not written during this gate run"
	MarkerInvalid   gate.ObservationProblem = "the marker is not valid"
	MarkerForeign   gate.ObservationProblem = "the marker names another capture"
	MarkerChanged   gate.ObservationProblem = "the marker changed while it was used"
	ConfigInvalid   gate.ObservationProblem = ConfigFile + " has problems"
	LanesDiffer     gate.ObservationProblem = "the marker's lanes are not the lanes run with JUnit reports"
	ReportsDiffer   gate.ObservationProblem = "the marker's report counts are not the files found"
	ReportLinked    gate.ObservationProblem = "a report is reached through a link"
	ReportRepeated  gate.ObservationProblem = "a report file belongs to two reports"
	ReportPartial   gate.ObservationProblem = "a report file is not a whole JUnit document"
	SuitesTooDeep   gate.ObservationProblem = "suites are nested too deep"
	LabelTooLong    gate.ObservationProblem = "a suite, class or case label is too long"
	notYetCollected gate.ObservationProblem = "the capture was not built"
)

// marker is MarkerPath's whole content.
type marker struct {
	Version   int          `json:"version"`
	CaptureID string       `json:"capture_id"`
	Command   string       `json:"command"`
	Lanes     []markerLane `json:"lanes"`
}

type markerLane struct {
	Name    string `json:"name"`
	Reports int    `json:"reports"`
}

// Observations is a run's payload and its totals.
type Observations struct {
	Set     gate.ObservationSet
	Payload []byte
}

// observing collects the observations of one marked capture beside its
// record. Its first problem stops it, and never reaches the record.
type observing struct {
	problem error
	marker  marker
	info    os.FileInfo
	text    []byte
	w       *gate.ObservationWriter
	limits  []gate.ObservationLimit
	files   map[fileStamp][]os.FileInfo
}

// fileStamp narrows the files that may be one file under two names.
type fileStamp struct {
	size int64
	mod  time.Time
}

// Observe asks c to collect observations while Build reads the reports. It
// does nothing without a marker.
func (c *Capture) Observe() {
	dir, err := os.OpenRoot(c.root)
	if err != nil {
		return
	}
	defer func() { _ = dir.Close() }()
	// A repo that has no marker may still keep build/ behind any link.
	if _, err := dir.Lstat(MarkerPath); err != nil {
		return
	}
	c.obs = &observing{problem: notYetCollected, files: map[fileStamp][]os.FileInfo{}}
	info, text, err := readMarker(dir)
	if err != nil {
		c.obs.problem = err
		return
	}
	c.obs.info, c.obs.text = info, text
	if mod := info.ModTime(); mod.Before(c.Started()) || mod.After(c.files[summaryPath].ModTime()) {
		c.obs.problem = MarkerStale
		return
	}
	if err := c.obs.marker.parse(text, c.id); err != nil {
		c.obs.problem = err
	}
}

// readMarker reads the marker as one bounded regular file, no part of whose
// path is a link.
func readMarker(dir *os.Root) (os.FileInfo, []byte, error) {
	info, err := dir.Lstat(MarkerPath)
	if err != nil || !info.Mode().IsRegular() || !unlinked(dir, filepath.Dir(MarkerPath)) {
		return nil, nil, MarkerUnsafe
	}
	if info.Size() > maxMarker {
		return nil, nil, MarkerTooLarge
	}
	f, err := dir.Open(MarkerPath)
	if err != nil {
		return nil, nil, MarkerUnsafe
	}
	defer func() { _ = f.Close() }()
	text, err := io.ReadAll(io.LimitReader(f, maxMarker+1))
	if err != nil {
		return nil, nil, MarkerUnsafe
	}
	if after, err := f.Stat(); err != nil || !sameInput(info, after) || int64(len(text)) != info.Size() {
		return nil, nil, MarkerChanged
	}
	return info, text, nil
}

// unlinked reports whether every part of the directory path is a directory
// itself.
func unlinked(dir *os.Root, path string) bool {
	for ; path != "."; path = filepath.Dir(path) {
		if info, err := dir.Lstat(path); err != nil || !info.IsDir() {
			return false
		}
	}
	return true
}

// parse reads the marker of capture id strictly: json/v2 refuses repeated
// names, other letter case, bad UTF-8 and trailing data.
func (m *marker) parse(text []byte, id string) error {
	if json.Unmarshal(text, m) == nil && m.Version != gate.ObservationVersion && m.Version != 0 {
		return gate.ObservationsUnsupported
	}
	*m = marker{}
	if json.Unmarshal(text, m, json.RejectUnknownMembers(true)) != nil || m.Version == 0 ||
		!gate.ValidObservationCommand(m.Command) || !captureID.MatchString(m.CaptureID) || len(m.Lanes) == 0 {
		return MarkerInvalid
	}
	for i, l := range m.Lanes {
		if l.Name == "" || l.Reports < 1 || i > 0 && l.Name <= m.Lanes[i-1].Name {
			return MarkerInvalid
		}
	}
	if m.CaptureID != id {
		return MarkerForeign
	}
	return nil
}

// expect starts the payload of run once the marker's lanes are exactly the
// lanes that ran with a declared JUnit report, and names every other lane.
func (c *Capture) expect(run string, ran []gate.SummaryLane, cfg Config, problems []Problem) {
	if c == nil || c.obs == nil || !errors.Is(c.obs.problem, notYetCollected) {
		return
	}
	o := c.obs
	// A report left out for a problem would pass for one not declared.
	if slices.ContainsFunc(problems, func(p Problem) bool { return !p.Ignored }) {
		o.problem = ConfigInvalid
		return
	}
	formats := map[string]string{}
	for _, r := range cfg.Reports {
		if r.Kind == KindTests {
			formats[r.Lane] = r.Format
		}
	}
	var names []string
	for _, l := range ran {
		switch formats[l.Lane] {
		case FormatJUnitXML:
			names = append(names, l.Lane)
		case "":
			o.limits = append(o.limits, gate.ObservationLimit{Lane: l.Lane, Limit: gate.LimitSummaryOnly})
		default:
			o.limits = append(o.limits, gate.ObservationLimit{Lane: l.Lane, Limit: gate.LimitUnsupported})
		}
	}
	slices.Sort(names)
	lanes := make([]gate.ObservationLane, len(o.marker.Lanes))
	marked := make([]string, len(o.marker.Lanes))
	for i, l := range o.marker.Lanes {
		marked[i], lanes[i] = l.Name, gate.ObservationLane{Name: l.Name, Reports: l.Reports}
	}
	if !slices.Equal(names, marked) {
		o.problem = LanesDiffer
		return
	}
	o.w, o.problem = gate.NewObservationWriter(run, o.marker.Command, lanes), nil
}

// report starts observing lane's report, the files at paths, or returns nil
// when there is nothing to observe.
func (c *Capture) report(dir *os.Root, lane string, paths []string) *reportObserver {
	if c == nil || c.obs == nil || c.obs.problem != nil {
		return nil
	}
	o := c.obs
	at := slices.IndexFunc(o.marker.Lanes, func(l markerLane) bool { return l.Name == lane })
	if at < 0 || o.marker.Lanes[at].Reports != len(paths) {
		o.problem = ReportsDiffer
		return nil
	}
	r := &reportObserver{o: o, lane: lane, ends: make([]int64, len(paths)), whole: make([]bool, len(paths))}
	if !unlinked(dir, filepath.Dir(paths[0])) { // a * is in the file name alone
		o.problem = ReportLinked
		return nil
	}
	var end int64
	for i, p := range paths {
		info, err := dir.Lstat(p)
		if err != nil || !info.Mode().IsRegular() {
			o.problem = ReportLinked
			return nil
		}
		if o.owned(info) {
			o.problem = ReportRepeated
			return nil
		}
		end += c.files[p].Size()
		r.ends[i] = end
		end++ // the newline readReport puts between files
	}
	return r
}

// owned reports whether an earlier report holds the file, and keeps it.
func (o *observing) owned(info os.FileInfo) bool {
	at := fileStamp{info.Size(), info.ModTime()}
	for _, seen := range o.files[at] {
		if os.SameFile(seen, info) {
			return true
		}
	}
	o.files[at] = append(o.files[at], info)
	return false
}

// Observations ends the collection, after Verify has cleared the reports:
// nil without a marker, or the reason there is none. The marker must still
// be the one Observe read.
func (c *Capture) Observations() (*Observations, error) {
	if c.obs == nil {
		return nil, nil
	}
	if c.obs.problem != nil {
		return nil, c.obs.problem
	}
	dir, err := os.OpenRoot(c.root)
	if err != nil {
		return nil, MarkerChanged
	}
	defer func() { _ = dir.Close() }()
	info, text, err := readMarker(dir)
	if err != nil || !sameInput(info, c.obs.info) || !bytes.Equal(text, c.obs.text) {
		return nil, MarkerChanged
	}
	payload, set, err := c.obs.w.Close(c.obs.limits)
	if err != nil {
		return nil, err
	}
	return &Observations{Set: set, Payload: payload}, nil
}

// reportObserver sees one report's elements in the reader's own pass, before
// it folds or trims them. Its methods do nothing on nil or after a problem.
type reportObserver struct {
	o        *observing
	lane     string
	ends     []int64 // where each file ends in the joined input
	whole    []bool  // the files that hold a whole document
	depth    int
	failures int
}

func (r *reportObserver) active() bool { return r != nil && r.o.problem == nil }

// file is the index of the file that holds the byte before offset.
func (r *reportObserver) file(offset int64) int {
	at, _ := slices.BinarySearch(r.ends, offset)
	return at
}

// open sees a testsuites or testsuite start tag between two offsets. A
// document's outermost tag must lie within one file.
func (r *reportObserver) open(from, to int64) {
	if !r.active() {
		return
	}
	if r.depth++; r.depth > maxSuiteDepth {
		r.o.problem = SuitesTooDeep
		return
	}
	if r.depth == 1 && r.file(from+1) != r.file(to) {
		r.o.problem = ReportPartial
		return
	}
	if r.depth == 1 {
		if at := r.file(to); at < len(r.whole) {
			r.whole[at] = false // until this document ends in it
		}
	}
}

// close sees the matching end tag, before offset.
func (r *reportObserver) close(offset int64) {
	if !r.active() {
		return
	}
	if r.depth--; r.depth > 0 {
		return
	}
	if at := r.file(offset); at < len(r.whole) {
		r.whole[at] = true
	}
}

func (r *reportObserver) suite(s *suite) {
	if r.active() && r.label(s.reported) {
		s.key = gate.SuiteKey(s.reported)
	}
}

// label reports whether a label is short enough to digest.
func (r *reportObserver) label(v string) bool {
	if len(v) > gate.MaxObservationLabel {
		r.o.problem = LabelTooLong
		return false
	}
	return true
}

func (r *reportObserver) testcase(s *suite, c junitCase, o gate.CaseObservation) {
	if !r.active() || !r.label(c.Class) || !r.label(c.Name) {
		return
	}
	o.Lane, o.Group, o.Case = r.lane, s.key, gate.CaseKey(s.reported, c.Class, c.Name)
	r.o.problem = r.o.w.Add(o)
}

// suiteFailure counts a failure a suite reports outside its cases.
func (r *reportObserver) suiteFailure() {
	if r.active() {
		r.failures++
	}
}

// done ends the report once its reader has accepted it.
func (r *reportObserver) done() {
	if !r.active() {
		return
	}
	if slices.Contains(r.whole, false) {
		r.o.problem = ReportPartial
		return
	}
	if r.failures > 0 {
		r.o.limits = append(r.o.limits, gate.ObservationLimit{Lane: r.lane, Limit: gate.LimitSuiteFailure, Count: r.failures})
	}
}
