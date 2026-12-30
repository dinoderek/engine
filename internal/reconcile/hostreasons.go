package reconcile

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/control"
)

// HostReasons is why each host does not start w, which placement left waiting:
// one entry a host, in host order, over every harness w could start with. A
// host w may not go to at all has none.
func (f Fleet) HostReasons(w Want) []control.HostReason {
	running := f.Running()
	names, _, err := f.harnesses(w, running)
	if err != nil {
		return nil
	}
	var out []control.HostReason
	for _, h := range f.Hosts {
		row := control.HostReason{Host: h.Name}
		var waits, lacks []string
		for _, name := range names {
			v := f.hostVerdict(w, h, name, f.reservedProbes)
			if h.Unreachable != "" && v.lack == h.unreadKey(w.APIKeyName) {
				// Once read it may have the key, so only what else it lacks counts.
				v = f.verdict(w, h, name, f.reservedProbes)
			}
			switch {
			case v.skip:
			case v.lack != "":
				lacks = append(lacks, v.lack)
			default:
				waits = append(waits, f.hostWait(w, h, name, v.wait, running))
			}
		}
		if row.Compatible = len(waits) > 0; !row.Compatible {
			waits = lacks
		}
		if len(waits) > 0 {
			slices.Sort(waits)
			row.Reason = strings.Join(slices.Compact(waits), "; ")
			out = append(out, row)
		}
	}
	return out
}

// hostWait is what w waits for on h, which could run it with harness: wait when
// its verdict gives one, else the slot or cap it lacks.
func (f Fleet) hostWait(w Want, h HostLoad, harness, wait string, running map[string]int) string {
	switch {
	case h.Unreachable != "":
		return "unreachable: " + h.Unreachable
	case wait != "":
		return wait
	case h.free().left(f.heavy(w)) < 1:
		return "no free " + slotKind(f.heavy(w))
	case running[harness] >= f.Caps[harness]:
		return fmt.Sprintf("%s has no session left under its cap", harness)
	}
	return "room opened after its turn: the next pass tries it"
}
