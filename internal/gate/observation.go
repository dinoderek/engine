package gate

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"regexp"
	"slices"
	"strings"
)

// ObservationVersion is the version of the marker and of the payload.
const ObservationVersion = 1

// Limits of one run's observations. A run past any of them has none: a
// payload is whole or absent.
const (
	MaxObservations          = 150_000
	MaxObservationBytes      = 32 << 20 // expanded
	MaxObservationCompressed = 8 << 20
	MaxObservationLabel      = 64 << 10 // one suite, class or case label, in bytes
	maxObservationLine       = 128 << 10
	maxObservationRun        = 200
)

// ObservationProblem is why a run has no observations: a fixed text, which
// never quotes the input.
type ObservationProblem string

func (p ObservationProblem) Error() string { return string(p) }

// Reasons a payload is refused, by its writer or its reader.
const (
	ObservationsTooMany     ObservationProblem = "too many test cases"
	ObservationsTooLarge    ObservationProblem = "too many bytes"
	ObservationsEmpty       ObservationProblem = "no test cases"
	ObservationsInvalid     ObservationProblem = "invalid observations"
	ObservationsUnsupported ObservationProblem = "unsupported observation version"
)

// What a lane's observations leave out. The first two name a lane that has
// none; a suite failure names a lane that has them, and counts the failures
// its suites reported outside every case.
const (
	LimitSummaryOnly  = "summary-only"
	LimitUnsupported  = "unsupported-format"
	LimitSuiteFailure = "suite-failure"
)

// ObservationSet is one run's observations without their rows: the run,
// the gate command's short name, the cases, each observed lane's totals,
// and what the lanes leave out. Lanes and Limits are sorted by lane.
type ObservationSet struct {
	Run     string
	Command string
	Cases   int
	Lanes   []ObservationLane
	Limits  []ObservationLimit
}

// ObservationLane is an observed lane: the report files read and the
// results of the cases in them.
type ObservationLane struct {
	Name    string `json:"name"`
	Reports int    `json:"reports"`
	Cases   int    `json:"cases"`
	Pass    int    `json:"pass"`
	Fail    int    `json:"fail"`
	Skip    int    `json:"skip"`
}

// ObservationLimit is one thing a lane's observations leave out. Count is
// set for a suite failure alone.
type ObservationLimit struct {
	Lane  string `json:"lane"`
	Limit string `json:"limit"`
	Count int    `json:"count,omitempty"`
}

// CaseObservation is one testcase element as reported. Ordinal numbers, from 1,
// the elements of the lane with the same case key, in report order: a
// repeated label, which says nothing about a retry. Timed is false when the
// report gives no duration.
type CaseObservation struct {
	Lane    string
	Group   ObservationKey
	Case    ObservationKey
	Ordinal int
	Seconds float64
	Timed   bool
	Result  string
}

// ObservationKey is an opaque key of reported labels.
type ObservationKey [16]byte

func (k ObservationKey) String() string { return hex.EncodeToString(k[:]) }

// SuiteKey is the key of a testsuite's name as reported.
func SuiteKey(suite string) ObservationKey { return observationKey("suite-v1", suite) }

// CaseKey is the key of a testcase: its immediate testsuite's name, its
// classname, empty when absent, and its name, each as reported.
func CaseKey(suite, class, name string) ObservationKey {
	return observationKey("case-v1", suite, class, name)
}

// observationKey is the first 16 bytes of the SHA-256 of the domain, a zero
// byte, and each part after its length as four big-endian bytes.
func observationKey(domain string, parts ...string) ObservationKey {
	buf := append(make([]byte, 0, 256), domain...)
	buf = append(buf, 0)
	for _, p := range parts {
		buf = binary.BigEndian.AppendUint32(buf, uint32(len(p)))
		buf = append(buf, p...)
	}
	sum := sha256.Sum256(buf)
	return ObservationKey(sum[:16])
}

var observationCommand = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

// ValidObservationCommand reports whether name may name a gate command: a
// short literal, never an argument list.
func ValidObservationCommand(name string) bool { return observationCommand.MatchString(name) }

// check refuses a set no writer makes: its totals must add up, and its
// limits must agree with its lanes.
func (s ObservationSet) check() error {
	if strings.TrimSpace(s.Run) == "" || len(s.Run) > maxObservationRun || !ValidObservationCommand(s.Command) || len(s.Lanes) == 0 {
		return ObservationsInvalid
	}
	total := 0
	observed := make(map[string]bool, len(s.Lanes))
	for i, l := range s.Lanes {
		if l.Name == "" || i > 0 && l.Name <= s.Lanes[i-1].Name || l.Reports < 1 ||
			min(l.Pass, l.Fail, l.Skip) < 0 || l.Cases != l.Pass+l.Fail+l.Skip {
			return ObservationsInvalid
		}
		observed[l.Name] = true
		total += l.Cases
	}
	if total != s.Cases {
		return ObservationsInvalid
	}
	for i, l := range s.Limits {
		if l.Lane == "" || i > 0 && l.Lane <= s.Limits[i-1].Lane {
			return ObservationsInvalid
		}
		switch l.Limit {
		case LimitSuiteFailure:
			if !observed[l.Lane] || l.Count < 1 {
				return ObservationsInvalid
			}
		case LimitSummaryOnly, LimitUnsupported:
			if observed[l.Lane] || l.Count != 0 {
				return ObservationsInvalid
			}
		default:
			return ObservationsInvalid
		}
	}
	if s.Cases == 0 {
		return ObservationsEmpty
	}
	return nil
}

// sortLimits is limits sorted by lane, never nil, which a payload would
// write as null.
func sortLimits(limits []ObservationLimit) []ObservationLimit {
	out := make([]ObservationLimit, len(limits))
	for i, l := range limits {
		l.Lane = strings.ToValidUTF8(l.Lane, "\uFFFD") // as JSON has it
		out[i] = l
	}
	slices.SortFunc(out, func(a, b ObservationLimit) int { return cmp.Compare(a.Lane, b.Lane) })
	return out
}
