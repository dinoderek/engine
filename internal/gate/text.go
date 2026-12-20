package gate

import (
	"fmt"
	"strings"
)

// Text reports drift and the available load measurements.
func (j Judgement) Text(load *Load, overlaps int) string {
	text := "no drift"
	if len(j.Drift) > 0 {
		text = "drift: " + DriftText(j.Drift)
	} else if j.Baseline < Defaults().MinHistory {
		text += fmt.Sprintf(" (%d baseline runs)", j.Baseline)
	}
	if load != nil {
		var figures []string
		if load.End != nil {
			figures = append(figures, fmt.Sprintf("%.2f per CPU at peak", load.Peak))
		}
		if load.Baseline != nil {
			figures = append(figures, fmt.Sprintf("%.2f at the start", load.Baseline.PerCPU()))
		}
		if len(figures) > 0 {
			text += "; load " + strings.Join(figures, ", ")
		}
	}
	if overlaps > 0 {
		text += fmt.Sprintf("; beside %d other gate run(s)", overlaps)
	}
	return text
}

// DriftText is each drift as "<kind> [<lane>/<name>] <change>%", joined by
// commas: the run's names nothing, a lane's its name, a package's or
// test's its lane and name.
func DriftText(drift []Drift) string {
	parts := make([]string, len(drift))
	for i, d := range drift {
		fields := []string{d.Kind}
		switch {
		case d.Lane != "":
			fields = append(fields, d.Lane+"/"+d.Name)
		case d.Name != "":
			fields = append(fields, d.Name)
		}
		parts[i] = strings.Join(append(fields, fmt.Sprintf("%+.0f%%", 100*d.Change())), " ")
	}
	return strings.Join(parts, ", ")
}
