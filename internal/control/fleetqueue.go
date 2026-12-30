package control

import (
	"maps"
	"slices"
	"time"
)

// OpFleetQueue reads the FleetQueue. Its ID is the host to narrow it to, if
// any.
const OpFleetQueue = "fleet-queue"

const (
	// PassFresh is how old what the coordinator saw may be before it counts as
	// stale: several passes.
	PassFresh = 3 * time.Minute
	// queueRows bounds each list of a FleetQueue.
	queueRows = 50
)

// FleetQueue is one snapshot of what holds the fleet's capacity and what waits
// for it. Work, turns and queues are the records as they stand At. What only a
// host shows is as the coordinator last saw it, each with its own time: the
// read asks no host and decides nothing.
type FleetQueue struct {
	At   time.Time `json:"at"`
	Host string    `json:"host,omitempty"` // the host it is narrowed to
	Pass QueuePass `json:"pass"`
	// Tests says how much of the fleet reports the local gates its sessions
	// run: TestsReported, TestsPartial, or QueueUnavailable while no host does.
	Tests string `json:"tests"`
	// Every list is empty, never missing, when there is nothing to show.
	// Harnesses are the fleet's session caps; the rest is in the order things
	// go: hosts and sessions by name, Ready in start order, turns and queues in
	// their own.
	Harnesses    []HarnessUse   `json:"harnesses"`
	Hosts        []QueueHost    `json:"hosts"`
	Sessions     []QueueSession `json:"sessions"`
	Turns        []QueueTurn    `json:"turns"`
	Merges       []QueueWork    `json:"merges"`
	Integrations []QueueWork    `json:"integrations"`
	Ready        []QueueReady   `json:"ready"`
	Blocked      []QueueBlocked `json:"blocked"`
	// More counts the rows each list left out, by the list's name.
	More map[string]int `json:"more,omitempty"`
}

// The states of what a FleetQueue shows of the coordinator and of a host.
const (
	// QueueUnread is nothing seen since the server started.
	QueueUnread = "unread"
	QueueFresh  = "fresh"
	// QueueStale is seen longer than PassFresh ago.
	QueueStale = "stale"
	// QueueIdle is a coordinator with nothing to coordinate, which reads no
	// host.
	QueueIdle = "idle"
	// QueueUnreachable is a host the last pass could not read.
	QueueUnreachable = "unreachable"
	// QueueUnavailable is a signal nothing gives.
	QueueUnavailable = "unavailable"
)

// How far a host, or the fleet, reports the gates its sessions run. A host
// that no read has shown is QueueUnavailable.
const (
	TestsReported = "reported"
	TestsPartial  = "partial"
	// TestsUnsupported is a host whose engine is too old to.
	TestsUnsupported = "unsupported"
)

// QueuePass is how fresh the coordinator's part of a snapshot is.
type QueuePass struct {
	State string `json:"state"`
	// Ran is when the coordinator was last known to run, and Read when it last
	// read the hosts.
	Ran  time.Time `json:"ran,omitzero"`
	Read time.Time `json:"read,omitzero"`
}

// HostCapacity splits a host's slots as a pass charged them. Running, Reserved
// and Lent are charged and never overlap; with Free they make up Slots, unless
// more runs than the host has slots for. Parked sessions hold no slot.
type HostCapacity struct {
	Slots   int `json:"slots"`
	Running int `json:"running"`
	// Reserved are held for a session about to be woken or started, or by a
	// helper (Assist.Charged).
	Reserved int `json:"reserved"`
	// Lent run work on the slot of a session that waits for its checks.
	Lent       int `json:"lent"`
	Free       int `json:"free"`
	Parked     int `json:"parked"`
	HeavySlots int `json:"heavy_slots"`
	HeavyBusy  int `json:"heavy_busy"`
	HeavyFree  int `json:"heavy_free"`
	// Unsplit is set when the host did not show which sessions hold its slots:
	// Running then counts every slot it knew to be busy, Lent and Parked are
	// not known, and sessions with an unreadable record are in no count.
	Unsplit bool `json:"unsplit,omitempty"`
}

// HarnessUse is a harness's sessions on the hosts the pass could read, against
// its cap, which spans the fleet: those of an unreachable or Unsplit host may
// not be counted. Held
// is how much of the cap waits for a session to be woken.
type HarnessUse struct {
	Harness string `json:"harness"`
	Running int    `json:"running"`
	Cap     int    `json:"cap"`
	Held    int    `json:"held,omitempty"`
}

// PassCapacity is how one pass charged the fleet's slots. Waking are the
// attempts it reserved a slot to wake.
type PassCapacity struct {
	Hosts     map[string]HostCapacity
	Harnesses []HarnessUse
	Waking    map[string]bool
}

// HostSeen is a host as its last successful read showed it: its capacity,
// whether it reports its sessions' gates, and those it did, by run.
type HostSeen struct {
	At       time.Time
	Capacity HostCapacity
	Reports  bool
	Tests    map[string][]QueueTesting
}

// HostReason is what one host said to a task that did not start. Compatible is
// whether it could run the task once what Reason says has passed.
type HostReason struct {
	Host       string `json:"host"`
	Compatible bool   `json:"compatible"`
	Reason     string `json:"reason"`
}

// QueueHost is a host that is configured, or that work names. State is
// QueueFresh, QueueStale, QueueUnreachable or QueueUnread.
type QueueHost struct {
	Name  string `json:"name"`
	State string `json:"state"`
	// Read is when Capacity was seen: with any State but QueueFresh it is old
	// evidence. Capacity is missing when no read since the server started
	// showed it.
	Read     time.Time     `json:"read,omitzero"`
	Capacity *HostCapacity `json:"capacity,omitempty"`
	// Tests is TestsReported, TestsUnsupported or QueueUnavailable, as of Read.
	Tests string `json:"tests"`
	// Constraints are what keeps work off the host, or some of it.
	Constraints []string `json:"constraints"`
}

// QueueRef names the work a row is about and where it runs. Host is empty
// while it has none.
type QueueRef struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Title string `json:"title,omitempty"`
	Plan  string `json:"plan,omitempty"`
	Repo  string `json:"repo,omitempty"`
	Host  string `json:"host,omitempty"`
}

func (r QueueRef) on() string { return r.Host }

// queueRead is one FleetQueue being read.
type queueRead struct {
	tx    *Tx
	out   *FleetQueue
	pass  StatusPass
	facts summaryFacts
	// causes are what is stuck, by item, until a row of the item takes them.
	causes map[string][]QueueCause
	stuck  []string // the items of causes, in order
	repos  map[string]Item
}

// fleetQueue is the operator's one read of the fleet's queues. Calls out are
// taken a moment after its transaction fixed the records (merges).
func (s Service) fleetQueue(tx *Tx, a Actor, host string) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	calls := s.callsOut()
	q := queueRead{tx: tx, facts: s.newFacts(), causes: map[string][]QueueCause{}, repos: map[string]Item{},
		out: &FleetQueue{At: s.now(), Host: host, Tests: QueueUnavailable, Harnesses: []HarnessUse{}, More: map[string]int{}}}
	if s.StatusPass != nil {
		q.pass = s.StatusPass()
	}
	q.out.Harnesses = append(q.out.Harnesses, q.pass.Capacity.Harnesses...)
	q.readPass()
	new(WorkSummary).readQuestions(tx, q.facts)
	s.readSessions(tx, q.facts)
	q.readCauses()
	q.sessions()
	q.turns()
	q.merges(calls)
	q.integrations()
	q.waiting()
	q.hosts()
	if err := tx.Err(); err != nil {
		return Response{}, err
	}
	if host != "" && !slices.ContainsFunc(q.out.Hosts, func(h QueueHost) bool { return h.Name == host }) {
		if !q.pass.Fleet.At.IsZero() {
			return Response{}, problem(404, "unknown host %s: hosts.toml does not have it and no work names it", host)
		}
		// Before any read, no one can say that the host does not exist.
		q.out.Hosts = append(q.out.Hosts, QueueHost{Name: host, State: QueueUnread, Tests: QueueUnavailable, Constraints: []string{}})
	}
	q.bound()
	return Response{FleetQueue: q.out}, nil
}

func (q *queueRead) readPass() {
	p := &q.out.Pass
	p.Ran, p.Read = q.tx.PassAt(), q.pass.Fleet.At
	p.State = q.freshness(p.Read)
	if q.pass.Idle && len(q.tx.CoordinatedItems()) == 0 {
		p.State = QueueIdle
	}
}

// freshness is the state of what was seen at.
func (q *queueRead) freshness(at time.Time) string {
	switch {
	case at.IsZero():
		return QueueUnread
	case q.out.At.Sub(at) > PassFresh:
		return QueueStale
	}
	return QueueFresh
}

// hosts lists every host the last pass had, those the slot history knows
// before the first pass, and any other that a row names.
func (q *queueRead) hosts() {
	rows := map[string]QueueHost{}
	for _, h := range q.pass.Fleet.Hosts {
		rows[h.Name] = q.seenHost(h)
	}
	names := map[string]bool{}
	if q.pass.Fleet.At.IsZero() {
		for name := range q.tx.SlotsNow() {
			names[name] = true
		}
	}
	addHosts(names, q.out.Sessions)
	addHosts(names, q.out.Turns)
	addHosts(names, q.out.Merges)
	addHosts(names, q.out.Integrations)
	for name := range names {
		if _, ok := rows[name]; !ok && name != "" {
			rows[name] = QueueHost{Name: name, State: QueueUnread, Tests: QueueUnavailable}
		}
	}
	q.out.Hosts = []QueueHost{}
	for _, name := range slices.Sorted(maps.Keys(rows)) {
		h := rows[name]
		h.Constraints = append(q.holds(name), h.Constraints...)
		q.out.Hosts = append(q.out.Hosts, h)
	}
}

func addHosts[T interface{ on() string }](names map[string]bool, rows []T) {
	for _, r := range rows {
		names[r.on()] = true
	}
}

func (q *queueRead) hostState(h HostRow) string {
	if h.Unreachable != "" {
		return QueueUnreachable
	}
	return q.freshness(q.pass.Fleet.At)
}

// seenHost is h as the last pass saw it. An unreachable host keeps what its
// last successful read showed.
func (q *queueRead) seenHost(h HostRow) QueueHost {
	out := QueueHost{Name: h.Name, State: q.hostState(h), Tests: QueueUnavailable}
	if seen, ok := q.pass.Seen[h.Name]; ok {
		out.Read, out.Capacity, out.Tests = seen.At, &seen.Capacity, TestsUnsupported
		if seen.Reports {
			out.Tests = TestsReported
		}
	}
	add := func(why string) { out.Constraints = append(out.Constraints, Summary(why)) }
	if h.Unreachable != "" {
		add("unreachable: " + h.Unreachable)
		return out
	}
	if h.RunsError != "" {
		add("its session records cannot be read, so what holds its slots is unknown, and more may be busy: " + h.RunsError)
	}
	if h.Unready != "" {
		add("unready: " + h.Unready)
	}
	launch := q.pass.Launch[h.Name].Unlaunchable
	for _, name := range slices.Sorted(maps.Keys(launch)) {
		add("cannot launch " + name + ": " + launch[name])
	}
	for _, name := range h.SignedOut {
		add(name + " is signed out")
	}
	for _, u := range q.pass.Uses {
		if u.Host == h.Name {
			for _, name := range u.Limited {
				add(name + " is at a usage limit")
			}
		}
	}
	return out
}

// holds are what the records say keeps new sessions off host, as they stand
// now.
func (q *queueRead) holds(host string) []string {
	rec, out := q.tx.Host(host), []string{}
	switch {
	case rec.Paused && rec.PauseSubscriptionsOnly:
		out = append(out, "paused by "+rec.PausedBy()+" for subscription sessions")
	case rec.Paused:
		out = append(out, "paused by "+rec.PausedBy())
	}
	if rec.Upgrade != nil {
		out = append(out, "held for an upgrade")
	}
	if quiet := rec.QuietAt(q.out.At); quiet != nil {
		out = append(out, quiet.Text())
	}
	return out
}

// bound narrows every list to the host asked for, keeping rows that name none,
// and then to queueRows rows.
func (q *queueRead) bound() {
	o := q.out
	if o.Host != "" {
		o.Hosts = slices.DeleteFunc(o.Hosts, func(h QueueHost) bool { return h.Name != o.Host })
		o.Ready = slices.DeleteFunc(o.Ready, func(r QueueReady) bool { return !r.couldRunOn(o.Host) })
	}
	o.Tests = testCoverage(o.Hosts)
	o.Hosts = cut(o, "hosts", o.Hosts)
	o.Sessions = cut(o, "sessions", onHost(o, o.Sessions))
	o.Turns = cut(o, "turns", onHost(o, o.Turns))
	o.Merges = cut(o, "merges", onHost(o, o.Merges))
	o.Integrations = cut(o, "integrations", onHost(o, o.Integrations))
	o.Ready = cut(o, "ready", o.Ready)
	o.Blocked = cut(o, "blocked", o.Blocked)
}

func onHost[T interface{ on() string }](o *FleetQueue, rows []T) []T {
	if o.Host == "" {
		return rows
	}
	return slices.DeleteFunc(rows, func(r T) bool { return r.on() != "" && r.on() != o.Host })
}

func cut[T any](o *FleetQueue, name string, rows []T) []T {
	if len(rows) > queueRows {
		o.More[name] = len(rows) - queueRows
		return rows[:queueRows]
	}
	if rows == nil {
		return []T{}
	}
	return rows
}

// ref names item, on host.
func (q *queueRead) ref(item Item, host string) QueueRef {
	repo, ok := q.repos[item.Repo]
	if !ok {
		repo = q.tx.item(item.Repo)
		q.repos[item.Repo] = repo
	}
	return QueueRef{ID: item.ID, Name: WorkName(repo, item), Title: Summary(item.Title), Plan: item.Plan, Repo: repo.Slug, Host: host}
}
