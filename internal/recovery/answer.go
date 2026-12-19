package recovery

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"
)

// Answer is a diagnostician's decision as it answered, checked only for
// its shape (ParseAnswer). Nothing in it is executed: engine derives an
// action's arguments from its own records.
type Answer struct {
	Action Action `json:"action"`
	// Target is a target's Ref from the bundle.
	Target string `json:"target"`
	// Probe names the probe of a probe action, and is empty otherwise.
	Probe    ProbeName `json:"probe"`
	Evidence []string  `json:"evidence"`
	Reason   string    `json:"reason"`
	Success  string    `json:"success_signal"`
	// NextCheck is in how many minutes to look again.
	NextCheck int `json:"next_check_minutes"`
}

// The answer's bounds, in bytes or entries. A reason or success signal
// fits an incident action's text, a reference an evidence reference.
const (
	MaxAnswerBytes   = 16 << 10
	MaxAnswerText    = 1000
	MaxAnswerRef     = 300
	MaxAnswerRefs    = 20
	MaxNextCheckMins = 7 * 24 * 60
)

// RejectReason says why an answer was rejected.
type RejectReason string

// The rejection reasons.
const (
	Oversized         RejectReason = "oversized"
	NotJSON           RejectReason = "not-json"
	FreeFormCommand   RejectReason = "free-form-command"
	UnknownField      RejectReason = "unknown-field"
	MissingField      RejectReason = "missing-field"
	InvalidField      RejectReason = "invalid-field"
	UnknownAction     RejectReason = "unknown-action"
	UnsupportedAction RejectReason = "unsupported-action"
	NotPermitted      RejectReason = "action-not-permitted"
	UnknownTarget     RejectReason = "unknown-target"
	WrongTarget       RejectReason = "wrong-target-kind"
	UnknownProbe      RejectReason = "unknown-probe"
	UnknownEvidence   RejectReason = "unknown-evidence"
	TooLate           RejectReason = "next-check-too-late"
	StaleEvidence     RejectReason = "stale-evidence"
)

// Rejection is why an answer is not a valid decision. Detail quotes the
// answer only redacted and cut.
type Rejection struct {
	Reason RejectReason
	Detail string
}

func (r *Rejection) Error() string { return "rejected: " + string(r.Reason) + ": " + r.Detail }

// Reject is a rejection for reason, its detail formatted, redacted and cut.
func Reject(reason RejectReason, format string, args ...any) *Rejection {
	return &Rejection{Reason: reason, Detail: Clip(fmt.Sprintf(format, args...), maxNoteText)}
}

// answerFields are the answer's fields, in the order they are checked.
var answerFields = []string{"action", "target", "probe", "evidence", "reason", "success_signal", "next_check_minutes"}

// commandFields are fields that would carry something to run: no answer
// may hold one.
var commandFields = []string{"command", "commands", "cmd", "shell", "script", "exec", "run", "args", "argv", "arguments"}

// ParseAnswer reads a diagnostician's answer: exactly one JSON object of at
// most MaxAnswerBytes with every answer field and no other, each of its
// type, within its bound, and free of control characters, naming a known
// action.
func ParseAnswer(text string) (Answer, error) {
	var a Answer
	if len(text) > MaxAnswerBytes {
		return a, Reject(Oversized, "the answer is %d bytes, at most %d", len(text), MaxAnswerBytes)
	}
	fields, err := object(text)
	if err != nil {
		return a, err
	}
	keys := slices.Sorted(maps.Keys(fields))
	for _, key := range keys {
		switch {
		case slices.Contains(commandFields, strings.ToLower(key)):
			return a, Reject(FreeFormCommand, "field %q would carry a command", key)
		case !slices.Contains(answerFields, key):
			return a, Reject(UnknownField, "field %q is not in the schema", key)
		}
	}
	for _, key := range answerFields {
		if err := decodeField(fields, key, &a); err != nil {
			return Answer{}, err
		}
	}
	if !slices.Contains(Actions, a.Action) {
		return Answer{}, Reject(UnknownAction, "action %q", string(a.Action))
	}
	return a, nil
}

// object is text's one JSON object, by field.
func object(text string) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(strings.NewReader(text))
	var fields map[string]json.RawMessage
	if err := dec.Decode(&fields); err != nil || fields == nil {
		return nil, Reject(NotJSON, "the answer is not one JSON object")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, Reject(NotJSON, "the answer holds more than one JSON value")
	}
	return fields, nil
}

// decodeField reads field key of fields into a, refusing it missing,
// empty where it is required, of the wrong type or out of bounds.
func decodeField(fields map[string]json.RawMessage, key string, a *Answer) error {
	raw, ok := fields[key]
	if !ok || bytes.Equal(raw, []byte("null")) {
		return Reject(MissingField, "%s is missing", key)
	}
	switch key {
	case "action":
		return text(raw, key, (*string)(&a.Action), true)
	case "target":
		return text(raw, key, &a.Target, true)
	case "probe":
		return text(raw, key, (*string)(&a.Probe), false)
	case "evidence":
		return refs(raw, &a.Evidence)
	case "reason":
		return text(raw, key, &a.Reason, true)
	case "success_signal":
		return text(raw, key, &a.Success, true)
	}
	return minutes(raw, &a.NextCheck)
}

// text reads a string field, required when need.
func text(raw json.RawMessage, key string, out *string, need bool) error {
	if json.Unmarshal(raw, out) != nil {
		return Reject(InvalidField, "%s is not a string", key)
	}
	switch {
	case need && strings.TrimSpace(*out) == "":
		return Reject(MissingField, "%s is empty", key)
	case len(*out) > MaxAnswerText:
		return Reject(InvalidField, "%s is over %d bytes", key, MaxAnswerText)
	case !plain(*out):
		return Reject(InvalidField, "%s holds control characters", key)
	}
	return nil
}

// refs reads the evidence references: 1 to MaxAnswerRefs strings.
func refs(raw json.RawMessage, out *[]string) error {
	if json.Unmarshal(raw, out) != nil {
		return Reject(InvalidField, "evidence is not a list of strings")
	}
	if len(*out) == 0 {
		return Reject(MissingField, "evidence names no reference")
	}
	if len(*out) > MaxAnswerRefs {
		return Reject(InvalidField, "evidence names %d references, at most %d", len(*out), MaxAnswerRefs)
	}
	for _, r := range *out {
		if r == "" || len(r) > MaxAnswerRef || !plain(r) {
			return Reject(InvalidField, "an evidence reference is 1 to %d plain bytes", MaxAnswerRef)
		}
	}
	return nil
}

// minutes reads the next check: a whole number of minutes, 1 to
// MaxNextCheckMins.
func minutes(raw json.RawMessage, out *int) error {
	var n float64
	if json.Unmarshal(raw, &n) != nil || n != math.Trunc(n) || n < 1 || n > MaxNextCheckMins {
		return Reject(InvalidField, "next_check_minutes must be a whole number from 1 to %d", MaxNextCheckMins)
	}
	*out = int(n)
	return nil
}
