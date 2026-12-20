package gate

import (
	"fmt"
	"math"
	"slices"
	"strings"
)

// problem is what is wrong with one row: the field, or none for the row as
// a whole, and why. The zero problem is a valid row.
type problem struct{ field, why string }

func rowError(n int, p problem) error {
	if p.why == "" {
		return nil
	}
	return &Error{Line: n, Field: p.field, Problem: p.why}
}

// first is the first of ps that is a problem.
func first(ps ...problem) problem {
	for _, p := range ps {
		if p.why != "" {
			return p
		}
	}
	return problem{}
}

func required(field, v string) problem {
	if strings.TrimSpace(v) == "" {
		return problem{field, "missing"}
	}
	return problem{}
}

func oneOf(field, v string, allowed ...string) problem {
	if !slices.Contains(allowed, v) {
		return problem{field, fmt.Sprintf("%q is not one of %s", v, strings.Join(allowed, ", "))}
	}
	return problem{}
}

func notNegative(field string, v float64) problem {
	if v < 0 {
		return problem{field, "negative"}
	}
	return problem{}
}

// seconds refuses a duration that is negative or over MaxSeconds.
func seconds(v float64) problem {
	if v > MaxSeconds {
		return problem{"seconds", fmt.Sprintf("over %d", MaxSeconds)}
	}
	return notNegative("seconds", v)
}

func result(v string) problem { return oneOf("result", v, Pass, Fail, Skip) }

func (r Run) check() problem {
	ps := []problem{required("run", r.Run), required("repo", r.Repo), required("host", r.Host), required("writer", r.Writer), result(r.Result),
		seconds(r.Seconds), notNegative("cpus", float64(r.CPUs)), notNegative("load1", r.Load1)}
	if r.Started.IsZero() {
		ps = append(ps, problem{"started", "missing"})
	}
	for _, p := range r.Top {
		ps = append(ps, required("top", p.Command), notNegative("top", p.CPU))
	}
	for _, u := range r.Unread {
		ps = append(ps, required("unread", u.Lane), required("unread", u.Path), required("unread", u.Reason))
	}
	if field, why := r.Rules.Problem(); why != "" {
		ps = append(ps, problem{"rules", field + ": " + why})
	}
	return first(ps...)
}

// Problem is the first rule set to a value no judge can use, with the
// rule's engine.toml key, or empty strings when every rule is usable.
func (r Rules) Problem() (key, why string) {
	for _, n := range []struct {
		key string
		v   *float64
	}{{"drift_percent", r.DriftPercent}, {"load_per_cpu_ceiling", r.LoadPerCPUCeiling}, {"peak_multiple", r.PeakMultiple}} {
		if n.v != nil && (*n.v <= 0 || math.IsNaN(*n.v) || math.IsInf(*n.v, 0)) {
			return n.key, "must be a finite number above 0"
		}
	}
	if r.HistoryRuns != nil && *r.HistoryRuns <= 0 {
		return "history_runs", "must be above 0"
	}
	for _, l := range r.Lanes {
		if strings.TrimSpace(l) == "" {
			return "lanes", "holds an empty lane name"
		}
	}
	return "", ""
}

func (l Lane) check() problem {
	return first(required("name", l.Name), seconds(l.Seconds), result(l.Result),
		oneOf("level", l.Level, LevelLane, LevelTests, LevelCoverage))
}

func (p Package) check() problem {
	return first(required("lane", p.Lane), required("name", p.Name), seconds(p.Seconds), result(p.Result))
}

func (p Package) key() string { return KindPackage + "\x00" + p.Lane + "\x00" + p.Name }

func (t Test) check() problem {
	return first(required("lane", t.Lane), required("name", t.Name), seconds(t.Seconds), result(t.Result))
}

func (t Test) key() string { return KindTest + "\x00" + t.Lane + "\x00" + t.Name }

func (c Coverage) check() problem {
	ps := []problem{required("lane", c.Lane), oneOf("scope", c.Scope, ScopeTotal, ScopePackage, ScopeFile),
		oneOf("unit", c.Unit, UnitStatements, UnitLines, UnitBranches),
		notNegative("covered", float64(c.Covered)), notNegative("total", float64(c.Total))}
	switch {
	case c.Scope == ScopeTotal && c.Name != "":
		ps = append(ps, problem{"name", "a total has no name"})
	case c.Scope != ScopeTotal:
		ps = append(ps, required("name", c.Name))
	}
	if c.Covered > c.Total {
		ps = append(ps, problem{"covered", fmt.Sprintf("%d is more than the total %d", c.Covered, c.Total)})
	}
	return first(ps...)
}

func (c Coverage) key() string {
	return strings.Join([]string{KindCoverage, c.Lane, c.Scope, c.Name, c.Unit}, "\x00")
}

// LaneSet is a run's lane set: its lanes' names, sorted and joined by
// commas.
func LaneSet(names []string) string {
	s := slices.Clone(names)
	slices.Sort(s)
	return strings.Join(s, ",")
}
