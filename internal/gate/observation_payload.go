package gate

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math"
	"strconv"
)

// The payload is one gzip member of lines: a head, a row per case in report
// order, and an end with the totals. A row is
// [lane index,"group","case",ordinal,seconds or null,"result"]. Every line
// has one encoding, so a reader that writes back what it read must get the
// same bytes: no unknown, repeated or reordered field passes.
type observationHead struct {
	Kind    string   `json:"kind"`
	Version int      `json:"version"`
	Run     string   `json:"run"`
	Command string   `json:"command"`
	Lanes   []string `json:"lanes"`
}

type observationEnd struct {
	Kind   string             `json:"kind"`
	Cases  int                `json:"cases"`
	Lanes  []ObservationLane  `json:"lanes"`
	Limits []ObservationLimit `json:"limits"`
}

const (
	kindObservations = "observations"
	kindEnd          = "end"
)

type observationCaps struct{ cases, expanded, compressed int }

var defaultObservationCaps = observationCaps{MaxObservations, MaxObservationBytes, MaxObservationCompressed}

// occurrence is what an ordinal counts.
type occurrence struct {
	lane int
	key  ObservationKey
}

// ObservationWriter compresses a run's observations as they come, keeping
// no row. After an error it only repeats that error.
type ObservationWriter struct {
	set      ObservationSet
	lanes    map[string]int
	seen     map[occurrence]int
	caps     observationCaps
	expanded int
	out      bytes.Buffer
	gz       *gzip.Writer
	row      []byte
	err      error
}

// NewObservationWriter starts the payload of run for lanes, which must be
// sorted, each with its Name and Reports.
func NewObservationWriter(run, command string, lanes []ObservationLane) *ObservationWriter {
	w := &ObservationWriter{set: ObservationSet{Run: run, Command: command}, lanes: map[string]int{},
		seen: map[occurrence]int{}, caps: defaultObservationCaps}
	// BestSpeed: the keys, most of the bytes, do not compress further.
	w.gz, w.err = gzip.NewWriterLevel(&w.out, gzip.BestSpeed)
	names := make([]string, len(lanes))
	for i, l := range lanes {
		names[i], w.lanes[l.Name] = l.Name, i
		w.set.Lanes = append(w.set.Lanes, ObservationLane{Name: l.Name, Reports: l.Reports})
	}
	w.line(observationHead{kindObservations, ObservationVersion, run, command, names})
	return w
}

// Add writes o, whose Ordinal the writer sets.
func (w *ObservationWriter) Add(o CaseObservation) error {
	if w.err != nil {
		return w.err
	}
	i, ok := w.lanes[o.Lane]
	if !ok || o.Timed && (math.IsNaN(o.Seconds) || o.Seconds < 0 || o.Seconds > MaxSeconds) || !w.set.Lanes[i].count(o.Result) {
		w.err = ObservationsInvalid
		return w.err
	}
	if w.set.Cases++; w.set.Cases > w.caps.cases {
		w.err = ObservationsTooMany
		return w.err
	}
	at := occurrence{i, o.Case}
	w.seen[at]++
	o.Ordinal = w.seen[at]
	w.row = append(appendObservation(w.row[:0], i, o), '\n')
	w.write(w.row)
	return w.err
}

// count adds a case's result to the lane's totals.
func (l *ObservationLane) count(result string) bool {
	switch result {
	case Pass:
		l.Pass++
	case Fail:
		l.Fail++
	case Skip:
		l.Skip++
	default:
		return false
	}
	l.Cases++
	return true
}

// Close ends the payload with what the lanes leave out, and returns it with
// its totals.
func (w *ObservationWriter) Close(limits []ObservationLimit) ([]byte, ObservationSet, error) {
	w.set.Limits = sortLimits(limits)
	if w.err == nil {
		w.err = w.set.check()
	}
	w.line(observationEnd{kindEnd, w.set.Cases, w.set.Lanes, w.set.Limits})
	if w.err == nil {
		w.err = w.gz.Close()
	}
	if w.err == nil && w.out.Len() > w.caps.compressed {
		w.err = ObservationsTooLarge
	}
	if w.err != nil {
		w.out = bytes.Buffer{}
		return nil, ObservationSet{}, w.err
	}
	return w.out.Bytes(), w.set, nil
}

func (w *ObservationWriter) line(v any) {
	if w.err != nil {
		return
	}
	data, err := observationLine(v)
	if err != nil {
		w.err = err
		return
	}
	w.write(data)
}

// write compresses one line. The compressor holds back a bounded block, so
// what is already out passes the cap by little before Close judges it.
func (w *ObservationWriter) write(line []byte) {
	if w.expanded += len(line); w.expanded > w.caps.expanded || w.out.Len() > w.caps.compressed {
		w.err = ObservationsTooLarge
		return
	}
	_, w.err = w.gz.Write(line)
}

// observationLine is v's only encoding as a head or end line.
func observationLine(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, ObservationsInvalid
	}
	if buf.Len() > maxObservationLine {
		return nil, ObservationsTooLarge
	}
	return buf.Bytes(), nil
}

// appendObservation appends o's row, without its newline.
func appendObservation(b []byte, lane int, o CaseObservation) []byte {
	b = strconv.AppendInt(append(b, '['), int64(lane), 10)
	b = hex.AppendEncode(append(b, ',', '"'), o.Group[:])
	b = hex.AppendEncode(append(b, '"', ',', '"'), o.Case[:])
	b = strconv.AppendInt(append(b, '"', ','), int64(o.Ordinal), 10)
	b = append(b, ',')
	if o.Timed {
		b = strconv.AppendFloat(b, o.Seconds+0, 'g', -1, 64) // -0 is 0
	} else {
		b = append(b, "null"...)
	}
	b = append(b, ',', '"')
	b = append(b, o.Result...)
	return append(b, '"', ']')
}

// DecodeObservations reads a payload within the limits, checks every line
// and total, and calls visit, unless nil, with each observation in report
// order. A caller must not use what visit saw unless the error is nil,
// which only the last line settles.
func DecodeObservations(data []byte, visit func(CaseObservation) error) (ObservationSet, error) {
	return decodeObservations(data, defaultObservationCaps, visit)
}

func decodeObservations(data []byte, caps observationCaps, visit func(CaseObservation) error) (ObservationSet, error) {
	if len(data) > caps.compressed {
		return ObservationSet{}, ObservationsTooLarge
	}
	src := bytes.NewReader(data)
	gz, err := gzip.NewReader(src)
	if err != nil || gz.Name != "" || gz.Comment != "" || len(gz.Extra) > 0 {
		return ObservationSet{}, ObservationsInvalid
	}
	gz.Multistream(false)
	r := &observationReader{limit: io.LimitedReader{R: gz, N: int64(caps.expanded) + 1}, caps: caps, visit: visit, seen: map[occurrence]int{}}
	r.in = bufio.NewReaderSize(&r.limit, maxObservationLine)
	if err := r.read(); err != nil {
		return ObservationSet{}, err
	}
	if src.Len() > 0 {
		return ObservationSet{}, ObservationsInvalid
	}
	return r.set, nil
}

type observationReader struct {
	limit io.LimitedReader
	in    *bufio.Reader
	caps  observationCaps
	visit func(CaseObservation) error
	seen  map[occurrence]int
	set   ObservationSet
}

func (r *observationReader) read() error {
	if err := r.head(); err != nil {
		return err
	}
	for {
		line, err := r.next()
		if err != nil {
			return err
		}
		if line[0] != '[' {
			return r.end(line)
		}
		if err := r.observation(line[:len(line)-1]); err != nil {
			return err
		}
	}
}

// next is the next line with its newline, valid until the one after.
func (r *observationReader) next() ([]byte, error) {
	line, err := r.in.ReadSlice('\n')
	switch {
	case r.limit.N <= 0 || errors.Is(err, bufio.ErrBufferFull):
		return nil, ObservationsTooLarge
	case err != nil:
		return nil, ObservationsInvalid
	}
	return line, nil
}

func (r *observationReader) head() error {
	line, err := r.next()
	if err != nil {
		return err
	}
	var h observationHead
	if json.Unmarshal(line, &h) != nil || h.Kind != kindObservations {
		return ObservationsInvalid
	}
	if h.Version != ObservationVersion {
		return ObservationsUnsupported
	}
	if same, err := observationLine(h); err != nil || !bytes.Equal(line, same) {
		return ObservationsInvalid
	}
	r.set = ObservationSet{Run: h.Run, Command: h.Command}
	for _, name := range h.Lanes {
		r.set.Lanes = append(r.set.Lanes, ObservationLane{Name: name})
	}
	return nil
}

func (r *observationReader) observation(line []byte) error {
	if r.set.Cases++; r.set.Cases > r.caps.cases {
		return ObservationsTooMany
	}
	lane, o, ok := parseObservation(line)
	if !ok || lane >= len(r.set.Lanes) || !r.set.Lanes[lane].count(o.Result) {
		return ObservationsInvalid
	}
	at := occurrence{lane, o.Case}
	r.seen[at]++
	if o.Ordinal != r.seen[at] {
		return ObservationsInvalid
	}
	if r.visit == nil {
		return nil
	}
	o.Lane = r.set.Lanes[lane].Name
	return r.visit(o)
}

// parseObservation reads a row. No field holds a comma, and writing the row
// back settles everything the split lets through.
func parseObservation(line []byte) (lane int, o CaseObservation, ok bool) {
	fields := bytes.Split(line, []byte(","))
	if len(fields) != 6 {
		return 0, o, false
	}
	var errs [4]error
	lane, errs[0] = strconv.Atoi(string(bytes.TrimPrefix(fields[0], []byte("["))))
	errs[1] = o.Group.parse(fields[1])
	errs[2] = o.Case.parse(fields[2])
	o.Ordinal, errs[3] = strconv.Atoi(string(fields[3]))
	if errors.Join(errs[:]...) != nil || lane < 0 {
		return 0, o, false
	}
	if string(fields[4]) != "null" {
		secs, err := strconv.ParseFloat(string(fields[4]), 64)
		if err != nil || math.IsNaN(secs) || secs < 0 || secs > MaxSeconds {
			return 0, o, false
		}
		o.Seconds, o.Timed = secs, true
	}
	o.Result = string(bytes.Trim(fields[5], `"]`))
	return lane, o, bytes.Equal(line, appendObservation(make([]byte, 0, len(line)), lane, o))
}

func (k *ObservationKey) parse(field []byte) error {
	text := bytes.Trim(field, `"`)
	if len(text) != hex.EncodedLen(len(k)) {
		return ObservationsInvalid
	}
	_, err := hex.Decode(k[:], text)
	return err
}

// end checks the last line against the rows and the head, and that nothing
// follows it.
func (r *observationReader) end(line []byte) error {
	var e observationEnd
	if json.Unmarshal(line, &e) != nil || e.Kind != kindEnd || e.Limits == nil || e.Cases != r.set.Cases || len(e.Lanes) != len(r.set.Lanes) {
		return ObservationsInvalid
	}
	if same, err := observationLine(e); err != nil || !bytes.Equal(line, same) {
		return ObservationsInvalid
	}
	for i, l := range e.Lanes {
		counted := r.set.Lanes[i]
		if counted.Reports = l.Reports; counted != l {
			return ObservationsInvalid
		}
	}
	r.set.Lanes, r.set.Limits = e.Lanes, e.Limits
	if err := r.set.check(); err != nil {
		return err
	}
	if _, err := r.in.ReadByte(); !errors.Is(err, io.EOF) {
		return ObservationsInvalid
	}
	return nil
}
