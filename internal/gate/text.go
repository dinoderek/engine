package gate

import (
	"fmt"
	"strings"
)

// Text is the judgement as one line: its verdict, its reasons in brackets,
// then its drift (DriftText), or "no drift".
func (j Judgement) Text() string {
	text := j.Verdict
	if len(j.Reasons) > 0 {
		text += " (" + strings.Join(j.Reasons, "; ") + ")"
	}
	if len(j.Drift) == 0 {
		return text + ", no drift"
	}
	return text + ", drift: " + DriftText(j.Drift)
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
