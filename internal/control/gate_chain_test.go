package control

import (
	"strings"
	"testing"
	"time"
)

// step is the acceptance task's own candidate on base, gated at scope n
// hours after the full pass.
func step(base, head byte, scope string, n int) Evidence {
	ev := evidence(base, head)
	ev.Scope = scope
	if scope == ScopeDocs {
		ev.Text, ev.Runs = "static checks green", []GateRun{{Command: "make docs-check", Result: RunPassed}}
	}
	after := time.Duration(n) * time.Hour
	ev.Started, ev.Ended = ev.Started.Add(after), ev.Ended.Add(after)
	return ev
}

// docsSync is a clean sync that brings in only Markdown.
func docsSync(base, head, main byte, n int) Evidence {
	ev := step(base, head, ScopeDocs, n)
	ev.Form, ev.RefreshBase = FormSync, sha(main)
	return ev
}

// land integrates task's candidate and returns what the server recorded.
func (d *delivering) land(t *testing.T, a Actor, task Item, ev Evidence) Evidence {
	t.Helper()
	u := call(t, d.s, a, integrate(task.ID, ev)).Updates[0]
	if err := d.s.RecordIntegrated(task.ID, u.ID, ev.Base, "verified"); err != nil {
		t.Fatal(err)
	}
	return *u.Evidence
}

// final is a step's evidence as a final request on base repeats it.
func final(ev Evidence, base byte) Evidence {
	ev.Base, ev.Form, ev.RefreshBase = sha(base), "", ""
	return ev
}

// After a full pass each next step runs only what it can break, and the
// final request takes the evidence of the last.
func TestTheFinalRequestTakesEveryUnbrokenChain(t *testing.T) {
	t.Parallel()
	sync := focusedSync('c', 'd', '8')
	later := focusedSync('d', 'e', '8')
	later.Started, later.Ended = later.Started.Add(time.Hour), later.Ended.Add(time.Hour)
	for name, c := range map[string]struct {
		steps []Evidence
		forms []string
	}{
		"a Markdown edit":                {[]Evidence{step('c', 'd', ScopeDocs, 1)}, []string{FormEdit}},
		"a code edit focused covers":     {[]Evidence{step('c', 'd', ScopeFocused, 1)}, []string{FormEdit}},
		"a clean sync":                   {[]Evidence{sync}, []string{FormRefresh}},
		"a clean Markdown sync":          {[]Evidence{docsSync('c', 'd', '8', 1)}, []string{FormRefresh}},
		"an edit of each kind":           {[]Evidence{step('c', 'd', ScopeFocused, 1), step('d', 'e', ScopeDocs, 2)}, []string{FormEdit, FormEdit}},
		"a sync, then a Markdown edit":   {[]Evidence{sync, step('d', 'e', ScopeDocs, 2)}, []string{FormRefresh, FormEdit}},
		"a Markdown edit, then a sync":   {[]Evidence{step('c', 'd', ScopeDocs, 1), later}, []string{FormEdit, FormRefresh}},
		"a claimed form is decided here": {[]Evidence{func() Evidence { e := step('c', 'd', ScopeFocused, 1); e.Form = FormEdit; return e }()}, []string{FormEdit}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDelivering(t)
			a, _ := d.requested(t)
			for i, ev := range c.steps {
				got := d.land(t, a, d.acc, ev)
				if got.Form != c.forms[i] || got.PriorTree != sha('f') || got.Scope != ev.Scope {
					t.Fatalf("step %d recorded as %+v, want the form %s", i, got, c.forms[i])
				}
			}
			last := c.steps[len(c.steps)-1]
			head := last.Head[0]
			wrong := final(last, '8')
			wrong.Tree = sha('1')
			reject(t, d.s, a, finalRequest(d.acc.ID, head, wrong), 409)
			rebase := finalRequest(d.acc.ID, head, final(last, '8'))
			rebase.Merge.Method = "rebase"
			reject(t, d.s, a, rebase, 409)
			u := call(t, d.s, a, finalRequest(d.acc.ID, head, final(last, '8'))).Updates[0]
			if u.Evidence.Scope != last.Scope {
				t.Fatalf("recorded %+v", u.Evidence)
			}
			if err := d.s.RecordDelivered(d.acc.ID, u.ID, sha(head), sha('7'), nil); err != nil {
				t.Fatal(err)
			}
			if got := d.item(t, d.plan.ID).Delivered.FullGates; got != 1 {
				t.Errorf("ran %d full gates, want one", got)
			}
		})
	}
}

// A sync names the default branch's commit; an edit made after it must be
// delivered on that commit, not on one its chain never took in.
func TestAnEditAfterASyncKeepsTheSyncsBase(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, _ := d.requested(t)
	d.land(t, a, d.acc, focusedSync('c', 'd', '8'))
	last := step('d', 'e', ScopeDocs, 2)
	d.land(t, a, d.acc, last)
	req := finalRequest(d.acc.ID, 'e', final(last, '9'))
	req.Key = Secret()
	if _, err := d.s.Execute(a, req); err == nil || !strings.Contains(err.Error(), "--base "+sha('8')) {
		t.Fatalf("another base gave %v, want the commit to name", err)
	}
	call(t, d.s, a, finalRequest(d.acc.ID, 'e', final(last, '8')))
}

func TestAStepWithoutAnUnbrokenChainNeedsTheFullGate(t *testing.T) {
	t.Parallel()
	const refused = "needs the full gate"
	failed := step('c', 'c', ScopeFull, 1)
	failed.Runs = []GateRun{{Command: "make test", Result: RunFailed}}
	early := step('c', 'd', ScopeFocused, 0)
	for name, c := range map[string]struct {
		full  bool
		setup func(*testing.T, *delivering, Actor)
		ev    Evidence
		why   string
	}{
		"no earlier full pass":         {false, nil, step('c', 'd', ScopeFocused, 1), refused},
		"no full pass, Markdown":       {false, nil, step('c', 'd', ScopeDocs, 1), refused},
		"another focused command":      {true, nil, withGateCommand(step('c', 'd', ScopeFocused, 1), "make lint"), "registered focused command"},
		"gated before the full pass":   {true, nil, early, refused},
		"a sync Git was not asked for": {true, nil, func() Evidence { e := step('c', 'd', ScopeDocs, 1); e.Form = FormSync; return e }(), "--refresh-base"},
		"full_refresh": {true, func(t *testing.T, d *delivering, _ Actor) {
			editItem(t, d.s.Store, d.plan.ID, func(p *Item) { p.Gates.FullRefresh = true })
		}, step('c', 'd', ScopeDocs, 1), "gate contract"},
		"the full pass failed again": {true, func(t *testing.T, d *delivering, a Actor) {
			call(t, d.s, a, Request{Op: "final-release", ID: d.acc.ID, Body: "red on rerun", Evidence: &failed})
			call(t, d.s, a, finalTurn(d.acc.ID))
			d.inReview(t, a, d.acc.ID)
		}, step('c', 'd', ScopeDocs, 1), refused},
		"an edit does not lift the turn's full scope": {true, func(t *testing.T, d *delivering, a Actor) {
			d.askFull(t)
			d.land(t, a, d.acc, step('c', 'd', ScopeDocs, 1))
		}, func() Evidence {
			ev := focusedSync('d', 'e', '8')
			ev.Started, ev.Ended = ev.Started.Add(time.Hour), ev.Ended.Add(time.Hour)
			return ev
		}(), "as its merge turn says"},
		"a merge turn that asks for full": {true, func(t *testing.T, d *delivering, _ Actor) {
			d.askFull(t)
		}, focusedSync('c', 'd', '8'), "as its merge turn says"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDelivering(t)
			var a Actor
			if c.full {
				a, _ = d.requested(t)
			} else {
				a = d.accepting(t)
				d.setState(t, a, d.acc.ID, "in-review")
			}
			if c.setup != nil {
				c.setup(t, d, a)
			}
			req := integrate(d.acc.ID, c.ev)
			req.Key = Secret()
			_, err := d.s.Execute(a, req)
			wantStatus(t, err, 409)
			if !strings.Contains(err.Error(), c.why) {
				t.Fatalf("refused with %q, want %q", err, c.why)
			}
		})
	}
}

// A focused turn judged one commit: a sync that took in a later one runs the
// full gate, or takes in just that commit.
func TestAFocusedTurnCoversOnlyTheCommitItJudged(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, _ := d.requested(t)
	d.turned(t, MergeRefresh{Scope: ScopeFocused, Base: sha('8')})
	req := integrate(d.acc.ID, focusedSync('c', 'd', '9'))
	req.Key = Secret()
	if _, err := d.s.Execute(a, req); err == nil || !strings.Contains(err.Error(), "--refresh-base "+sha('8')) {
		t.Fatalf("a later commit gave %v, want the one judged named", err)
	}
	d.land(t, a, d.acc, focusedSync('c', 'd', '8'))
	// The turn is answered: it bounds no later sync.
	next := focusedSync('d', 'e', '9')
	next.Started, next.Ended = next.Started.Add(time.Hour), next.Ended.Add(time.Hour)
	d.land(t, a, d.acc, next)
}

// askFull is the queue's answer that main's changes need the full command.
func (d *delivering) askFull(t *testing.T) {
	t.Helper()
	d.turned(t, MergeRefresh{Scope: ScopeFull})
}

// turned gives the acceptance task a merge turn that asks for refresh.
func (d *delivering) turned(t *testing.T, refresh MergeRefresh) {
	t.Helper()
	edit(t, d.s.Store, func(tx *Tx) {
		u := tx.AppendUpdate(coordinatorActor, Request{ID: d.acc.ID}, MergeTurn, "behind", d.s.now())
		u.Refresh = &refresh
		tx.PutUpdate(u)
	})
}

// A chain that broke after its steps landed no longer delivers.
func TestTheFinalRequestIsRefusedOnABrokenChain(t *testing.T) {
	t.Parallel()
	last := step('d', 'e', ScopeDocs, 2)
	for name, breakIt := range map[string]func(*testing.T, *delivering, Actor){
		"the middle step failed since": func(t *testing.T, d *delivering, a Actor) {
			red := step('c', 'd', ScopeFocused, 3)
			red.Runs[0].Result = RunFailed
			d.record(t, a, KindFinalReleased, red)
		},
		"the contract asks for full now": func(t *testing.T, d *delivering, _ Actor) {
			editItem(t, d.s.Store, d.plan.ID, func(p *Item) { p.Gates.FullRefresh = true })
		},
		"the full command changed": func(t *testing.T, d *delivering, _ Actor) {
			editItem(t, d.s.Store, d.plan.ID, func(p *Item) { p.Gates.Full = "make everything" })
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDelivering(t)
			a, _ := d.requested(t)
			d.land(t, a, d.acc, step('c', 'd', ScopeFocused, 1))
			d.land(t, a, d.acc, last)
			breakIt(t, d, a)
			reject(t, d.s, a, finalRequest(d.acc.ID, 'e', final(last, '9')), 409)
			full := fullGate('e')
			full.Runs[0].Command = d.item(t, d.plan.ID).Gates.Full
			call(t, d.s, a, finalRequest(d.acc.ID, 'e', full))
		})
	}
}

// record appends an update of kind with the worker's evidence.
func (d *delivering) record(t *testing.T, a Actor, kind string, ev Evidence) {
	t.Helper()
	edit(t, d.s.Store, func(tx *Tx) {
		u := tx.AppendUpdate(a, Request{ID: d.acc.ID}, kind, "recorded", d.s.now())
		ev.Source = EvidenceWorker
		u.Evidence = &ev
		tx.PutUpdate(u)
	})
}

// An intermediate task's clean blocking sync runs the focused command once
// a full pass, any task's, leads to the tip by verified steps alone. A
// task's own focused candidate is no such step.
func TestATasksCleanSyncUsesTheFocusedCommandAfterAFullPass(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	one := d.review(t, d.one)
	reject(t, d.s, one, integrate(d.one.ID, focusedSync('a', 'b', '8')), 409)
	d.land(t, one, d.one, taskSync('a', 'b'))
	two := d.review(t, d.two)
	later := func(base, head, main byte, n int) Evidence {
		ev := step(base, head, ScopeFocused, n)
		ev.Form, ev.RefreshBase = FormSync, sha(main)
		return ev
	}
	reject(t, d.s, two, integrate(d.two.ID, withGateCommand(later('b', 'c', '8', 1), "make lint")), 409)
	if got := d.land(t, two, d.two, later('b', 'c', '8', 1)); got.Form != FormRefresh || got.PriorTree != sha('f') {
		t.Fatalf("the focused sync recorded as %+v", got)
	}
	u := call(t, d.s, two, integrate(d.two.ID, later('c', 'd', '9', 2))).Updates[0]
	if err := d.s.RecordIntegrateTurn(d.two.ID, u.ID); err != nil {
		t.Fatal(err)
	}
	if turn := lastUpdate(t, d.s, d.two.ID); !strings.Contains(turn.Body, "the focused gate for a clean sync") {
		t.Errorf("the turn %q", turn.Body)
	}
	if got := d.land(t, two, d.two, step('c', 'd', ScopeFocused, 3)); got.Form != FormTask {
		t.Fatalf("a task's own candidate recorded as %+v", got)
	}
	reject(t, d.s, one, integrate(d.one.ID, later('d', 'e', '9', 4)), 409)
	call(t, d.s, one, integrate(d.one.ID, taskSync('d', 'e')))
}

// Only a sync, or the acceptance task, may run less than the focused gate.
func TestAnIntermediateCandidateIsNeverDocumentationOnly(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.review(t, d.one)
	reject(t, d.s, a, integrate(d.one.ID, step('a', 'b', ScopeDocs, 1)), 409)
}
