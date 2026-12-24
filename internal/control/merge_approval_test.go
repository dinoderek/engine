package control

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
	"time"
)

// standing is the approval that stands for task at the reviewed head, or 0.
func standing(t *testing.T, s Service, task string) (id int) {
	t.Helper()
	if err := s.Store.Read(t.Context(), func(tx *Tx) error {
		id = StandingApproval(tx, tx.item(task), good().PR, head, s.now())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return id
}

func approval(task string) Request {
	return Request{Op: "merge-approve", ID: task, MergeHead: head, Body: "the gate took 94 minutes"}
}

func offering(task string) Request {
	return Request{Op: "ask", ID: task, MergeHead: head, Choices: []string{"Refresh first"}, Parts: Parts{Lead: "Merge the tested head?"}}
}

// setState moves a task's item with the state op, as its executor does.
func setState(t *testing.T, s Service, a Actor, task, state string) {
	t.Helper()
	item := *call(t, s, op, Request{Op: "get", ID: task}).Item
	call(t, s, a, Request{Op: "state", ID: task, Version: item.Version, State: state})
}

func TestOnlyTheOperatorApprovesAMerge(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, _ := reviewed(t, s)
	recovery := Actor{Name: "recovery", Role: "coordinator"}
	for _, a := range []Actor{worker, coordinatorActor, recovery} {
		reject(t, s, a, approval(task.ID), 403)
	}
	if n := standing(t, s, task.ID); n != 0 {
		t.Fatalf("a refused approval stands as update %d", n)
	}
	u := call(t, s, op, approval(task.ID)).Updates[0]
	if u.Kind != KindMergeApproved || u.Author != "operator" || u.Approval == nil || *u.Approval != (MergeApproval{PR: good().PR, Head: head}) ||
		!strings.Contains(u.Body, "94 minutes") || standing(t, s, task.ID) != u.ID {
		t.Fatalf("approval %+v (%+v), standing %d", u, u.Approval, standing(t, s, task.ID))
	}
	// A second approval of the head is a new record, and the newest stands.
	if again := call(t, s, op, approval(task.ID)).Updates[0]; again.ID == u.ID || standing(t, s, task.ID) != again.ID {
		t.Fatalf("second approval %d, standing %d", again.ID, standing(t, s, task.ID))
	}
}

func TestAnApprovalTheQueueWouldNotUseIsRefused(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	fresh := newTask(t, s, repo.ID, plan.ID)
	task, worker, _ := inReview(t, s, repo, plan)
	call(t, s, worker, ready(task.ID, good()))
	other := strings.Repeat("b", 40)
	for name, c := range map[string]struct {
		id, head string
		status   int
	}{
		"a plan":             {plan.ID, head, 400},
		"a short head":       {task.ID, "0123abc", 400},
		"a head not queued":  {task.ID, other, 409},
		"a task not started": {fresh.ID, head, 409},
	} {
		r := approval(c.id)
		r.MergeHead = c.head
		t.Run(name, func(t *testing.T) { reject(t, s, op, r, c.status) })
		ask := offering(c.id)
		ask.MergeHead = c.head
		t.Run(name+" offered", func(t *testing.T) { reject(t, s, op, ask, c.status) })
	}
	silent := approval(task.ID)
	silent.Body = " "
	reject(t, s, op, silent, 400)
	reject(t, s, op, Request{Op: "merge-approve", ID: "t999", MergeHead: head, Body: "why"}, 404)
	reject(t, s, worker, Request{Op: "say", ID: task.ID, Body: "note", MergeHead: head}, 400)

	started := newTask(t, s, repo.ID, plan.ID)
	a, _ := dispatch(t, s, started)
	reject(t, s, a, offering(started.ID), 409) // it has no PR
	reject(t, s, op, approval(started.ID), 409)
}

func TestTheServerWordsTheOffer(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, _ := reviewed(t, s)
	for _, own := range []string{ChoiceMergeHead, "merge  Tested HEAD "} {
		reject(t, s, worker, Request{Op: "ask", ID: task.ID, Body: "Merge?", Choices: []string{own}}, 400)
		r := offering(task.ID)
		r.Choices = []string{own}
		reject(t, s, worker, r, 400)
	}
	bare := offering(task.ID)
	bare.Parts, bare.Body = Parts{}, "Merge?"
	reject(t, s, worker, bare, 400)
	full := offering(task.ID)
	full.Choices = []string{"a", "b", "c", "d", "e", "f"}
	reject(t, s, worker, full, 400)

	r := offering(task.ID)
	pick := 1
	r.Recommended = &pick // the server's choice comes after the asker's
	q := call(t, s, worker, r).Updates[0]
	if !slices.Equal(q.Choices, []string{"Refresh first", ChoiceMergeHead}) || q.Offers == nil || q.Offers.Head != head || q.Offers.PR != good().PR {
		t.Fatalf("question %+v, offers %+v", q, q.Offers)
	}
	for _, text := range []string{q.Lead, q.Body} {
		if !strings.Contains(text, "Merge the tested head?") || !strings.Contains(text, good().PR+" at "+head) {
			t.Errorf("%q does not name the PR and head", text)
		}
	}
}

func TestPickingTheChoiceApprovesInOneTransaction(t *testing.T) {
	t.Parallel()
	for answer, approves := range map[string]bool{
		ChoiceMergeHead: true, ChoiceMergeHead + "\nThe gate is slow.": true,
		"Refresh first": false, "Yes, " + ChoiceMergeHead: false, "No.\n" + ChoiceMergeHead: false,
	} {
		t.Run(answer, func(t *testing.T) {
			s := service(t)
			task, worker, _ := reviewed(t, s)
			call(t, s, worker, ready(task.ID, good()))
			refreshing(t, s, task.ID)
			q := call(t, s, worker, offering(task.ID)).Updates[0]
			reject(t, s, worker, Request{Op: "resolve", ReplyTo: q.ID, Body: ChoiceMergeHead}, 403)
			out := call(t, s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: answer}).Updates
			last := out[len(out)-1]
			if !approves {
				if last.Kind == KindMergeApproved || standing(t, s, task.ID) != 0 {
					t.Fatalf("approved by %q: %+v", answer, last)
				}
				return
			}
			if last.Kind != KindMergeApproved || last.Approval.Question != q.ID || last.Author != "operator" || standing(t, s, task.ID) != last.ID {
				t.Fatalf("updates %+v", out)
			}
			// The entry told to refresh is due at once at the same head.
			e := mustSnapshot(t, s).Queue[task.ID]
			if e.Phase != QueueWaiting || !e.CheckedAt.IsZero() || !e.TurnAt.IsZero() || e.Head != head || e.Approval != 0 {
				t.Errorf("entry %+v", e)
			}
			item := mustSnapshot(t, s).Items[task.ID]
			if got := call(t, s, op, Request{Op: "merge-queue", ID: item.Repo}).Queue; len(got) != 1 || got[0].Approval != last.ID {
				t.Errorf("the queue read shows %+v", got)
			}
		})
	}
}

// refreshing puts task's queue entry on its merge turn.
func refreshing(t *testing.T, s Service, task string) {
	t.Helper()
	from := mustSnapshot(t, s).Queue[task]
	to := from
	to.Phase, to.TurnAt, to.CheckedAt = QueueRefresh, s.now(), s.now()
	if ok, err := s.QueueStep(QueueStep{From: from, To: &to, Kind: MergeTurn, Text: "Your turn"}); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

// The approve command answers the open question that offers the same merge,
// which would otherwise hold it.
func TestTheCommandAnswersTheQuestionOfferingTheMerge(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, _ := reviewed(t, s)
	q := call(t, s, worker, offering(task.ID)).Updates[0]
	call(t, s, op, approval(task.ID))
	st := mustSnapshot(t, s)
	if st.Items[task.ID].State != "in-review" || OwnQuestion(st.tx(), task.ID) != 0 || standing(t, s, task.ID) == 0 {
		t.Fatalf("task %s, open question %d, standing %d", st.Items[task.ID].State, OwnQuestion(st.tx(), task.ID), standing(t, s, task.ID))
	}
	if u := latestOf(t, s, task.ID, "resolved"); u.ReplyTo != q.ID || !strings.HasPrefix(u.Body, ChoiceMergeHead+"\n") {
		t.Errorf("resolution %+v", u)
	}
}

// stop has the operator stop task, whose session has started.
func stop(t *testing.T, s Service, task string, worker Actor) {
	t.Helper()
	if err := s.SetAttempt(worker.Attempt, "running", "@1"); err != nil {
		t.Fatal(err)
	}
	call(t, s, op, Request{Op: "task-stop", ID: task})
}

func TestAnAnswerThatCanNoLongerApproveSaysSo(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, _ := reviewed(t, s)
	q := call(t, s, worker, offering(task.ID)).Updates[0]
	setState(t, s, op, task.ID, "failed")
	call(t, s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: ChoiceMergeHead})
	if n := notes(mustSnapshot(t, s), task.ID); standing(t, s, task.ID) != 0 || len(n) != 1 || !strings.Contains(n[0].Body, "approved no merge") {
		t.Fatalf("standing %d, notes %+v", standing(t, s, task.ID), n)
	}
}

// The question named one PR; the task's is another by the time it is answered.
func TestAnAnswerApprovesOnlyThePRTheQuestionNamed(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, _ := reviewed(t, s)
	q := call(t, s, worker, offering(task.ID)).Updates[0]
	edit(t, s.Store, func(tx *Tx) {
		item := tx.item(task.ID)
		item.PR = externalPR("owner/demo") + "3"
		tx.PutItem(item)
	})
	call(t, s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: ChoiceMergeHead})
	if n := notes(mustSnapshot(t, s), task.ID); latestOf(t, s, task.ID, KindMergeApproved).ID != 0 || len(n) != 1 || !strings.Contains(n[0].Body, "the task's PR is now") {
		t.Fatalf("notes %+v", n)
	}
}

func TestWhenAnApprovalEnds(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		do     func(*testing.T, *Service, string, Actor)
		stands bool
	}{
		"nothing happened": {func(*testing.T, *Service, string, Actor) {}, true},
		"requested at the head": {func(t *testing.T, s *Service, task string, a Actor) {
			call(t, *s, a, ready(task, good()))
		}, true},
		"requested at another head, then again at this one": {func(t *testing.T, s *Service, task string, a Actor) {
			m := good()
			m.Head = strings.Repeat("b", 40)
			call(t, *s, a, ready(task, m))
			call(t, *s, a, ready(task, good()))
		}, false},
		"another question asked and answered": {func(t *testing.T, s *Service, task string, a Actor) {
			q := call(t, *s, a, Request{Op: "ask", ID: task, Body: "Which name?"}).Updates[0]
			call(t, *s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: "That one"})
		}, true},
		"set running, then in review again": {func(t *testing.T, s *Service, task string, a Actor) {
			setState(t, *s, a, task, "running")
			setState(t, *s, a, task, "in-review")
		}, false},
		"set running from a question's hold": {func(t *testing.T, s *Service, task string, a Actor) {
			q := call(t, *s, a, Request{Op: "ask", ID: task, Body: "Rework it?"}).Updates[0]
			call(t, *s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: "Yes"})
			setState(t, *s, a, task, "running")
		}, false},
		"stopped": {func(t *testing.T, s *Service, task string, a Actor) {
			stop(t, *s, task, a)
		}, false},
		"just under 24 hours": {func(_ *testing.T, s *Service, _ string, _ Actor) {
			at := s.now().Add(ApprovalLasts - time.Second)
			s.Now = func() time.Time { return at }
		}, true},
		"24 hours": {func(_ *testing.T, s *Service, _ string, _ Actor) {
			at := s.now().Add(ApprovalLasts)
			s.Now = func() time.Time { return at }
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			s := service(t)
			task, worker, _ := reviewed(t, s)
			call(t, s, op, approval(task.ID))
			c.do(t, &s, task.ID, worker)
			if got := standing(t, s, task.ID) != 0; got != c.stands {
				t.Errorf("stands %v, want %v", got, c.stands)
			}
		})
	}
}

// An approval given while the task still runs, before it requests its
// merge, stands once it does, through a question asked meanwhile.
func TestAnApprovalBeforeTheReviewStateStands(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, _ := reviewed(t, s)
	setState(t, s, worker, task.ID, "running")
	call(t, s, op, approval(task.ID))
	call(t, s, worker, Request{Op: "say", ID: task.ID, Body: "Still running."})
	q := call(t, s, worker, Request{Op: "ask", ID: task.ID, Body: "Which name?"}).Updates[0]
	call(t, s, op, Request{Op: "resolve", ReplyTo: q.ID, Body: "That one"})
	setState(t, s, worker, task.ID, "in-review")
	if standing(t, s, task.ID) == 0 {
		t.Error("the approval ended as the task reached in-review")
	}
}

// The exact text of the choice, typed in the pane, signed and in the
// transcript, still arrives on the session's credential: it approves
// nothing, the question stays open, and the session is told.
func TestAPaneAnswerNeverApproves(t *testing.T) {
	t.Parallel()
	s := service(t)
	task, worker, claimed := reviewed(t, s)
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Started(claimed.Attempt.ID, "@4", hex.EncodeToString(pub), ""); err != nil {
		t.Fatal(err)
	}
	q := call(t, s, worker, offering(task.ID)).Updates[0]
	out := call(t, s, worker, vouched(priv, worker.Attempt, ChoiceMergeHead, time.Time{})).Updates
	if len(out) != 2 || out[0].Kind != KindPaneMessage || out[0].Body != ChoiceMergeHead || out[1].Kind != KindPaneRefused || out[1].ReplyTo != q.ID ||
		!strings.Contains(out[1].Body, "dashboard") || !strings.Contains(out[1].Body, "engine resolve") {
		t.Fatalf("updates %+v", out)
	}
	// Chat about it is no refused pick, and the session's quote of it is no
	// approval either.
	if out = call(t, s, worker, vouched(priv, worker.Attempt, "Merge it as it is", s.now())).Updates; len(out) != 1 || out[0].Kind != KindPaneMessage {
		t.Fatalf("chat gave %+v", out)
	}
	reject(t, s, worker, Request{Op: "answered", ReplyTo: q.ID, Body: ChoiceMergeHead, Quote: "Merge it as it is"}, 403)
	st := mustSnapshot(t, s)
	if OwnQuestion(st.tx(), task.ID) != q.ID || st.Items[task.ID].State != "needs-human" || standing(t, s, task.ID) != 0 {
		t.Fatalf("open question %d, task %s, standing %d", OwnQuestion(st.tx(), task.ID), st.Items[task.ID].State, standing(t, s, task.ID))
	}
}

// Relaxed mode never offers the tested head: the map decides, or a refresh
// does. The operator can still approve it unasked.
func TestARelaxedRepositoryOffersNoTestedHead(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, _ := d.requested(t)
	ask := Request{Op: "ask", ID: d.acc.ID, MergeHead: sha('c'), Parts: Parts{Lead: "Merge the tested head?"}}
	set := func(r Request) {
		r.Op, r.ID, r.Version = "repo-behind", d.repo.ID, d.item(t, d.repo.ID).Version
		call(t, d.s, op, r)
	}
	set(Request{State: "relaxed", Item: Item{BehindRule: &BehindRule{}}})
	reject(t, d.s, a, ask, 409)
	call(t, d.s, op, approveTip(d.acc.ID, 'c'))
	set(Request{State: "strict"})
	call(t, d.s, a, ask)
}
