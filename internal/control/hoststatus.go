package control

import (
	"fmt"
	"slices"
	"time"
)

// HostStatus is the coordinator's latest read of the fleet: what the
// host-status op returns. At is zero until a pass has read the hosts.
type HostStatus struct {
	At    time.Time `json:"at,omitzero"`
	Hosts []HostRow `json:"hosts"`
	// Archive is the run archive's size, read from the server's records,
	// once it holds a file.
	Archive *ArchiveTotal `json:"archive,omitempty"`
}

// HostRow is one host of the latest pass, in hosts.toml. An unreachable host
// carries only what is declared or saved of it and why; the rest is unknown.
type HostRow struct {
	Name string `json:"name"`
	// Harnesses and Capabilities are what hosts.toml declares of the host.
	Harnesses    []string `json:"harnesses,omitempty"`
	Capabilities []string `json:"capabilities,omitempty"`
	// Paused is a pause: the host takes no new session. PausedBy says whose
	// it is, PausedByOperator or PausedByRecovery.
	Paused   bool   `json:"paused,omitempty"`
	PausedBy string `json:"paused_by,omitempty"`
	// PauseSubscriptionsOnly marks a pause that leaves named keys eligible.
	PauseSubscriptionsOnly bool `json:"pause_subscriptions_only,omitempty"`
	// Upgrade is an upgrade's hold: the host takes no new session until the
	// upgrade's setup of it passes.
	Upgrade *UpgradeHold `json:"upgrade_hold,omitempty"`
	// Quiet is the quiet hold in force when the row was asked for, not when
	// the pass read the host.
	Quiet       *QuietHold `json:"quiet_hold,omitempty"`
	Unreachable string     `json:"unreachable,omitempty"`
	// RunsError says why the host's run records could not be read: its
	// sessions are unknown.
	RunsError string `json:"runs_error,omitempty"`
	// Slots are how many sessions the host runs at once and how many more
	// it can start, with the heavy ones counted apart.
	Slots          int `json:"slots"`
	FreeSlots      int `json:"free_slots"`
	HeavySlots     int `json:"heavy_slots"`
	FreeHeavySlots int `json:"free_heavy_slots"`
	// Unready is why the host takes no session, when its tmux server's
	// working directory is gone.
	Unready string `json:"unready,omitempty"`
	// SignedOut names the harnesses the host says are signed out.
	SignedOut []string `json:"signed_out,omitempty"`
	// LaunchFaults says, by harness, why its pinned binary cannot be launched.
	LaunchFaults map[string]string `json:"launch_faults,omitempty"`
	Windows      []HostWindow      `json:"windows"`
	// Ended are the session windows that ended in an out-of-memory kill, as
	// the host's systemd recorded it.
	Ended   []HostEnded    `json:"ended,omitempty"`
	Quota   []HostQuota    `json:"quota,omitempty"`
	APIKeys []APIKeyStatus `json:"api_keys,omitempty"`
	// Readiness is the probe's answer for each repo asked about.
	Readiness []HostReadiness `json:"readiness,omitempty"`
}

// APIKeyStatus is the fleet's read of a host's named API key for one harness.
type APIKeyStatus struct {
	Name    string `json:"name"`
	Harness string `json:"harness"`
	Ready   bool   `json:"ready"`
	Reason  string `json:"reason,omitempty"`
}

// HostWindow is a window of the host's tmux session, and the attempt it
// runs, when one matches it.
type HostWindow struct {
	APIKeyRejected bool   `json:"api_key_rejected,omitempty"`
	APIKeyName     string `json:"api_key_name,omitempty"`
	Name           string `json:"name"`
	Alive          bool   `json:"alive"`
	Harness        string `json:"harness,omitempty"`
	// State is working, waiting or limited, from the harness; empty is unknown.
	State   string `json:"state,omitempty"`
	Item    string `json:"item,omitempty"`
	Attempt string `json:"attempt,omitempty"`
}

// HostEnded is a session window that ended after systemd recorded the
// kernel's OOM kill in its scope, and the attempt it ran, when one matches.
type HostEnded struct {
	Name string `json:"name"`
	// Result is the scope's systemd result, oom-kill.
	Result string `json:"result"`
	// MemoryPeak is the most memory the scope held, in bytes; zero is unknown.
	MemoryPeak int64  `json:"memory_peak,omitempty"`
	Item       string `json:"item,omitempty"`
	Attempt    string `json:"attempt,omitempty"`
}

// HostQuota is one usage window of one harness: the share used and when it
// resets, in epoch seconds. Window is placement's key for it, not its length:
// that is Minutes, zero when the harness reported none.
type HostQuota struct {
	Harness  string  `json:"harness"`
	Window   string  `json:"window"`
	Minutes  int64   `json:"minutes,omitempty"`
	Used     float64 `json:"used"`
	ResetsAt int64   `json:"resets_at"`
}

// Length names the window by the length its harness reported, and is empty
// when it reported none.
func (q HostQuota) Length() string {
	const hour, day = 60, 24 * 60
	switch m := q.Minutes; {
	case m <= 0:
		return ""
	case m == 7*day:
		return "weekly"
	case m == day:
		return "daily"
	case m%day == 0:
		return fmt.Sprintf("%d-day", m/day)
	case m%hour == 0:
		return fmt.Sprintf("%d-hour", m/hour)
	default:
		return fmt.Sprintf("%d-minute", m)
	}
}

// HostReadiness is a host's readiness for one repo. State is ready, unready
// or unknown; Detail names the failed checks, or why the probe could not run.
type HostReadiness struct {
	Repo   string `json:"repo"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
}

// hostStatus is the host-status op: an operator-only read of the cached
// pass, so a request never contacts a host.
func (s Service) hostStatus(tx *Tx, a Actor) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	out := HostStatus{Hosts: []HostRow{}}
	if s.Hosts != nil {
		out = s.Hosts()
		out.Hosts = slices.Clone(out.Hosts)
		for i := range out.Hosts {
			out.Hosts[i].Quiet = tx.Host(out.Hosts[i].Name).QuietAt(s.now())
		}
	}
	if total := tx.ArchiveTotal(); total.Files > 0 {
		out.Archive = &total
	}
	return Response{Fleet: &out}, tx.Err()
}
