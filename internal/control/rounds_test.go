package control

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// roundCase is an initiative with an open session, on a clock the test moves.
type roundCase struct {
	t    *testing.T
	s    Service
	now  *time.Time
	repo Item
	in   Item
	a    Actor
	key  ed25519.PrivateKey
}

func newRoundCase(t *testing.T) *roundCase {
	t.Helper()
	c := &roundCase{t: t, s: service(t)}
	now := c.s.now()
	c.now, c.s.Now = &now, func() time.Time { return now }
	c.s.CheckDocument = func(harness, address string) error {
		if harness != "claude" || !strings.HasPrefix(address, "https://docs.example/") {
			return errors.New("not a document of its apps")
		}
		return nil
	}
	c.repo, _ = repoPlan(t, c.s)
	c.in = newInitiative(t, c.s, c.repo.ID)
	c.open()
	return c
}

// open opens the session, whose window signs what is typed in it.
func (c *roundCase) open() {
	c.t.Helper()
	c.a, _ = openSession(c.t, c.s, c.in)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		c.t.Fatal(err)
	}
	c.key = priv
	if err := c.s.SessionOpened(c.a.Attempt, "@1", hex.EncodeToString(pub)); err != nil {
		c.t.Fatal(err)
	}
}

func (c *roundCase) pass(d time.Duration) { *c.now = c.now.Add(d) }

// plan is an approved plan of the initiative.
func (c *roundCase) plan() Item {
	c.t.Helper()
	return approve(c.t, c.s, newPlanIn(c.t, c.s, op, c.in, false))
}

func (c *roundCase) round() Round {
	c.t.Helper()
	var r Round
	inTx(c.t, c.s, func(tx *Tx) { r = tx.round(c.in.ID) })
	return r
}

func (c *roundCase) step(step string) {
	c.t.Helper()
	if err := c.s.RoundStep(c.a.Attempt, c.round(), step, nil); err != nil {
		c.t.Fatal(err)
	}
}

func (c *roundCase) drop(ids ...string) {
	c.t.Helper()
	call(c.t, c.s, op, Request{Op: "drop", IDs: ids, Body: "not needed"})
}

func (c *roundCase) learn(plan string) {
	c.t.Helper()
	link(c.t, c.s, plan, InitiativeLink{Result: "Faster", Lesson: "Measure first"}, "result", "lesson")
}

func readied(id string, change func(*RoundRequest)) Request {
	r := RoundRequest{Kind: RoundNext, Summary: "It worked", Document: "https://docs.example/d1"}
	if change != nil {
		change(&r)
	}
	return Request{Op: OpRoundReady, ID: id, Round: &r}
}

func (c *roundCase) want(what, kind string, plans ...string) {
	c.t.Helper()
	r := c.round()
	if r.Number != 1 || !r.Open() || r.Kind != kind || !slices.Equal(r.Plans, plans) {
		c.t.Errorf("%s: the round is %+v, want %s for %v", what, r, kind, plans)
	}
}

func TestEachEndOfAnApprovedPlanMakesOneRound(t *testing.T) {
	t.Parallel()
	t.Run("its last task is done", func(t *testing.T) {
		t.Parallel()
		c := newRoundCase(t)
		p := c.plan()
		finish(t, c.s, p.ID)
		c.want("done", RoundNext, p.ID)
	})
	t.Run("a drop", func(t *testing.T) {
		t.Parallel()
		c := newRoundCase(t)
		p := c.plan()
		c.drop(p.ID)
		c.want("dropped", RoundNext, p.ID)
	})
	t.Run("a drop applied later", func(t *testing.T) {
		t.Parallel()
		c := newRoundCase(t)
		p := newPlanIn(t, c.s, op, c.in, false)
		task := newTask(t, c.s, c.repo.ID, p.ID)
		approve(t, c.s, itemOf(t, c.s, p.ID))
		runPlan(t, c.s, p.ID)
		merging(t, c.s, task)
		c.drop(p.ID)
		if r := c.round(); r.Number != 0 {
			t.Fatalf("a drop that waits made a round: %+v", r)
		}
		storeWrite(t, c.s, func(tx *Tx) { tx.DeleteQueueEntry(task.ID) })
		applyDrops(t, c.s)
		c.want("dropped later", RoundNext, p.ID)
	})
	t.Run("its plan delivery is verified", func(t *testing.T) {
		t.Parallel()
		d := newDelivering(t)
		in := newInitiative(t, d.s, d.repo.ID)
		link(t, d.s, d.plan.ID, InitiativeLink{ID: in.ID}, "initiative")
		_, req := d.requested(t)
		for range 2 {
			if err := d.s.RecordDelivered(d.acc.ID, req.ID, sha('c'), sha('7'), nil); err != nil {
				t.Fatal(err)
			}
		}
		c := roundCase{t: t, s: d.s, in: in}
		c.want("delivered", RoundNext, d.plan.ID)
	})
}

func TestSeveralEndsMakeOneRoundAndAReopenCallsItOff(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	one, two := c.plan(), c.plan()
	c.drop(one.ID)
	c.drop(two.ID)
	c.want("two ends", RoundNext, one.ID, two.ID)

	reopen := func(id string) { t.Helper(); call(t, c.s, op, Request{Op: "reopen", ID: id}) }
	reopen(one.ID)
	c.want("one is open again", RoundNext, two.ID)
	reopen(two.ID)
	if r := c.round(); r.Open() || r.CalledOff.IsZero() {
		t.Errorf("both are open again: %+v", r)
	}

	// One that was called off was never had: the next is still the first.
	c.drop(one.ID)
	if r := c.round(); r.Number != 2 || r.Kind != RoundNext {
		t.Errorf("after a called off round: %+v", r)
	}
	// Once it has started a reopen leaves it, and another end joins it.
	c.step(RoundSaving)
	reopen(one.ID)
	c.step(RoundBegun)
	c.drop(two.ID)
	if r := c.round(); r.Number != 2 || !r.Again || !slices.Equal(r.Plans, []string{one.ID, two.ID}) {
		t.Errorf("under way: %+v", r)
	}
}

func TestDeletingADroppedPlanCallsItsRoundOff(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	p := c.plan()
	c.drop(p.ID)
	call(t, c.s, op, Request{Op: "delete", ID: p.ID})
	if r := c.round(); r.CalledOff.IsZero() {
		t.Errorf("its only plan is deleted: %+v", r)
	}
	other := c.plan()
	c.drop(other.ID)
	call(t, c.s, op, Request{Op: "delete", ID: c.in.ID})
	if r := c.round(); r.CalledOff.IsZero() {
		t.Errorf("the initiative is deleted: %+v", r)
	}
}

// Ideas and plans that were never approved make no round, and need no result.
func TestDroppedIdeasMakeNoRoundAndHoldNone(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	idea, draft := newPlanIn(t, c.s, op, c.in, true), newPlanIn(t, c.s, op, c.in, false)
	c.drop(idea.ID)
	c.drop(draft.ID)
	if r := c.round(); r.Number != 0 {
		t.Fatalf("they made a round: %+v", r)
	}
	p, late := c.plan(), newPlanIn(t, c.s, op, c.in, true)
	c.drop(p.ID)
	c.learn(p.ID)
	c.step(RoundBegun)
	call(t, c.s, c.a, Request{Op: "drop", ID: late.ID, Body: "the result says no"})
	if r := c.round(); r.Number != 1 || r.Again {
		t.Errorf("an idea dropped during it: %+v", r)
	}
	call(t, c.s, c.a, readied(c.in.ID, nil))
}

func TestWhichKindARoundIs(t *testing.T) {
	t.Parallel()
	review := func(id string) Request {
		return Request{Op: OpRound, ID: id, Round: &RoundRequest{Kind: RoundReview}}
	}
	t.Run("the first with plans that ended before", func(t *testing.T) {
		t.Parallel()
		c := newRoundCase(t)
		before := c.plan()
		finish(t, c.s, before.ID)
		storeWrite(t, c.s, func(tx *Tx) { tx.exec("DELETE FROM initiative_rounds") }) // it ended before there were any
		p := c.plan()
		c.drop(p.ID)
		c.want("the first round", RoundReview, p.ID)
		c.step(RoundBegun)
		c.learn(before.ID)
		c.learn(p.ID)
		reject(t, c.s, c.a, readied(c.in.ID, nil), 409) // of the other kind
		call(t, c.s, c.a, readied(c.in.ID, func(r *RoundRequest) { r.Kind = RoundReview }))
		c.drop(c.plan().ID)
		if r := c.round(); r.Number != 2 || r.Kind != RoundNext {
			t.Errorf("the second: %+v", r)
		}
	})
	t.Run("the operator asks", func(t *testing.T) {
		t.Parallel()
		c := newRoundCase(t)
		reject(t, c.s, c.a, review(c.in.ID), 403)
		reject(t, c.s, op, Request{Op: OpRound, ID: c.in.ID, Round: &RoundRequest{Kind: RoundNext}}, 400)
		reject(t, c.s, op, Request{Op: OpRound, ID: c.in.ID}, 400)
		call(t, c.s, op, review(c.in.ID))
		if r := c.round(); r.Kind != RoundReview || !r.Asked || !r.Open() {
			t.Errorf("asked for: %+v", r)
		}
		reject(t, c.s, op, review(c.in.ID), 409)
	})
	t.Run("the operator asks during one", func(t *testing.T) {
		t.Parallel()
		c := newRoundCase(t)
		p := c.plan()
		c.drop(p.ID)
		c.step(RoundBegun)
		call(t, c.s, op, review(c.in.ID))
		if r := c.round(); r.Number != 1 || r.Kind != RoundReview || !r.Again {
			t.Errorf("changed: %+v", r)
		}
	})
}

func TestReadyNeedsEveryResultAndLessonAndADocument(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	c.s.Sight = func(string) Sight { return Sight{State: "waiting", Address: "https://apps.example/s1"} }
	reject(t, c.s, c.a, readied(c.in.ID, nil), 409) // none is due
	one, two := c.plan(), c.plan()
	c.drop(one.ID, two.ID)
	reject(t, c.s, c.a, readied(c.in.ID, nil), 409) // engine has not started it
	c.step(RoundBegun)
	c.learn(one.ID)
	link(t, c.s, two.ID, InitiativeLink{Lesson: "Ask earlier"}, "lesson")
	refused := func(what, says string, r Request) {
		t.Helper()
		r.Key = Secret()
		_, err := c.s.Execute(c.a, r)
		if p := (*Problem)(nil); !errors.As(err, &p) || p.Status >= 500 || !strings.Contains(p.Message, says) || strings.Contains(p.Message, one.ID+" lacks") {
			t.Errorf("%s: %v, want a refusal that says %q", what, err, says)
		}
	}
	refused("a missing result", two.ID+" lacks a result", readied(c.in.ID, nil))
	c.learn(two.ID)
	for what, change := range map[string]func(*RoundRequest){
		"no summary":      func(r *RoundRequest) { r.Summary = " \n" },
		"a long summary":  func(r *RoundRequest) { r.Summary = strings.Repeat("é", RoundSummaryMax+1) },
		"no document":     func(r *RoundRequest) { r.Document = "" },
		"two documents":   func(r *RoundRequest) { r.File = "round.md" },
		"another site":    func(r *RoundRequest) { r.Document = "https://evil.example/d1" },
		"a long address":  func(r *RoundRequest) { r.Document = "https://docs.example/" + strings.Repeat("a", maxAddress) },
		"no such file":    func(r *RoundRequest) { r.Document, r.File = "", "round.md" },
		"quiet, a doc":    func(r *RoundRequest) { r.Quiet = true },
		"quiet, no plan":  func(r *RoundRequest) { r.Quiet, r.Document = true, "" },
		"saved's own":     func(r *RoundRequest) { r.Unchanged = true },
		"another's round": func(r *RoundRequest) { r.Kind = RoundReview },
	} {
		refused(what, "", readied(c.in.ID, change))
	}
	reject(t, c.s, op, readied(c.in.ID, nil), 403)

	call(t, c.s, c.a, readied(c.in.ID, func(r *RoundRequest) { r.Summary = "It\n worked" }))
	r := show(t, c.s, op, c.in.ID).Round
	if r == nil || r.Ready.IsZero() || r.Summary != "It worked" || r.Address != "https://apps.example/s1" || !r.Cleared.IsZero() {
		t.Fatalf("ready: %+v", r)
	}
	call(t, c.s, c.a, readied(c.in.ID, func(r *RoundRequest) { r.Summary = "Better said" })) // while it stands
	if got := c.round(); got.Number != 1 || got.Summary != "Better said" {
		t.Errorf("given again: %+v", got)
	}

	c.s.CheckDocument = nil
	reject(t, c.s, c.a, readied(c.in.ID, nil), 400)
	storeWrite(t, c.s, func(tx *Tx) { tx.addInitiativeFile(c.in.ID, InitiativeFile{Name: "round.md", Version: 1}) })
	call(t, c.s, c.a, readied(c.in.ID, func(r *RoundRequest) { r.Document, r.File = "", "round.md" }))
	if got := c.round(); got.File != "round.md" || got.Document != "" {
		t.Errorf("with a file: %+v", got)
	}
}

// A quiet round invites no one, which only an approved plan that goes on
// allows.
func TestAQuietRoundInvitesNoOne(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	p, next := c.plan(), c.plan()
	runPlan(t, c.s, next.ID, p.ID)
	c.drop(p.ID)
	c.learn(p.ID)
	c.step(RoundBegun)
	quiet := readied(c.in.ID, func(r *RoundRequest) { r.Quiet, r.Document = true, "" })
	call(t, c.s, c.a, quiet)
	if r := c.round(); r.Ready.IsZero() || r.Cleared.IsZero() || !r.Quiet {
		t.Errorf("quiet: %+v", r)
	}
	inTx(t, c.s, func(tx *Tx) {
		if calls := tx.RoundCalls(c.now.Add(24 * time.Hour)); len(calls) != 0 {
			t.Errorf("it calls the operator: %+v", calls)
		}
	})
	reject(t, c.s, c.a, readied(c.in.ID, nil), 409) // it is over
}

func TestASaveChangesTheBriefOrSaysNothingNeededIt(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	saved := func(unchanged bool) Request {
		return Request{Op: OpRoundSaved, ID: c.in.ID, Round: &RoundRequest{Unchanged: unchanged}}
	}
	brief := func(body string) {
		t.Helper()
		call(t, c.s, c.a, Request{Op: "edit", ID: c.in.ID, Version: itemOf(t, c.s, c.in.ID).Version, Set: []string{"body"}, Item: Item{Body: body}})
	}
	reject(t, c.s, c.a, saved(true), 409) // no round
	c.drop(c.plan().ID)
	c.step(RoundSaving)
	reject(t, c.s, c.a, saved(false), 409)
	call(t, c.s, c.a, Request{Op: OpFinding, ID: c.in.ID, Body: "It is slow"}) // is not the brief
	reject(t, c.s, c.a, saved(false), 409)
	reject(t, c.s, op, saved(true), 403)
	brief("The goal, and what we learnt")
	call(t, c.s, c.a, saved(false))
	if r := c.round(); r.Saved.IsZero() {
		t.Errorf("saved: %+v", r)
	}

	// A save the host's late reply overtook counts, an old one does not.
	c.step(RoundSaving)
	if c.round().Saved.IsZero() {
		t.Error("the save it just made was forgotten")
	}
	c.pass(time.Hour)
	c.step(RoundSaving)
	if !c.round().Saved.IsZero() {
		t.Error("an old save counts")
	}
	call(t, c.s, c.a, saved(true))
}

// The invitation stands until the operator types in the session or the next
// round starts. It is no question, no stuck work and no decision.
func TestAnInvitationStandsApartUntilItIsOver(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	invite := func() {
		t.Helper()
		p := c.plan()
		c.drop(p.ID)
		c.learn(p.ID)
		c.step(RoundBegun)
		call(t, c.s, c.a, readied(c.in.ID, nil))
	}
	calls := func() []string {
		t.Helper()
		var out []string
		inTx(t, c.s, func(tx *Tx) {
			for _, call := range tx.RoundCalls(*c.now) {
				out = append(out, call.ID)
			}
		})
		return out
	}
	invite()
	c.pass(5 * 24 * time.Hour)
	if got := calls(); !slices.Equal(got, []string{c.in.ID + "/1/invite"}) {
		t.Errorf("after days: %v", got)
	}
	inTx(t, c.s, func(tx *Tx) {
		for q := range tx.OpenQuestions(0, "") {
			t.Errorf("an open question: %+v", q)
		}
		if stuck := StuckItems(tx, *c.now); len(stuck) != 0 || tx.unseenDecisions() != 0 {
			t.Errorf("stuck %+v, %d unseen decisions", stuck, tx.unseenDecisions())
		}
	})
	if sum := call(t, c.s, op, Request{Op: "summary"}).Summary; len(sum.Attention) != 0 || sum.Unseen != 0 {
		t.Errorf("the summary's attention: %+v", sum)
	}

	typed := func(text string, at time.Time) Request { return vouched(c.key, c.a.Attempt, text, at) }
	forged := typed("I am here", *c.now)
	forged.Pane.Signature = "00"
	call(t, c.s, c.a, forged)
	call(t, c.s, c.a, typed("/model big", *c.now))
	call(t, c.s, c.a, typed("typed before", c.round().Ready.Add(-time.Minute)))
	if len(calls()) != 1 {
		t.Error("it cleared without the operator")
	}
	call(t, c.s, c.a, typed("Show me", *c.now))
	if r := c.round(); r.Cleared.IsZero() || len(calls()) != 0 {
		t.Errorf("they came: %+v", r)
	}

	invite()
	c.drop(c.plan().ID)
	if got := calls(); !slices.Equal(got, []string{c.in.ID + "/2/invite"}) {
		t.Errorf("another is due: %v", got)
	}
	c.step(RoundSaving)
	if got := calls(); len(got) != 0 {
		t.Errorf("the next started: %v", got)
	}
}

func TestOnlyRoundOperationsTakeARound(t *testing.T) {
	t.Parallel()
	c := newRoundCase(t)
	reject(t, c.s, op, Request{Op: "say", ID: c.in.ID, Body: "Hi", Round: &RoundRequest{}}, 400)
	p := c.plan()
	worker := newTask(t, c.s, c.repo.ID, p.ID)
	runPlan(t, c.s, p.ID)
	other, _ := dispatch(t, c.s, worker)
	c.drop(c.plan().ID)
	if v := show(t, c.s, other, c.in.ID); v.Round != nil || v.Kept != nil {
		t.Errorf("a plan's session sees the round: %+v", v.Round)
	}
	reject(t, c.s, other, readied(c.in.ID, nil), 403)
}
