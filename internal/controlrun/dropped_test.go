package controlrun

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
)

// ClosePR closes any PR, for the tests that do not look.
func (h *host) ClosePR(hostops.ClosePRRequest) (hostops.ClosedPR, error) {
	return hostops.ClosedPR{Code: hostops.PRClosed}, nil
}

// closer is a host that answers a drop's cleanup with prReply and removal,
// recording every release and PR call in order.
type closer struct {
	*host
	prReply func() (hostops.ClosedPR, error)
	removal func() (hostops.Released, error)
	closes  []hostops.ClosePRRequest
	did     []string
	bare    bool // the branch and worktree are gone, as after a cleanup
}

func (h *closer) ClosePR(r hostops.ClosePRRequest) (hostops.ClosedPR, error) {
	h.did, h.closes = append(h.did, "close-pr"), append(h.closes, r)
	return h.prReply()
}

func (h *closer) Release(name string, outcome hostops.Outcome, head string) (hostops.Released, error) {
	h.did = append(h.did, string(outcome))
	got, err := h.host.Release(name, outcome, head)
	if err != nil || outcome != hostops.RunDropped {
		if h.bare && outcome == hostops.RunMoved {
			got.Unpushed, got.Gone = "whatever its branch holds, which could not be checked", true
		}
		return got, err
	}
	h.bare = true
	return h.removal()
}

func prIs(code, reason string) func() (hostops.ClosedPR, error) {
	return func() (hostops.ClosedPR, error) { return hostops.ClosedPR{Code: code, Reason: reason}, nil }
}

func removes() (hostops.Released, error) { return hostops.Released{BranchDeleted: true}, nil }

// inReview is a running task with an open PR, on a closer that cleans up
// without trouble.
func inReview(t *testing.T) (*Coordinator, *closer, control.Item) {
	t.Helper()
	c, h, _, _, task := setup(t)
	started(t, c, task)
	mutate(t, c.Service.Store, func(tx *control.Tx) error {
		item, _ := tx.Item(task.ID)
		item.State, item.PR = "in-review", reviewedPR
		tx.PutItem(item)
		return nil
	})
	x := &closer{host: h, prReply: prIs(hostops.PRClosed, ""), removal: removes}
	c.Client = func(hosts.Host) remote.Client { return x }
	return c, x, itemNow(t, c, task.ID)
}

func dropIt(t *testing.T, c *Coordinator, id string) {
	t.Helper()
	execute(t, c.Service, control.Request{Op: "drop", ID: id})
}

// passes runs n passes, each after every wait of the cleanup is over.
func passes(t *testing.T, c *Coordinator, n int) {
	t.Helper()
	for range n {
		pass(t, c)
		later(c, 2*time.Hour)
	}
}

func cleaned(t *testing.T, c *Coordinator, id string) control.DropCleanup {
	t.Helper()
	return itemNow(t, c, id).Dropped.CleanedUp()
}

// The branch is pushed and the window closed, then the PR closes, then the
// worktree goes; once, whether the plan goes on, is stopped, or is dropped
// too, and whether the drop or a delete did it.
func TestADropClosesThePRAndRemovesTheWorktreeOnce(t *testing.T) {
	t.Parallel()
	for name, drop := range map[string]func(*testing.T, *Coordinator, control.Item){
		"the plan goes on": func(t *testing.T, c *Coordinator, task control.Item) { dropIt(t, c, task.ID) },
		"the plan is stopped": func(t *testing.T, c *Coordinator, task control.Item) {
			execute(t, c.Service, control.Request{Op: "stop", ID: task.Plan})
			dropIt(t, c, task.ID)
		},
		"the plan is dropped": func(t *testing.T, c *Coordinator, task control.Item) { dropIt(t, c, task.Plan) },
		"the task is deleted": func(t *testing.T, c *Coordinator, task control.Item) {
			execute(t, c.Service, control.Request{Op: "delete", ID: task.ID})
		},
		"the task was stopped before": func(t *testing.T, c *Coordinator, task control.Item) {
			execute(t, c.Service, control.Request{Op: "task-stop", ID: task.ID})
			pass(t, c)
			dropIt(t, c, task.ID)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, h, task := inReview(t)
			drop(t, c, task)
			passes(t, c, 3)
			if want := []string{"moved", "close-pr", "dropped"}; !slices.Equal(h.did, want) {
				t.Fatalf("did %q, want %q", h.did, want)
			}
			branch := triesOf(t, c, task.ID)[0].Branch
			if want := (hostops.ClosePRRequest{Repo: "owner/demo", PR: 42, Branch: branch}); branch == "" || h.closes[0] != want {
				t.Errorf("closed %+v, want %+v", h.closes[0], want)
			}
			if !cleaned(t, c, task.ID).Done || len(noticesWith(t, c, task.ID, "is dropped, but"))+len(noticesWith(t, c, task.Plan, "is dropped, but")) != 0 {
				t.Errorf("cleanup %+v", cleaned(t, c, task.ID))
			}
		})
	}
}

// What the PR's host finds settles the PR or not: only a GitHub that fails
// holds the worktree back, and a PR left open is told of once.
func TestADroppedTasksPR(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		pr    string
		reply func() (hostops.ClosedPR, error)
		calls int
		says  string
	}{
		"closed already":    {reviewedPR, prIs(hostops.PRSettled, "it was closed already"), 1, ""},
		"merged already":    {reviewedPR, prIs(hostops.PRMerged, ""), 1, ""},
		"missing":           {reviewedPR, prIs(hostops.PRMissing, ""), 1, ""},
		"on another branch": {reviewedPR, prIs(hostops.PROtherBranch, "its head is main"), 1, reviewedPR + " was not closed: its head is main"},
		"none":              {"", nil, 0, ""},
		"of another repo":   {strings.Replace(reviewedPR, "demo", "other", 1), nil, 0, "it is no PR of owner/demo"},
		"a host without it": {reviewedPR, func() (hostops.ClosedPR, error) {
			return hostops.ClosedPR{}, &remote.OutdatedError{Host: "devbox", Op: "close-pr"}
		}, 1, "engine setup --host devbox"},
		"an unreadable answer": {reviewedPR, prIs("odd", ""), 4, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c, h, task := inReview(t)
			mutate(t, c.Service.Store, func(tx *control.Tx) error {
				item, _ := tx.Item(task.ID)
				item.PR = tc.pr
				tx.PutItem(item)
				return nil
			})
			h.prReply = tc.reply
			dropIt(t, c, task.ID)
			passes(t, c, 4)
			if len(h.closes) != tc.calls {
				t.Errorf("%d calls, want %d", len(h.closes), tc.calls)
			}
			if done := cleaned(t, c, task.ID).Done; done != (tc.calls < 2) || slices.Contains(h.did, "dropped") != done {
				t.Errorf("did %q, cleanup %+v", h.did, cleaned(t, c, task.ID))
			}
			told := noticesWith(t, c, task.ID, "is dropped, but was not all cleaned up")
			if want := map[bool]int{true: 1}[tc.says != ""]; len(told) != want || want == 1 && !strings.Contains(told[0].Body, tc.says) {
				t.Errorf("told %+v, want %q", told, tc.says)
			}
		})
	}
}

// A GitHub that fails, or a host that does not answer, is tried again after
// growing waits, telling the operator once when it has gone on long, and the
// cleanup ends once it answers.
func TestADropsCleanupIsRetriedUntilItsHostAnswers(t *testing.T) {
	t.Parallel()
	for _, unreachable := range []bool{false, true} {
		c, h, task := inReview(t)
		h.outage = unreachable
		h.prReply = func() (hostops.ClosedPR, error) { return hostops.ClosedPR{}, errors.New("HTTP 502") }
		dropIt(t, c, task.ID)
		for range 3 { // within the first wait, nothing is tried again
			pass(t, c)
		}
		if got := cleaned(t, c, task.ID); got.Failures != 1 || got.Told || len(h.closes) != map[bool]int{false: 1}[unreachable] {
			t.Fatalf("unreachable %t: cleanup %+v after %d closes", unreachable, got, len(h.closes))
		}
		later(c, 2*time.Hour)
		passes(t, c, 12)
		if slices.Contains(h.did, "dropped") {
			t.Fatalf("unreachable %t: the worktree went first: %q", unreachable, h.did)
		}
		if told := noticesWith(t, c, task.ID, "its cleanup is held up"); len(told) != 1 || !strings.Contains(told[0].Body, "host devbox") {
			t.Errorf("unreachable %t: told %+v", unreachable, told)
		}
		h.outage, h.prReply = false, prIs(hostops.PRClosed, "")
		passes(t, c, 2)
		if !cleaned(t, c, task.ID).Done || h.did[len(h.did)-1] != "dropped" {
			t.Errorf("unreachable %t: did %q", unreachable, h.did)
		}
	}
}

// A refused push stops everything: the PR stays open and the worktree stays,
// and the operator hears of it once. So for a session that died before the
// drop, which no stop released.
func TestADroppedTasksRefusedPushKeepsItsPRAndWorktree(t *testing.T) {
	t.Parallel()
	for _, died := range []bool{false, true} {
		c, h, task := inReview(t)
		if died {
			if _, err := c.Service.EndDead(task.Attempt, "its window died", ""); err != nil {
				t.Fatal(err)
			}
		}
		h.unpushed = "2 commits on its branch, as the push failed"
		dropIt(t, c, task.ID)
		passes(t, c, 3)
		if len(h.closes) != 0 || slices.Contains(h.did, "dropped") {
			t.Fatalf("died %t: did %q", died, h.did)
		}
		if told := noticesWith(t, c, task.ID, "2 commits on its branch"); len(told) != 1 || !strings.Contains(told[0].Body, "host devbox") {
			t.Errorf("died %t: told %+v", died, told)
		}
		h.unpushed = ""
		passes(t, c, 3)
		if !cleaned(t, c, task.ID).Done || len(h.closes) != 1 {
			t.Errorf("died %t: did %q once origin took the push", died, h.did)
		}
	}
}

// A task that died, was dropped, reopened, and dropped again before it had
// another session is cleaned up the second time too, though its host has
// nothing left to push.
func TestASecondDropIsCleanedUpWithNothingLeftOnTheHost(t *testing.T) {
	t.Parallel()
	c, h, task := inReview(t)
	if _, err := c.Service.EndDead(task.Attempt, "its window died", ""); err != nil {
		t.Fatal(err)
	}
	execute(t, c.Service, control.Request{Op: "stop", ID: task.Plan})
	for range 2 {
		dropIt(t, c, task.ID)
		h.did = nil
		passes(t, c, 2)
		if want := []string{"moved", "close-pr", "dropped"}; !slices.Equal(h.did, want) || !cleaned(t, c, task.ID).Done {
			t.Fatalf("did %q, want %q", h.did, want)
		}
		execute(t, c.Service, control.Request{Op: "reopen", ID: task.ID})
	}
	if told := noticesWith(t, c, task.ID, "is dropped, but"); len(told) != 0 {
		t.Errorf("told %+v", told)
	}
}

// What the worktree's host keeps, or cannot do, is told once with where it is,
// and is not tried again; a failure is.
func TestWhatADropsCleanupLeavesIsToldOnce(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		got  hostops.Released
		err  error
		says string
	}{
		"uncommitted changes": {hostops.Released{Worktree: "/wt/7", WorktreeKept: true, Unpushed: "uncommitted changes in /wt/7"}, nil,
			"kept the worktree /wt/7 on host devbox, as origin lacks what it holds: uncommitted changes in /wt/7."},
		"a removal that failed": {hostops.Released{Worktree: "/wt/7", WorktreeKept: true, Note: "it is locked"}, nil,
			"could not remove the worktree /wt/7 on host devbox: it is locked."},
		"a note":             {hostops.Released{Note: "the repo's release failed"}, nil, "left a note: the repo's release failed."},
		"a host without it":  {hostops.Released{}, &remote.OutdatedError{Host: "devbox", Op: "release", Feature: "cleanup after a drop"}, "engine setup --host devbox"},
		"a release failing ": {hostops.Released{}, errors.New("origin is unread"), ""},
	} {
		c, h, task := inReview(t)
		h.removal = func() (hostops.Released, error) { return tc.got, tc.err }
		dropIt(t, c, task.ID)
		passes(t, c, 3)
		tried := len(h.did) - 2
		told := noticesWith(t, c, task.ID, "is dropped, but")
		if tc.says == "" {
			if tried != 3 || len(told) != 0 || cleaned(t, c, task.ID).Done {
				t.Errorf("%s: did %q, told %+v", name, h.did, told)
			}
			continue
		}
		if tried != 1 || len(told) != 1 || !strings.Contains(told[0].Body, tc.says) {
			t.Errorf("%s: did %q, told %+v; want %q", name, h.did, told, tc.says)
		}
	}
}

// Each host the task ran on is cleaned up, and one gone from hosts.toml is
// left to the operator.
func TestADropCleansUpEveryHostTheTaskRanOn(t *testing.T) {
	t.Parallel()
	for _, gone := range []bool{false, true} {
		c, devbox, _, _, task := setup(t)
		mac := twoHosts(c, devbox)
		started(t, c, task)
		c.Service.Hosts = readHosts(c, "devbox", "mac")
		execute(t, c.Service, control.Request{Op: "task-move", ID: task.ID, Move: &control.MoveRequest{Host: "mac"}})
		pass(t, c)
		pass(t, c)
		if at := triesOf(t, c, task.ID); len(at) != 2 || at[1].Host != "mac" {
			t.Fatalf("attempts %+v", at)
		}
		if gone {
			delete(c.Config.Hosts, "devbox")
			c.Host = c.Config.Hosts["mac"]
		}
		dropIt(t, c, task.ID)
		passes(t, c, 3)
		onDevbox := []hostops.Outcome{hostops.RunMoved, hostops.RunDropped}
		if gone {
			onDevbox = onDevbox[:1]
		}
		if !slices.Equal(devbox.outcomes, onDevbox) || !slices.Equal(mac.outcomes, []hostops.Outcome{hostops.RunMoved, hostops.RunDropped}) {
			t.Errorf("gone %t: devbox %v, mac %v", gone, devbox.outcomes, mac.outcomes)
		}
		if told := noticesWith(t, c, task.ID, "Host devbox is not in hosts.toml"); (len(told) == 1) != gone || gone && strings.Contains(told[0].Body, "push its branch") {
			t.Errorf("gone %t: told %+v", gone, told)
		}
	}
}

// The operator is warned that a session whose host left hosts.toml before it
// was released may hold the only copy of its commits.
func TestADropWarnsOfUnsavedWorkOnAHostThatIsGone(t *testing.T) {
	t.Parallel()
	c, h, task := inReview(t)
	if _, err := c.Service.EndDead(task.Attempt, "its window died", ""); err != nil {
		t.Fatal(err)
	}
	c.Config.Hosts["mac"] = hosts.Host{Name: "mac"}
	delete(c.Config.Hosts, "devbox")
	c.Host = c.Config.Hosts["mac"]
	dropIt(t, c, task.ID)
	passes(t, c, 2)
	told := noticesWith(t, c, task.ID, "Host devbox is not in hosts.toml")
	if len(told) != 1 || !strings.Contains(told[0].Body, "push its branch, whose commits origin may lack") || !strings.Contains(told[0].Body, "uncommitted changes") || slices.Contains(h.did, "dropped") {
		t.Errorf("did %q, told %+v", h.did, told)
	}
}

// A reopen during a close that succeeds still tells the next session of it,
// and no session once the task has another PR.
func TestAReopenDuringTheCloseStillTellsOfIt(t *testing.T) {
	t.Parallel()
	for _, another := range []bool{false, true} {
		c, h, task := inReview(t)
		h.prReply = func() (hostops.ClosedPR, error) {
			execute(t, c.Service, control.Request{Op: "reopen", ID: task.ID})
			return hostops.ClosedPR{Code: hostops.PRClosed}, nil
		}
		dropIt(t, c, task.ID)
		pass(t, c)
		if another {
			mutate(t, c.Service.Store, func(tx *control.Tx) error {
				item, _ := tx.Item(task.ID)
				item.PR = strings.Replace(reviewedPR, "42", "43", 1)
				tx.PutItem(item)
				return nil
			})
		}
		pass(t, c)
		at := triesOf(t, c, task.ID)
		if len(at) != 2 || slices.Contains(h.did, "dropped") {
			t.Fatalf("attempts %+v, did %q", at, h.did)
		}
		if kickoff := h.launches[at[1].RunID].Spawn.Kickoff; strings.Contains(kickoff, "closed its PR") == another {
			t.Errorf("another PR %t: kickoff %s", another, kickoff)
		}
	}
}

// A reopen calls off what is left of the cleanup, even during one of its
// calls, and the next session is told of the PR the drop closed. A second drop
// is cleaned up anew.
func TestAReopenCallsOffTheRestOfTheCleanup(t *testing.T) {
	t.Parallel()
	c, h, task := inReview(t)
	h.prReply = func() (hostops.ClosedPR, error) {
		if len(h.closes) == 1 {
			execute(t, c.Service, control.Request{Op: "reopen", ID: task.ID})
			return hostops.ClosedPR{}, errors.New("HTTP 502")
		}
		return hostops.ClosedPR{Code: hostops.PRClosed}, nil
	}
	dropIt(t, c, task.ID)
	pass(t, c)
	if got := itemNow(t, c, task.ID); got.State != "todo" || got.Dropped != nil || slices.Contains(h.did, "dropped") {
		t.Fatalf("after a reopen midway: %+v, did %q", got, h.did)
	}
	pass(t, c)
	at := triesOf(t, c, task.ID)
	if len(at) != 2 || slices.Contains(h.did, "dropped") || strings.Contains(h.launches[at[1].RunID].Spawn.Kickoff, "closed its PR") {
		t.Fatalf("attempts %+v, did %q", at, h.did)
	}
	dropIt(t, c, task.ID)
	passes(t, c, 2)
	if !cleaned(t, c, task.ID).Done || len(h.closes) != 2 {
		t.Fatalf("the second drop: did %q", h.did)
	}
	h.status.FreeSlots = 1 // the fake host never frees the slot itself
	execute(t, c.Service, control.Request{Op: "reopen", ID: task.ID})
	pass(t, c)
	at = triesOf(t, c, task.ID)
	spawn := h.launches[at[len(at)-1].RunID]
	if len(at) != 3 || !spawn.Spawn.Resume || spawn.Branch != at[0].Branch || !strings.Contains(spawn.Spawn.Kickoff, "closed its PR "+reviewedPR) {
		t.Errorf("the session after the cleanup: %+v", spawn)
	}
}

// A plan's drop leaves its tasks to a few passes, each once.
func TestAPlansDroppedTasksAreCleanedUpAFewAPass(t *testing.T) {
	t.Parallel()
	c, _, _, _, task := setup(t)
	ids := []string{task.ID}
	for range dropsPerPass {
		ids = append(ids, secondTask(t, c, task).ID)
	}
	dropIt(t, c, task.Plan)
	done := func() (n int) {
		for _, id := range ids {
			if cleaned(t, c, id).Done {
				n++
			}
		}
		return n
	}
	pass(t, c)
	if n := done(); n != dropsPerPass {
		t.Errorf("one pass cleaned up %d tasks", n)
	}
	pass(t, c)
	if n := done(); n != len(ids) {
		t.Errorf("two passes cleaned up %d tasks", n)
	}
}
