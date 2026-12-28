package controlrun

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/session"
)

// HostBoard keeps the fleet as the coordinator's latest pass read it, for the
// host-status op. A request reads only the board, never a host. It starts
// empty with the server and holds no more than one pass.
type HostBoard struct {
	Now func() time.Time

	mu    sync.Mutex
	last  control.HostStatus
	pass  control.StatusPass
	waits map[string]map[string]placementWait
}

// placementWait is why a pass did not start a task, as of version.
type placementWait struct {
	version int
	reason  string
}

// Record replaces the board with a pass's fleet reads: each host's status,
// the attempts running in its windows and its readiness. A nil board or
// readiness records without it.
func (b *HostBoard) Record(tx *control.Tx, fleet reconcile.Fleet, ready *Readiness) {
	if b == nil {
		return
	}
	now := time.Now()
	if b.Now != nil {
		now = b.Now()
	}
	snap := control.HostStatus{At: now.UTC(), Hosts: make([]control.HostRow, 0, len(fleet.Hosts))}
	attempts := tx.ActiveAttempts()
	for _, h := range fleet.Hosts {
		row := hostRow(tx, attempts, h)
		if ready != nil {
			row.Readiness = ready.Report(h.Name)
		}
		snap.Hosts = append(snap.Hosts, row)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.last = snap
}

// RecordWaits collects why v's ready tasks did not start across the plan's
// dispatch turns.
func (b *HostBoard) RecordWaits(v reconcile.View, waiting []reconcile.Waiting, later bool) {
	if b == nil {
		return
	}
	reasons := map[string]string{}
	for _, w := range waiting {
		reasons[w.Want.ID] = w.Reason
	}
	waits := make(map[string]placementWait, len(reasons))
	for _, t := range v.Tasks {
		if reason := reasons[t.ID]; reason != "" {
			waits[t.ID] = placementWait{version: t.Version, reason: reason}
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if later {
		maps.Copy(waits, b.waits[v.Root.ID])
	}
	if len(waits) == 0 {
		delete(b.waits, v.Root.ID)
		return
	}
	if b.waits == nil {
		b.waits = map[string]map[string]placementWait{}
	}
	b.waits[v.Root.ID] = waits
}

// PlacementWait is why the latest pass did not start item, empty when it did,
// when item is not ready, or when it changed since.
func (b *HostBoard) PlacementWait(item control.Item) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	wait := b.waits[item.Plan][item.ID]
	if wait.version != item.Version {
		return ""
	}
	return wait.reason
}

// Status is the latest pass's fleet; before any pass it has no hosts.
func (b *HostBoard) Status() control.HostStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.last
	if out.Hosts == nil {
		out.Hosts = []control.HostRow{}
	}
	return out
}

func hostRow(tx *control.Tx, attempts []control.Attempt, h reconcile.HostLoad) control.HostRow {
	host := tx.Host(h.Name)
	row := control.HostRow{Name: h.Name, Harnesses: h.Harnesses, Capabilities: h.Capabilities, Paused: host.Paused, PausedBy: host.PausedBy(), PauseSubscriptionsOnly: host.PauseSubscriptionsOnly, Upgrade: host.Upgrade, Windows: []control.HostWindow{}}
	if h.Unreachable != "" {
		row.Unreachable = h.Unreachable
		return row
	}
	s := h.Status
	row.RunsError = s.RunsError
	for _, k := range s.APIKeys {
		row.APIKeys = append(row.APIKeys, control.APIKeyStatus(k))
	}
	row.Slots, row.FreeSlots, row.HeavySlots, row.FreeHeavySlots = s.Slots, s.FreeSlots, s.HeavySlots, s.FreeHeavySlots
	row.Unready, row.SignedOut, row.LaunchFaults = h.Unready(), s.SignedOut, s.Unlaunchable
	harness := map[string]string{}
	for _, r := range s.Runs {
		harness[r.Name] = r.Record.Harness
	}
	for _, w := range s.Windows {
		row.Windows = append(row.Windows, hostWindow(tx, attempts, h.Name, w, harness[w.Name]))
	}
	row.Ended = hostEnded(tx, h.Name, s.Runs)
	for name, q := range s.Quota {
		for window, u := range q.Windows {
			row.Quota = append(row.Quota, control.HostQuota{Harness: cmpHarness(name, q.Harness), Window: window, Minutes: u.Minutes, Used: u.Used, ResetsAt: u.ResetsAt})
		}
	}
	slices.SortFunc(row.Quota, func(x, y control.HostQuota) int {
		return strings.Compare(x.Harness+"/"+x.Window, y.Harness+"/"+y.Window)
	})
	return row
}

// hostEnded are the runs that ended in an OOM kill, in name order, each with
// the attempt on host that ran it while its task is unfinished.
func hostEnded(tx *control.Tx, host string, runs []hostops.Run) []control.HostEnded {
	var out []control.HostEnded
	var attempts []control.Attempt
	for _, r := range runs {
		if r.OOM == nil {
			continue
		}
		if attempts == nil {
			attempts = tx.SessionAttempts()
		}
		e := control.HostEnded{Name: r.Name, Result: r.OOM.Result, MemoryPeak: r.OOM.MemoryPeak}
		for _, at := range attempts {
			if at.Host == host && at.RunID == r.Record.RunID {
				e.Item, e.Attempt = at.Item, at.ID
				break
			}
		}
		out = append(out, e)
	}
	return out
}

// cmpHarness names a quota's harness: the reading's own, else its key.
func cmpHarness(key, own string) string {
	if own != "" {
		return own
	}
	return key
}

// hostWindow is a window with the active attempt that runs in it: the one on
// this host with the window's id and its session's name, since tmux reuses
// window ids after a restart.
func hostWindow(tx *control.Tx, attempts []control.Attempt, host string, w hostops.Window, runHarness string) control.HostWindow {
	out := control.HostWindow{Name: w.Name, APIKeyRejected: w.KeyAuth == session.KeyAuthRejected, Alive: w.Alive, Harness: w.Harness, State: w.State, APIKeyName: w.APIKeyName}
	if out.Harness == "" {
		out.Harness = runHarness
	}
	for _, at := range attempts {
		item, _ := tx.Item(at.Item)
		repo, _ := tx.Item(item.Repo)
		if at.Host == host && at.Window == w.ID && w.Name == sessionName(repo.Slug, control.Number(item.ID)) {
			out.Item, out.Attempt, out.APIKeyName = item.ID, at.ID, at.APIKeyName
			out.APIKeyRejected = at.APIKeyName != "" && keyRejected(at.APIKeyRejected, w.KeyAuth)
			break
		}
	}
	return out
}

// Report is the host's readiness for each repo asked about, by repo name.
func (r *Readiness) Report(host string) []control.HostReadiness {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []control.HostReadiness
	for key, e := range r.entries {
		if key.host != host {
			continue
		}
		row := control.HostReadiness{Repo: e.slug, State: "unknown"}
		switch {
		case e.answered != r.gens[host]:
			// An answer of an earlier generation waits for the next probe.
		case e.err != "":
			row.State, row.Detail = "unready", "its readiness probe could not run: "+e.err
		case e.result != nil && len(e.result.Failed()) > 0:
			row.State, row.Detail = "unready", unready(*e.result)
		case e.result != nil:
			row.State = "ready"
		}
		out = append(out, row)
	}
	slices.SortFunc(out, func(x, y control.HostReadiness) int { return strings.Compare(x.Repo, y.Repo) })
	return out
}
