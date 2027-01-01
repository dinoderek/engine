package control

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

// noAssignments checks that a store from before assignments has none, takes
// one beside its records, and marks the reads checked.
func noAssignments(t *testing.T, s Service, ops map[string]bool) {
	t.Helper()
	s.Delegation = true
	before := mustSnapshot(t, s)
	if got := call(t, s, op, Request{Op: OpAssignmentList}).Assignments; len(got) != 0 {
		t.Errorf("the migrated store has assignments: %+v", got)
	}
	as := spawned(t, s, op, "Look at the old work", func(q *AssignmentRequest) { q.Repo, q.Work = "owner/demo", []string{"t3", "p2"} })
	_, a := started(t, s, as)
	if got := call(t, s, a, Request{Op: OpAssignmentGet, ID: as.ID}).Assignment; !slices.Equal(got.Work, []string{"t3", "p2"}) {
		t.Errorf("the migrated store keeps %+v", got)
	}
	after := mustSnapshot(t, s)
	delete(after.Attempts, a.Attempt)
	if !reflect.DeepEqual(after.Items, before.Items) || !reflect.DeepEqual(after.Attempts, before.Attempts) {
		t.Error("an assignment changed the items or attempts the store had")
	}
	if got := call(t, s, a, Request{Op: OpAssignmentShow, ID: as.ID}).Context; len(got.Work) != 2 || got.Work[0].ID != "t3" {
		t.Errorf("its context is %+v", got)
	}
	ops[OpAssignmentGet], ops[OpAssignmentShow], ops[OpAssignmentList] = true, true, true
}

// A database of this schema made before assignments gets their tables on open,
// and one that holds some keeps them, their executions' credentials and their
// replays across a restart.
func TestAssignmentsOutliveARestart(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "control.db")
	if err := openAt(t, path).Close(); err != nil {
		t.Fatal(err)
	}
	rawSQL(t, path, "DROP TABLE assignments; DROP TABLE assignment_work;")
	store := openAt(t, path)
	s := service(t)
	s.Store = store
	repo, _ := repoPlan(t, s)
	r := spawning("Find out", func(q *AssignmentRequest) { q.Repo = repo.ID })
	as, a := started(t, s, *call(t, s, op, r).Assignment)
	as = stepped(t, s, a, onIt(OpAssignmentCheckpoint, as, "Halfway"))
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	s.Store = openAt(t, path)
	if got := assignmentOf(t, s, as.ID); !reflect.DeepEqual(got, as) {
		t.Errorf("after a restart: %+v, want %+v", got, as)
	}
	if got := call(t, s, op, r).Assignment.ID; got != as.ID {
		t.Errorf("the spawn's replay made %s", got)
	}
	if as = stepped(t, s, a, onIt(OpAssignmentFinish, as, "Done")); as.State != AssignmentCompleted {
		t.Errorf("finished after a restart: %+v", as)
	}
}

// One key is one assignment, however many requests race with it, and another
// objective under it is refused.
func TestConcurrentSpawnsOfOneKeyMakeOneAssignment(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	r := spawning("Find out")
	ids := make([]string, 8)
	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	for i := range ids {
		wg.Go(func() {
			var out Response
			if out, errs[i] = w.s.Execute(w.executor, r); errs[i] == nil {
				ids[i] = out.Assignment.ID
			}
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil || len(slices.Compact(slices.Clone(ids))) != 1 {
		t.Fatalf("made %v: %v", ids, err)
	}
	other := spawning("Something else")
	other.Key = r.Key
	reject(t, w.s, w.executor, other, 409)
	if got := call(t, w.s, op, Request{Op: OpAssignmentList}).Assignments; len(got) != 1 {
		t.Errorf("there are %d assignments", len(got))
	}
	if got := history(t, w.s, ids[0]); !slices.Equal(got, []string{OpAssignmentSpawn}) {
		t.Errorf("its history is %v", got)
	}
	// A key is its requester's own.
	if got := call(t, w.s, w.main, r).Assignment.ID; got == ids[0] {
		t.Error("another session's key found it")
	}
}

// The end of the session that asked ends nothing it asked for, and its next
// attempt finds the same assignment by the key, where no receipt would.
func TestALostCallerKeepsItsAssignment(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	r := spawning("Find out")
	as, a := started(t, w.s, *call(t, w.s, w.executor, r).Assignment)
	call(t, w.s, op, Request{Op: "task-stop", ID: w.own.ID, Body: "Pause"})
	reject(t, w.s, w.executor, r, 403)
	as = stepped(t, w.s, a, onIt(OpAssignmentFinish, as, "Found"))
	call(t, w.s, op, Request{Op: "task-resume", ID: w.own.ID})
	again, _ := dispatch(t, w.s, itemOf(t, w.s, w.own.ID))
	if again.Attempt == w.executor.Attempt {
		t.Fatal("the task runs in its old attempt")
	}
	if got := call(t, w.s, again, r).Assignment; !reflect.DeepEqual(*got, as) || got.Requester.Attempt != w.executor.Attempt {
		t.Errorf("the next attempt found %+v, want %+v", got, as)
	}
	other := spawning("Something else")
	other.Key = r.Key
	reject(t, w.s, again, other, 409)
}

// A finish and a stop that race end it once: the other is refused, and the
// record, the attempt and the history agree.
func TestAFinishAndAStopEndAnAssignmentOnce(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	for range 10 {
		as, a := started(t, w.s, spawned(t, w.s, w.main, "Find out"))
		var errs [2]error
		var wg sync.WaitGroup
		for i, c := range []struct {
			by Actor
			op string
		}{{a, OpAssignmentFinish}, {w.main, OpAssignmentStop}} {
			wg.Go(func() {
				_, errs[i] = w.s.Execute(c.by, Request{Op: c.op, ID: as.ID, Version: as.Version, Body: "The end", Key: Secret()})
			})
		}
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("finish: %v, stop: %v", errs[0], errs[1])
		}
		state, last := AssignmentCompleted, OpAssignmentFinish
		if errs[0] != nil {
			state, last = AssignmentStopped, OpAssignmentStop
		}
		got := call(t, w.s, op, Request{Op: OpAssignmentGet, ID: as.ID})
		if got.Assignment.State != state || got.Assignment.Version != as.Version+1 || (got.Assignment.Result != nil) != (state == AssignmentCompleted) || got.Attempts[0].Reason != endReasons[state] {
			t.Errorf("%s left %+v and %+v", last, got.Assignment, got.Attempts[0])
		}
		if got := history(t, w.s, as.ID); !slices.Equal(got, []string{OpAssignmentSpawn, OpAssignmentClaim, last}) {
			t.Errorf("its history is %v", got)
		}
	}
}

// Each end that revokes a session's credential answers that session's retry of
// exactly that request, over the server's own API, and nothing else.
func TestTheEndOfAnAssignmentIsReplayedExactly(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	for _, name := range []string{OpAssignmentFinish, OpAssignmentFail, OpAssignmentStop} {
		as, a := started(t, w.s, spawned(t, w.s, w.main, "Find out"))
		token := Secret()
		storeWrite(t, w.s, func(tx *Tx) { tx.PutCredential(digest([]byte(token)), a) })
		send := func(r Request) (Response, error) {
			by, err := w.s.Authenticate(token, "operator-secret")
			if err != nil {
				return Response{}, err
			}
			return w.s.Execute(by, r)
		}
		r := Request{Op: name, ID: as.ID, Version: as.Version, Body: "The end", Key: Secret()}
		first, err := send(r)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		second, err := send(r)
		if err != nil || !reflect.DeepEqual(second, first) {
			t.Errorf("the retry of %s: %+v, %v, want %+v", name, second, err, first)
		}
		for what, change := range map[string]func(*Request){
			"another key":       func(r *Request) { r.Key = Secret() },
			"another text":      func(r *Request) { r.Body = "Another end" },
			"another operation": func(r *Request) { r.Op = OpAssignmentCheckpoint },
			"a read":            func(r *Request) { *r = Request{Op: OpAssignmentGet, ID: as.ID} },
		} {
			other := r
			change(&other)
			var p *Problem
			if _, err := send(other); !errors.As(err, &p) || p.Status != 403 {
				t.Errorf("%s after %s: %v", what, name, err)
			}
		}
		if got := history(t, w.s, as.ID); len(got) != 3 {
			t.Errorf("its history is %v", got)
		}
	}
}

// A spawn whose transaction fails at its last write leaves no record, work,
// update or number, and the log says that it failed, not that it was made.
func TestAFailedSpawnCommitsNothing(t *testing.T) {
	t.Parallel()
	w, l := auditedWorld(t)
	count := func() (n [4]int) {
		t.Helper()
		if err := w.s.Store.writer.QueryRow("SELECT (SELECT count(*) FROM assignments), (SELECT count(*) FROM assignment_work), (SELECT count(*) FROM updates), (SELECT value FROM counters WHERE name='next')").
			Scan(&n[0], &n[1], &n[2], &n[3]); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	exec := func(q string) {
		t.Helper()
		if _, err := w.s.Store.writer.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TRIGGER broken BEFORE INSERT ON receipts BEGIN SELECT RAISE(ABORT, 'the disk is full'); END")
	r := spawning("Find out", func(q *AssignmentRequest) { q.Work = []string{w.single.ID} })
	got := l.one(t, func() {
		if _, err := w.s.Execute(w.executor, r); err == nil {
			t.Fatal("the spawn was stored")
		}
	})
	if got.Result != accessFailed || slices.ContainsFunc(got.Targets, func(at accessTarget) bool { return at.As == "now" }) {
		t.Errorf("logged %s", Encode(got))
	}
	if after := count(); after != before {
		t.Errorf("it left %v, was %v", after, before)
	}
	exec("DROP TRIGGER broken")
	if got := l.one(t, func() { call(t, w.s, w.executor, r) }); got.Result != accessCommitted {
		t.Errorf("its retry is logged as %s", got.Result)
	}
}

// Every accessor of assignments searches an index.
func TestEveryAssignmentAccessorIsAnIndexedQuery(t *testing.T) {
	t.Parallel()
	store := seededStore(t)
	e := &explaining{t: t, db: store.readers}
	tx := &Tx{ctx: context.Background(), q: e}
	for name, c := range map[string]struct {
		read    func()
		indexes []string
	}{
		"Assignment":      {func() { tx.Assignment("s7") }, []string{"INTEGER PRIMARY KEY"}},
		"AssignmentsByID": {func() { tx.AssignmentsByID([]string{"s7", "s8"}) }, []string{"INTEGER PRIMARY KEY"}},
		"requested":       {func() { tx.requested("x", "y") }, []string{"sqlite_autoindex_assignments_1"}},
		"all":             {func() { tx.assignmentsUnder(Item{}, "", 0) }, []string{"INTEGER PRIMARY KEY"}},
		"in a state":      {func() { tx.assignmentsUnder(Item{}, AssignmentQueued, 0) }, []string{"assignments_state"}},
		"of a repository": {func() { tx.assignmentsUnder(Item{ID: "r1", Kind: "repo"}, "", 0) }, []string{"assignments_repo"}},
		"of a task": {func() { tx.assignmentsUnder(Item{ID: "t1", Kind: "task"}, "", 0) },
			[]string{"assignments_requester", "assignments_initiative", "assignment_work"}},
		"childrenOf": {func() { tx.childrenOf("s7", 5) }, []string{"assignments_requester"}},
		"under":      {func() { tx.under("s7") }, []string{"assignments_requester"}},
		"replied":    {func() { tx.replied(7) }, []string{"updates_reply"}},
		"said": {func() {
			for range tx.said("s7") {
				break
			}
		}, []string{"updates_item"}},
		"latestFiles": {func() { tx.latestFiles("s7", 5) }, []string{"PRIMARY KEY"}},
	} {
		e.plans = nil
		c.read()
		if tx.err != nil {
			t.Fatalf("%s: %v", name, tx.err)
		}
		plans := strings.Join(e.plans, "; ")
		for _, step := range e.plans {
			if strings.HasPrefix(step, "SCAN ") && !scansOnlyWhatIsBounded(step) || strings.Contains(step, "TEMP B-TREE FOR ORDER") {
				t.Errorf("%s scans or sorts: %s", name, plans)
			}
		}
		for _, index := range c.indexes {
			if !strings.Contains(plans, index) {
				t.Errorf("%s does not search %s: %s", name, index, plans)
			}
		}
	}
}
