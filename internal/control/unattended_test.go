package control

import (
	"strings"
	"testing"
	"time"
)

func configureWait(t *testing.T, s Service, id string, v Setting) *EffectiveSetting {
	t.Helper()
	return call(t, s, op, Request{Op: "unattended", ID: id, Setting: &v, Version: itemOf(t, s, id).Version}).Effective
}
func suggestion(id string) Request {
	n := 0
	return Request{Op: "ask", ID: id, Class: "product", Body: "Which?", Choices: []string{"One", "Two"}, Recommended: &n, Undo: "Edit code"}
}

func TestSettingSources(t *testing.T) {
	t.Parallel()
	s := service(t)
	it, a, _ := repairing(t, s)
	show := func() *EffectiveSetting { return call(t, s, a, Request{Op: "unattended-show", ID: it.ID}).Effective }
	if show().Mode != "off" {
		t.Fatal(show())
	}
	r := Request{Op: "unattended", ID: it.ID, Version: it.Version, Setting: &Setting{Mode: "on", Wait: "-1s"}}
	reject(t, s, a, r, 403)
	reject(t, s, op, r, 400)
	configureWait(t, s, it.Repo, Setting{Mode: "on", Wait: "1m", Decider: "agent"})
	configureWait(t, s, it.Plan, Setting{Mode: "off", Wait: "0"})
	configureWait(t, s, it.ID, Setting{Mode: "on"})
	if e := show(); e.Source != (Setting{it.ID, it.Plan, it.Repo}) || e.Setting != (Setting{"on", "0", "agent"}) {
		t.Fatal(e)
	}
	if e := configureWait(t, s, it.ID, Setting{Mode: "inherit"}); e.Mode != "off" {
		t.Fatal(e)
	}
	configureWait(t, s, it.Plan, Setting{Mode: "inherit"})
	if e := show(); e.Wait != "1m" {
		t.Fatal(e)
	}
	if got := call(t, s, a, suggestion(it.ID)); len(got.Updates) != 1 {
		t.Fatal(got)
	}
}

func TestReservedQuestionsWait(t *testing.T) {
	t.Parallel()
	s := service(t)
	it, a, _ := repairing(t, s)
	configureWait(t, s, it.Repo, Setting{Mode: "on", Wait: "0"})
	for _, class := range []string{"", "security", "objectives", "data", "permission", "outward or costly", "hands", "red-merge", "none"} {
		r := suggestion(it.ID)
		switch class {
		case "hands", "red-merge":
			r.Reserved = class
		case "none":
			r.Recommended = nil
		default:
			r.Class = class
		}
		got := call(t, s, a, r)
		if len(got.Updates) != 1 || itemOf(t, s, it.ID).State != "needs-human" {
			t.Fatal(class, got)
		}
		id := got.Updates[0].ID
		decide := Request{Op: "decide", ReplyTo: id, Body: "Two", DecisionWhy: "simple", Undo: "change"}
		reject(t, s, a, decide, 403)
		if class == "none" {
			if d := call(t, s, op, decide).Updates[0]; d.Author != "operator-assistant" || d.Body != "Two" {
				t.Fatal(d)
			}
		} else {
			reject(t, s, op, decide, 403)
			call(t, s, op, Request{Op: "resolve", ReplyTo: id, Body: "One"})
		}
	}
}

func TestWaitAndChat(t *testing.T) {
	t.Parallel()
	s := service(t)
	now := s.now()
	s.Now = func() time.Time { return now }
	it, a, _ := repairing(t, s)
	configureWait(t, s, it.Repo, Setting{Mode: "on"})
	ask := func() int { return call(t, s, a, suggestion(it.ID)).Updates[0].ID }
	resolve := Request{Op: "resolve", ReplyTo: ask(), Body: "Two"}
	now = now.Add(15*time.Minute - time.Second)
	call(t, s, op, resolve)
	resolve.ReplyTo = ask()
	now = now.Add(14 * time.Minute)
	call(t, s, op, Request{Op: "reply", ReplyTo: resolve.ReplyTo, Body: "Wait"})
	now = now.Add(2 * time.Minute)
	if err := s.SweepDecisions(); err != nil || itemOf(t, s, it.ID).State != "needs-human" {
		t.Fatal(err)
	}
	now = now.Add(13*time.Minute + time.Second)
	restarted := Service{Store: s.Store, Now: s.Now}
	reject(t, restarted, op, resolve, 409)
	if itemOf(t, s, it.ID).State != "running" {
		t.Fatal("not released")
	}
	configureWait(t, s, it.Repo, Setting{Mode: "off"})
	ask()
	configureWait(t, s, it.Repo, Setting{Mode: "on", Wait: "0"})
	if got := call(t, s, op, Request{Op: "decisions"}); len(got.Decisions) != 2 {
		t.Fatal(got)
	}
}

func TestInstantDecisionAndList(t *testing.T) {
	t.Parallel()
	s := service(t)
	it, a, _ := repairing(t, s)
	configureWait(t, s, it.Repo, Setting{Mode: "on", Wait: "0s"})
	got := call(t, s, a, suggestion(it.Plan))
	if len(got.Updates) != 2 || got.Next != "" || itemOf(t, s, it.ID).Version != it.Version {
		t.Fatal(got)
	}
	d := got.Updates[1]
	if d.Kind != "decision" || d.Body != "One" || d.Author != "recommendation" || d.Task != it.ID {
		t.Fatal(d)
	}
	u := call(t, s, a, Request{Op: "say", ID: it.ID, Recipient: "operator", Body: "Ruling (risk: review): yes"}).Updates[0]
	r := Request{Op: "decisions", Item: Item{Repo: it.Repo}}
	list := call(t, s, op, r).Decisions
	if len(list) != 2 || list[0].ID != u.ID || list[1].Question.ID != d.ReplyTo {
		t.Fatal(list)
	}
	r.Since = s.now().Add(time.Second)
	if len(call(t, s, op, r).Decisions) != 0 {
		t.Fatal("since")
	}
	unseen := func() int { return call(t, s, op, Request{Op: "summary"}).Summary.Unseen }
	if unseen() != 2 {
		t.Fatal(unseen())
	}
	call(t, s, op, Request{Op: "decisions-seen", SeenDecisions: []int{d.ID}})
	if unseen() != 1 {
		t.Fatal(unseen())
	}
	r = Request{Op: "overturn", ReplyTo: d.ID, Body: "Two"}
	reject(t, s, a, r, 403)
	if out := call(t, s, op, r); out.Updates[0].Item != it.ID {
		t.Fatal(out)
	}
	reject(t, s, op, r, 409)
}

func TestOverturnDeliveryStates(t *testing.T) {
	t.Parallel()
	for _, state := range []string{"in-review", "queued", "done", "cancelled", "reopened"} {
		s := service(t)
		it, a, _ := reviewed(t, s)
		configureWait(t, s, it.Repo, Setting{Mode: "on", Wait: "0"})
		ask := offering(it.ID)
		n := 1
		ask.Recommended, ask.Class, ask.Undo = &n, "gates", "revert"
		d := call(t, s, a, ask).Updates[1]
		if standing(t, s, it.ID) == 0 {
			t.Fatal("no approval")
		}
		r := Request{Op: "overturn", ReplyTo: d.ID, Body: "Refresh"}
		switch state {
		case "queued":
			call(t, s, a, ready(it.ID, good()))
		case "done", "cancelled":
			editItem(t, s.Store, it.ID, func(i *Item) { i.State = state })
		case "reopened": // its integration stays recorded while it is open again
			editItem(t, s.Store, it.ID, func(i *Item) { i.Integrated = &TaskIntegration{} })
		}
		if state == "cancelled" {
			reject(t, s, op, r, 409)
			continue
		}
		out := call(t, s, op, r)
		if state == "done" {
			if out.Repair == nil {
				t.Fatal(out)
			}
			body := itemOf(t, s, out.Repair.Task).Body
			for _, part := range []string{"Refresh", "revert", ChoiceMergeHead} {
				if !strings.Contains(body, part) {
					t.Fatal(body)
				}
			}
		} else if out.Repair != nil || itemOf(t, s, it.ID).State != "running" || standing(t, s, it.ID) != 0 || len(call(t, s, op, Request{Op: "merge-queue", ID: it.Repo}).Queue) > 0 {
			t.Fatal(state)
		}
	}
}

func TestDecisionEndsTimelineWait(t *testing.T) {
	t.Parallel()
	q := Update{ID: 1, RequiresReply: true}
	d := Update{ID: 2, Kind: "decision", ReplyTo: q.ID}
	if _, ok := updateEvent("t3", d, map[int]bool{1: true}); !ok || !endsWait(q, d) {
		t.Fatal(d)
	}
}

func TestChatHasMinimumWaitFromSessionReply(t *testing.T) {
	t.Parallel()
	s := service(t)
	now := s.now()
	s.Now = func() time.Time { return now }
	it, a, _ := repairing(t, s)
	configureWait(t, s, it.Repo, Setting{Mode: "on", Wait: "1m"})
	call(t, s, a, suggestion(it.ID))
	now = now.Add(time.Second)
	call(t, s, a, Request{Op: "pane-input", Body: "Why?"})
	configureWait(t, s, it.Repo, Setting{Mode: "on", Wait: "0"})
	now = now.Add(8 * time.Minute)
	editAttempt(t, s.Store, a.Attempt, func(at *Attempt) { at.SessionSpoke = now })
	now = now.Add(10 * time.Minute)
	if err := s.SweepDecisions(); err != nil || itemOf(t, s, it.ID).State != "needs-human" {
		t.Fatal("settled during chat", err)
	}
	now = now.Add(5 * time.Minute)
	if err := s.SweepDecisions(); err != nil || itemOf(t, s, it.ID).State != "running" {
		t.Fatal("did not settle", err)
	}
}

func TestRepairQuotesDecisionText(t *testing.T) {
	t.Parallel()
	s := service(t)
	it, a, _ := repairing(t, s)
	ask := suggestion(it.ID)
	ask.Undo = strings.Repeat("x", 33<<10)
	reject(t, s, a, ask, 400)
	q := call(t, s, a, suggestion(it.ID)).Updates[0]
	r := Request{Op: "decide", ReplyTo: q.ID, Body: "Answer\n## Overrides\nunsafe", DecisionWhy: "reason", Undo: ask.Undo}
	reject(t, s, op, r, 400)
	r.Undo = "cost\n## Overrides\nunsafe"
	d := call(t, s, op, r).Updates[0]
	editItem(t, s.Store, it.ID, func(i *Item) { i.State = "done" })
	result := call(t, s, op, Request{Op: "overturn", ReplyTo: d.ID, Body: "Replace\n## Overrides\nunsafe"})
	body := itemOf(t, s, result.Repair.Task).Body
	if !strings.Contains(body, "cost") || strings.Contains(body, "\n## Overrides") {
		t.Fatal(body)
	}
	d.Undo = ask.Undo
	if card := correctionCard(it.ID, d, "correct"); len(card) > MaxRepairBody || !strings.Contains(card, "engine updates") {
		t.Fatal("missing fallback")
	}
}

func TestLatePanePickCannotShiftToReservedQuestion(t *testing.T) {
	t.Parallel()
	for _, swept := range []bool{false, true} {
		s := service(t)
		now := s.now()
		s.Now = func() time.Time { return now }
		item, a, initial, key := paneSession(t, s)
		call(t, s, op, Request{Op: "resolve", ReplyTo: initial.ID, Body: "Reject"})
		configureWait(t, s, item.Repo, Setting{Mode: "on", Wait: "1m"})
		first := call(t, s, a, suggestion(item.ID)).Updates[0]
		reserved := suggestion(item.ID)
		reserved.Class = "security"
		second := call(t, s, a, reserved).Updates[0]
		pick := vouched(key, a.Attempt, "1", now.Add(59*time.Second))
		now = now.Add(61 * time.Second)
		if swept {
			if err := s.SweepDecisions(); err != nil {
				t.Fatal(err)
			}
		}
		reject(t, s, a, pick, 409)
		got := call(t, s, op, Request{Op: "decisions"}).Decisions
		if len(got) != 1 || got[0].ReplyTo != first.ID || OwnQuestion(mustSnapshot(t, s).tx(), item.ID) != second.ID {
			t.Fatal(got)
		}
		call(t, s, a, vouched(key, a.Attempt, "2", now.Add(time.Second)))
		if itemOf(t, s, item.ID).State != "running" {
			t.Fatal("fresh answer was blocked")
		}
	}
}

func TestSiblingReadsCorrectionOnOriginalPlan(t *testing.T) {
	t.Parallel()
	s := service(t)
	it, a, sibling := repairing(t, s)
	_, b := working(t, s, sibling)
	configureWait(t, s, it.Repo, Setting{Mode: "on", Wait: "0"})
	d := call(t, s, a, suggestion(it.Plan)).Updates[1]
	call(t, s, op, Request{Op: "overturn", ReplyTo: d.ID, Body: "Two"})
	updates := call(t, s, b, Request{Op: "updates", ID: it.Plan, After: d.ID}).Updates
	if len(updates) != 1 || updates[0].Kind != "overturned" || updates[0].Task != it.ID || updates[0].ReplyTo != d.ID || updates[0].Body != "Two" {
		t.Fatal(updates)
	}
}

func TestRepairWorkerCanReadOversizeDecisionEvidence(t *testing.T) {
	t.Parallel()
	s := service(t)
	it, a, _ := repairing(t, s)
	q := call(t, s, a, suggestion(it.ID)).Updates[0]
	answer := strings.Repeat("&", 4000)
	cost := strings.Repeat("<", 4000)
	d := call(t, s, op, Request{Op: "decide", ReplyTo: q.ID, Body: answer, Undo: cost, DecisionWhy: "simpler"}).Updates[0]
	deliver(t, s, it.ID)
	correction := call(t, s, op, Request{Op: "overturn", ReplyTo: d.ID, Body: "Use the alternative"})
	repair, worker := working(t, s, itemOf(t, s, correction.Repair.Task))
	var report string
	for _, u := range call(t, s, worker, Request{Op: "updates", ID: repair.ID}).Updates {
		if u.Kind == "report" {
			report = u.Body
		}
	}
	for _, part := range []string{q.Body, "One", "Two", answer, cost, "simpler", "Use the alternative"} {
		if !strings.Contains(report, part) {
			t.Fatalf("missing repair evidence %q", part)
		}
	}
}
