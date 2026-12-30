package control

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// Every unplaced task is listed once: in the last pass's order while it is as
// the pass saw it, without an answer when it is not, and among the blocked with
// each cause when more than capacity holds it.
func TestTheFleetQueueListsEachUnplacedTaskOnce(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	hosts := []HostReason{{Host: "mac", Compatible: true, Reason: "no free slot"}, {Host: "pi", Reason: "pi lacks docker"}}
	w.pass = StatusPass{Fleet: HostStatus{At: w.now, Hosts: []HostRow{{Name: "mac"}, {Name: "pi"}}}, Waits: []StatusWait{
		{ID: "t23", Version: 1, Reason: "no free slot", Usable: 1, Hosts: hosts}, {ID: "t20", Version: 1, Reason: "no free slot", Hosts: hosts},
		{ID: "t21", Version: 1, Reason: "an old reason", Hosts: hosts}, {ID: "t24", Version: 1, Reason: "held since"}},
		HeldBack: []StatusWait{{ID: "t30", Version: 1, Reason: "recovery holds its next start"}, {ID: "t22", Version: 9, Reason: "old"}}}
	w.edit(func(tx *Tx) {
		todo := func(id string, change func(*Item)) {
			item := Item{ID: id, Kind: "task", Plan: "p2", Repo: "r1", State: "todo", Version: 1, Title: "Task " + id}
			change(&item)
			tx.PutItem(item)
		}
		same := func(*Item) {}
		todo("t20", same)
		todo("t21", func(i *Item) { i.Version = 2 })
		todo("t22", same)
		todo("t23", same)
		todo("t24", func(i *Item) { i.Held = true })
		todo("t25", func(i *Item) { i.Depends = []string{"t20"} })
		todo("t26", func(i *Item) { i.State = "failed" })
		todo("t27", same)
		todo("t30", same)
		todo("t28", func(i *Item) { i.State = StateCancelled })
		onSlot(tx, "t29", "mac", "running", w.now)
		at := onSlot(tx, "t31", "mac", "in-review", w.now)
		at.State, at.Reason = "ended", "finished"
		tx.PutAttempt(at)
		todo("t32", func(i *Item) { i.PlanMove = &PlanMove{} })
		at = onSlot(tx, "t33", "mac", "needs-human", w.now)
		at.State, at.Reason = "ended", "finished"
		tx.PutAttempt(at)
		tx.PutItem(Item{ID: "p5", Kind: "plan", Repo: "r1", State: "planned", After: []string{"p3"}})
		tx.PutItem(Item{ID: "t50", Kind: "task", Plan: "p5", Repo: "r1", State: "todo"})
		tx.PutItem(Item{ID: "p3", Kind: "plan", Repo: "r1", State: "approved", Coordinating: true, ApprovedVersion: 1})
		tx.PutItem(Item{ID: "p4", Kind: "plan", Repo: "r1", State: "planned", Coordinating: true, ApprovedVersion: 1, Delivery: DeliveryPlan})
		tx.PutItem(Item{ID: "t40", Kind: "task", Plan: "p4", Repo: "r1", State: "todo", Version: 1})
		tx.putCauses("p2", []Cause{{Item: "t27", Reason: StuckBlocked, Key: "k", Text: "No host can run it.", Next: "engine setup"},
			{Item: "t29", Reason: StuckBlocked, Key: "k", Text: "It waits for a sign-in."}}, w.now)
	})
	got := w.read("")
	var ready []string
	for _, r := range got.Ready {
		ready = append(ready, r.ID)
	}
	if want := []string{"t23", "t20", "t21", "t22", "t27"}; !slices.Equal(ready, want) {
		t.Fatalf("ready %q, want %q", ready, want)
	}
	if r := got.Ready[0]; !r.Assessed || r.Slots != 1 || !slices.Equal(r.Hosts, hosts) {
		t.Errorf("assessed: %+v", r)
	}
	if r := got.Ready[2]; r.Assessed || strings.Contains(r.Why, "old") || len(r.Hosts) != 0 {
		t.Errorf("a changed task keeps an old answer: %+v", r)
	}
	if c := got.Ready[4].Causes; len(c) != 1 || !c[0].Operator || c[0].Next != "engine setup" || c[0].Alert == "" {
		t.Errorf("a ready task's cause: %+v", c)
	}
	blocked := map[string]string{}
	for _, b := range got.Blocked {
		if _, twice := blocked[b.ID]; twice || slices.Contains(ready, b.ID) {
			t.Errorf("%s is listed twice", b.ID)
		}
		for _, c := range b.Causes {
			blocked[b.ID] += c.Text + ";"
		}
	}
	for id, want := range map[string]string{"t24": "held", "t25": "waiting on demo-t20", "t26": "failed", "t30": "recovery holds", "t31": "nothing starts one", "t32": "move to another plan", "t33": "needs human input", "p5": "waiting on demo-p3", "p3": "planner has not started", "p4": "branch creation", "t40": "not created yet"} {
		if !strings.Contains(blocked[id], want) {
			t.Errorf("%s is blocked by %q, want %q", id, blocked[id], want)
		}
	}
	if len(blocked) != 11 {
		t.Errorf("blocked %q", blocked)
	}
	if s := got.Sessions[0]; s.ID != "t29" || len(s.Causes) != 1 {
		t.Errorf("a session's cause: %+v", s)
	}
	if on := w.read("pi"); len(on.Ready) != 3 { // those no pass has looked at
		t.Errorf("ready for a host that cannot run the rest: %+v", on.Ready)
	}
}

// A question holds what it is about, once, and the plan's holds its new tasks.
func TestTheFleetQueueTellsAQuestionOnce(t *testing.T) {
	t.Parallel()
	w := newAggregateWorld(t)
	editItem(t, w.s.Store, w.plan.ID, func(p *Item) { p.Coordinating, p.State = true, "planned" })
	call(t, w.s, w.planner, Request{Op: "ask", ID: w.plan.ID, Body: "Which way?"})
	got := call(t, w.s, op, Request{Op: OpFleetQueue}).FleetQueue
	asked := find(t, got.Sessions, w.running.ID, func(s QueueSession) bool { return s.ID == w.running.ID })
	if len(asked.Causes) != 1 || !asked.Causes[0].Operator || !strings.Contains(asked.Causes[0].Text, "Approve?") {
		t.Fatalf("the asker's causes %+v", asked.Causes)
	}
	idle := find(t, got.Blocked, w.idle.ID, func(b QueueBlocked) bool { return b.ID == w.idle.ID })
	if len(idle.Causes) != 1 || idle.Causes[0].Operator || !strings.Contains(idle.Causes[0].Text, "its plan waits on question") {
		t.Fatalf("a new task under the plan's question: %+v", idle.Causes)
	}
	planner := find(t, got.Sessions, w.plan.ID, func(s QueueSession) bool { return s.ID == w.plan.ID })
	if planner.Role != "planner" || len(planner.Causes) != 1 || !strings.Contains(planner.Causes[0].Text, "Which way?") {
		t.Fatalf("the planner %+v", planner)
	}
}

// Reading changes no record and asks the coordinator for no more than the
// snapshot it holds.
func TestTheFleetQueueReadChangesNothing(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	w.edit(func(tx *Tx) { onSlot(tx, "t20", "mac", "running", w.now) })
	state := func() (out string) {
		inTx(t, w.s, func(tx *Tx) {
			out = Encode([]any{tx.ItemsByKindUnder("", ""), tx.UnendedAttempts(), tx.QueueEntries(), tx.HostRecords(), tx.NewestUpdate()})
		})
		return out
	}
	before := state()
	w.now = w.now.Add(24 * time.Hour)
	w.read("")
	if after := state(); after != before {
		t.Fatalf("the read changed\n%s\nto\n%s", before, after)
	}
}

func checkFleetQueueRead(t *testing.T, s Service, ops map[string]bool) {
	t.Helper()
	q := call(t, s, op, Request{Op: OpFleetQueue}).FleetQueue
	if q == nil || q.Pass.State != QueueUnread || len(q.Turns)+len(q.Integrations) != 0 {
		t.Fatalf("the migrated store's fleet queue: %+v", q)
	}
	ops[OpFleetQueue] = true
}

// A task whose session died waits for a start, whatever state it died in: its
// dependencies hold it, and its answered question does not.
func TestTheFleetQueueReadsADeadSessionsTaskAsToStart(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	w.edit(func(tx *Tx) {
		for id, state := range map[string]string{"t20": "needs-human", "t21": "running", "t22": "in-review"} {
			at := onSlot(tx, id, "mac", state, w.now)
			at.State, at.Reason = "ended", EndVanished
			tx.PutAttempt(at)
		}
		item := tx.item("t21")
		item.Depends = []string{"t23"}
		tx.PutItem(item)
		tx.PutItem(Item{ID: "t23", Kind: "task", Plan: "p2", Repo: "r1", State: "todo", Held: true})
	})
	got := w.read("")
	if len(got.Ready) != 2 || got.Ready[0].ID != "t20" || got.Ready[0].State != "needs-human" || got.Ready[1].ID != "t22" {
		t.Errorf("ready %+v", got.Ready)
	}
	held := find(t, got.Blocked, "t21", func(b QueueBlocked) bool { return b.ID == "t21" })
	if len(held.Causes) != 1 || !strings.Contains(held.Causes[0].Text, "waiting on demo-t23") {
		t.Errorf("blocked %+v", held)
	}
	// The plan's question holds a new task only.
	w.edit(func(tx *Tx) {
		tx.PutItem(Item{ID: "t24", Kind: "task", Plan: "p2", Repo: "r1", State: "todo"})
		tx.AppendUpdate(op, Request{ID: "p2", RequiresReply: true}, "ask", "Which way?", w.now)
	})
	got = w.read("")
	held = find(t, got.Blocked, "t24", func(b QueueBlocked) bool { return b.ID == "t24" })
	if len(got.Ready) != 2 || !strings.Contains(held.Causes[0].Text, "its plan waits on question") {
		t.Errorf("under the plan's question: ready %+v, blocked %+v", got.Ready, held)
	}
}

// A task integrated on its plan's branch holds none of that plan's tasks,
// though it is not delivered.
func TestTheFleetQueueTakesAnIntegratedDependencyAsMet(t *testing.T) {
	t.Parallel()
	w := newQueueWorld(t)
	w.pass = StatusPass{Fleet: HostStatus{At: w.now}, Waits: []StatusWait{{ID: "t21", Version: 1, Reason: "no free slot"}}}
	w.edit(func(tx *Tx) {
		plan := tx.item("p2")
		plan.Delivery, plan.Integration = DeliveryPlan, &Integration{Branch: "b", Base: sha('b'), Tip: sha('c')}
		tx.PutItem(plan)
		tx.PutItem(Item{ID: "t20", Kind: "task", Plan: "p2", Repo: "r1", State: "done", Integrated: &TaskIntegration{}})
		tx.PutItem(Item{ID: "t21", Kind: "task", Plan: "p2", Repo: "r1", State: "todo", Version: 1, Depends: []string{"t20"}})
	})
	if got := w.read(""); len(got.Ready) != 1 || !got.Ready[0].Assessed || got.Ready[0].Why != "no free slot" || len(got.Blocked) != 0 {
		t.Fatalf("ready %+v, blocked %+v", got.Ready, got.Blocked)
	}
}
