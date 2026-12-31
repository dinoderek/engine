package control

import (
	"cmp"
	"time"
)

const OpStatus = "status"

type StatusPass struct {
	Launch map[string]StatusLaunch
	Fleet  HostStatus
	Uses   []SlotUse
	Waits  []StatusWait
	// HeldBack are the tasks the pass kept from placement, each with why.
	HeldBack []StatusWait
	// Capacity is how the pass charged the fleet's slots, and Seen what each
	// host's last successful read showed of them. Idle is set while nothing is
	// coordinated: no host has been read since.
	Capacity PassCapacity
	Seen     map[string]HostSeen
	Idle     bool
}

type StatusWait struct {
	Usable  int    `json:"usable"`
	ID      string `json:"id"`
	Version int    `json:"-"`
	Title   string `json:"title"`
	Reason  string `json:"reason"`
	// Hosts is what each host said to the task, for the fleet queue.
	Hosts []HostReason `json:"-"`
}

type StatusReport struct {
	At       time.Time     `json:"at"`
	HostsAt  time.Time     `json:"hosts_at,omitzero"`
	Hosts    []StatusHost  `json:"hosts"`
	Sessions int           `json:"sessions"`
	Running  []SummaryPlan `json:"running"`
	Stuck    []Stuck       `json:"stuck"`
	// Waiting are the rounds that wait for the operator, never among Stuck.
	Waiting []WaitingRound `json:"waiting"`
	Next    []StatusWait   `json:"next"`
	More    int            `json:"more"`
}

// StatusLaunch describes the current binaries independently of past notices.
type StatusLaunch struct {
	Unlaunchable map[string]string `json:"unlaunchable,omitempty"`
	Broken       bool              `json:"broken,omitempty"`
}

type StatusHost struct {
	StatusLaunch
	HeavyBusy int `json:"heavy_busy"`
	HostRow
	Limited  []string       `json:"limited,omitempty"`
	Idle     *SlotIdle      `json:"idle,omitempty"`
	Sessions map[string]int `json:"sessions,omitempty"`
	Log      []*UpdateRef   `json:"log,omitempty"`
}

func (s Service) readStatus(tx *Tx, a Actor) (Response, error) {
	if err := operator(a); err != nil {
		return Response{}, err
	}
	r := StatusReport{At: s.now(), Next: []StatusWait{}, Hosts: []StatusHost{}}
	r.Stuck = StuckItems(tx, r.At)
	summary, f := s.summary(tx, r.Stuck, true)
	r.Running, r.Waiting = summary.Running, summary.Waiting
	for _, p := range r.Running {
		r.Sessions += len(p.Sessions)
	}
	if s.StatusPass != nil {
		pass := s.StatusPass()
		r.readHosts(tx, pass)
		r.readNext(tx, pass.Waits, f.asked)
	}
	return Response{Status: &r}, tx.Err()
}

func (r *StatusReport) readNext(tx *Tx, waits []StatusWait, asked map[string]int) {
	for _, w := range waits {
		t, ok := tx.Item(w.ID)
		if !ok || t.Version != w.Version || t.Held || asked[t.ID] != 0 || asked[t.Plan] != 0 {
			continue
		}
		p := tx.item(t.Plan)
		if !p.Coordinating || p.State != "planned" || !(SummaryPlan{ID: p.ID}).readyFor(tx, t) {
			continue
		}
		if len(r.Next) == 10 {
			r.More++
			continue
		}
		w.Title = Summary(t.Title)
		r.Next = append(r.Next, w)
	}
}

func (p SummaryPlan) readyFor(tx *Tx, t Item) bool { return !p.dependencies(tx, t.Depends, everything) }

func (r *StatusReport) readHosts(tx *Tx, p StatusPass) {
	r.HostsAt = p.Fleet.At
	uses := map[string]SlotUse{}
	for _, u := range p.Uses {
		uses[u.Host] = u
	}
	for _, row := range p.Fleet.Hosts {
		row.Quiet = tx.Host(row.Name).QuietAt(r.At)
		h := StatusHost{StatusLaunch: p.Launch[row.Name], HostRow: row, Sessions: map[string]int{}}
		if u, ok := uses[h.Name]; ok && !u.Unreachable {
			h.FreeSlots = max(0, u.Slots-u.Busy)
			h.HeavyBusy = u.HeavyBusy
			h.FreeHeavySlots = min(h.FreeSlots, max(0, u.HeavySlots-u.HeavyBusy))
			h.Idle, h.Limited = u.Idle, u.Limited
		}
		for _, w := range row.Windows {
			if w.Alive {
				h.Sessions[cmp.Or(w.Harness, "unknown")]++
			}
		}
		for _, u := range tx.HostLog(h.Name, 0) {
			h.Log = append(h.Log, updateRef(u))
		}
		r.Hosts = append(r.Hosts, h)
	}
}

func (plan *SummaryPlan) statusDetails(tx *Tx, f summaryFacts, p Item, tasks []Item) {
	plan.Waiting = nil
	for _, t := range tasks {
		if Landed(p, t) == LandedIntegrated {
			plan.Integrated++
		}
	}
	for i := range plan.Sessions {
		session := &plan.Sessions[i]
		session.Harness = f.sessions[session.ID].Harness
		if u, ok := tx.LatestUpdate(session.ID, KindStep); ok && !u.At.Before(session.Started) {
			session.Step = updateRef(u)
		}
	}
}
