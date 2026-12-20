package gate

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

const (
	PackageTimes    = "package-rows"
	PackageCoverage = "package-coverage"
	UnknownScope    = "unknown-scope"
	ZeroTotal       = "zero-denominator"
	MixedUnits      = "mixed-units"
	DifferentScope  = "different-scope"
)

// Observation describes a passing total and the observed package set.
// The digest identifies a chart series. Comparisons use the actual names.
type Observation struct {
	Run      string    `json:"run"`
	Started  time.Time `json:"started"`
	Commit   string    `json:"commit,omitempty"`
	Dirty    bool      `json:"dirty,omitempty"`
	Lane     string    `json:"lane"`
	Unit     string    `json:"unit"`
	Covered  int       `json:"covered"`
	Total    int       `json:"total"`
	Percent  *float64  `json:"percent"`
	Evidence string    `json:"evidence,omitempty"`
	Scope    string    `json:"scope,omitempty"`
	Packages int       `json:"packages"`
	names    []string
}

type coverageKey struct{ lane, unit string }

// Observations uses timing membership first and falls back to package
// coverage of the measured unit. File rows never establish membership.
func Observations(run Run, rec *Record) []Observation {
	if rec == nil || run.Result != Pass {
		return nil
	}
	passing := map[string]bool{}
	for _, l := range rec.Lanes {
		passing[l.Name] = l.Result == Pass
	}
	sets := map[coverageKey][]string{}
	for _, p := range rec.Packages {
		k := coverageKey{p.Lane, ""}
		sets[k] = append(sets[k], p.Name)
	}
	for _, c := range rec.Coverage {
		if c.Scope == ScopePackage {
			k := coverageKey{c.Lane, c.Unit}
			sets[k] = append(sets[k], c.Name)
		}
	}
	for k, names := range sets {
		slices.Sort(names)
		sets[k] = slices.Compact(names)
	}
	var out []Observation
	for _, c := range rec.Coverage {
		if c.Scope != ScopeTotal || !passing[c.Lane] {
			continue
		}
		o := Observation{Run: run.Run, Started: run.Started, Commit: run.Commit, Dirty: run.Dirty, Lane: c.Lane, Unit: c.Unit, Covered: c.Covered, Total: c.Total}
		if c.Total > 0 {
			p := 100 * float64(c.Covered) / float64(c.Total)
			o.Percent = &p
		}
		o.names = sets[coverageKey{c.Lane, ""}]
		if len(o.names) > 0 {
			o.Evidence = PackageTimes
		} else if names := sets[coverageKey{c.Lane, c.Unit}]; len(names) > 0 {
			o.names = names
			o.Evidence = PackageCoverage
		}
		if len(o.names) > 0 {
			b, _ := json.Marshal(o.names)
			o.Scope = fmt.Sprintf("%x", sha256.Sum256(b))
			o.Packages = len(o.names)
		}
		out = append(out, o)
	}
	return out
}

func (o Observation) Gap() string {
	if o.Total == 0 {
		return ZeroTotal
	}
	if o.Evidence == "" {
		return UnknownScope
	}
	return ""
}

// Change compares a task total to a candidate from the same lane,
// subtracting unrounded percentages.
func (o Observation) Change(base Observation) (*float64, string) {
	switch {
	case o.Gap() != "":
		return nil, o.Gap()
	case o.Unit != base.Unit:
		return nil, MixedUnits
	case base.Evidence == "":
		return nil, UnknownScope
	case o.Evidence != base.Evidence || !slices.Equal(o.names, base.names):
		return nil, DifferentScope
	case base.Total == 0:
		return nil, ZeroTotal
	}
	d := *o.Percent - *base.Percent
	return &d, ""
}
