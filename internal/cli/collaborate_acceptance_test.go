package cli

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// The four kinds of session do the ordinary work of their repository through
// the engine command, whatever plan or initiative it is in.

// Every session finds all the work of its repository, in lists and by ID or
// name, and none of another's.
func TestEverySessionDiscoversTheWorkOfItsRepositoryThroughTheCLI(t *testing.T) {
	t.Parallel()
	c := newCollab(t)
	c.each(func(s *collabSession) {
		plans, initiatives := s.must("plan", "list"), s.must("initiative", "list")
		for _, g := range append(c.groups, collabGroup{"home", c.home, c.homeTask}) {
			if !strings.Contains(plans, `"`+g.plan+`"`) {
				t.Errorf("the %s session's list of plans lacks the %s one", s.kind, g.kind)
			}
			s.finds(g)
		}
		for _, in := range []string{c.goal, c.rival} {
			if !strings.Contains(initiatives, in) || !strings.Contains(s.must("initiative", "load", in), "Brief of ") {
				t.Errorf("the %s session does not find initiative %s:\n%s", s.kind, in, initiatives)
			}
			for _, args := range [][]string{{"initiative", "show", in}, {"initiative", "outcomes", in}, {"initiative", "file", "list", in}} {
				s.must(args...)
			}
		}
		if all := plans + initiatives; strings.Contains(all, c.farPlan+`"`) || strings.Contains(all, c.farGoal) {
			t.Errorf("the %s session lists another repository's work", s.kind)
		}
		for _, args := range [][]string{{"plan", "show", c.farPlan}, {"task", "show", c.farTask}, {"task", "list", c.farPlan}, {"lint", c.farPlan}, {"timeline", c.farTask}, {"initiative", "load", c.farGoal}, {"plan", "preview", c.farPlan}} {
			s.refused("scope", args...)
		}
		if got := s.response("", "updates", c.farTask).Updates; len(got) != 0 {
			t.Errorf("the %s session reads another repository's thread: %+v", s.kind, got)
		}
	})
}

// finds reads the plan and the task of g every way there is.
func (s *collabSession) finds(g collabGroup) {
	t := s.c.t
	t.Helper()
	if got := s.response("", "task", "list", g.plan).Items; len(got) == 0 || got[0].ID != g.task || got[0].Body != collabCard {
		t.Errorf("the %s session lists the tasks of the %s plan as %+v", s.kind, g.kind, got)
	}
	for noun, id := range map[string]string{"plan": g.plan, "task": g.task} {
		byID := s.item("", noun, "show", id)
		if byName := s.item("", noun, "show", strings.ToUpper(byID.Name)); byName.ID != id || byID.Body == "" {
			t.Errorf("the %s session reads %s as %+v, and by name as %+v", s.kind, id, byID, byName)
		}
		if got := s.response("", "updates", id).Updates; len(got) == 0 || got[0].Kind != "created" {
			t.Errorf("the %s session reads the thread of %s as %+v", s.kind, id, got)
		}
	}
	for _, args := range [][]string{{"lint", g.plan}, {"attempt", "list", g.task}, {"timeline", g.task}, {"review", "list", g.task}, {"merge-queue", g.plan}} {
		s.must(args...)
	}
}

// A prepared plan with cards, at version 3 in plan delivery, goes to task
// delivery by one session's preview and switch, and back by another's.
func TestEverySessionSwitchesAPreparedPlansDeliveryThroughTheCLI(t *testing.T) {
	t.Parallel()
	c := newCollab(t)
	repo := c.records(c.repo)
	for i, tt := range []struct{ by, initiative, next string }{
		{"initiative", c.goal, "executor"}, {"initiative", c.rival, "planner"}, {"planning", "", "initiative"}, {"planner", c.rival, "planning"}, {"executor", c.rival, "initiative"},
	} {
		s := c.sessions[tt.by]
		flags := []string{"--delivery", "plan"}
		if tt.initiative != "" {
			flags = append(flags, "--initiative", tt.initiative)
		}
		word := fmt.Sprintf("switch%d", i)
		// Creating it chooses its delivery, and the operator approves it.
		plan := s.item("What it does", append([]string{"plan", "create", "--repo", "demo", "--word", word, "--title", "Do " + word, "--body-file", "-"}, flags...)...).ID
		first := c.card(s, c.repo, plan, "first")
		last := c.card(s, c.repo, plan, "last", "--depends", first)
		c.prepared(plan)
		c.switches(s, plan, tt.by == "initiative" && tt.initiative == c.goal, first, last)
		c.switchesBack(c.sessions[tt.next], plan, func() { s.edits(first, "--tier", "light") })
	}
	if now := c.records(c.repo); now != repo {
		t.Errorf("the repository's defaults changed from\n%s\nto\n%s", repo, now)
	}

	// A plan at work is not converted, by whoever asks.
	home, version := c.records(c.home), fmt.Sprint(c.get(c.home).Version)
	c.each(func(s *collabSession) {
		got := s.response("", "plan", "preview", c.home).Conversion
		if got == nil || !strings.Contains(strings.Join(got.Blockers, "; "), c.homeTask+" active attempt") {
			t.Fatalf("the preview of a plan at work: %+v", got)
		}
		s.refused("active attempt", "plan", "delivery", c.home, "--version", version, "--delivery", "plan", "--snapshot", got.Snapshot)
	})
	if now := c.records(c.home); now != home {
		t.Errorf("a refused switch changed\n%s\nto\n%s", home, now)
	}
}

// switches has s take the prepared plan at version 3 to task delivery, which
// changes nothing else. The log names the plan unless it is s's own.
func (c *collab) switches(s *collabSession, plan string, own bool, cards ...string) {
	t := c.t
	t.Helper()
	before, stood := c.get(plan), c.records(cards...)
	if before.Version != 3 || before.State != "planned" || before.Delivery != control.DeliveryPlan {
		t.Fatalf("the prepared plan is %+v", before)
	}
	to := c.previews(s, plan, control.DeliveryTask)
	size := len(c.log.String())
	s.must("plan", "delivery", plan, "--version", fmt.Sprint(to.Version), "--delivery", "task", "--snapshot", to.Snapshot)
	got := s.item("", "plan", "show", plan)
	if got.Version != 4 || got.Delivery != control.DeliveryTask || got.State != "planned" || got.ApprovedVersion != before.ApprovedVersion || got.Coordinating {
		t.Errorf("switched by the %s session, the plan reads %+v", s.kind, got)
	}
	if now := c.records(cards...); now != stood {
		t.Errorf("the switch changed the cards:\n%s\nwere\n%s", now, stood)
	}
	if by := c.authors(plan); !slices.Contains(by, s.attempt) {
		t.Errorf("the thread names %q, not %s", by, s.attempt)
	}
	lines := s.logged(size, "delivery")
	if own && len(lines) != 0 || !own && (len(lines) != 1 || !lines[0].crosses() || lines[0].Targets[0].ID != plan) {
		t.Errorf("the switch by the %s session is logged as %+v", s.kind, lines)
	}
	s.refused("version", "plan", "delivery", plan, "--version", "3", "--delivery", "plan", "--snapshot", to.Snapshot)
}

// switchesBack has s take plan back to plan delivery, once a preview is stale
// for what unseen changed.
func (c *collab) switchesBack(s *collabSession, plan string, unseen func()) {
	c.t.Helper()
	back := c.previews(s, plan, control.DeliveryPlan)
	unseen()
	s.refused("preview", "plan", "delivery", plan, "--version", fmt.Sprint(back.Version), "--delivery", "plan", "--snapshot", back.Snapshot)
	back = c.previews(s, plan, control.DeliveryPlan)
	s.must("plan", "delivery", plan, "--version", fmt.Sprint(back.Version), "--delivery", "plan", "--snapshot", back.Snapshot)
	if got := c.get(plan); got.Version != 5 || got.Delivery != control.DeliveryPlan {
		c.t.Errorf("switched back by the %s session, the plan reads %+v", s.kind, got)
	}
}

// previews is what a session's preview of plan says of a switch to delivery.
func (c *collab) previews(s *collabSession, plan, delivery string) control.Conversion {
	c.t.Helper()
	got := s.response("", "plan", "preview", plan).Conversion
	if got == nil || got.Delivery != delivery || len(got.Blockers) != 0 || got.ApprovalRequired || len(got.Remaining) != 2 {
		c.t.Fatalf("the %s session previews %+v", s.kind, got)
	}
	return *got
}

// Every session creates, edits and coordinates work of each group, at its
// version, and each change is in the item's thread and the server's log under
// that session's name.
func TestEverySessionCoordinatesOtherGroupsThroughTheCLI(t *testing.T) {
	t.Parallel()
	c := newCollab(t)
	for _, g := range c.groups {
		c.each(func(s *collabSession) { c.coordinates(s, g) })
	}
	c.each(func(s *collabSession) {
		in := s.item("Why", "initiative", "create", "--repo", "demo", "--word", "new", "--title", "Of the "+s.kind, "--brief-file", "-").ID
		for _, id := range []string{in, c.rival, c.goal} {
			version := fmt.Sprint(c.get(id).Version)
			s.out("Brief by "+s.kind, "initiative", "brief", id, "--file", "-", "--version", version)
			s.refused("version", "initiative", "brief", id, "--file", "-", "--version", version)
			s.must("initiative", "finding", id, "Reads are slow")
			s.out("numbers", "initiative", "file", "put", id, s.kind+".txt", "-", "--about", "Numbers")
			s.must("initiative", "measure", "add", id, "reads", "12", "ms")
			if text := s.must("initiative", "load", id); !strings.Contains(text, "Brief by "+s.kind) || !strings.Contains(text, s.kind+".txt") {
				t.Errorf("after the %s session's changes %s loads as:\n%s", s.kind, id, text)
			}
		}
	})
	if at := c.sessions["executor"]; c.get(c.homeTask).State != "running" || c.get(c.homeTask).Attempt != at.attempt {
		t.Errorf("coordinating others ended the executor's own task: %+v", c.get(c.homeTask))
	}
}

// coordinates has s add, edit, order, message, stop, resume, drop, reopen and
// transfer work of g, whose plan runs.
func (c *collab) coordinates(s *collabSession, g collabGroup) {
	t := c.t
	t.Helper()
	size := len(c.log.String())
	one := c.card(s, c.repo, g.plan, "one", "--priority", "P1", "--tier", "light")
	two := c.card(s, c.repo, g.plan, "two", "--depends", one)
	version := fmt.Sprint(c.get(two).Version)
	s.out(collabCard+"\nBy "+s.kind, "task", "edit", two, "--version", version, "--body-file", "-", "--title", "By "+s.kind)
	s.refused("version", "task", "edit", two, "--version", version, "--body-file", "-") // a concurrent edit is not undone
	if got := c.get(two); got.Title != "By "+s.kind || got.Body == collabCard {
		t.Errorf("the refused edit changed %+v", got)
	}
	s.edits(two, "--priority", "P0")
	s.edits(two, "--depends", one+","+c.next)
	if got := c.get(two); !slices.Equal(got.Depends, []string{one, c.next}) || got.Priority != "P0" {
		t.Errorf("the %s session left %+v", s.kind, got)
	}
	s.must("tell", g.task, "The cache changed its key")
	if u := c.newest(g.task); u.Author != s.attempt || u.Body != "The cache changed its key" {
		t.Errorf("the message of the %s session is %+v", s.kind, u)
	}
	at := c.dispatches("executor", one)
	s.refused("--why", "task", "stop", one) // as for any stop
	s.must("task", "stop", one, "--why", "It waits for the key")
	at.refused("no longer active", "step", one, "Going on")
	other := c.sessions["planner"]
	if s == other {
		other = c.sessions["executor"]
	}
	other.must("task", "resume", one)
	c.dispatches("executor", one)
	s.must("task", "wait", one, "--after", g.task, "--version", fmt.Sprint(c.get(one).Version))
	if got := c.get(one); got.State != "todo" || !slices.Equal(got.Depends, []string{g.task}) {
		t.Errorf("the %s session had it wait: %+v", s.kind, got)
	}
	s.must("plan", "stop", g.plan, "--why", "The key changes")
	other.must("run", g.plan)
	if got := c.get(g.plan); !got.Coordinating || c.get(one).Held {
		t.Errorf("after a stop by the %s session and a run by the %s one: %+v, %+v", s.kind, other.kind, got, c.get(one))
	}
	s.must("drop", one, "--why", "The key covers it")
	other.must("reopen", one)
	to := c.groups[0].plan
	if to == g.plan {
		to = c.groups[1].plan
	}
	s.edits(one, "--plan", to)
	if got := c.get(one); got.State != "todo" || got.Plan != to {
		t.Errorf("dropped, reopened and moved, %s is %+v", one, got)
	}
	s.must("drop", one, two, "--why", "Done with them")

	crossed := map[string]int{}
	for _, r := range s.logged(size, "") {
		if r.crosses() {
			crossed[r.Op]++
		}
	}
	own := s.kind == "initiative" && g.kind == "plan"
	for _, op := range []string{"create", "edit", "priority", "say", "task-stop", "task-wait", "stop", "drop"} {
		if (crossed[op] == 0) != (own && op != "edit" && op != "drop") {
			t.Errorf("the %s session's %s of the %s work crosses groups %d times in the log", s.kind, op, g.kind, crossed[op])
		}
	}
}

// A change of another group's work is found in the log, traced to the item's
// thread, counted apart when it is sent again, and says nothing private.
func TestAChangeAcrossGroupsIsTracedFromTheLogToTheThread(t *testing.T) {
	t.Parallel()
	c := newCollab(t)
	g := c.groups[1]
	s := c.sessions["executor"]
	size := len(c.log.String())
	const text, key = "The passphrase is xyzzy", "a-key-of-this-session"
	version := fmt.Sprint(c.get(g.task).Version)
	edit := []string{"task", "edit", g.task, "--version", version, "--title", text, "--body-file", "-", "--request-key", key}
	first := s.out(collabCard+text, edit...)
	if again := s.out(collabCard+text, edit...); again != first {
		t.Errorf("sent again, the edit answers\n%s\nnot\n%s", again, first)
	}
	s.refused("request key", "tell", g.task, "Another command", "--request-key", key)
	s.must("task", "show", g.task)
	s.refused("", "initiative", "close", c.rival, "--yes")
	s.edits(g.task, "--plan", c.groups[2].plan)

	lines := s.logged(size, "")
	var results []string
	for _, r := range lines {
		results = append(results, r.Op+" "+r.Result)
		if r.Role != "executor" || r.Item != c.homeTask || r.Plan != c.home || r.Initiative != c.goal {
			t.Errorf("a line says who acted as %+v", r)
		}
	}
	if want := []string{"edit committed", "edit replayed", "say refused", "get read", "initiative-close refused", "edit committed"}; !slices.Equal(results, want) {
		t.Fatalf("logged %q, want %q", results, want)
	}
	edited, again, moved := lines[0], lines[1], lines[5]
	if to := edited.Targets[0]; to.ID != g.task || to.Plan != g.plan || to.Initiative != c.rival || to.Relation != "initiative" || edited.Request == "" || edited.Request != again.Request {
		t.Errorf("the edit is logged as %+v, and its replay as %+v", edited, again)
	}
	var was, now string
	for _, to := range moved.Targets {
		switch to.As {
		case "item":
			was = to.Plan + " " + to.Relation
		case "now":
			now = to.Plan + " " + to.Relation
		}
	}
	if was != g.plan+" initiative" || now != c.groups[2].plan+" ungrouped" {
		t.Errorf("the move goes from %q to %q: %+v", was, now, moved)
	}
	// From the line to the thread: one update for the edit, by that attempt.
	edits := 0
	for _, u := range c.stack.operatorCall(control.Request{Op: "updates", ID: edited.Targets[0].ID}).Updates {
		if u.Author == edited.Attempt && u.Kind == "edited" && u.Snapshot != nil && u.Snapshot.Title == text && u.Snapshot.Version == c.get(g.task).Version-1 {
			edits++
		}
	}
	if edits != 1 {
		t.Errorf("the thread of %s has %d updates of the logged edit", g.task, edits)
	}
	c.each(func(s *collabSession) {
		for _, private := range []string{text, "xyzzy", key, s.credential, c.operator.credential} {
			if log := c.log.String(); strings.Contains(log, private) {
				t.Errorf("the log holds %q", private)
			}
		}
	})
	if raw, _ := json.Marshal(lines); strings.Contains(string(raw), c.far) {
		t.Errorf("the log names another repository: %s", raw)
	}
}

func TestEverySessionCanOpenAndClosePlanningAcrossInitiatives(t *testing.T) {
	t.Parallel()
	c := newCollab(t)
	draft := c.plan(c.repo, "related", c.rival, "--idea")
	remote := c.plan(c.far, "remote", c.farGoal, "--idea")
	c.each(func(s *collabSession) {
		s.must("plan", "session", "open", draft)
		s.must("plan", "session", "close", draft)
		s.denied("plan", "session", "open", remote)
	})
}
