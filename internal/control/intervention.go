package control

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"
)

// Intervention is one problem that stands and that only the operator ends: an
// alert (Alerts), an open question about an item, or a host's incident that
// recovery gave up on.
type Intervention struct {
	// ID is the alert's, the question entry's, or "incident/" and the
	// incident's: the same for as long as the problem lasts. Generation tells
	// one spell of it from the next, and is empty until the server recorded it.
	ID         string    `json:"id"`
	Generation string    `json:"generation,omitempty"`
	Since      time.Time `json:"since"`
	// Item is the task or plan it is about, the first when it holds several
	// (Others), and empty for a host's own. Repo is where a repair is likely
	// made, and Host the host it is about; either may be unknown.
	Item string `json:"item,omitempty"`
	Repo string `json:"repo,omitempty"`
	Host string `json:"host,omitempty"`
	// Name and Title are the item's, and Others the names of what else it holds.
	Name   string   `json:"name,omitempty"`
	Title  string   `json:"title,omitempty"`
	Others []string `json:"others,omitempty"`
	Reason string   `json:"reason"`
	Text   string   `json:"text"`
	Next   string   `json:"next,omitempty"`
	Tried  string   `json:"tried,omitempty"`
	// about are the incidents it consists of, or none when it is, or is also,
	// something else.
	about []string
}

// incidentAlert opens the ID of a host incident's intervention.
const incidentAlert = "incident/"

// standingRow is the record of an intervention that stands: its generation, and
// the incidents it was about when it was last looked at.
type standingRow struct {
	ID         string   `json:"id"`
	Generation string   `json:"generation"`
	About      []string `json:"about,omitempty"`
}

// same reports whether iv is the problem that r records: not when it is about
// other incidents only, as those ended and came anew between two looks.
func (r standingRow) same(iv Intervention) bool {
	return len(r.About) == 0 || len(iv.about) == 0 || slices.ContainsFunc(iv.about, func(id string) bool { return slices.Contains(r.About, id) })
}

// Interventions are those that stand as of now, the ones recorded with their
// generation.
func (t *Tx) Interventions(now time.Time) []Intervention {
	var out []Intervention
	stuck := StuckItems(t, now)
	for _, a := range Alerts(stuck) {
		out = append(out, t.intervention(a.ID, a.Entries, a.Held))
	}
	for _, s := range stuck {
		if s.Reason == StuckQuestion {
			out = append(out, t.intervention(s.ID, []Stuck{s}, nil))
		}
	}
	for _, inc := range t.OpenIncidents() {
		if inc.Target == "" && inc.Host != "" && !inc.Escalated.IsZero() {
			out = append(out, Intervention{ID: incidentAlert + inc.ID, Since: inc.Escalated, Host: inc.Host, Repo: t.repoOf(inc), Reason: StuckRecovery,
				Text: sentence("Recovery gave up on host " + inc.Host + " (" + inc.Cause + "): " + Summary(inc.Escalation)), Next: "engine recovery status", Tried: inc.tried()})
		}
	}
	rows := t.standing()
	for i, iv := range out {
		if row := rows[iv.ID]; row.same(iv) {
			out[i].Generation = row.Generation
		}
	}
	return out
}

// intervention is the one that entries, which hold others up, make.
func (t *Tx) intervention(id string, entries, held []Stuck) Intervention {
	s := entries[0]
	item := t.item(s.Item)
	at, _ := t.Attempt(item.Attempt)
	out := Intervention{ID: id, Since: s.Since, Item: s.Item, Repo: item.Repo, Host: cmp.Or(s.host(), at.Host), Name: cmp.Or(s.Name, s.Item), Title: s.Title,
		Reason: s.Reason, Text: s.Text, Next: s.Next, Tried: s.Tried}
	for _, o := range slices.Concat(entries[1:], held) {
		if name := cmp.Or(o.Name, o.Item); name != out.Name && !slices.Contains(out.Others, name) {
			out.Others = append(out.Others, name)
		}
	}
	for _, e := range entries {
		for _, c := range e.causes {
			if c.incident == "" {
				out.about = nil
				return out
			}
			out.about = append(out.about, c.incident)
		}
	}
	return out
}

// host is the one whose repair ends s, when a cause names one: each way names
// what closes it, then the host.
func (s Stuck) host() string {
	for _, c := range s.causes {
		for _, way := range c.ways {
			if part := strings.Split(way, "/"); len(part) > 1 && slices.Contains([]string{"refused", "signed-out", "unready"}, part[0]) {
				return part[1]
			}
		}
	}
	return ""
}

// repoOf is a repository that host incident inc holds up: one of an item it
// covers, else of the newest work on its host.
func (t *Tx) repoOf(inc Incident) string {
	for _, under := range t.IncidentsUnder(inc.ID) {
		if repo := t.item(under.Target).Repo; repo != "" {
			return repo
		}
	}
	for _, at := range slices.Backward(t.AttemptsOnHost(inc.Host)) {
		if repo := t.item(at.Item).Repo; repo != "" {
			return repo
		}
	}
	return ""
}

func (t *Tx) standing() map[string]standingRow {
	out := map[string]standingRow{}
	for _, r := range fetchAll[standingRow](t, "SELECT data FROM interventions ORDER BY id") {
		out[r.ID] = r
	}
	return out
}

// followInterventions records which interventions stand as of now, giving each
// new one a generation, and settles the helpers of those that do not any more.
func (s Service) followInterventions(tx *Tx) []Intervention {
	out, gone := tx.Interventions(s.now()), tx.standing()
	for i, iv := range out {
		row := gone[iv.ID]
		delete(gone, iv.ID)
		if iv.Generation == "" {
			out[i].Generation = tx.NextID("g")
		}
		if iv.Generation == "" || !slices.Equal(iv.about, row.About) {
			tx.exec("INSERT INTO interventions(id,data) VALUES(?,?) ON CONFLICT(id) DO UPDATE SET data=excluded.data",
				iv.ID, tx.encode(standingRow{ID: iv.ID, Generation: out[i].Generation, About: iv.about}))
		}
	}
	for id := range gone {
		tx.exec("DELETE FROM interventions WHERE id=?", id)
	}
	for _, a := range tx.OpenAssists() {
		if a.Resolved.IsZero() && !slices.ContainsFunc(out, func(iv Intervention) bool { return iv.ID == a.Intervention && iv.Generation == a.Generation }) {
			s.resolveAssist(tx, a)
		}
	}
	return out
}

// SawInterventions brings the records of what stands up to date, writing only
// when that changed.
func (s Service) SawInterventions() error {
	changed := false
	if err := s.Store.Read(context.Background(), func(tx *Tx) error {
		out, was := tx.Interventions(s.now()), tx.standing()
		changed = len(out) != len(was) || slices.ContainsFunc(out, func(iv Intervention) bool {
			return iv.Generation == "" || !slices.Equal(iv.about, was[iv.ID].About)
		})
		return tx.Err()
	}); err != nil || !changed {
		return err
	}
	return s.write(func(tx *Tx) error { s.followInterventions(tx); return nil })
}

// Fleet is the fleet's queues as the operator reads them, for what a helper is
// told of its problem.
func (s Service) Fleet() (FleetQueue, error) {
	var out FleetQueue
	err := s.Store.Read(context.Background(), func(tx *Tx) error {
		r, err := s.fleetQueue(tx, Actor{Role: "operator"}, "")
		if err == nil {
			out = *r.FleetQueue
		}
		return err
	})
	return out, err
}
