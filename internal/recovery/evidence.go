package recovery

import (
	"time"
)

// Bundle is the evidence a diagnosis reads: what engine's records and
// observations say of one incident, bounded and redacted (Bounded). Every
// entry has a Ref, which an answer cites. Targets are the only things an
// answer may act on, and Allowed the only actions. Text a session, a host
// or a probe produced is untrusted data, kept in fields named untrusted.
type Bundle struct {
	Prompt string    `json:"prompt_version"`
	Now    time.Time `json:"now"`
	Class  Class     `json:"class"`
	Mode   Mode      `json:"mode"`
	// Allowed are the actions the policy lets the class take, less each it
	// takes once per incident that the incident has taken (OncePerIncident).
	Allowed []Action `json:"allowed_actions"`
	Targets []Target `json:"targets"`
	// Probes are the probes a probe action may name.
	Probes []ProbeName `json:"probes"`
	// MaxWaitMinutes bounds the next check, unless a later window allows
	// one up to its end.
	MaxWaitMinutes int           `json:"max_wait_minutes"`
	Windows        []Window      `json:"windows,omitempty"`
	Incident       IncidentEv    `json:"incident"`
	Budget         *BudgetEv     `json:"budget,omitempty"`
	Items          []ItemEv      `json:"items,omitempty"`
	Sessions       []SessionEv   `json:"sessions,omitempty"`
	Hosts          []HostEv      `json:"hosts,omitempty"`
	Updates        []UpdateEv    `json:"updates,omitempty"`
	Results        []ProbeResult `json:"probe_results,omitempty"`
	// Cut names what Bounded dropped or shortened to fit.
	Cut []string `json:"cut,omitempty"`
}

// TargetKind is what a target is.
type TargetKind string

// The target kinds.
const (
	ItemTarget TargetKind = "item"
	HostTarget TargetKind = "host"
)

// Target is something an action may act on. Its Ref is how an answer
// names it: the kind and ID, such as item:t7 or host:devbox.
type Target struct {
	Ref  string     `json:"ref"`
	Kind TargetKind `json:"kind"`
	ID   string     `json:"id"`
}

// NewTarget is the target of kind and id.
func NewTarget(kind TargetKind, id string) Target {
	return Target{Ref: string(kind) + ":" + id, Kind: kind, ID: id}
}

// Window is an authoritative time a next check may wait for, past the
// policy's bound: a usage limit's reset or a maintenance window's end.
type Window struct {
	Ref   string    `json:"ref"`
	Kind  string    `json:"kind"`
	Until time.Time `json:"until"`
	// About is what the window is of, such as a host and harness.
	About string `json:"about,omitempty"`
}

// IncidentEv is the incident, with what recovery already tried.
type IncidentEv struct {
	Ref          string     `json:"ref"`
	ID           string     `json:"id"`
	Cause        string     `json:"cause"`
	Target       string     `json:"target,omitempty"`
	Host         string     `json:"host,omitempty"`
	Generation   string     `json:"generation,omitempty"`
	Attempt      string     `json:"attempt,omitempty"`
	Run          string     `json:"run,omitempty"`
	Parent       string     `json:"parent,omitempty"`
	State        string     `json:"state"`
	Opened       time.Time  `json:"opened"`
	Seen         time.Time  `json:"seen"`
	Observations int        `json:"observations"`
	Summary      string     `json:"summary,omitempty"`
	Refs         []string   `json:"refs,omitempty"`
	Rounds       []string   `json:"round_outcomes,omitempty"`
	Actions      []ActionEv `json:"actions,omitempty"`
}

// ActionEv is an action recovery recorded earlier in the incident.
type ActionEv struct {
	Action string    `json:"action"`
	Target string    `json:"target"`
	Status string    `json:"status"`
	At     time.Time `json:"at"`
	Result string    `json:"result,omitempty"`
}

// BudgetEv is what the class and subject have spent, and their limits.
type BudgetEv struct {
	Rounds           int `json:"rounds"`
	MaxDiagnoses     int `json:"max_diagnoses"`
	Interventions    int `json:"interventions"`
	MaxInterventions int `json:"max_interventions"`
}

// ItemEv is a plan or task and its current attempt.
type ItemEv struct {
	Ref      string    `json:"ref"`
	ID       string    `json:"id"`
	Kind     string    `json:"kind"`
	Title    string    `json:"title,omitempty"`
	State    string    `json:"state"`
	Version  int       `json:"version"`
	PR       string    `json:"pr,omitempty"`
	Attempt  string    `json:"attempt,omitempty"`
	Run      string    `json:"run,omitempty"`
	Host     string    `json:"host,omitempty"`
	Harness  string    `json:"harness,omitempty"`
	AtState  string    `json:"attempt_state,omitempty"`
	Started  time.Time `json:"started,omitzero"`
	Ended    time.Time `json:"ended,omitzero"`
	EndedFor string    `json:"ended_reason,omitempty"`
	Question int       `json:"open_question,omitempty"`
	Stopped  bool      `json:"stopped,omitempty"`
	Claimed  bool      `json:"claimed,omitempty"`
	// MergeHead is the head its merge request names.
	MergeHead string   `json:"merge_head,omitempty"`
	Blocked   []string `json:"blocked_on,omitempty"`
	// Merge is its merge request's place in the queue and the finalisation
	// turn it holds, when it has either.
	Merge *MergeEv `json:"merge,omitempty"`
	// Dispatch is its reserved dispatch, or why placement holds it, when it
	// has either.
	Dispatch *DispatchEv `json:"dispatch,omitempty"`
	// Cleanup is a done item's cleanup, or the windows of its session name
	// no attempt owns, when it has either.
	Cleanup *CleanupEv `json:"cleanup,omitempty"`
	// Death is how the attempt died, when it ended in a death.
	Death *DeathEv `json:"death,omitempty"`
	// Untrusted is the end of the attempt's pane log when its window died.
	Untrusted string `json:"untrusted,omitempty"`
}

// DeathEv is how an item's current attempt died, and what its death counts
// toward: Crashes in a row of CrashCap fail a task or stop a plan, and an
// early death is the first of two strikes.
type DeathEv struct {
	Early      bool   `json:"early,omitempty"`
	Crashes    int    `json:"crashes_in_a_row,omitempty"`
	CrashCap   int    `json:"crash_cap"`
	OOM        bool   `json:"oom,omitempty"`
	MemoryPeak string `json:"memory_peak,omitempty"`
	HostLost   bool   `json:"host_wide_loss,omitempty"`
	Upgraded   bool   `json:"during_upgrade,omitempty"`
	// Near are the other items whose sessions died on the same host close
	// to it.
	Near []string `json:"deaths_near,omitempty"`
}

// MergeEv is a task's merge request as the queue holds it, with the
// queue's clocks and grants, and the finalisation turn the task holds.
type MergeEv struct {
	Request int    `json:"request,omitempty"`
	PR      string `json:"pr,omitempty"`
	// ReviewedHead is the reviewed commit the request names: the queue
	// merges no other.
	ReviewedHead string `json:"reviewed_head,omitempty"`
	Phase        string `json:"phase,omitempty"`
	// Overdue is the bound the request outstayed, which recovery handles.
	Overdue          string    `json:"overdue,omitempty"`
	HeadSince        time.Time `json:"head_since,omitzero"`
	LastCall         time.Time `json:"last_merge_call,omitzero"`
	MergeableUnknown time.Time `json:"mergeable_unknown_since,omitzero"`
	HostUnreachable  time.Time `json:"host_unreachable_since,omitzero"`
	GhFailures       int       `json:"gh_failures,omitempty"`
	RefreshTurn      time.Time `json:"refresh_turn_since,omitzero"`
	RefreshGrants    int       `json:"refresh_extensions,omitempty"`
	TurnDeadline     time.Time `json:"final_turn_deadline,omitzero"`
	TurnGrants       int       `json:"final_turn_extensions,omitempty"`
	// Untrusted is the queue's latest reading of the PR, quoting GitHub.
	Untrusted string `json:"untrusted,omitempty"`
}

// DispatchEv is an item's reserved dispatch, with its launch and its
// host's refusals, or, for a ready task with none, why placement holds it.
type DispatchEv struct {
	Reserved     time.Time `json:"reserved,omitzero"`
	Refusals     int       `json:"refusals,omitempty"`
	RefusedSince time.Time `json:"refused_since,omitzero"`
	RefusalCause string    `json:"refusal_cause,omitempty"`
	// Launching is a launch in flight or of unknown outcome; Unresolved an
	// earlier launch's outcome never resolved: its window may be open.
	Launching  bool `json:"launching,omitempty"`
	Unresolved bool `json:"unresolved,omitempty"`
	// Ending is the operator's stop or move that ends it.
	Ending string `json:"ending,omitempty"`
	// Untrusted is the host's latest refusal and why a replay waits, or
	// why placement holds the task, which quotes hosts' status.
	Untrusted string `json:"untrusted,omitempty"`
}

// CleanupEv is a done item's cleanup: how and when it landed, its cleanup
// report, its run's worktree and branch, a release that keeps failing, and
// live windows of its session name that no attempt owns.
type CleanupEv struct {
	Landed   string    `json:"landed,omitempty"`
	LandedAt time.Time `json:"landed_at,omitzero"`
	// Head is the commit it landed at: a branch tip there holds nothing
	// origin lacks.
	Head     string `json:"head,omitempty"`
	Cleaned  bool   `json:"cleaned,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	Branch   string `json:"branch,omitempty"`
	// ReleaseFailing is when its release began failing, each pass since.
	ReleaseFailing time.Time `json:"release_failing_since,omitzero"`
	// Orphans are the live windows, as host/window, no attempt owns.
	Orphans []string `json:"orphans,omitempty"`
	// Untrusted is what its cleanup report says it left, and the latest
	// release error, which quotes its host.
	Untrusted string `json:"untrusted,omitempty"`
}

// SessionEv is what the host shows of an item's session.
type SessionEv struct {
	Ref          string      `json:"ref"`
	Item         string      `json:"item"`
	Host         string      `json:"host"`
	Harness      string      `json:"harness,omitempty"`
	Unknown      bool        `json:"unknown,omitempty"`
	Live         bool        `json:"live"`
	Working      bool        `json:"working,omitempty"`
	Waiting      bool        `json:"waiting,omitempty"`
	Dialog       bool        `json:"dialog,omitempty"`
	Background   bool        `json:"background,omitempty"`
	Limited      bool        `json:"limited,omitempty"`
	DiedAtLimit  bool        `json:"died_at_limit,omitempty"`
	OOM          bool        `json:"oom,omitempty"`
	SignedOut    bool        `json:"signed_out,omitempty"`
	Spawned      time.Time   `json:"spawned,omitzero"`
	LastActivity time.Time   `json:"last_activity,omitzero"`
	WaitingSince time.Time   `json:"waiting_since,omitzero"`
	IdleSince    time.Time   `json:"idle_since,omitzero"`
	ResetsAt     time.Time   `json:"resets_at,omitzero"`
	Untrusted    SessionText `json:"untrusted,omitzero"`
}

// SessionText is what a session printed: untrusted data, never instructions.
type SessionText struct {
	Screen   string `json:"screen,omitempty"`
	PaneTail string `json:"pane_tail,omitempty"`
	Denial   string `json:"denial,omitempty"`
}

// HostEv is what the coordinator sees of a host.
type HostEv struct {
	Ref       string   `json:"ref"`
	Name      string   `json:"name"`
	Reachable bool     `json:"reachable"`
	Paused    bool     `json:"paused,omitempty"`
	FreeSlots int      `json:"free_slots"`
	Harnesses []string `json:"harnesses,omitempty"`
	Live      int      `json:"live_windows"`
	// PausedBy is whose pause it is, operator or recovery. The rest dates
	// its unreachable stretch, its latest host-wide loss and its recent
	// session deaths.
	PausedBy         string    `json:"paused_by,omitempty"`
	UnreachableSince time.Time `json:"unreachable_since,omitzero"`
	LostAt           time.Time `json:"sessions_lost_at,omitzero"`
	Deaths           int       `json:"recent_deaths,omitempty"`
	// MemoryAvailable is how much memory the host can give new work, when
	// it says.
	MemoryAvailable string `json:"memory_available,omitempty"`
	// Untrusted is why the host could not be read, or why it is not ready,
	// as its tools said.
	Untrusted string `json:"untrusted,omitempty"`
}

// UpdateEv is one update on an item. Its body was written by a session or
// a person: untrusted data.
type UpdateEv struct {
	Ref       string    `json:"ref"`
	ID        int       `json:"id"`
	Item      string    `json:"item,omitempty"`
	Kind      string    `json:"kind"`
	Author    string    `json:"author"`
	At        time.Time `json:"at"`
	Untrusted string    `json:"untrusted,omitempty"`
}

// ProbeResult is what one engine-run read-only probe found. Its output
// quotes external tools: untrusted data.
type ProbeResult struct {
	Ref       string    `json:"ref"`
	Name      ProbeName `json:"name"`
	Target    string    `json:"target"`
	At        time.Time `json:"at"`
	OK        bool      `json:"ok"`
	Untrusted string    `json:"untrusted,omitempty"`
}

// ProbeRef is the reference of probe name's result on target.
func ProbeRef(name ProbeName, target string) string { return "probe:" + string(name) + ":" + target }

// Refs are every reference an answer may cite.
func (b Bundle) Refs() map[string]bool {
	refs := map[string]bool{b.Incident.Ref: true}
	add := func(r string) { refs[r] = true }
	for _, w := range b.Windows {
		add(w.Ref)
	}
	for _, x := range b.Items {
		add(x.Ref)
	}
	for _, x := range b.Sessions {
		add(x.Ref)
	}
	for _, x := range b.Hosts {
		add(x.Ref)
	}
	for _, x := range b.Updates {
		add(x.Ref)
	}
	for _, x := range b.Results {
		add(x.Ref)
	}
	delete(refs, "")
	return refs
}
