package control

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

const goAhead = "looks right, go ahead with it"

func quoting(plan, words string) Request { return Request{Op: "approve", ID: plan, Quote: words} }

// say posts text as the operator's, typed in the session at at.
func (c *roundCase) say(text string, at time.Time) Update {
	c.t.Helper()
	return call(c.t, c.s, c.a, entered(c.key, c.a.Attempt, text, at, at)).Updates[0]
}

// entered is vouched, with the time when the operator entered the text.
func entered(priv ed25519.PrivateKey, attempt, text string, submitted, at time.Time) Request {
	r := vouched(priv, attempt, text, submitted)
	r.Pane.Entered = at
	r.Pane.Signature = hex.EncodeToString(ed25519.Sign(priv, PaneMessage(attempt, r.Key, *r.Pane, text)))
	return r
}

// The operator's words, typed after all of the plan was as it is, approve it
// and start it, and both show it.
func TestTheOperatorsWordsInTheSessionApproveAPlan(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	p := newPlanIn(t, c.s, c.a, c.in, false)
	card := newTask(t, c.s, c.repo.ID, p.ID)
	c.pass(time.Minute)
	message := c.say("Yes, "+goAhead+". Mind the cost", *c.now)
	// What changes nothing of the plan or its cards does not matter.
	c.pass(time.Minute)
	call(t, c.s, op, Request{Op: "say", ID: card.ID, Body: "A hint"})
	call(t, c.s, op, Request{Op: "priority", ID: p.ID, Version: itemOf(t, c.s, p.ID).Version, Item: Item{Priority: "P1"}})
	link(t, c.s, p.ID, InitiativeLink{Order: 1}, "order")
	out := call(t, c.s, c.a, quoting(p.ID, goAhead))
	got := itemOf(t, c.s, p.ID)
	if got.State != "approved" || got.ApprovedVersion == 0 || !got.Coordinating {
		t.Fatalf("the plan: %+v", got)
	}
	u := out.Updates[0]
	if u.Author != "operator" || u.Kind != "approve" || u.Quote == nil || *u.Quote != (PaneQuote{Text: goAhead, Message: message.ID, Attempt: c.a.Attempt}) || !strings.Contains(u.Body, "“…"+goAhead+"…”") {
		t.Errorf("its record: %+v", u)
	}
	thread := call(t, c.s, op, Request{Op: "updates", ID: p.ID}).Updates
	if last := thread[len(thread)-1]; last.ID != u.ID {
		t.Errorf("the plan's thread ends in %+v", last)
	}
	approved := call(t, c.s, op, Request{Op: "summary"}).Summary.Approved
	if len(approved) != 1 || approved[0].Plan != p.ID || approved[0].Text != goAhead || approved[0].Shown != "…"+goAhead+"…" || approved[0].Message != message.ID || approved[0].Initiative != c.in.ID {
		t.Errorf("the summary: %+v", approved)
	}
	if a := show(t, c.s, op, c.in.ID).Plans[0].Approval; a == nil || *a != approved[0] {
		t.Errorf("on the initiative: %+v", a)
	}
	if a := call(t, c.s, op, Request{Op: "plan-detail", ID: p.ID}).Approval; a == nil || *a != approved[0] {
		t.Errorf("on the plan: %+v", a)
	}
	byHand := c.plan()
	if a := call(t, c.s, op, Request{Op: "plan-detail", ID: byHand.ID}).Approval; a != nil {
		t.Errorf("a plan approved outside a session quotes %+v", a)
	}
	c.pass(approvalsShown + time.Hour)
	if late := call(t, c.s, op, Request{Op: "summary"}).Summary.Approved; len(late) != 0 {
		t.Errorf("the summary, much later: %+v", late)
	}
	reject(t, c.s, c.a, quoting(p.ID, goAhead), 403) // no unapproved plan
}

// Words from before the last change of the plan or of a card approve nothing:
// they were about something else.
func TestWordsFromBeforeAChangeApproveNothing(t *testing.T) {
	t.Parallel()
	edit := func(c *roundCase, id, body string) {
		call(c.t, c.s, c.a, Request{Op: "edit", ID: id, Version: itemOf(c.t, c.s, id).Version, Set: []string{"body"}, Item: Item{Body: body}})
	}
	changes := map[string]func(*roundCase, Item, Item){
		"the plan is edited": func(c *roundCase, p, _ Item) { edit(c, p.ID, "Something else") },
		"a card is edited":   func(c *roundCase, _, card Item) { edit(c, card.ID, "Build more") },
		"a card is added":    func(c *roundCase, p, _ Item) { newTask(c.t, c.s, c.repo.ID, p.ID) },
		"a card is dropped":  func(c *roundCase, _, card Item) { c.drop(card.ID) },
		"a card is deleted":  func(c *roundCase, _, card Item) { call(c.t, c.s, op, Request{Op: "delete", ID: card.ID}) },
		"a card moves away":  func(c *roundCase, _, card Item) { c.move(card.ID, newPlanIn(c.t, c.s, op, c.in, false).ID) },
		"a card moves in": func(c *roundCase, p, _ Item) {
			c.move(newTask(c.t, c.s, c.repo.ID, newPlanIn(c.t, c.s, op, c.in, false).ID).ID, p.ID)
		},
		"a session gives the plan a priority": func(c *roundCase, p, _ Item) {
			call(c.t, c.s, c.a, Request{Op: "priority", ID: p.ID, Version: itemOf(c.t, c.s, p.ID).Version, Item: Item{Priority: "P0"}})
		},
		"a card moved within": func(c *roundCase, p, card Item) { edit(c, card.ID, "Build less"); edit(c, card.ID, "Build it") },
	}
	for what, change := range changes {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			c := newRoundCase(t)
			p := newPlanIn(t, c.s, c.a, c.in, false)
			card := newTask(t, c.s, c.repo.ID, p.ID)
			newTask(t, c.s, c.repo.ID, p.ID)
			c.pass(time.Minute)
			c.say(goAhead, *c.now)
			c.pass(time.Minute)
			change(c, p, card)
			at := *c.now
			c.pass(time.Minute)
			c.refused("typed before")
			// Typed ten seconds before it, and posted after: another session's
			// skew allows that, this does not.
			c.say(goAhead, at.Add(-10*time.Second))
			c.refused("typed just before, and posted after")
			c.say(goAhead, at)
			c.refused("typed at the same moment")
			c.say(goAhead, at.Add(time.Second))
			if got := call(t, c.s, c.a, quoting(p.ID, goAhead)).Item; got.State != "approved" {
				t.Errorf("typed after: %+v", got)
			}
		})
	}
}

// Words whose time proves nothing approve nothing either: entered before the
// change, though submitted after the turn that made it; stamped by a clock that
// runs ahead; or with no time of entry. The session is told why.
func TestWordsOfAnUncertainTimeApproveNothing(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	p := newPlanIn(t, c.s, c.a, c.in, false)
	typed := *c.now
	c.pass(time.Minute)
	call(t, c.s, c.a, Request{Op: "edit", ID: p.ID, Version: p.Version, Set: []string{"body"}, Item: Item{Body: "Something else"}})
	c.pass(time.Minute)
	now := *c.now
	for _, x := range []struct {
		what               string
		submitted, entered time.Time
		why                string
	}{
		{"queued during the turn", now, typed, "before that change"},
		{"a clock two minutes ahead", now.Add(2 * time.Minute), now.Add(2 * time.Minute), "runs ahead of the server's"},
		{"entry after submission", now, now.Add(time.Second), "could not tell when they were typed"},
		{"no submission time", time.Time{}, now, "could not tell when they were typed"},
		{"no time of entry", now, time.Time{}, "could not tell when they were typed. The operator can approve directly"},
	} {
		call(t, c.s, c.a, entered(c.key, c.a.Attempt, goAhead, x.submitted, x.entered))
		r := quoting(p.ID, goAhead)
		r.Key = Secret()
		if _, err := c.s.Execute(c.a, r); err == nil || !strings.Contains(err.Error(), x.why) {
			t.Errorf("%s: %v", x.what, err)
		}
	}
	altered := entered(c.key, c.a.Attempt, goAhead, now, typed)
	altered.Pane.Entered = now
	call(t, c.s, c.a, altered)
	c.refused("another time than the signed one")
	c.say(goAhead, now)
	call(t, c.s, c.a, quoting(p.ID, goAhead))
}

// refused checks that the words approve no plan of the initiative that is not
// approved.
func (c *roundCase) refused(what string) {
	c.t.Helper()
	for _, p := range show(c.t, c.s, op, c.in.ID).Plans {
		if p.State != "prepare" || p.Idea {
			continue
		}
		r := quoting(p.ID, goAhead)
		r.Key = Secret()
		_, err := c.s.Execute(c.a, r)
		if err == nil || !strings.Contains(err.Error(), "ask whether to start it") {
			c.t.Errorf("%s: approving %s gives %v", what, p.ID, err)
		}
	}
}

func (c *roundCase) move(card, plan string) {
	c.t.Helper()
	call(c.t, c.s, op, Request{Op: "edit", ID: card, Version: itemOf(c.t, c.s, card).Version, Set: []string{"plan"}, Item: Item{Plan: plan}})
}

func TestWordsThatAreNotTheOperatorsHereApproveNothing(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	p := newPlanIn(t, c.s, c.a, c.in, false)
	c.pass(time.Minute)
	reject(t, c.s, c.a, Request{Op: "approve", ID: p.ID}, 403)
	c.refused("nothing typed")

	_, stranger, _ := ed25519.GenerateKey(rand.Reader)
	call(t, c.s, c.a, entered(stranger, c.a.Attempt, goAhead, *c.now, *c.now))
	c.refused("signed by another key")
	unseen := entered(c.key, c.a.Attempt, goAhead, *c.now, *c.now)
	unseen.Pane.Transcript = false
	call(t, c.s, c.a, unseen)
	c.refused("not in the transcript")
	call(t, c.s, c.a, Request{Op: "pane-input", Body: goAhead})
	c.refused("unsigned")
	c.say("/loop "+goAhead, *c.now)
	c.refused("a harness command")
	c.say(goAhead, time.Time{})
	c.refused("with no time")
	call(t, c.s, c.a, Request{Op: "say", ID: c.in.ID, Body: goAhead})
	c.refused("the session's own words")
	call(t, c.s, op, Request{Op: "say", ID: c.in.ID, Body: goAhead})
	c.refused("a comment, which is not typed here")
	c.say("no, do not "+goAhead[:10], *c.now)
	c.refused("half the quote")

	// The session before this one heard them; this one did not.
	c.say(goAhead, *c.now)
	call(t, c.s, op, Request{Op: OpSessionClose, ID: c.in.ID})
	c.open()
	c.refused("typed in another session")
	c.pass(time.Second)
	c.say(goAhead, *c.now)

	// A plan may be elsewhere in this repository. An idea and a merge still wait.
	other := newInitiative(t, c.s, c.repo.ID)
	foreign, idea := newPlanIn(t, c.s, op, other, false), newPlanIn(t, c.s, op, c.in, true)
	loose := *call(t, c.s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: c.repo.ID, Title: "Loose", Body: "Alone"}}).Item
	task := newTask(t, c.s, c.repo.ID, p.ID)
	c.pass(time.Second)
	c.say(goAhead, *c.now)
	call(t, c.s, c.a, quoting(foreign.ID, goAhead))
	call(t, c.s, c.a, quoting(loose.ID, goAhead))
	reject(t, c.s, c.a, quoting(idea.ID, goAhead), 409)
	reject(t, c.s, c.a, quoting(task.ID, goAhead), 403)
	reject(t, c.s, c.a, quoting(c.in.ID, goAhead), 403)
	reject(t, c.s, c.a, Request{Op: "merge-approve", ID: task.ID, MergeHead: sha('a'), Body: "They said so"}, 403)
	reject(t, c.s, c.a, Request{Op: "merge-approve", ID: task.ID, MergeHead: sha('a'), Quote: goAhead}, 403)
	reject(t, c.s, c.a, Request{Op: "run", ID: p.ID, Quote: goAhead}, 400)
	reject(t, c.s, op, quoting(p.ID, goAhead), 400) // the operator needs no quote
	extra := quoting(p.ID, goAhead)
	extra.Item.After = []string{loose.ID}
	reject(t, c.s, c.a, extra, 403)

	worker := newTask(t, c.s, c.repo.ID, approve(t, c.s, newPlanIn(t, c.s, op, c.in, false)).ID)
	runPlan(t, c.s, worker.Plan)
	builder, _ := dispatch(t, c.s, worker)
	reject(t, c.s, builder, quoting(p.ID, goAhead), 409)
	if got := itemOf(t, c.s, p.ID); got.State != "prepare" {
		t.Fatalf("it was approved: %+v", got)
	}
	call(t, c.s, c.a, quoting(p.ID, goAhead))
}

// A clear before the loop first looked is told by the conversation that engine
// named.
func TestAClearBeforeTheFirstLookIsSeen(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	p := newPlanIn(t, c.s, c.a, c.in, false)
	named := c.kept().Conversation
	c.pass(time.Minute)
	c.say(goAhead, *c.now)
	c.pass(time.Minute)
	if err := c.s.SessionAlive(c.a.Attempt, "", "after-"+named, true); err != nil {
		t.Fatal(err)
	}
	c.refused("typed before the clear")
	if k := c.kept(); named == "" || k.Cleared == 0 || itemOf(t, c.s, p.ID).State != "prepare" {
		t.Errorf("the session: %+v", k)
	}
}

// A conversation that was cleared took what the words were about with it. The
// attempt stays, so only the clear tells them apart.
func TestWordsFromBeforeAClearApproveNothing(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	p := newPlanIn(t, c.s, c.a, c.in, false)
	alive := func(conversation string) {
		t.Helper()
		if err := c.s.SessionAlive(c.a.Attempt, "", conversation, true); err != nil {
			t.Fatal(err)
		}
	}
	first := c.kept().Conversation
	alive(first)
	if k := c.kept(); k.Cleared != 0 {
		t.Fatalf("no clear, yet %+v", k)
	}
	c.pass(time.Minute)
	c.say(goAhead, *c.now)
	typed := *c.now
	c.pass(time.Minute)
	alive(first)
	alive("") // its host could not tell
	alive("another")
	c.refused("typed before the clear")
	r := quoting(p.ID, goAhead)
	r.Key = Secret()
	if _, err := c.s.Execute(c.a, r); err == nil || !strings.Contains(err.Error(), "after this conversation began") {
		t.Errorf("the session is not told why: %v", err)
	}
	c.pass(time.Minute)
	alive("another")
	c.say(goAhead, typed)
	c.refused("typed before the clear, and posted after")
	c.say(goAhead, *c.now)
	if got := call(t, c.s, c.a, quoting(p.ID, goAhead)).Item; got.State != "approved" {
		t.Errorf("typed after: %+v", got)
	}
}

func TestQuotedApprovalSurvivesRestoringThePlansInitiative(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	other := newInitiative(t, c.s, c.repo.ID)
	idea := newIdea(t, c.s, other, "Measure")
	call(t, c.s, op, Request{Op: "delete", ID: other.ID, Body: "Set aside"})
	c.pass(time.Minute)
	c.say(goAhead, *c.now)
	call(t, c.s, c.a, quoting(idea.ID, goAhead))
	call(t, c.s, op, Request{Op: "restore", ID: other.ID})
	view := show(t, c.s, op, other.ID)
	if len(view.Plans) != 1 || view.Plans[0].Idea || view.Plans[0].State != "approved" || !itemOf(t, c.s, idea.ID).Coordinating {
		t.Fatalf("restored: %+v", view.Plans)
	}
}
