package gatewrite

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/gate"
)

// The fixture of the observation contract, which the packages that carry
// and read a payload share.
var observationsDir = filepath.Join("..", "gate", "testdata", "observations")

const (
	webReport = "reports/web.xml"
	fooReport = "reports/backend/TEST-example.FooTest.xml"
	barReport = "reports/backend/TEST-example.BarTest.xml"
	summaryAt = ".test-ai-results/summary.md"
)

var runStart = time.Date(2026, 12, 19, 20, 15, 0, 0, time.UTC)

func observationFixture(t testing.TB, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(observationsDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// markedFiles is the fixture as a gate leaves it in a worktree.
func markedFiles(t testing.TB) map[string]string {
	t.Helper()
	files := map[string]string{summaryAt: observationFixture(t, "summary.txt"), MarkerPath: observationFixture(t, "observations.json")}
	for _, name := range []string{ConfigFile, webReport, fooReport, barReport, "reports/tools.jsonl"} {
		files[name] = observationFixture(t, name)
	}
	return files
}

// publish dates every file of the worktree within the run.
func publish(t testing.TB, root string) {
	t.Helper()
	at := runStart.Add(9 * time.Second)
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		return os.Chtimes(p, at, at)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// observed runs a capture of root as engine gate record does, change
// acting between the build and its verification.
func observed(t testing.TB, root string, change func()) (gate.Record, *Observations, error) {
	t.Helper()
	c, err := OpenCapture(root, "sample_1", runStart.Add(10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	c.Observe()
	built, err := c.Build(facts())
	if err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change()
	}
	if err := c.Verify(); err != nil {
		t.Fatal(err)
	}
	got, err := c.Observations()
	return built.Record, got, err
}

func expand(t testing.TB, payload []byte) string {
	t.Helper()
	gz, err := gzip.NewReader(bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(gz)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func encoded(t testing.TB, rec gate.Record) string {
	t.Helper()
	data, err := gate.Encode(rec)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestObservationsOfTheContractFixture(t *testing.T) {
	t.Parallel()
	root := worktree(t, markedFiles(t))
	publish(t, root)
	rec, got, err := observed(t, root, nil)
	if err != nil {
		t.Fatal(err)
	}
	text := expand(t, got.Payload)
	if want := observationFixture(t, "payload.jsonl"); text != want {
		t.Errorf("payload\n%s\nwant\n%s", text, want)
	}
	t.Logf("%d observations, %d bytes expanded, %d compressed", got.Set.Cases, len(text), len(got.Payload))
	want := gate.ObservationSet{Run: facts().Run, Command: "test-impacted", Cases: 9,
		Lanes: []gate.ObservationLane{{Name: "backend", Reports: 2, Cases: 7, Pass: 4, Fail: 2, Skip: 1}, {Name: "web", Reports: 1, Cases: 2, Pass: 2}},
		Limits: []gate.ObservationLimit{{Lane: "lint", Limit: gate.LimitSummaryOnly}, {Lane: "tools", Limit: gate.LimitUnsupported},
			{Lane: "web", Limit: gate.LimitSuiteFailure, Count: 1}}}
	var rows []gate.CaseObservation
	set, err := gate.DecodeObservations(got.Payload, func(o gate.CaseObservation) error { rows = append(rows, o); return nil })
	if err != nil || !reflect.DeepEqual(set, want) || !reflect.DeepEqual(got.Set, want) {
		t.Errorf("err %v, decoded\n%+v\nbuilt\n%+v\nwant\n%+v", err, set, got.Set, want)
	}
	// Files are read in name order, and one key is numbered across them.
	works := gate.CaseKey("example.FooTest", "example.FooTest", "works()")
	var ordinals []int
	for _, o := range rows {
		if o.Case == works {
			ordinals = append(ordinals, o.Ordinal)
		}
	}
	if !reflect.DeepEqual(ordinals, []int{1, 2, 3}) || rows[0].Seconds != 0.3 {
		t.Errorf("ordinals %v, first row %+v", ordinals, rows[0])
	}
	if strings.Contains(text, "SENTINEL") || strings.Contains(text, "example") || strings.Contains(text, "padded") {
		t.Error("the payload holds reported text")
	}
	if _, again, err := observed(t, root, nil); err != nil || !bytes.Equal(again.Payload, got.Payload) {
		t.Errorf("a second collection differs: %v", err)
	}
	// The record folds the repeats and may be cut; the observations are not.
	if small, cut := Shrink(rec, 1); cut == 0 || len(small.Tests) != 0 || len(rec.Tests) >= set.Cases {
		t.Errorf("the record kept %d of %d tests", len(small.Tests), len(rec.Tests))
	}
	if set, err := gate.DecodeObservations(got.Payload, nil); err != nil || set.Cases != 9 {
		t.Errorf("after the cut: %d cases, %v", set.Cases, err)
	}
}

// Every marker leaves the record as it is without one, byte for byte, and
// a problem gives its own fixed reason.
func TestObservationsNeverChangeTheRecord(t *testing.T) {
	t.Parallel()
	plain := markedFiles(t)
	delete(plain, MarkerPath)
	root := worktree(t, plain)
	publish(t, root)
	rec, got, err := observed(t, root, nil)
	if got != nil || err != nil {
		t.Fatalf("without a marker: %+v, %v", got, err)
	}
	want := encoded(t, rec)

	for name, tt := range map[string]struct {
		marker string
		want   error
	}{
		"empty":            {"", MarkerInvalid},
		"not JSON":         {"{", MarkerInvalid},
		"trailing data":    {marked(`"sample_1"`, `"test"`, twoLanes) + "{}", MarkerInvalid},
		"not an object":    {"null", MarkerInvalid},
		"unknown key":      {`{"extra":1,` + marked(`"sample_1"`, `"test"`, twoLanes)[1:], MarkerInvalid},
		"repeated key":     {`{"version":1,` + marked(`"sample_1"`, `"test"`, twoLanes)[1:], MarkerInvalid},
		"other case":       {strings.Replace(marked(`"sample_1"`, `"test"`, twoLanes), "version", "Version", 1), MarkerInvalid},
		"bad UTF-8":        {marked(`"sample_1"`, `"test"`, `[{"name":"backend`+"\xff"+`","reports":2}]`), MarkerInvalid},
		"no version":       {strings.Replace(marked(`"sample_1"`, `"test"`, twoLanes), `"version":1,`, "", 1), MarkerInvalid},
		"later version":    {strings.Replace(marked(`"sample_1"`, `"test"`, twoLanes), `"version":1`, `"version":2,"new":{}`, 1), gate.ObservationsUnsupported},
		"another capture":  {marked(`"sample_2"`, `"test"`, twoLanes), MarkerForeign},
		"bad capture":      {marked(`"../x"`, `"test"`, twoLanes), MarkerInvalid},
		"command line":     {marked(`"sample_1"`, `"test SENTINEL"`, twoLanes), MarkerInvalid},
		"no command":       {marked(`"sample_1"`, `""`, twoLanes), MarkerInvalid},
		"long command":     {marked(`"sample_1"`, `"`+strings.Repeat("x", 65)+`"`, twoLanes), MarkerInvalid},
		"no lanes":         {marked(`"sample_1"`, `"test"`, `[]`), MarkerInvalid},
		"null lanes":       {marked(`"sample_1"`, `"test"`, `null`), MarkerInvalid},
		"no reports":       {marked(`"sample_1"`, `"test"`, `[{"name":"backend","reports":0},{"name":"web","reports":1}]`), MarkerInvalid},
		"half a report":    {marked(`"sample_1"`, `"test"`, `[{"name":"backend","reports":1.5},{"name":"web","reports":1}]`), MarkerInvalid},
		"repeated lane":    {marked(`"sample_1"`, `"test"`, `[{"name":"web","reports":1},{"name":"web","reports":1}]`), MarkerInvalid},
		"unsorted":         {marked(`"sample_1"`, `"test"`, `[{"name":"web","reports":1},{"name":"backend","reports":2}]`), MarkerInvalid},
		"missing lane":     {marked(`"sample_1"`, `"test"`, `[{"name":"backend","reports":2}]`), LanesDiffer},
		"unsupported lane": {marked(`"sample_1"`, `"test"`, `[{"name":"backend","reports":2},{"name":"tools","reports":1},{"name":"web","reports":1}]`), LanesDiffer},
		"lane not run":     {marked(`"sample_1"`, `"test"`, `[{"name":"SENTINEL","reports":2},{"name":"backend","reports":2},{"name":"web","reports":1}]`), LanesDiffer},
		"too few reports":  {marked(`"sample_1"`, `"test"`, `[{"name":"backend","reports":1},{"name":"web","reports":1}]`), ReportsDiffer},
		"too many reports": {marked(`"sample_1"`, `"test"`, `[{"name":"backend","reports":3},{"name":"web","reports":1}]`), ReportsDiffer},
		"at the limit":     {pad(marked(`"sample_1"`, `"test"`, twoLanes), 16<<10), nil},
		"over the limit":   {pad(marked(`"sample_1"`, `"test"`, twoLanes), 16<<10+1), MarkerTooLarge},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			files := maps.Clone(plain)
			files[MarkerPath] = tt.marker
			root := worktree(t, files)
			publish(t, root)
			rec, got, err := observed(t, root, nil)
			if !errors.Is(err, tt.want) || (err == nil) != (got != nil) {
				t.Errorf("got %v, err %v, want %v", got != nil, err, tt.want)
			}
			if encoded(t, rec) != want {
				t.Error("the record changed")
			}
		})
	}
}

const twoLanes = `[{"name":"backend","reports":2},{"name":"web","reports":1}]`

func marked(id, command, lanes string) string {
	return `{"version":1,"capture_id":` + id + `,"command":` + command + `,"lanes":` + lanes + `}`
}

func pad(text string, size int) string { return text + strings.Repeat(" ", size-len(text)) }

// change edits a worktree file under a test.
func change(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// The files behind a marker are the run's own, whole, and each used once.
func TestObservationsNeedSoundFiles(t *testing.T) {
	t.Parallel()
	for name, tt := range map[string]struct {
		files func(files map[string]string)
		setup func(t *testing.T, at func(string) string)
		late  func(t *testing.T, at func(string) string)
		want  error
	}{
		"older marker": {setup: func(t *testing.T, at func(string) string) {
			change(t, os.Chtimes(at(MarkerPath), runStart, runStart.Add(-time.Second)))
		}, want: MarkerStale},
		"marker after the summary": {setup: func(t *testing.T, at func(string) string) {
			change(t, os.Chtimes(at(MarkerPath), runStart, runStart.Add(9*time.Second+time.Millisecond)))
		}, want: MarkerStale},
		"marker is a link": {setup: func(t *testing.T, at func(string) string) {
			change(t, os.Rename(at(MarkerPath), at("marker.json")))
			change(t, os.Symlink("../../marker.json", at(MarkerPath)))
		}, want: MarkerUnsafe},
		"marker behind a link": {setup: func(t *testing.T, at func(string) string) {
			change(t, os.Rename(at("build"), at("real")))
			change(t, os.Symlink("real", at("build")))
		}, want: MarkerUnsafe},
		"marker is a directory": {setup: func(t *testing.T, at func(string) string) {
			change(t, os.Remove(at(MarkerPath)))
			change(t, os.Mkdir(at(MarkerPath), 0o755))
		}, want: MarkerUnsafe},
		"marker replaced": {late: func(t *testing.T, at func(string) string) {
			change(t, os.WriteFile(at("new.json"), []byte(observationFixture(t, "observations.json")), 0o644))
			change(t, os.Rename(at("new.json"), at(MarkerPath)))
		}, want: MarkerChanged},
		"marker removed": {late: func(t *testing.T, at func(string) string) { change(t, os.Remove(at(MarkerPath))) }, want: MarkerChanged},
		"report is a link": {setup: func(t *testing.T, at func(string) string) {
			change(t, os.Rename(at(webReport), at("real.xml")))
			change(t, os.Symlink("../real.xml", at(webReport)))
		}, want: ReportLinked},
		"reports behind a link": {setup: func(t *testing.T, at func(string) string) {
			change(t, os.Rename(at("reports/backend"), at("real")))
			change(t, os.Symlink("../real", at("reports/backend")))
		}, want: ReportLinked},
		"one file under two names": {setup: func(t *testing.T, at func(string) string) {
			change(t, os.Remove(at(webReport)))
			change(t, os.Link(at(fooReport), at(webReport)))
		}, want: ReportRepeated},
		"one file in two lanes": {files: func(files map[string]string) {
			files[ConfigFile] = strings.Replace(files[ConfigFile], webReport, fooReport, 1)
		}, want: ReportRepeated},
		"a report with problems": {files: func(files map[string]string) {
			files[ConfigFile] += "[[gate.report]]\nlane = \"lint\"\nkind = \"tests\"\nformat = \"tap\"\npath = \"x\"\n"
		}, want: ConfigInvalid},
		"an empty file": {files: func(files map[string]string) { files[barReport] = "" }, want: ReportPartial},
		"a document over two files": {files: func(files map[string]string) {
			files[barReport] = `<testsuite name="s"><testcase name="c"/>`
			files[fooReport] = `<testcase name="d"/></testsuite>`
		}, want: ReportPartial},
		"a tag over two files": {files: func(files map[string]string) {
			files[barReport] = `<testsuite name="s"><testcase name="c"/></testsuite><testsuite`
			files[fooReport] = ` name="t"/>`
		}, want: ReportPartial},
		"two documents in a file": {files: func(files map[string]string) {
			files[barReport] = `<testsuite name="s"><testcase name="c"/></testsuite><testsuites><testsuite name="t"/></testsuites>`
		}},
		"no cases": {files: func(files map[string]string) {
			for _, name := range []string{webReport, fooReport, barReport} {
				files[name] = `<testsuite name="s"><failure/></testsuite>`
			}
		}, want: gate.ObservationsEmpty},
		"nested to the limit": {files: func(files map[string]string) { files[webReport] = nested(maxSuiteDepth) }},
		"nested past it":      {files: func(files map[string]string) { files[webReport] = nested(maxSuiteDepth + 1) }, want: SuitesTooDeep},
		"a label at the limit": {files: func(files map[string]string) {
			files[webReport] = labelled("s", "c", strings.Repeat("x", gate.MaxObservationLabel))
		}},
		"a long suite": {files: func(files map[string]string) {
			files[webReport] = labelled(strings.Repeat("x", gate.MaxObservationLabel+1), "c", "n")
		}, want: LabelTooLong},
		"a long class": {files: func(files map[string]string) {
			files[webReport] = labelled("s", strings.Repeat("x", gate.MaxObservationLabel+1), "n")
		}, want: LabelTooLong},
		"a long case": {files: func(files map[string]string) {
			files[webReport] = labelled("s", "c", strings.Repeat("x", gate.MaxObservationLabel+1))
		}, want: LabelTooLong},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			files := markedFiles(t)
			if tt.files != nil {
				tt.files(files)
			}
			root := worktree(t, files)
			publish(t, root)
			at := func(name string) string { return filepath.Join(root, filepath.FromSlash(name)) }
			if tt.setup != nil {
				tt.setup(t, at)
			}
			rec, got, err := observed(t, root, func() {
				if tt.late != nil {
					tt.late(t, at)
				}
			})
			if !errors.Is(err, tt.want) || (err == nil) != (got != nil) {
				t.Errorf("got %v, err %v, want %v", got != nil, err, tt.want)
			}
			plain, err := Build(root, facts())
			if err != nil || encoded(t, plain.Record) != encoded(t, rec) {
				t.Errorf("the record is not the one built without a capture: %v", err)
			}
		})
	}
}

func nested(depth int) string {
	return strings.Repeat(`<testsuite name="s">`, depth) + `<testcase name="c"/>` + strings.Repeat(`</testsuite>`, depth)
}

func labelled(suite, class, name string) string {
	return `<testsuite name="` + suite + `"><testcase classname="` + class + `" name="` + name + `"/></testsuite>`
}

// A build/ that leaves the worktree, or is a file, is a repo without a
// marker: it gets no warning.
func TestObserveIgnoresAnUnrelatedBuild(t *testing.T) {
	t.Parallel()
	outside := worktree(t, map[string]string{"engine-capture/observations.json": observationFixture(t, "observations.json")})
	for name, make := range map[string]func(path string) error{
		"link": func(path string) error { return os.Symlink(outside, path) },
		"file": func(path string) error { return os.WriteFile(path, nil, 0o644) },
	} {
		files := markedFiles(t)
		delete(files, MarkerPath)
		root := worktree(t, files)
		change(t, make(filepath.Join(root, "build")))
		publish(t, root)
		if _, got, err := observed(t, root, nil); got != nil || err != nil {
			t.Errorf("%s: %v, %v", name, got, err)
		}
	}
}

// Watching a report never changes its rows, for every JUnit XML fixture,
// nor hides its error.
func TestReadJUnitWatchedGivesTheSameRows(t *testing.T) {
	t.Parallel()
	names, err := filepath.Glob(filepath.Join("testdata", "junit-*.xml"))
	if err != nil || len(names) < 5 {
		t.Fatalf("fixtures %v, %v", names, err)
	}
	more, err := filepath.Glob(filepath.Join("testdata", "gradle", "*.xml"))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]int{"junit-jest.xml": 5, "junit-vitest.xml": 3, "junit-pytest.xml": 4, "junit-nested.xml": 4,
		"TEST-com.example.BarTest.xml": 3, "TEST-com.example.FooTest.xml": 2}
	for _, name := range append(names, more...) {
		text, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		want, wantErr := readJUnitXML(bytes.NewReader(text), "unit", nil)
		w := gate.NewObservationWriter("r", "test", []gate.ObservationLane{{Name: "unit", Reports: 1}})
		watch := &reportObserver{o: &observing{w: w}, lane: "unit", ends: []int64{int64(len(text))}, whole: make([]bool, 1)}
		got, gotErr := readJUnit(bytes.NewReader(text), "unit", watch)
		if !reflect.DeepEqual(got, want) || (gotErr == nil) != (wantErr == nil) || gotErr != nil && gotErr.Error() != wantErr.Error() {
			t.Errorf("%s: watched %+v, %v\nwant %+v, %v", name, got, gotErr, want, wantErr)
		}
		if gotErr != nil {
			continue
		}
		if _, set, err := w.Close(nil); watch.o.problem != nil || err != nil || set.Cases != cases[filepath.Base(name)] {
			t.Errorf("%s: %d cases, problem %v, %v", name, set.Cases, watch.o.problem, err)
		}
	}
}
