package control

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPlansOfAnInitiativeAreGroupedWhereItsFirstOneStands(t *testing.T) {
	t.Parallel()
	one, two := &InitiativeRef{ID: "n1"}, &InitiativeRef{ID: "n2"}
	plan := func(id string, in *InitiativeRef) SummaryPlan { return SummaryPlan{ID: id, Initiative: in} }
	read := func(plans ...SummaryPlan) string {
		var out []string
		for _, g := range GroupPlans(plans, SummaryPlan.InInitiative) {
			var ids []string
			for _, p := range g.Plans {
				ids = append(ids, p.ID)
			}
			name := ""
			if g.Initiative != nil {
				name = g.Initiative.ID + ":"
			}
			out = append(out, name+strings.Join(ids, ","))
		}
		return strings.Join(out, " ")
	}
	if got := read(plan("p1", nil), plan("p2", one), plan("p3", nil), plan("p4", two), plan("p5", one)); got != "p1 n1:p2,p5 p3 n2:p4" {
		t.Errorf("groups: %s", got)
	}
	if got := read(plan("p1", nil), plan("p2", nil)); got != "p1 p2" {
		t.Errorf("without an initiative: %s", got)
	}
	if got := read(); got != "" {
		t.Errorf("of nothing: %s", got)
	}
}

// Every report names the initiative of a plan, and none of a plan that has
// none or whose initiative is deleted. An idea is in no report.
func TestReportsNameThePlansInitiative(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	from := *now
	repo, alone := repoPlan(t, s)
	in := newInitiative(t, s, repo.ID)
	linked := newPlanIn(t, s, op, in, false)
	idea := newIdea(t, s, in, "Maybe")
	ref := &InitiativeRef{ID: in.ID, Name: "demo-goal-" + in.ID, Title: "Reach the goal"}
	for _, p := range []Item{alone, linked} {
		task := newTask(t, s, repo.ID, p.ID)
		approve(t, s, p)
		call(t, s, op, Request{Op: "run", ID: p.ID})
		complete(t, s, task.ID, "")
		next := newTask(t, s, repo.ID, p.ID)
		edit(t, s.Store, func(tx *Tx) {
			at := Attempt{ID: "a" + next.ID[1:], Item: next.ID, Host: "mac", Harness: "demo", State: "running", Started: from}
			tx.PutAttempt(at)
			it := tx.item(next.ID)
			it.State, it.Attempt = "running", at.ID
			tx.PutItem(it)
		})
	}
	*now = from.Add(time.Hour)
	check := func(what string, want *InitiativeRef) {
		t.Helper()
		summary, status := call(t, s, op, Request{Op: "summary"}).Summary, call(t, s, op, Request{Op: OpStatus}).Status
		reads := map[string]map[string]*InitiativeRef{"summary": {}, "status": {}, "progress": {}}
		for _, p := range slices.Concat(summary.Running, summary.Pending) {
			reads["summary"][p.ID] = p.Initiative
		}
		for _, p := range status.Running {
			reads["status"][p.ID] = p.Initiative
		}
		for _, w := range reportFor(t, s, from.Add(-time.Hour), time.Time{}).Delivered[0].Work {
			reads["progress"][w.ID] = w.Initiative
		}
		for name, got := range reads {
			if !reflect.DeepEqual(got, map[string]*InitiativeRef{alone.ID: nil, linked.ID: want}) {
				t.Errorf("%s: the %s names %+v, idea %s, want %+v", what, name, got, idea.ID, want)
			}
		}
	}
	check("linked", ref)
	call(t, s, op, Request{Op: "delete", IDs: []string{in.ID, idea.ID}}) // without it, the idea is a plan to approve
	check("its initiative deleted", nil)
}

// A round that waits is in the summary and the status under its own list, and
// in no list of stuck work or of questions.
func TestReportsListTheRoundsThatWaitApartFromStuckWork(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	read := func(what string, kinds ...string) []WaitingRound {
		t.Helper()
		sum, status := call(t, c.s, op, Request{Op: "summary"}).Summary, call(t, c.s, op, Request{Op: OpStatus}).Status
		if len(sum.Attention) != 0 || len(status.Stuck) != 0 {
			t.Errorf("%s: stuck %+v %+v", what, sum.Attention, status.Stuck)
		}
		if !slices.Equal(sum.Waiting, status.Waiting) {
			t.Errorf("%s: the summary says %+v and the status %+v", what, sum.Waiting, status.Waiting)
		}
		var got []string
		for _, w := range status.Waiting {
			got = append(got, w.Kind)
			if w.Initiative != (InitiativeRef{ID: c.in.ID, Name: "demo-goal-" + c.in.ID, Title: "Reach the goal"}) || w.Number != 1 || w.Next != "engine attach "+c.in.ID {
				t.Errorf("%s: %+v", what, w)
			}
		}
		if !slices.Equal(got, kinds) {
			t.Errorf("%s: waiting %v, want %v", what, got, kinds)
		}
		return status.Waiting
	}
	read("no round")
	p := c.plan()
	c.drop(p.ID)
	c.learn(p.ID)
	c.step(RoundBegun)
	read("being prepared")
	c.pass(RoundLate)
	if w := read("late", RoundIsLate)[0]; !strings.Contains(w.Text, "Round 1 is late") || !w.Since.Equal(c.round().Due) {
		t.Errorf("late: %+v", w)
	}
	if err := c.s.RoundSeen(c.a.Attempt, "https://apps.example/s1", "a dialog"); err != nil {
		t.Fatal(err)
	}
	c.pass(RoundPrompt)
	if w := read("late, at a prompt", RoundAsks)[0]; !strings.Contains(w.Text, "waits for a dialog. Round 1 is late") {
		t.Errorf("late, at a prompt: %+v", w)
	}
	call(t, c.s, c.a, readied(c.in.ID, nil))
	c.pass(3 * 24 * time.Hour)
	if w := read("ready", RoundInvites)[0]; w.Text != "The next step is ready: It worked" || !w.Since.Equal(c.round().Ready) {
		t.Errorf("ready: %+v", w)
	}
	call(t, c.s, c.a, vouched(c.key, c.a.Attempt, "Show me", *c.now))
	read("they came")
}

func TestTheListOfInitiativesSaysWhatRunsAndWaits(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	list := func() []InitiativeRow { t.Helper(); return call(t, c.s, op, Request{Op: OpInitiatives}).Initiatives }
	c.pass(time.Hour)
	other := newInitiative(t, c.s, c.repo.ID)
	if got := list(); len(got) != 2 || got[0].ID != other.ID || !got[0].Moved.Equal(*c.now) || got[0].Round != nil || got[0].Repo != "owner/demo" {
		t.Fatalf("the last to move is not first: %+v", got)
	}
	c.pass(time.Hour)
	ran, dropped, gone := c.plan(), c.plan(), c.plan()
	newIdea(t, c.s, c.in, "Maybe")
	for _, p := range []Item{ran, gone} {
		call(t, c.s, op, Request{Op: "run", ID: p.ID})
		task := newTask(t, c.s, c.repo.ID, p.ID)
		edit(t, c.s.Store, func(tx *Tx) {
			it := tx.item(task.ID)
			it.State, it.Attempt = "running", "a9"+it.ID[1:]
			tx.PutItem(it)
			tx.PutAttempt(Attempt{ID: it.Attempt, Item: it.ID, Host: "mac", Harness: "demo", State: "running", Started: *c.now})
		})
	}
	edit(t, c.s.Store, func(tx *Tx) {
		it := tx.item(gone.ID)
		it.Deleted = &Deletion{At: *c.now}
		tx.PutItem(it)
	})
	c.drop(dropped.ID)
	c.learn(dropped.ID)
	c.step(RoundBegun)
	call(t, c.s, c.a, readied(c.in.ID, nil))
	got := list()
	first := got[0]
	if first.ID != c.in.ID || first.State != InitiativeOpen || !slices.Equal(first.Running, []string{WorkName(c.repo, ran)}) || first.Plans != 1 || first.Ideas != 1 || first.Done != 0 ||
		first.Round == nil || first.Round.Ready.IsZero() {
		t.Errorf("the list: %+v", first)
	}
	call(t, c.s, op, Request{Op: "delete", ID: other.ID})
	if got := list(); len(got) != 1 {
		t.Errorf("a deleted initiative is listed: %+v", got)
	}
	reject(t, c.s, c.a, Request{Op: OpInitiatives}, 403)
	reject(t, c.s, coordinatorActor, Request{Op: OpInitiatives}, 403)
}
