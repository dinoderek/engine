package controlrun

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

// behind is a task whose reviewed PR changes a gate script and its test,
// all checks green, while two commits its gate never saw reached main. Its
// host runs engine's real merge op against a GitHub over a real repository.
type behind struct {
	t      *testing.T
	c      *Coordinator
	m      *merger
	o      *origin
	gh     *github
	path   string
	task   control.Item
	worker control.Actor
	// tested is the reviewed head, and base main's newest commit.
	tested, base string
}

func newBehind(t *testing.T) *behind {
	t.Helper()
	b := &behind{t: t, o: newOrigin(t), path: filepath.Join(t.TempDir(), "db")}
	b.gh = newGitHub(t, b.o.bare)
	b.tested = b.o.change(b.o.main, "scripts/gate/selection_oracle.py", "ORACLE = 2\n", "work")
	b.tested = b.o.change(b.tested, "scripts/gate/test_selection_oracle.py", "assert ORACLE == 2\n", "work")
	b.gh.open(42, "work")
	b.base = b.o.changeFiles(b.o.main, "main", incidentFiles[:4], "build")
	b.advance(incidentFiles[4])
	c, h, _, _, task := setupAt(t, b.path)
	b.task = task
	b.m = &merger{host: h, reply: func(r hostops.MergeRequest) (hostops.Merged, error) {
		return hostops.Merge(hostops.Deps{Home: t.TempDir(), Run: b.gh.run}, r)
	}}
	c.Client = func(hosts.Host) remote.Client { return b.m }
	b.c = c
	b.passes(2)
	st, _ := snapshotOf(c.Service.Store)
	worker, err := c.Service.Authenticate(b.m.launches[st.Attempts[st.Items[task.ID].Attempt].RunID].Credential, "operator")
	if err != nil {
		t.Fatal(err)
	}
	b.worker = worker
	b.as(control.Request{Op: "state", ID: task.ID, Version: st.Items[task.ID].Version, State: "in-review", Item: control.Item{PR: reviewedPR}})
	return b
}

// advance lands another commit on main.
func (b *behind) advance(file string) { b.base = b.o.change(b.o.tip("main"), file, file+"\n", "main") }

func (b *behind) passes(n int) {
	b.t.Helper()
	for range n {
		pass(b.t, b.c)
	}
}

// as makes a request as the task's session.
func (b *behind) as(r control.Request) control.Response {
	b.t.Helper()
	r.Key = control.Secret()
	out, err := b.c.Service.Execute(b.worker, r)
	if err != nil {
		b.t.Fatal(r.Op, err)
	}
	return out
}

func (b *behind) request() { b.t.Helper(); request(b.t, b.c, b.worker, b.task.ID, b.tested) }

func (b *behind) approve() {
	b.t.Helper()
	execute(b.t, b.c.Service, control.Request{Op: "merge-approve", ID: b.task.ID, MergeHead: b.tested, Body: "the gate took 94 minutes"})
}

func (b *behind) state() string {
	b.t.Helper()
	st, _ := snapshotOf(b.c.Service.Store)
	return st.Items[b.task.ID].State
}

// count is how many updates of kind the task has.
func (b *behind) count(kind string) (n int) {
	b.t.Helper()
	st, _ := snapshotOf(b.c.Service.Store)
	for _, u := range st.Updates {
		if u.Item == b.task.ID && u.Kind == kind {
			n++
		}
	}
	return n
}

// restart serves the same database from a new process: a reopened store and
// a new coordinator.
func (b *behind) restart() {
	b.t.Helper()
	store := restartStore(b.t, b.c.Service.Store, b.path)
	now := b.c.Service.Now
	c, _ := coordinatorOn(b.t, store)
	c.Service.Now, c.Client = now, b.c.Client
	b.c = c
}

// turned fails unless the merge was handed back with nothing merged.
func (b *behind) turned() {
	b.t.Helper()
	u, ok := lastUpdate(b.t, b.c, b.task.ID, control.MergeTurn)
	if !ok || !strings.Contains(u.Body, "commits behind") || len(b.gh.merges) != 0 || b.state() == "done" {
		b.t.Fatalf("turn %v %q, merges %v, task %s", ok, u.Body, b.gh.merges, b.state())
	}
}

// landed fails unless the PR merged once at the tested head, recorded once,
// with the base it landed on.
func (b *behind) landed(base string, commits int) {
	b.t.Helper()
	u, _ := lastUpdate(b.t, b.c, b.task.ID, control.MergeMerged)
	approved, _ := lastUpdate(b.t, b.c, b.task.ID, control.KindMergeApproved)
	want := control.MergedBehind{Head: b.tested, Base: base, Commits: commits, Parent: base, Approval: approved.ID}
	if len(b.gh.merges) != 1 || b.gh.prs[42].head != b.tested || b.state() != "done" || b.count(control.MergeMerged) != 1 {
		b.t.Fatalf("merges %v at %s, task %s, recorded %d times", b.gh.merges, b.gh.prs[42].head, b.state(), b.count(control.MergeMerged))
	}
	if u.Behind == nil || *u.Behind != want {
		b.t.Fatalf("record %+v, want %+v", u.Behind, want)
	}
	for _, s := range []string{b.tested, base, "approval"} {
		if !strings.Contains(u.Body, s) {
			b.t.Errorf("merged update lacks %q: %s", s, u.Body)
		}
	}
	// Both sides' files are on main: the incoming commits were kept.
	for _, file := range append([]string{"scripts/gate/selection_oracle.py", "scripts/gate/test_selection_oracle.py"}, incidentFiles...) {
		b.o.git(b.o.bare, "cat-file", "-e", "main:"+file)
	}
}

// The incident: a gate longer than the time between merges, every check
// green, and a base two commits ahead. The queue hands it back, and picking
// the choice on the task's question merges it with no further request.
func TestPickingTheChoiceMergesTheTestedHeadThatIsBehind(t *testing.T) {
	t.Parallel()
	b := newBehind(t)
	b.request()
	b.passes(1)
	b.turned()
	q := b.as(control.Request{Op: "ask", ID: b.task.ID, MergeHead: b.tested, Choices: []string{"Refresh first"},
		Parts: control.Parts{Lead: "The gate takes 94 minutes and main moved again. Merge the tested head?"}}).Updates[0]
	b.passes(2)
	b.turned()
	calls := len(b.m.requests)
	execute(t, b.c.Service, control.Request{Op: "resolve", ReplyTo: q.ID, Body: control.ChoiceMergeHead + "\nNever mind the docs."})
	b.passes(1)
	b.landed(b.base, 2)
	if b.count("merge-request") != 1 || len(b.m.requests) != calls+1 {
		t.Errorf("%d requests, %d calls after the answer", b.count("merge-request"), len(b.m.requests)-calls)
	}
	if got := b.m.requests[calls].Behind; got == nil || got.Approval == 0 {
		t.Errorf("the host was sent %+v", got)
	}
}

func TestAnApprovalGivenBeforeTheRequestMergesWithNoTurn(t *testing.T) {
	t.Parallel()
	b := newBehind(t)
	b.approve()
	b.passes(1)
	if len(b.gh.merges) != 0 {
		t.Fatal("an approval merged with no request")
	}
	b.request()
	b.passes(1)
	b.landed(b.base, 2)
	if b.count(control.MergeTurn) != 0 {
		t.Error("an approved merge was handed back first")
	}
}

func TestTheRecordNamesTheBaseThatMovedAfterTheApproval(t *testing.T) {
	t.Parallel()
	b := newBehind(t)
	b.request()
	b.passes(1)
	b.approve()
	b.advance("docs/three.md")
	b.passes(1)
	b.landed(b.base, 3)
}

func TestAnApprovalThatHasEndedMergesNothing(t *testing.T) {
	t.Parallel()
	for name, end := range map[string]func(*behind){
		"a day old": func(b *behind) { later(b.c, control.ApprovalLasts) },
		"another head requested": func(b *behind) {
			b.tested = b.o.change(b.tested, "scripts/gate/fix.py", "FIX = 1\n", "work")
			b.request()
		},
		"set running": func(b *behind) {
			for _, state := range []string{"running", "in-review"} {
				item, _ := snapshotOf(b.c.Service.Store)
				b.as(control.Request{Op: "state", ID: b.task.ID, Version: item.Items[b.task.ID].Version, State: state})
			}
			b.request()
		},
		"GitHub requires a current branch": func(b *behind) { b.gh.prs[42].merge = "BEHIND" },
	} {
		t.Run(name, func(t *testing.T) {
			b := newBehind(t)
			b.request()
			b.approve()
			end(b)
			b.passes(2)
			b.turned()
		})
	}
	t.Run("stopped", func(t *testing.T) {
		b := newBehind(t)
		b.request()
		b.approve()
		execute(t, b.c.Service, control.Request{Op: "task-stop", ID: b.task.ID})
		b.passes(2)
		if len(b.gh.merges) != 0 || b.state() == "done" {
			t.Fatalf("a stopped task merged %v, state %s", b.gh.merges, b.state())
		}
	})
}

func TestARestartBetweenTheApprovalAndTheMergeMergesOnce(t *testing.T) {
	t.Parallel()
	b := newBehind(t)
	b.request()
	b.passes(1)
	b.approve()
	b.restart()
	b.passes(3)
	b.landed(b.base, 2)
}

// The server dies with the merge made and its reply unread: the next
// process finds the PR merged and records it, once, as made while behind.
func TestARestartBetweenTheMergeAndItsReplyRecordsItOnce(t *testing.T) {
	t.Parallel()
	b := newBehind(t)
	b.request()
	b.passes(1)
	b.approve()
	b.loseReply(t)
	b.passes(1)
	for range 5 {
		later(b.c, time.Minute)
		b.passes(1)
	}
	b.landed(b.base, 2)
}

func (b *behind) loseReply(t *testing.T) {
	t.Helper()
	merge, died := b.m.reply, errors.New("the server died")
	b.m.reply = func(r hostops.MergeRequest) (hostops.Merged, error) {
		if got, err := merge(r); err != nil || got.Code != hostops.CodeMerged {
			t.Errorf("merge %+v, %v", got, err)
		}
		panic(died)
	}
	func() {
		defer func() {
			if got := recover(); got != any(died) {
				t.Fatalf("the pass ended with %v", got)
			}
		}()
		_ = b.c.Pass(t.Context())
	}()
	b.m.reply = merge
	b.restart()
	if b.state() != "in-review" || b.count(control.MergeMerged) != 0 {
		t.Fatalf("task %s was recorded merged before the restart", b.state())
	}
}

// A session held at its question is told, once, that text typed in its pane
// approved nothing; no other update wakes it there.
func TestASessionAtItsQuestionLearnsItsPaneAnswerDidNotCount(t *testing.T) {
	t.Parallel()
	c, m, task, worker := requested(t, reply(hostops.CodeBehind, "main moved"))
	m.status.Windows[0].State = session.StateWaiting
	var woken []string
	c.Wake = func(_ reconcile.Session, text string) error { woken = append(woken, text); return nil }
	pass(t, c)
	woken = nil
	ask := control.Request{Op: "ask", ID: task.ID, MergeHead: reviewedHead, Key: control.Secret(), Choices: []string{"Refresh first"}, Parts: control.Parts{Lead: "Merge it?"}}
	if _, err := c.Service.Execute(worker, ask); err != nil {
		t.Fatal(err)
	}
	execute(t, c.Service, control.Request{Op: "say", ID: task.ID, Body: "Looking at it"})
	pass(t, c)
	if len(woken) != 0 {
		t.Fatalf("woken at its question by %q", woken)
	}
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		tx.AppendUpdate(control.Actor{Name: "coordinator", Role: "coordinator"}, control.Request{ID: task.ID}, control.KindPaneRefused, "Not an answer", c.Service.Now())
		return nil
	})
	pass(t, c)
	pass(t, c)
	if len(woken) != 1 || !strings.Contains(woken[0], "engine updates "+task.ID) {
		t.Fatalf("woken %q, want once", woken)
	}
}
