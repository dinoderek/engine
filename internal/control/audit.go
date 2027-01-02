package control

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
)

// accessMark opens each line of the server's log that says what a session did
// to another group's work or to an assignment, or was refused. JSON follows
// (accessLine).
const accessMark = "session-access"

// accessNamed and accessFound bound a line's work, and so a request's: the
// items it names one by one, and those of a broad read that it counts.
const (
	accessNamed = 50
	accessFound = 500
)

// How the work a session names or reads stands to its own. The own work of an
// assignment's session is that assignment alone.
const (
	relationSame       = "same"       // its plan, its assignment, or its initiative itself; for an initiative's main session also its plans
	relationPlan       = "plan"       // another plan of its initiative; for an assignment's session, anything in the one it was placed in
	relationInitiative = "initiative" // another initiative, or a plan of one
	relationUngrouped  = "ungrouped"  // another plan, which is in no initiative
	relationRepository = "repository" // another repository's: always refused, or named only
)

// The outcomes of a request. A committed one is logged after its commit, and
// a replay of its receipt changes nothing.
const (
	accessDone      = "read"
	accessCommitted = "committed"
	accessReplayed  = "replayed"
	accessRefused   = "refused"
	accessFailed    = "failed"
)

// accessLine is one line. It holds what the records say of the session and of
// the items, and never a text, name, key or address that a request carries.
type accessLine struct {
	At         time.Time `json:"at"`
	Attempt    string    `json:"attempt"`
	Role       string    `json:"role"`
	Item       string    `json:"item"`
	Plan       string    `json:"plan,omitempty"`
	Initiative string    `json:"initiative,omitempty"`
	Repo       string    `json:"repo"`
	Host       string    `json:"host,omitempty"`
	// Assignment is the session's own, which Role is then of, and Parent the
	// assignment whose session asked for it.
	Assignment string `json:"assignment,omitempty"`
	Parent     string `json:"parent,omitempty"`
	Op         string `json:"op"`
	Access     access `json:"access,omitempty"`
	Result     string `json:"result"`
	Status     int    `json:"status,omitempty"`
	// Request is the same for a write and each replay of it.
	Request string         `json:"request,omitempty"`
	Targets []accessTarget `json:"targets,omitempty"`
	// Found counts the items a read answered with, by relation, but the
	// targets. Whole is a read that sums up the repository's.
	Found map[string]int `json:"found,omitempty"`
	Whole bool           `json:"whole,omitempty"`
	// More counts the items past the bounds, whose relation is unknown.
	More int `json:"more,omitempty"`
}

// accessTarget is an item as it stood before the request, or, As "now" and
// "repair", after.
type accessTarget struct {
	As         string `json:"as"`
	ID         string `json:"id"`
	Plan       string `json:"plan,omitempty"`
	Initiative string `json:"initiative,omitempty"`
	Relation   string `json:"relation"`
	// Parent is the assignment whose session asked for this one.
	Parent string `json:"parent,omitempty"`
}

// trail gathers the line of one session's request. A nil one does nothing: it
// is anyone else's, or no one reads the log.
type trail struct {
	s        Service
	a        Actor
	line     accessLine
	write    bool
	replayed bool
}

func (s Service) trailOf(a Actor, r Request) *trail {
	if a.Role != "worker" || s.Logf == nil {
		return nil
	}
	t := &trail{s: s, a: a, write: !slices.Contains(readOps, r.Op) && r.Op != OpObservationRead}
	t.line = accessLine{Attempt: a.Attempt, Op: "unknown", Access: accessFor(r)}
	if t.line.Access != "" {
		t.line.Op = r.Op // any other is a text of the request's
	}
	if t.write && r.Key != "" {
		t.line.Request = receiptID(a, r)[:12]
	}
	return t
}

// itself reads whose request it is: a kept planning conversation's is its
// plan's, though its attempt is the initiative's.
func (t *trail) itself(tx *Tx) {
	at := tx.attempt(t.a.Attempt)
	owner := tx.subject(at.Item)
	t.line.Item, t.line.Repo = owner.ID, owner.Repo
	group := tx.placed([]Item{owner})[owner.ID]
	t.line.Role, t.line.Plan, t.line.Initiative = roleOf(at, owner), group.plan, group.initiative
	if at.Planning != "" {
		t.line.Item, t.line.Plan = at.Planning, at.Planning
	}
	if as, ok := tx.Assignment(owner.ID); ok {
		t.line.Role, t.line.Assignment, t.line.Parent = as.Role, as.ID, as.Parent
	}
}

// namedItem is one item a request names, and as what.
type namedItem struct{ as, id string }

// itemsNamed are the items r names, once its names are resolved.
func itemsNamed(tx *Tx, r Request) []namedItem {
	var out []namedItem
	seen := map[namedItem]bool{}
	add := func(as string, ids ...string) {
		for _, id := range ids {
			if n := (namedItem{as, id}); id != "" && !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	if !slices.Contains(foreignIDs, r.Op) {
		add("item", r.ID)
	}
	add("item", r.IDs...)
	if r.ReplyTo != 0 {
		add("reply", tx.update(r.ReplyTo).Item)
	}
	add("to", r.Item.Plan, r.Item.Repo)
	if r.Item.Initiative != nil {
		add("to", r.Item.Initiative.ID)
	}
	if r.Filter != nil {
		add("filter", r.Filter.Plan, r.Filter.Task, r.Filter.Repo)
	}
	add("depends", r.Item.Depends...)
	add("after", r.Item.After...)
	add("waiter", r.Waiters...)
	if q := r.Assignment; q != nil {
		add("to", q.Repo, q.initiative())
		add("for", q.Work...)
	}
	return out
}

// refersTo is the ID that ref, an ID or an item's right name, stands for, also
// where the request was refused before its names were resolved.
func refersTo(tx *Tx, ref string) string {
	id := WorkID(ref)
	if item, ok := tx.Item(id); ok && (strings.EqualFold(id, ref) || strings.EqualFold(WorkName(tx.item(item.Repo), item), ref)) {
		return id
	}
	return ref
}

// names records whose request it is and what it names, before it changes
// anything: a transfer's source is where the item is now.
func (t *trail) names(tx *Tx, r Request) {
	if t == nil {
		return
	}
	t.itself(tx)
	if r.Op == OpHostQuiet || r.Op == OpHostQuietEnd {
		for _, h := range t.s.fleet().Hosts {
			if h.Name == r.ID {
				t.line.Host = h.Name // Never copy unverified request text.
				break
			}
		}
	}
	named := itemsNamed(tx, r)
	t.line.More = max(0, len(named)-accessNamed)
	named = named[:len(named)-t.line.More]
	ids := make([]string, len(named))
	for i, n := range named {
		named[i].id = refersTo(tx, n.id)
		ids[i] = named[i].id
	}
	items, assigned := tx.ItemsByID(ids), tx.AssignmentsByID(ids)
	for id, as := range assigned {
		items[id] = as.item()
	}
	groups := tx.placed(values(items))
	for _, n := range named {
		// An ID no item has is a text, and the repository itself no one's group.
		if item, ok := items[n.id]; ok && (item.Kind != "repo" || item.ID != t.line.Repo) {
			t.target(n.as, item, groups[item.ID], assigned[item.ID].Parent)
		}
	}
}

func (t *trail) target(as string, item Item, g group, parent string) {
	t.line.Targets = append(t.line.Targets, accessTarget{As: as, ID: item.ID, Plan: g.plan, Initiative: g.initiative, Relation: t.relation(g), Parent: parent})
}

func (t *trail) replays() {
	if t != nil {
		t.replayed = true
	}
}

// did records what the request that r is came to, in its transaction: where a
// write put its item, the repair it reported to, and what a read answered with.
func (t *trail) did(tx *Tx, r Request, out Response) {
	switch {
	case t == nil:
	case t.write:
		if r.Op == OpHostQuietEnd && out.Host != nil && out.Host.QuietEnded != nil && out.Host.QuietEnded.KnownHost {
			t.line.Host = out.Host.Name // A held host may have left the fleet.
		}
		if out.Repair != nil {
			t.wrote(tx, "repair", out.Repair.Task)
		}
		if out.Item != nil {
			t.wrote(tx, "now", out.Item.ID)
		}
		if out.Assignment != nil {
			t.wrote(tx, "now", out.Assignment.ID)
		}
		for i, as := range out.Assignments { // a stopped tree
			if i == accessNamed {
				t.line.More += len(out.Assignments) - i
				break
			}
			t.wrote(tx, "now", as.ID)
		}
	default:
		t.found(tx, out)
		t.line.Whole = r.Op == "timeline-floor" || r.Op == "review-metrics" && (r.Filter == nil || r.Filter.Plan == "" && r.Filter.Task == "")
	}
}

// wrote adds the item id as it now stands, unless the request named it there.
func (t *trail) wrote(tx *Tx, as, id string) {
	assigned, _ := tx.Assignment(id)
	item := tx.subject(id)
	g := tx.placed([]Item{item})[item.ID]
	if item.ID != "" && !slices.ContainsFunc(t.line.Targets, func(was accessTarget) bool {
		return was.As == "item" && was.ID == item.ID && was.Plan == g.plan && was.Initiative == g.initiative
	}) {
		t.target(as, item, g, assigned.Parent)
	}
}

// found counts what a read answered with, in a fixed number of queries.
func (t *trail) found(tx *Tx, out Response) {
	seen, items := map[string]bool{}, map[string]Item{}
	for _, target := range t.line.Targets {
		seen[target.ID] = true
	}
	var ids []string
	add := func(id string) bool {
		if id == "" || seen[id] {
			return false
		}
		seen[id] = true
		if len(items)+len(ids) == accessFound {
			t.line.More++
			return false
		}
		return true
	}
	for _, item := range out.Items {
		if item.Kind != "repo" && add(item.ID) {
			items[item.ID] = item
		}
	}
	assignments := out.Assignments
	if out.Assignment != nil {
		assignments = append(slices.Clone(assignments), *out.Assignment)
	}
	for _, as := range assignments {
		if add(as.ID) {
			items[as.ID] = as.item()
		}
	}
	for _, id := range answeredWith(out) {
		if add(id) {
			ids = append(ids, id)
		}
	}
	for id, as := range tx.AssignmentsByID(ids) {
		items[id] = as.item()
	}
	for id, item := range tx.ItemsByID(ids) {
		if item.Kind != "repo" {
			items[id] = item
		}
	}
	for _, g := range tx.placed(values(items)) {
		if t.line.Found == nil {
			t.line.Found = map[string]int{}
		}
		t.line.Found[t.relation(g)]++
	}
}

// answeredWith are the items whose records out holds.
func answeredWith(out Response) []string {
	var ids []string
	for _, at := range out.Attempts {
		ids = append(ids, at.Item)
	}
	for _, u := range out.Updates {
		ids = append(ids, u.Item)
	}
	for _, e := range out.Queue {
		ids = append(ids, e.Task)
	}
	if c := out.Context; c != nil {
		ids = append(ids, c.Assignment.ID)
		if c.Initiative != nil {
			ids = append(ids, c.Initiative.ID)
		}
		for _, w := range c.Work {
			ids = append(ids, w.ID)
		}
		for _, child := range c.Children {
			ids = append(ids, child.ID)
		}
	}
	if out.Export != nil {
		for _, r := range out.Export.Reviews {
			ids = append(ids, r.Task)
		}
		for _, e := range out.Export.Events {
			ids = append(ids, e.Task)
		}
	}
	return ids
}

// group is where an item belongs.
type group struct{ repo, plan, initiative, assignment string }

// placed are the groups of items by ID, in at most two queries. A deleted
// initiative groups nothing (linkOf).
func (t *Tx) placed(items []Item) map[string]group {
	out, plans := map[string]group{}, map[string]Item{}
	var ids []string
	for _, item := range items {
		switch item.Kind {
		case "plan", KindAssignment:
			plans[item.ID] = item
		case "task":
			ids = append(ids, item.Plan)
		}
	}
	for id, plan := range t.ItemsByID(ids) {
		plans[id] = plan
	}
	ids = nil
	for _, plan := range plans {
		if plan.Initiative != nil {
			ids = append(ids, plan.Initiative.ID)
		}
	}
	initiatives := t.ItemsByID(ids)
	for _, item := range items {
		g, linked := group{repo: item.Repo}, item.Plan
		switch item.Kind {
		case "repo":
			g.repo = item.ID
		case KindInitiative:
			g.initiative = item.ID
		case "plan":
			g.plan, linked = item.ID, item.ID
		case KindAssignment:
			g.assignment, linked = item.ID, item.ID
		case "task":
			g.plan = item.Plan
		}
		if link := plans[linked].Initiative; link != nil {
			if in, ok := initiatives[link.ID]; ok && in.Deleted == nil {
				g.initiative = in.ID
			}
		}
		out[item.ID] = g
	}
	return out
}

func (t *trail) relation(g group) string {
	switch {
	case g.repo != t.line.Repo:
		return relationRepository
	case g.assignment != "" && g.assignment == t.line.Assignment:
		return relationSame
	case g.plan != "" && g.plan == t.line.Plan:
		return relationSame
	case g.initiative == "":
		return relationUngrouped
	case g.initiative != t.line.Initiative:
		return relationInitiative
	case t.line.Assignment != "":
		return relationPlan
	case g.plan == "" || t.line.Plan == "":
		return relationSame
	}
	return relationPlan
}

// Record planning, drops and resumes even inside a group. A drop can close a
// planning conversation and a resume can lift a recovery hold.
func (l accessLine) report() bool {
	switch l.Op {
	case "approve", OpHostQuiet, OpHostQuietEnd, OpPlanningOpen, OpPlanningClose, "task-resume", "drop", "cancel", "task-cancel":
		return true
	}
	if slices.Contains(delegationOps, l.Op) || l.Status == 403 || l.Whole || l.More > 0 {
		return true
	}
	if slices.Contains([]string{OpFilePut, OpFileRemove, OpFileRestore}, l.Op) && slices.ContainsFunc(l.Targets, func(t accessTarget) bool { return IsAssignment(t.ID) }) {
		return true
	}
	for relation := range l.Found {
		if relation != relationSame {
			return true
		}
	}
	return slices.ContainsFunc(l.Targets, func(t accessTarget) bool { return t.Relation != relationSame })
}

// log writes the line, now that err is what the request came to: a write that
// succeeded is committed.
func (t *trail) log(err error) {
	if t == nil {
		return
	}
	t.line.Result = accessDone
	var p *Problem
	switch {
	case errors.As(err, &p):
		t.line.Result, t.line.Status = accessRefused, p.Status
	case err != nil:
		t.line.Result = accessFailed
	case t.replayed:
		t.line.Result = accessReplayed
	case t.write:
		t.line.Result = accessCommitted
	}
	if err != nil {
		// What was undone, or never answered, says nothing of where work is.
		t.line.Targets = slices.DeleteFunc(t.line.Targets, func(t accessTarget) bool { return t.As == "now" || t.As == "repair" })
		t.line.Found, t.line.Whole = nil, false
	}
	if !t.line.report() {
		return
	}
	if t.line.Item == "" { // refused outside a transaction
		_ = t.s.Store.Read(context.Background(), func(tx *Tx) error { t.itself(tx); return nil })
	}
	t.line.At = t.s.now()
	if b, err := json.Marshal(t.line); err == nil {
		t.s.Logf("%s %s", accessMark, b)
	}
}

func values(items map[string]Item) []Item {
	out := make([]Item, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	return out
}
