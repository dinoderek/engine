package gate

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func observationFile(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "observations", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The vectors were computed outside Go, and the first is the contract's.
func TestObservationKeys(t *testing.T) {
	t.Parallel()
	var vectors []struct{ Suite, Classname, Name, Group, Case string }
	if err := json.Unmarshal(observationFile(t, "keys.json"), &vectors); err != nil {
		t.Fatal(err)
	}
	if len(vectors) != 10 || vectors[0].Group != "4b391d7441f2ccfd10f36075d195cdb0" || vectors[0].Case != "e267acc9da863972a3816165728f08e0" {
		t.Fatalf("%d vectors, the first %+v", len(vectors), vectors[0])
	}
	seen := map[string]bool{}
	for _, v := range vectors {
		if g, c := SuiteKey(v.Suite).String(), CaseKey(v.Suite, v.Classname, v.Name).String(); g != v.Group || c != v.Case || seen[c] {
			t.Errorf("%+v: keys %s %s", v, g, c)
		}
		seen[v.Case] = true
	}
}

func squeeze(t *testing.T, head gzip.Header, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	gz.Header = head
	_, err := gz.Write([]byte(text))
	if err := errors.Join(err, gz.Close()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestObservationPayloadRoundTrip(t *testing.T) {
	t.Parallel()
	text := string(observationFile(t, "payload.jsonl"))
	var rows []CaseObservation
	set, err := DecodeObservations(squeeze(t, gzip.Header{}, text), func(o CaseObservation) error { rows = append(rows, o); return nil })
	if err != nil || len(rows) != set.Cases {
		t.Fatalf("%d rows, set %+v, %v", len(rows), set, err)
	}
	w := NewObservationWriter(set.Run, set.Command, set.Lanes)
	for _, o := range rows {
		o.Ordinal = 0 // the writer's to set
		if err := w.Add(o); err != nil {
			t.Fatal(err)
		}
	}
	data, wrote, err := w.Close(set.Limits)
	if err != nil || !reflect.DeepEqual(wrote, set) {
		t.Fatalf("wrote %+v, %v", wrote, err)
	}
	var again []CaseObservation
	if _, err := DecodeObservations(data, func(o CaseObservation) error { again = append(again, o); return nil }); err != nil || !reflect.DeepEqual(again, rows) {
		t.Errorf("rows changed: %v", err)
	}
	stop := errors.New("stop")
	if _, err := DecodeObservations(data, func(CaseObservation) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("a visitor's error: %v", err)
	}
}

func TestDecodeObservationsRefuses(t *testing.T) {
	t.Parallel()
	text := string(observationFile(t, "payload.jsonl"))
	lines := strings.SplitAfter(text, "\n")
	first := lines[1]
	swap := func(old, with string) string {
		if !strings.Contains(text, old) {
			t.Fatalf("the fixture has no %q", old)
		}
		return strings.Replace(text, old, with, 1)
	}
	for name, tt := range map[string]struct {
		text string
		want error
	}{
		"empty":                {"", ObservationsInvalid},
		"no end":               {strings.Join(lines[:10], ""), ObservationsInvalid},
		"a cut line":           {text[:len(text)-1], ObservationsInvalid},
		"a row missing":        {strings.Replace(text, lines[8], "", 1), ObservationsInvalid},
		"a row repeated":       {strings.Replace(text, first, first+first, 1), ObservationsInvalid},
		"a line after the end": {text + "\n", ObservationsInvalid},
		"a blank line":         {swap(first, "\n"+first), ObservationsInvalid},
		"no head":              {strings.Join(lines[1:], ""), ObservationsInvalid},
		"another kind":         {swap(`"observations"`, `"run"`), ObservationsInvalid},
		"a later version":      {swap(`"version":1`, `"version":2`), ObservationsUnsupported},
		"unknown head field":   {swap(`"version":1`, `"version":1,"log":"x"`), ObservationsInvalid},
		"unknown end field":    {swap(`"cases":9`, `"cases":9,"log":"x"`), ObservationsInvalid},
		"repeated end field":   {swap(`"cases":9`, `"cases":9,"cases":9`), ObservationsInvalid},
		"another total":        {swap(`"cases":9`, `"cases":8`), ObservationsInvalid},
		"other results":        {swap(`"pass":4,"fail":2`, `"pass":5,"fail":1`), ObservationsInvalid},
		"no reports":           {swap(`"reports":2`, `"reports":0`), ObservationsInvalid},
		"another lane":         {swap(`{"name":"web"`, `{"name":"wex"`), ObservationsInvalid},
		"unsorted lanes":       {strings.ReplaceAll(text, `"backend"`, `"x"`), ObservationsInvalid},
		"no command":           {swap(`"test-impacted"`, `"make test"`), ObservationsInvalid},
		"no run":               {swap(`"20261219T201500Z-4f2a"`, `" "`), ObservationsInvalid},
		"a long run":           {swap(`20261219T201500Z-4f2a`, strings.Repeat("r", 201)), ObservationsInvalid},
		"unknown limit":        {swap(`"summary-only"`, `"other"`), ObservationsInvalid},
		"limits not a list":    {swap(text[strings.Index(text, `"limits":`):], `"limits":null}`+"\n"), ObservationsInvalid},
		"unsorted limits":      {swap(`"lane":"lint"`, `"lane":"v"`), ObservationsInvalid},
		"observed summary":     {swap(`"lane":"lint"`, `"lane":"backend"`), ObservationsInvalid},
		"unobserved failure":   {swap(`"lane":"web"`, `"lane":"zeb"`), ObservationsInvalid},
		"a lane index":         {swap(`[1,`, `[2,`), ObservationsInvalid},
		"a negative lane":      {swap(`[1,`, `[-1,`), ObservationsInvalid},
		"a padded lane":        {swap(`[1,`, `[01,`), ObservationsInvalid},
		"a short key":          {swap(`"4b391d`, `"391d`), ObservationsInvalid},
		"an upper-case key":    {swap(`"4b391d`, `"4B391d`), ObservationsInvalid},
		"not a key":            {swap(`"4b391d`, `"zb391d`), ObservationsInvalid},
		"an ordinal":           {swap(`,1,0.3,`, `,2,0.3,`), ObservationsInvalid},
		"negative seconds":     {swap(`,1,0.3,`, `,1,-0.3,`), ObservationsInvalid},
		"negative zero":        {swap(`,2,0,`, `,2,-0,`), ObservationsInvalid},
		"long seconds":         {swap(`,1,0.3,`, `,1,604801,`), ObservationsInvalid},
		"NaN":                  {swap(`,1,0.3,`, `,1,NaN,`), ObservationsInvalid},
		"padded seconds":       {swap(`,1,0.3,`, `,1,0.30,`), ObservationsInvalid},
		"a result":             {swap(`"skip"]`, `"none"]`), ObservationsInvalid},
		"an extra field":       {swap(`"skip"]`, `"skip","x"]`), ObservationsInvalid},
		"a long line":          {strings.Repeat("x", maxObservationLine+1), ObservationsTooLarge},
	} {
		if set, err := DecodeObservations(squeeze(t, gzip.Header{}, tt.text), nil); !errors.Is(err, tt.want) || !reflect.DeepEqual(set, ObservationSet{}) {
			t.Errorf("%s: %+v, err %v, want %v", name, set, err, tt.want)
		}
	}
	whole := squeeze(t, gzip.Header{}, text)
	flipped := bytes.Clone(whole)
	flipped[len(flipped)-5] ^= 1 // the checksum, read after the last line
	for name, data := range map[string][]byte{
		"not gzip": []byte(text), "cut": whole[:len(whole)-1], "a bad checksum": flipped,
		"a second member": append(bytes.Clone(whole), whole...), "trailing bytes": append(bytes.Clone(whole), 0),
		"a file name": squeeze(t, gzip.Header{Name: "x"}, text), "a comment": squeeze(t, gzip.Header{Comment: "x"}, text),
		"an extra field": squeeze(t, gzip.Header{Extra: []byte("x")}, text),
	} {
		if _, err := DecodeObservations(data, nil); !errors.Is(err, ObservationsInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func unitLane() []ObservationLane { return []ObservationLane{{Name: "unit", Reports: 1}} }

func TestObservationWriterRefuses(t *testing.T) {
	t.Parallel()
	good := CaseObservation{Lane: "unit", Result: Pass}
	for name, bad := range map[string]CaseObservation{
		"lane": {Lane: "x", Result: Pass}, "result": {Lane: "unit", Result: "x"},
		"negative": {Lane: "unit", Result: Pass, Timed: true, Seconds: -1},
		"NaN":      {Lane: "unit", Result: Pass, Timed: true, Seconds: math.NaN()},
		"long":     {Lane: "unit", Result: Pass, Timed: true, Seconds: MaxSeconds + 1},
	} {
		w := NewObservationWriter("r", "test", unitLane())
		if err := w.Add(bad); !errors.Is(err, ObservationsInvalid) {
			t.Errorf("%s: %v", name, err)
		}
		if err := w.Add(good); !errors.Is(err, ObservationsInvalid) {
			t.Errorf("%s: went on: %v", name, err)
		}
		if data, _, err := w.Close(nil); data != nil || !errors.Is(err, ObservationsInvalid) {
			t.Errorf("%s: closed with %d bytes, %v", name, len(data), err)
		}
	}
	if _, _, err := NewObservationWriter("r", "test", unitLane()).Close(nil); !errors.Is(err, ObservationsEmpty) {
		t.Errorf("no cases: %v", err)
	}
	long := []ObservationLane{{Name: strings.Repeat("x", maxObservationLine), Reports: 1}}
	if err := NewObservationWriter("r", "test", long).Add(good); !errors.Is(err, ObservationsTooLarge) {
		t.Errorf("a long head: %v", err)
	}
	// What the writer takes the reader takes: a zero it writes one way, and
	// a lane name JSON cannot hold.
	w := NewObservationWriter("r", "test", unitLane())
	good.Timed, good.Seconds = true, math.Copysign(0, -1)
	if err := w.Add(good); err != nil {
		t.Fatal(err)
	}
	data, _, err := w.Close([]ObservationLimit{{Lane: "z\xff", Limit: LimitSummaryOnly}, {Lane: "a", Limit: LimitUnsupported}})
	if err != nil {
		t.Fatal(err)
	}
	if set, err := DecodeObservations(data, nil); err != nil || len(set.Limits) != 2 || set.Limits[0].Lane != "a" {
		t.Errorf("%+v, %v", set, err)
	}
}

// numbered writes n cases of distinct keys within caps.
func numbered(n int, caps observationCaps) ([]byte, ObservationSet, error) {
	w := NewObservationWriter("r", "test", unitLane())
	w.caps = caps
	for i := range n {
		o := CaseObservation{Lane: "unit", Timed: true, Seconds: float64(i) / 1000, Result: Pass}
		binary.BigEndian.PutUint64(o.Case[:], uint64(i)*0x9e3779b97f4a7c15)
		if w.Add(o) != nil {
			break
		}
	}
	return w.Close(nil)
}

// The real row limit holds at its boundary, within the byte limits.
func TestObservationRowLimit(t *testing.T) {
	t.Parallel()
	data, set, err := numbered(MaxObservations, defaultObservationCaps)
	if err != nil || set.Cases != MaxObservations {
		t.Fatalf("%d cases, %v", set.Cases, err)
	}
	if set, err := DecodeObservations(data, nil); err != nil || set.Cases != MaxObservations {
		t.Errorf("decoded %d cases, %v", set.Cases, err)
	}
	caps := defaultObservationCaps
	caps.cases--
	if _, err := decodeObservations(data, caps, nil); !errors.Is(err, ObservationsTooMany) {
		t.Errorf("a reader one row short: %v", err)
	}
	if data, _, err := numbered(MaxObservations+1, defaultObservationCaps); data != nil || !errors.Is(err, ObservationsTooMany) {
		t.Errorf("one row over: %d bytes, %v", len(data), err)
	}
}

// Each byte limit holds at its boundary, in the writer and in the reader.
func TestObservationByteLimits(t *testing.T) {
	t.Parallel()
	const n = 2000
	data, _, err := numbered(n, defaultObservationCaps)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	var text bytes.Buffer
	if _, err := text.ReadFrom(gz); err != nil {
		t.Fatal(err)
	}
	exact := observationCaps{n, text.Len(), len(data)}
	if _, _, err := numbered(n, exact); err != nil {
		t.Errorf("the writer at its limits: %v", err)
	}
	if _, err := decodeObservations(data, exact, nil); err != nil {
		t.Errorf("the reader at its limits: %v", err)
	}
	for name, caps := range map[string]observationCaps{
		"expanded": {n, exact.expanded - 1, exact.compressed}, "compressed": {n, exact.expanded, exact.compressed - 1},
	} {
		if data, _, err := numbered(n, caps); data != nil || !errors.Is(err, ObservationsTooLarge) {
			t.Errorf("the writer over %s: %d bytes, %v", name, len(data), err)
		}
		if _, err := decodeObservations(data, caps, nil); !errors.Is(err, ObservationsTooLarge) {
			t.Errorf("the reader over %s: %v", name, err)
		}
	}
	// A small payload that expands without end stops at the line limit.
	if _, err := DecodeObservations(squeeze(t, gzip.Header{}, strings.Repeat("0", 1<<20)), nil); !errors.Is(err, ObservationsTooLarge) {
		t.Errorf("a bomb: %v", err)
	}
}
