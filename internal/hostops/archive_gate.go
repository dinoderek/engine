package hostops

import (
	"fmt"
	"slices"

	"github.com/dinoderek/engine/internal/gatewrite"
	"github.com/dinoderek/engine/internal/session"
)

// GateRunDir is the archive's folder of the gate records the server did not
// take, each named <run id>.jsonl.
const GateRunDir = "gate-runs/"

// addUnsent adds the unsent gate records of the run rec: built in its
// worktree, and started after it spawned and before any later run in that
// worktree spawned, so never another attempt's. It adds them newest first,
// at most maxResultFiles of them and within the archive's other bounds. A
// host with no engine data directory keeps none.
func (a *Archived) addUnsent(d Deps, rec session.Record) {
	if rec.Worktree == "" || rec.Spawned.IsZero() {
		return
	}
	until, _ := session.NextSpawn(d.Home, rec)
	data, err := gatewrite.DataDir(d.Getenv, d.Home)
	if err != nil {
		return
	}
	u := gatewrite.UnsentIn(data)
	runs, err := u.Of(rec.Worktree, rec.Spawned, until)
	if err != nil {
		a.Unread = append(a.Unread, fmt.Sprintf("%s: %v", gatewrite.UnsentDir, err))
		return
	}
	slices.Reverse(runs)
	for i, run := range runs {
		if i == maxResultFiles {
			a.Skipped = append(a.Skipped, fmt.Sprintf("%s: more than %d unsent records; the %d oldest are left", GateRunDir, maxResultFiles, len(runs)-i))
			return
		}
		a.add(GateRunDir+run+".jsonl", u.Path(run), true) // one resent meanwhile is gone
	}
}
