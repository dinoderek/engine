package gate

import (
	"cmp"
	"errors"
	"math"
	"slices"
	"strings"
)

// The straggler rule: a passing measurement is a straggler when it is over
// both StragglerFactor times the lower quartile of its earlier comparable
// measurements and that quartile plus StragglerMargin seconds.
const (
	StragglerFactor = 2.0
	StragglerMargin = 1.0
	keySeparator    = ':'
	keyEscape       = '\\'
	keyEscapable    = `:\`
)

// String is the key's text: its kind, then the fields its kind has (a
// lane's name; a package's or test's lane and name), joined by ':', each
// ':' and '\' inside a field escaped by a '\'. ParseKey reads it back.
func (k Key) String() string {
	switch k.Kind {
	case KindRun:
		return KindRun
	case KindLane:
		return KindLane + ":" + escapeKey(k.Name)
	}
	return k.Kind + ":" + escapeKey(k.Lane) + ":" + escapeKey(k.Name)
}

func escapeKey(s string) string {
	return strings.NewReplacer(`\`, `\\`, ":", `\:`).Replace(s)
}

// ParseKey reads a key's text, as Key.String writes it. It refuses an
// unknown kind, a field count its kind does not have, an empty lane or
// name, and a '\' that escapes neither ':' nor '\'.
func ParseKey(text string) (Key, error) {
	fields, err := splitKey(text)
	if err != nil {
		return Key{}, err
	}
	want := map[string]int{KindRun: 1, KindLane: 2, KindPackage: 3, KindTest: 3}[fields[0]]
	switch {
	case want == 0:
		return Key{}, errors.New("a measurement key's kind is run, lane, package or test")
	case len(fields) != want:
		return Key{}, errors.New("a " + fields[0] + " key has " + [...]string{"", "no other field", "a lane name", "a lane and a name"}[want])
	case slices.Contains(fields[1:], ""):
		return Key{}, errors.New("a measurement key's lane and name are not empty")
	case want == 1:
		return Key{Kind: KindRun}, nil
	case want == 2:
		return Key{Kind: KindLane, Name: fields[1]}, nil
	}
	return Key{Kind: fields[0], Lane: fields[1], Name: fields[2]}, nil
}

// splitKey splits text at each unescaped ':' and unescapes each field.
func splitKey(text string) ([]string, error) {
	var fields []string
	var b strings.Builder
	escaped := false
	for _, r := range text {
		switch {
		case escaped && !strings.ContainsRune(keyEscapable, r):
			return nil, errors.New(`a '\' in a measurement key escapes only ':' or '\'`)
		case escaped:
			b.WriteRune(r)
			escaped = false
		case r == keyEscape:
			escaped = true
		case r == keySeparator:
			fields = append(fields, b.String())
			b.Reset()
		default:
			b.WriteRune(r)
		}
	}
	if escaped {
		return nil, errors.New(`a measurement key ends in a lone '\'`)
	}
	return append(fields, b.String()), nil
}

// Median is the middle of values, interpolated between the two middle ones
// when their count is even; 0 when there are none.
func Median(values []float64) float64 { return quantile(values, 0.5) }

// LowerQuartile is the baseline drift compares with: the value one quarter
// of the way from the smallest to the largest of values, interpolated.
func LowerQuartile(values []float64) float64 { return quantile(values, baselineQuantile) }

// Straggler is a passing measurement far above its own history: Seconds
// against Reference, the lower quartile of the Runs earlier comparable
// runs that measured it.
type Straggler struct {
	Key
	Seconds   float64
	Reference float64
	Runs      int
}

// Stragglers are the measurements of now over both StragglerFactor times
// and StragglerMargin seconds above the lower quartile of their values in
// history, the baseline runs' measures, newest first, of which only the
// first l.History count. A measurement fewer than l.MinHistory of them
// measured is never one. Unlike drift, any measurement may be one, tests
// included, without a cap. They come by kind (run, lanes, packages,
// tests), then most times their reference first, then lane and name.
func Stragglers(now map[Key]float64, history []map[Key]float64, l Limits) []Straggler {
	var out []Straggler
	for key, v := range now {
		values := prior(key, history, l)
		if len(values) < max(l.MinHistory, 1) {
			continue
		}
		ref := LowerQuartile(values)
		if v > StragglerFactor*ref && v > ref+StragglerMargin {
			out = append(out, Straggler{Key: key, Seconds: v, Reference: ref, Runs: len(values)})
		}
	}
	slices.SortFunc(out, func(a, b Straggler) int {
		return cmp.Or(cmp.Compare(kindOrder(a.Kind), kindOrder(b.Kind)),
			cmp.Compare(ratio(b), ratio(a)), cmp.Compare(a.Lane, b.Lane), cmp.Compare(a.Name, b.Name))
	})
	return out
}

// ratio is how many times its reference a straggler took.
func ratio(s Straggler) float64 {
	if s.Reference == 0 {
		return math.Inf(1)
	}
	return s.Seconds / s.Reference
}

// prior are key's values in the first l.History of history.
func prior(key Key, history []map[Key]float64, l Limits) []float64 {
	var values []float64
	for _, h := range history[:min(len(history), l.History)] {
		if v, ok := h[key]; ok {
			values = append(values, v)
		}
	}
	return values
}
