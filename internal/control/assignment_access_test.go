package control

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// assigned is a world with an assignment that the executor asked for, and its
// session.
func assigned(t *testing.T) (*accessWorld, *accessLog, Assignment, Actor) {
	t.Helper()
	w, l := auditedWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Find out"))
	return w, l, as, a
}

// Until a server is told to serve them, each operation on assignments is one
// it does not know, for anyone it would not refuse anyway.
func TestAssignmentsAreUnknownUntilTurnedOn(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	w.s.Delegation = false
	for _, name := range assignmentOps {
		for _, a := range []Actor{op, coordinatorActor, w.main, w.executor} {
			_, err := w.s.Execute(a, Request{Op: name, Key: Secret()})
			var p *Problem
			if !errors.As(err, &p) || (p.Status != 400 || !strings.HasPrefix(p.Message, unknownOperation)) && (a.Role != "worker" || name != OpAssignmentClaim) {
				t.Errorf("%s by %s: %v", name, a.Name, err)
			}
		}
	}
}

// An assignment's session has the ordinary work of its whole repository, and
// none of its requester's own, whichever initiative it was placed in.
func TestAnAssignmentsSessionWorksAcrossItsRepository(t *testing.T) {
	t.Parallel()
	w, _, as, a := assigned(t)
	for _, task := range []Item{w.near, w.strange, w.single} {
		got := call(t, w.s, a, Request{Op: "edit", ID: task.ID, Version: task.Version, Set: []string{"title"}, Item: Item{Title: "By " + as.ID}}).Item
		if got.Title != "By "+as.ID {
			t.Errorf("it edited %+v", got)
		}
		if got := call(t, w.s, a, Request{Op: "get", ID: task.ID}).Item; got == nil || got.ID != task.ID {
			t.Errorf("it read %+v", got)
		}
	}
	running := itemOf(t, w.s, w.own.ID)
	for name, r := range map[string]Request{
		"another repository's task":   {Op: "get", ID: w.farTask.ID},
		"an edit there":               {Op: "edit", ID: w.farTask.ID, Version: 1, Set: []string{"title"}, Item: Item{Title: "x"}},
		"an approval":                 {Op: "approve", ID: w.cross.ID, Version: w.cross.Version},
		"its requester's step":        {Op: KindStep, ID: w.own.ID, Body: "Mine"},
		"its requester's state":       {Op: "state", ID: w.own.ID, Version: running.Version, State: "failed"},
		"its requester's merge":       {Op: "merge-request", ID: w.own.ID, Version: running.Version},
		"a start of its own":          {Op: OpAssignmentClaim, ID: as.ID, Version: as.Version, Body: "devbox", State: "claude"},
		"a question only tasks ask":   {Op: "task-cancel", ID: w.farTask.ID},
		"an unknown item as its own":  {Op: KindStep, ID: "t999", Body: "Mine"},
		"another's attempt reconcile": {Op: "attempt-reconcile", ID: w.executor.Attempt, Body: "gone"},
	} {
		if got := refusedWith(t, w.s, a, r); got != 403 && got != 404 {
			t.Errorf("%s: HTTP %d", name, got)
		}
	}
	// A stop of work it directs says whose session it was.
	call(t, w.s, a, Request{Op: "task-stop", ID: w.own.ID, Body: "It changes"})
	inTx(t, w.s, func(tx *Tx) {
		if at := tx.attempt(w.executor.Attempt); at.Director != as.ID {
			t.Errorf("the stop is by %q", at.Director)
		}
	})
}

// What the operator typed in an initiative's conversation stays closed to an
// assignment placed there, and what they typed in an assignment's to any other
// session.
func TestTypedTextStaysInItsConversation(t *testing.T) {
	t.Parallel()
	w, _, as, a := assigned(t)
	_, other := started(t, w.s, spawned(t, w.s, w.executor, "Another"))
	storeWrite(t, w.s, func(tx *Tx) {
		for _, id := range []string{w.in.ID, as.ID} {
			tx.AppendUpdate(op, Request{ID: id}, KindPaneMessage, "private "+id, w.s.now())
		}
	})
	shows := func(by Actor, id string) bool {
		t.Helper()
		all := call(t, w.s, by, Request{Op: "updates"}).Updates
		own := call(t, w.s, by, Request{Op: "updates", ID: id}).Updates
		in := func(list []Update) bool {
			return slices.ContainsFunc(list, func(u Update) bool { return u.Body == "private "+id })
		}
		if in(all) != in(own) {
			t.Errorf("%s reads it in one list and not in the other", by.Name)
		}
		return in(own)
	}
	for _, c := range []struct {
		by   Actor
		id   string
		want bool
	}{{w.main, w.in.ID, true}, {a, w.in.ID, false}, {a, as.ID, true}, {other, as.ID, false}, {w.main, as.ID, false}, {w.executor, as.ID, false}} {
		if got := shows(c.by, c.id); got != c.want {
			t.Errorf("%s reads what was typed to %s: %v", c.by.Name, c.id, got)
		}
	}
	if got := history(t, w.s, as.ID); !slices.Contains(got, OpAssignmentSpawn) {
		t.Errorf("its history is %v", got)
	}
}

// Every list and pass of plans, tasks and their attempts is as it was without
// the assignment and its attempt, and no approval or round counts it.
func TestAnAssignmentIsNoPlanOrTask(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	read := func() map[string]any {
		t.Helper()
		out := map[string]any{}
		for name, r := range listReads(w.plan.Repo, w.plan.ID) {
			if name != "updates" {
				out[name] = call(t, w.s, op, r)
			}
		}
		out["initiative"] = call(t, w.s, op, Request{Op: OpInitiative, ID: w.in.ID})
		out["items"] = mustSnapshot(t, w.s).Items
		return out
	}
	before := read()
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Find out", func(q *AssignmentRequest) { q.Work = []string{w.own.ID, w.in.ID} }))
	storeWrite(t, w.s, func(tx *Tx) { storeListsLeaveOut(t, tx, as.item(), a.Attempt) })
	after := read()
	for name, want := range before {
		if got := after[name]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s shows it: %s", name, Encode(got))
		}
	}
	for _, r := range []Request{{Op: "get"}, {Op: "approve", Version: 1}, {Op: "state", Version: 1, State: "done"}, {Op: "merge-request", Version: 1}, {Op: "delete"}} {
		r.ID = as.ID
		if got := refusedWith(t, w.s, op, r); got == 0 {
			t.Errorf("the operator may %s an assignment", r.Op)
		}
	}
	// Its execution ends with it, never alone, which would orphan the work.
	if err := w.s.setAttempt(a.Attempt, "running", "@3", "", ""); err != nil {
		t.Fatal(err)
	}
	if err := w.s.setAttempt(a.Attempt, "ended", "", "", ""); err == nil {
		t.Error("its attempt ended alone")
	}
	w.s.Reconcile = func(string) error { return nil }
	reject(t, w.s, op, Request{Op: "attempt-reconcile", ID: a.Attempt, Body: "gone"}, 409)
	stepped(t, w.s, a, onIt(OpAssignmentFinish, as, "Found"))
	storeWrite(t, w.s, func(tx *Tx) { storeListsLeaveOut(t, tx, as.item(), a.Attempt) })
	if err := w.s.setAttempt(a.Attempt, "ended", "", "", ""); err != nil {
		t.Errorf("a host that saw it end after the assignment did: %v", err)
	}
}

// The own work of an assignment's session is that assignment alone: what it
// does to a plan of the initiative it was placed in is logged, its requester's
// own task too, and what it does to itself is no work of another's.
func TestAnAssignmentsSessionIsLoggedOutsideItsAssignment(t *testing.T) {
	t.Parallel()
	w, l, _, placed := assigned(t)
	none := ""
	_, loose := started(t, w.s, spawned(t, w.s, w.executor, "Loose", func(q *AssignmentRequest) { q.Initiative = &none }))
	for _, c := range []struct {
		by       Actor
		task     Item
		relation string
	}{{placed, w.near, relationPlan}, {placed, w.own, relationPlan}, {placed, w.strange, relationInitiative}, {placed, w.single, relationUngrouped},
		{loose, w.next, relationInitiative}, {loose, w.single, relationUngrouped}} {
		for _, r := range []Request{{Op: "get", ID: c.task.ID}, {Op: "priority", ID: c.task.ID, Version: itemOf(t, w.s, c.task.ID).Version, Item: Item{Priority: "P1"}}} {
			if got := w.logged(t, l, withKey(r), c.by, 0); len(got.Targets) != 1 || got.Targets[0].Relation != c.relation {
				t.Errorf("%s of %s: %s, want %s", r.Op, c.task.ID, Encode(got), c.relation)
			}
		}
	}
	if got := w.logged(t, l, withKey(Request{Op: "task-stop", ID: w.own.ID, Body: "It changes"}), placed, 0); got.Result != accessCommitted || got.Targets[0].Relation != relationPlan {
		t.Errorf("a stop of its requester's task: %s", Encode(got))
	}
	for _, a := range []Actor{placed, loose} {
		as := assignmentOf(t, w.s, w.ownerOf(t, a))
		if got := w.logged(t, l, withKey(onIt(OpAssignmentCheckpoint, as, "Halfway")), a, 0); got.Targets[0].Relation != relationSame {
			t.Errorf("its own checkpoint: %s", Encode(got))
		}
		l.taken(t)
		call(t, w.s, a, Request{Op: OpAssignmentGet, ID: as.ID})
		call(t, w.s, a, Request{Op: "updates", ID: as.ID})
		if got := l.taken(t); len(got) != 0 {
			t.Errorf("its reads of itself are logged: %+v", got)
		}
	}
}

// logged is the one line of r by the session by, which status answers.
func (w *accessWorld) logged(t *testing.T, l *accessLog, r Request, by Actor, status int) accessLine {
	t.Helper()
	got := l.one(t, func() {
		if had := refusedWith(t, w.s, by, r); had != status {
			t.Fatalf("%s: HTTP %d, want %d", r.Op, had, status)
		}
	})
	if (got.Result == accessRefused) != (status != 0) || got.Status != status || got.Op != r.Op || got.Attempt != by.Attempt || (got.Request == "") != slices.Contains(readOps, r.Op) {
		t.Errorf("%s is logged as %s", r.Op, Encode(got))
	}
	return got
}

// The log has every delegation, in the session's own group too.
func TestEveryDelegationIsLogged(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	for role, by := range w.sessions() {
		r := spawning("private words", func(q *AssignmentRequest) { q.Work = []string{w.strange.ID} })
		first := w.logged(t, l, r, by, 0)
		about := accessTarget{"for", w.strange.ID, w.cross.ID, w.other.ID, relationInitiative, ""}
		if first.Result != accessCommitted || first.Role != role || first.Assignment != "" || first.Access != accessWork || len(first.Targets) != 2 || first.Targets[0] != about {
			t.Errorf("a spawn by the %s session: %s", role, Encode(first))
			continue
		}
		made := first.Targets[1]
		if made != (accessTarget{"now", made.ID, "", w.in.ID, relationSame, ""}) {
			t.Errorf("a spawn by the %s session made %+v", role, made)
		}
		if again := w.logged(t, l, r, by, 0); again.Result != accessReplayed || again.Request != first.Request || !slices.Equal(again.Targets, first.Targets) {
			t.Errorf("its replay: %s", Encode(again))
		}
		r.Assignment.Objective = "other private words"
		w.logged(t, l, r, by, 409)
		r = spawning("private words", func(q *AssignmentRequest) { q.Work = []string{w.farTask.ID} })
		if got := w.logged(t, l, r, by, 403); !slices.Equal(got.Targets, []accessTarget{{"for", w.farTask.ID, w.farPlan.ID, "", relationRepository, ""}}) {
			t.Errorf("a spawn across repositories: %s", Encode(got))
		}
	}
}

// A change of an assignment's files is logged within its own group too.
func TestEveryChangeOfItsFilesIsLogged(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Find out"))
	l.taken(t)
	file := &InitiativeFileRequest{Name: "raw.csv"}
	for _, by := range []Actor{w.executor, a} {
		for _, r := range []Request{putFileRequest(as.ID, "raw.csv", []byte(by.Name)), {Op: OpFileRemove, ID: as.ID, File: file}, {Op: OpFileRestore, ID: as.ID, File: file}} {
			if r.Op == OpFilePut && by.Name == a.Name {
				r.Version = 1
			}
			if got := w.logged(t, l, r, by, 0); got.Op != r.Op || got.Result != accessCommitted || got.Targets[0].ID != as.ID {
				t.Errorf("%s by %s: %s", r.Op, by.Name, Encode(got))
			}
		}
	}
}

// No search covers an assignment's files, though they share a table with an
// initiative's.
func TestNoSearchFindsAnAssignmentsFiles(t *testing.T) {
	t.Parallel()
	w, _, as, own := assigned(t)
	placed := spawned(t, w.s, op, "Measure it", func(q *AssignmentRequest) { q.Initiative = &w.other.ID })
	for _, id := range []string{as.ID, placed.ID, w.other.ID} {
		call(t, w.s, op, putFileRequest(id, id+".md", []byte("evidence")))
	}
	drainKnowledge(t, w.s.Store)
	for _, by := range []Actor{op, own} {
		search := Request{Op: OpSearch, ID: w.other.ID, Search: &SearchRequest{Query: "evidence"}}
		if got := *call(t, w.s, by, search).Search; !got.Complete || !slices.Equal(hitNames(got), []string{"document " + w.other.ID + ".md"}) {
			t.Errorf("%s found %+v", by.Name, got)
		}
		for _, id := range []string{as.ID, placed.ID} {
			search.ID = id
			reject(t, w.s, by, search, 404)
		}
	}
}

// A line of an assignment's session says which it is and what asked for it, and
// so does one about an assignment.
func TestTheLogFollowsAnAssignmentsAncestry(t *testing.T) {
	t.Parallel()
	w, l, as, a := assigned(t)
	child := w.logged(t, l, spawning("private words"), a, 0)
	if child.Role != RoleResearch || child.Assignment != as.ID || child.Item != as.ID || child.Parent != "" || child.Targets[0].Parent != as.ID {
		t.Errorf("a child's spawn: %s", Encode(child))
	}
	kid, b := started(t, w.s, assignmentOf(t, w.s, child.Targets[0].ID))
	l.taken(t)
	r := Request{Op: OpAssignmentFail, ID: kid.ID, Version: kid.Version, Body: "private words", Key: Secret()}
	if got := w.logged(t, l, r, b, 0); got.Result != accessCommitted || got.Parent != as.ID || got.Assignment != kid.ID || got.Access != accessSelf || got.Targets[0].Parent != as.ID {
		t.Errorf("a child's end: %s", Encode(got))
	}
	if got := w.logged(t, l, r, b, 0); got.Result != accessReplayed || got.Assignment != kid.ID {
		t.Errorf("the replay of its end: %s", Encode(got))
	}
	// A read is logged like any other, when it finds another group's.
	none := ""
	outside := spawned(t, w.s, op, "private words", func(q *AssignmentRequest) { q.Repo, q.Initiative = w.plan.Repo, &none })
	for _, r := range []Request{{Op: OpAssignmentList, State: AssignmentQueued}, {Op: "updates", After: call(t, w.s, op, Request{Op: "updates", ID: outside.ID}).Updates[0].ID - 1}} {
		if got := l.one(t, func() { call(t, w.s, w.main, r) }); got.Result != accessDone || got.Found[relationUngrouped] != 1 {
			t.Errorf("%s: %s", r.Op, Encode(got))
		}
	}
	w.logged(t, l, Request{Op: OpAssignmentStop, ID: as.ID, Body: "private words", Key: Secret()}, b, 403)
	w.logged(t, l, Request{Op: OpAssignmentStop, ID: as.ID, Key: Secret()}, a, 400)
}

func TestADelegationsLogHoldsNoText(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	var log strings.Builder
	w.s.Logf = func(format string, args ...any) { fmt.Fprintf(&log, format+"\n", args...) }
	const private = "confidential"
	r := spawning(private, func(q *AssignmentRequest) { q.Deliverable, q.Constraints = private, private })
	r.Key = private
	as, a := started(t, w.s, *call(t, w.s, w.executor, r).Assignment)
	for _, name := range []string{OpAssignmentCheckpoint, OpAssignmentWait, OpAssignmentResume, OpAssignmentFinish} {
		body := private
		if name == OpAssignmentResume {
			body = ""
		}
		as = stepped(t, w.s, a, onIt(name, as, body))
	}
	reject(t, w.s, w.executor, Request{Op: OpAssignmentStop, ID: private, Body: private}, 403)
	if got := log.String(); strings.Count(got, "\n") != 6 || strings.Contains(got, private) {
		t.Errorf("logged %s", got)
	}
}

// Text that may not be the operator's, in an assignment's session, names the
// stop and the message that reach that session.
func TestDoubtfulTextInAnAssignmentNamesItsOwnCommands(t *testing.T) {
	t.Parallel()
	w, _, as, a := assigned(t)
	out := call(t, w.s, a, Request{Op: "pane-input", Body: "Go on", Pane: &PaneInput{}})
	note := out.Updates[len(out.Updates)-1]
	if note.Item != as.ID || note.Next != "engine session stop "+as.ID || !strings.Contains(note.Detail, "engine tell "+as.ID) {
		t.Errorf("the note is %s", Encode(note))
	}
}

// A stop of a tree, and a read of a context, are logged with all they reached.
func TestTheLogHasATreeAndAContext(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	as, a := started(t, w.s, spawned(t, w.s, w.executor, "Find out", func(q *AssignmentRequest) { q.Work = []string{w.strange.ID} }))
	one, two := spawned(t, w.s, a, "One"), spawned(t, w.s, a, "Two")
	l.taken(t)
	read := w.logged(t, l, Request{Op: OpAssignmentShow, ID: as.ID}, w.executor, 0)
	if read.Found[relationInitiative] != 1 || read.Found[relationSame] != 3 || read.Targets[0].ID != as.ID {
		t.Errorf("a context: %s", Encode(read))
	}
	stop := w.logged(t, l, Request{Op: OpAssignmentStop, ID: as.ID, Body: "Enough", Tree: true, Key: Secret()}, w.executor, 0)
	for _, id := range []string{one.ID, two.ID} {
		if !slices.ContainsFunc(stop.Targets, func(got accessTarget) bool { return got.As == "now" && got.ID == id && got.Parent == as.ID }) {
			t.Errorf("a tree without %s: %s", id, Encode(stop))
		}
	}
}
