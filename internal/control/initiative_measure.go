package control

import (
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Measurement keeps the supplied decimal text, including its precision. A
// target has no sequence, and a reading's file names the version at recording.
type Measurement struct {
	Name        string    `json:"name"`
	Value       string    `json:"value"`
	Unit        string    `json:"unit"`
	Commit      string    `json:"commit,omitempty"`
	Host        string    `json:"host,omitempty"`
	Conditions  string    `json:"conditions,omitempty"`
	Command     string    `json:"command,omitempty"`
	File        string    `json:"file,omitempty"`
	FileVersion int       `json:"file_version,omitempty"`
	Sequence    int       `json:"sequence,omitempty"`
	By          string    `json:"by,omitempty"`
	At          time.Time `json:"at,omitzero"`
}

// MeasureSummary uses the first and most recent readings in recording order.
type MeasureSummary struct {
	Name   string    `json:"name"`
	Unit   string    `json:"unit"`
	Start  string    `json:"start,omitempty"`
	Now    string    `json:"now,omitempty"`
	At     time.Time `json:"at,omitzero"`
	Target string    `json:"target,omitempty"`
}

func (s Service) measurement(tx *Tx, a Actor, r Request) (Response, error) {
	if a.Role != "worker" {
		if err := operator(a); err != nil {
			return Response{}, err
		}
	}
	if r.Op == OpMeasureList {
		readings, next := tx.measurements(r.ID, r.Body, r.recordCursor())
		return Response{Measurements: readings, RecordNext: next}, nil
	}
	m := *r.Measure
	if err := checkMeasurement(m); err != nil {
		return Response{}, err
	}
	last, _ := tx.latestMeasure(r.ID, m.Name)
	if last.Unit != "" && last.Unit != m.Unit {
		return Response{}, problem(409, "%q uses %q, not %q", m.Name, last.Unit, m.Unit)
	}
	if r.Op == OpMeasureTarget {
		if m != (Measurement{Name: m.Name, Value: m.Value, Unit: m.Unit}) {
			return Response{}, problem(400, "a target takes only a name, value and unit")
		}
	} else {
		if err := pinMeasurementFile(tx, r.ID, &m); err != nil {
			return Response{}, err
		}
		m.Sequence = last.Sequence + 1
	}
	m.By, m.At = a.Name, s.now()
	tx.putMeasure(r.ID, m)
	return Response{Measurements: []Measurement{m}}, nil
}

func checkMeasurement(m Measurement) error {
	for _, field := range []string{m.Name, m.Unit} {
		if strings.TrimSpace(field) == "" || len(field) > 200 || strings.IndexFunc(field, unicode.IsControl) >= 0 {
			return problem(400, "a measure needs a name and unit of at most 200 bytes each")
		}
	}
	value, err := strconv.ParseFloat(m.Value, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) || len(m.Value) > 100 {
		return problem(400, "a measure needs a finite number")
	}
	if len(m.Commit)+len(m.Host)+len(m.Conditions)+len(m.Command) > 8192 {
		return problem(400, "measurement details may take at most 8192 bytes")
	}
	if m.Sequence != 0 || m.By != "" || !m.At.IsZero() {
		return problem(400, "the server sets the author, time and sequence")
	}
	return nil
}

func pinMeasurementFile(tx *Tx, id string, m *Measurement) error {
	if m.File == "" && m.FileVersion == 0 {
		return nil
	}
	f, hidden := tx.initiativeFile(id, m.File, m.FileVersion)
	if hidden || f.Version == 0 {
		return problem(404, "no such file or version %q", m.File)
	}
	m.FileVersion = f.Version
	return nil
}
