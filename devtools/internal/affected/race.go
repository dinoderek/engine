package affected

import (
	"slices"

	"github.com/dinoderek/engine/devtools/internal/lanes"
)

// Race names the optional race detector lane.
const Race = "race"

// AddRace gives an explicit race request the same package scope as unit.
// An empty package list can mean either all packages or no Go work.
func (s Selection) AddRace(registry []lanes.Lane) Selection {
	if !slices.ContainsFunc(s.Lanes, func(l lanes.Lane) bool { return l.Name == "unit" }) {
		return s
	}
	for _, l := range registry {
		if l.Name == Race && l.Gate == "extra" {
			if len(s.Packages) > 0 {
				l.Command = narrow(l.Command, s.Packages)
			}
			s.Lanes = append(slices.Clone(s.Lanes), l)
			break
		}
	}
	return s
}
