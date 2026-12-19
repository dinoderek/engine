package reconcile

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
)

// DeathProbe runs probe d.Probe on d's target from what v holds: the run
// record of a dead item's attempt, as its host listed it this pass, or a
// host's status. Neither calls a host.
func (v View) DeathProbe(d Decision) recovery.ProbeResult {
	r := recovery.ProbeResult{Name: d.Probe, Target: d.Target.ID, At: v.Now}
	switch d.Probe {
	case recovery.RunRecord:
		v.runRecordProbe(&r)
	case recovery.HostStatus:
		v.hostStatusProbe(&r)
	default:
		r.Untrusted = fmt.Sprintf("the death class runs no %s probe", d.Probe)
	}
	return r
}

// runRecordProbe fills r, a run-record probe of item r.Target, with its
// current attempt's run as its host listed it this pass.
func (v View) runRecordProbe(r *recovery.ProbeResult) {
	it, ok := v.recoveryItem(r.Target)
	at := it.Current
	h, read := v.Fleet.Host(at.Host)
	switch {
	case !ok || at.ID == "":
		r.Untrusted = r.Target + " has no execution"
		return
	case !read:
		r.Untrusted = "host " + at.Host + " is not in hosts.toml"
		return
	case h.Unreachable != "":
		r.Untrusted = "host " + at.Host + " was unreachable this pass: " + h.Unreachable
		return
	}
	i := slices.IndexFunc(h.Status.Runs, func(run hostops.Run) bool { return run.Record.RunID == at.RunID && at.RunID != "" })
	if i < 0 {
		r.Untrusted = fmt.Sprintf("host %s lists no run %s: it lists each session's newest run only", at.Host, at.RunID)
		return
	}
	r.OK, r.Untrusted = true, runText(h.Status, h.Status.Runs[i])
}

// runText says what host status st shows of run: its window, whether it
// died of an OOM kill or at a usage limit, and how much pane log it kept.
func runText(st hostops.Status, run hostops.Run) string {
	parts := []string{fmt.Sprintf("run %s of %s on %s", run.Record.RunID, run.Record.Harness, run.Record.Host)}
	i := slices.IndexFunc(st.Windows, func(w hostops.Window) bool { return w.Name == run.Name })
	switch {
	case i < 0:
		parts = append(parts, "its window is gone")
	case st.Windows[i].Alive:
		parts = append(parts, "its window is live")
	case st.Windows[i].ExitCode != nil:
		parts = append(parts, fmt.Sprintf("its window's command exited with code %d", *st.Windows[i].ExitCode))
	default:
		parts = append(parts, "its window's command ended on a signal")
	}
	switch {
	case run.OOM != nil && run.OOM.MemoryPeak > 0:
		parts = append(parts, "OOM kill (memory peak "+control.MemorySize(run.OOM.MemoryPeak)+")")
	case run.OOM != nil:
		parts = append(parts, "OOM kill")
	}
	if run.Limit != nil {
		parts = append(parts, "usage limit marker set")
	}
	parts = append(parts, fmt.Sprintf("%d pane log lines kept", strings.Count(run.PaneTail, "\n")))
	return strings.Join(parts, "; ")
}
