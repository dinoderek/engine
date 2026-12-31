package control

import (
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// convertible is the access world with a gate contract, and two prepared plans
// in task delivery with cards: one of another initiative and one of none. A
// task of each has a retained branch, which its host is asked about.
type convertible struct {
	*accessWorld
	linked, loose Item
	calls         []string // what the hosts and origin were asked
	work          BranchStatus
	tip           string
}

func newConvertible(t *testing.T) *convertible {
	t.Helper()
	c := &convertible{accessWorld: newAccessWorld(t), work: BranchStatus{Head: head}, tip: head}
	repo := itemOf(t, c.s, c.plan.Repo)
	call(t, c.s, op, Request{Op: "gates", ID: repo.ID, Version: repo.Version, Item: Item{Gates: &testGates}})
	c.linked, c.loose = c.prepared(t, c.other.ID), c.prepared(t, "")
	c.s.CheckWork = func(at Attempt) BranchStatus { c.calls = append(c.calls, at.ID); return c.work }
	c.s.BranchTip = func(_ Item, branch string) string { c.calls = append(c.calls, branch); return c.tip }
	return c
}

// prepared is a planned plan whose second card waits for its first.
func (c *convertible) prepared(t *testing.T, initiative string) Item {
	t.Helper()
	plan, first := repoPlanIn(t, c.s, c.plan.Repo)
	taskAfter(t, c.s, plan.Repo, plan.ID, first.ID)
	if initiative != "" {
		link(t, c.s, plan.ID, InitiativeLink{ID: initiative}, fieldInitiative)
	}
	plan = approve(t, c.s, plan)
	plan = *call(t, c.s, op, Request{Op: "state", ID: plan.ID, Version: plan.Version, State: "planned"}).Item
	storeWrite(t, c.s, func(tx *Tx) {
		tx.PutAttempt(Attempt{ID: "a9" + plan.ID[1:], Item: first.ID, State: "ended", Host: "devbox", Branch: "engine/" + first.ID})
	})
	return plan
}

func (c *convertible) asked() []string {
	out := c.calls
	c.calls = nil
	return out
}

// changes is the switch of plan to its other mode, as a previews it.
func (c *convertible) changes(t *testing.T, a Actor, plan string) Request {
	t.Helper()
	preview := call(t, c.s, a, Request{Op: "conversion-preview", ID: plan}).Conversion
	if len(preview.Blockers) != 0 {
		t.Fatalf("the preview is blocked: %v", preview.Blockers)
	}
	return applyMode(Item{ID: plan}, preview)
}

// Every kind of session previews and switches a plan's delivery, both ways, and
// the switch changes nothing but the plan's mode and its version, once.
func TestEverySessionSwitchesAPlansDelivery(t *testing.T) {
	t.Parallel()
	c := newConvertible(t)
	for kind, send := range c.clients(t) {
		for _, plan := range []string{c.linked.ID, c.loose.ID} {
			for _, mode := range []string{DeliveryPlan, DeliveryTask} {
				c.switches(t, kind, plan, mode, must(t, kind, send))
			}
		}
	}
}

// switches has the session of that kind preview plan's change to mode, make it
// and repeat it.
func (c *convertible) switches(t *testing.T, kind, plan, mode string, do func(Request) Response) {
	t.Helper()
	c.asked()
	preview := do(Request{Op: "conversion-preview", ID: plan}).Conversion
	if preview.Delivery != mode || preview.ApprovalRequired || len(preview.Remaining) != 2 || len(c.asked()) != 1 {
		t.Fatalf("the %s session previews %+v", kind, preview)
	}
	before, told := mustSnapshot(t, c.s), len(toOperator(t, c.s, plan))
	r := applyMode(Item{ID: plan}, preview)
	if u := do(r).Updates[0]; u.Author != c.sessions()[kind].Name || u.Kind != "delivery" || !strings.HasPrefix(u.Body, "delivery: "+mode) {
		t.Errorf("the update of the %s session: %+v", kind, u)
	}
	after := mustSnapshot(t, c.s)
	want, got := before.Items[plan], after.Items[plan]
	if got.Version != want.Version+1 || got.Delivery != mode || got.Integration == nil {
		t.Errorf("the %s session switched to %+v", kind, got)
	}
	want.Version, want.Delivery, want.Integration, want.Gates = got.Version, got.Delivery, got.Integration, got.Gates
	before.Items[plan] = want
	if !reflect.DeepEqual(before.Items, after.Items) {
		t.Errorf("the switch by the %s session changed more than the mode of %s", kind, plan)
	}
	notices := toOperator(t, c.s, plan)[told:]
	if len(notices) != 1 || !strings.Contains(notices[0].Lead, "edited "+plan) || !strings.Contains(notices[0].Detail, "Changed: delivery.") {
		t.Errorf("the operator is told %+v", notices)
	}
	c.asked()
	if again := do(r).Item; again.Version != got.Version || len(c.asked()) != 0 {
		t.Errorf("a retry by the %s session: %+v", kind, again)
	}
}

// A new plan takes the mode its session names, and the repository's default
// without one.
func TestEverySessionChoosesANewPlansDelivery(t *testing.T) {
	t.Parallel()
	c := newConvertible(t)
	before := itemOf(t, c.s, c.plan.Repo)
	for kind, a := range c.sessions() {
		for mode, want := range map[string]string{DeliveryPlan: DeliveryPlan, DeliveryTask: DeliveryTask, "": DeliveryTask} {
			for _, link := range []*InitiativeLink{nil, {ID: c.other.ID}} {
				got := call(t, c.s, a, Request{Op: "create", Item: Item{Kind: "plan", Repo: before.ID, Title: "New", Body: "x", Delivery: mode, Initiative: link}}).Item
				if got.Delivery != want || (got.Integration != nil) != (want == DeliveryPlan) || !reflect.DeepEqual(got.Gates, &testGates) || got.ApprovedVersion != 0 {
					t.Errorf("the %s session's plan in %q: %+v", kind, mode, got)
				}
			}
		}
		for _, bad := range []Item{{Kind: "plan", Delivery: "branch"}, {Kind: "task", Plan: c.loose.ID, Delivery: DeliveryPlan}} {
			bad.Repo, bad.Title, bad.Body = before.ID, "New", addedCard
			if got := refusedWith(t, c.s, a, Request{Op: "create", Item: bad}); got != 400 {
				t.Errorf("a %s in %s by the %s session: HTTP %d", bad.Kind, bad.Delivery, kind, got)
			}
		}
	}
	if after := itemOf(t, c.s, before.ID); after.Version != before.Version || after.Delivery != before.Delivery {
		t.Errorf("the default changed: %+v", after)
	}
}

// No host is asked for a request that is refused whatever it would answer.
func TestARefusedConversionAsksNoHost(t *testing.T) {
	t.Parallel()
	c := newConvertible(t)
	storeWrite(t, c.s, func(tx *Tx) { // work of the other repository to ask about
		tx.PutAttempt(Attempt{ID: "a900", Item: c.farTask.ID, State: "ended", Host: "devbox", Branch: "x"})
	})
	good := c.changes(t, op, c.loose.ID)
	if got := c.asked(); !slices.Equal(got, []string{"a9" + c.loose.ID[1:]}) {
		t.Fatalf("a preview asked %v", got)
	}
	but := func(change func(*Request)) Request { r := good; r.Key = Secret(); change(&r); return r }
	name := itemOf(t, c.s, c.farPlan.ID).Name
	repo := itemOf(t, c.s, c.plan.Repo)
	used := Secret()
	for kind, a := range c.sessions() {
		call(t, c.s, a, Request{Op: "say", ID: c.own.ID, Body: "x", Key: used, Recipient: ""})
		c.asked()
		for _, r := range []struct {
			what   string
			r      Request
			status int
		}{
			{"another repository's", but(func(r *Request) { r.ID, r.Version = c.farPlan.ID, c.farPlan.Version }), 403},
			{"another repository's by name", but(func(r *Request) { r.ID, r.Version = name, c.farPlan.Version }), 403},
			{"a preview of it", Request{Op: "conversion-preview", ID: c.farPlan.ID}, 403},
			{"a wrong name", Request{Op: "conversion-preview", ID: "wrong-" + c.loose.ID}, 400},
			{"a task", Request{Op: "conversion-preview", ID: c.single.ID}, 404},
			{"the default", but(func(r *Request) { r.ID, r.Version = repo.ID, repo.Version }), 403},
			{"a stale version", but(func(r *Request) { r.Version-- }), 409},
			{"no mode", but(func(r *Request) { r.Item.Delivery = "branch" }), 400},
			{"its own mode", but(func(r *Request) { r.Item.Delivery = DeliveryTask }), 409},
			{"with gates", but(func(r *Request) { r.Item.Gates = &testGates }), 403},
			{"with a branch", but(func(r *Request) { r.Item.Integration = &Integration{Branch: "mine"} }), 403},
			{"with a question", but(func(r *Request) { r.Recipient, r.RequiresReply = "operator", true }), 403},
			{"a used key", but(func(r *Request) { r.Key = used }), 409},
		} {
			if got := refusedWith(t, c.s, a, r.r); got != r.status {
				t.Errorf("%s by the %s session: HTTP %d, want %d", r.what, kind, got, r.status)
			}
			if got := c.asked(); len(got) != 0 {
				t.Errorf("%s by the %s session asked %v", r.what, kind, got)
			}
		}
	}
	for _, r := range []Request{good, {Op: "conversion-preview", ID: c.loose.ID}} {
		reject(t, c.s, coordinatorActor, r, 403)
	}
	storeWrite(t, c.s, func(tx *Tx) {
		changeAttempt(tx, c.executor.Attempt, func(at *Attempt) { at.State = "ended" })
	})
	for _, r := range []Request{good, {Op: "conversion-preview", ID: c.loose.ID}} {
		reject(t, c.s, c.executor, r, 403)
	}
	if got := c.asked(); len(got) != 0 {
		t.Errorf("the coordinator or an ended session asked %v", got)
	}
	if now := itemOf(t, c.s, c.loose.ID); now.Version != c.loose.Version {
		t.Errorf("a refused switch changed %+v", now)
	}
}

// What holds a switch for the operator holds it for a session.
func TestASessionsSwitchKeepsEveryCheck(t *testing.T) {
	t.Parallel()
	c := newConvertible(t)
	for kind, a := range c.sessions() {
		plan := c.prepared(t, "")
		refuse := func(what string, r Request, says string) {
			t.Helper()
			r.Key = Secret()
			_, err := c.s.Execute(a, r)
			if got := problemText(t, err, 409); !strings.Contains(got, says) {
				t.Errorf("%s by the %s session: %q", what, kind, got)
			}
		}
		r := c.changes(t, a, plan.ID)
		without := r
		without.Snapshot = ""
		refuse("no snapshot", without, "stale snapshot")
		c.work.Head = strings.Repeat("b", 40)
		refuse("a branch that moved", r, "stale snapshot")
		c.work.Problem = "dirty worktree"
		refuse("a dirty worktree", r, "dirty worktree")
		c.work = BranchStatus{Head: head}
		runPlan(t, c.s, plan.ID)
		r.Version = itemOf(t, c.s, plan.ID).Version
		refuse("a running plan", r, "stop dispatch")
		call(t, c.s, op, Request{Op: "stop", ID: plan.ID})

		r = c.changes(t, a, plan.ID)
		task := call(t, c.s, op, Request{Op: "list", State: "task", ID: plan.ID}).Items[0]
		call(t, c.s, a, Request{Op: "edit", ID: task.ID, Version: task.Version, Set: []string{"title"}, Item: Item{Title: "Since then"}})
		refuse("a card edited since", r, "stale snapshot")
		call(t, c.s, a, c.changes(t, a, plan.ID))
		if err := c.s.RecordBranch(plan.ID, head, head); err != nil {
			t.Fatal(err)
		}
		r = c.changes(t, a, plan.ID)
		c.tip = strings.Repeat("c", 40)
		refuse("an integration branch that moved", r, "integration branch")
		c.tip = head
		call(t, c.s, a, r)
		storeWrite(t, c.s, func(tx *Tx) { changeItem(tx, plan.ID, func(it *Item) { it.OneShot = true }) })
		r.Version++
		refuse("a one-shot", Request{Op: "delivery", ID: plan.ID, Version: r.Version, Item: Item{Delivery: DeliveryPlan}}, "one-shots use task delivery")
	}
	_, worker := working(t, c.s, itemOf(t, c.s, c.single.ID))
	call(t, c.s, worker, Request{Op: "conversion-preview", ID: c.alone.ID})
	reject(t, c.s, worker, Request{Op: "delivery", ID: c.alone.ID, Version: itemOf(t, c.s, c.alone.ID).Version, Item: Item{Delivery: DeliveryPlan}}, 409)
}

// A preview covers a wait on another repository's work, and shows a session
// nothing of it.
func TestAPreviewHoldsNoVersionOfAnotherRepository(t *testing.T) {
	t.Parallel()
	c := newConvertible(t)
	approve(t, c.s, c.farPlan)
	call(t, c.s, op, Request{Op: "run", ID: c.loose.ID, Item: Item{After: []string{c.farPlan.ID}}})
	theirs := call(t, c.s, op, Request{Op: "conversion-preview", ID: c.loose.ID}).Conversion
	if theirs.Versions[c.farPlan.ID] == 0 {
		t.Fatalf("the operator's preview: %v", theirs.Versions)
	}
	for kind, a := range c.sessions() {
		got := call(t, c.s, a, Request{Op: "conversion-preview", ID: c.loose.ID}).Conversion
		foreign := []string{c.farPlan.ID, c.farTask.ID}
		if maps.DeleteFunc(theirs.Versions, func(id string, _ int) bool { return slices.Contains(foreign, id) }); got.Snapshot != theirs.Snapshot || !maps.Equal(got.Versions, theirs.Versions) {
			t.Errorf("the %s session previews %v, want %v", kind, got.Versions, theirs.Versions)
		}
	}
	call(t, c.s, c.executor, c.changes(t, c.executor, c.loose.ID))
}
