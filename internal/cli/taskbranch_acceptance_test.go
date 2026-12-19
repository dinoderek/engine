package cli

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/session"
)

// The acceptance tests of task branches and repeated launch refusals: the
// real coordinator and control server, real git, against the fake fleet in
// opsfleet_test.go.

// taskBranch is the name of the task's first branch, before any suffix.
func (f *opsFleet) taskBranch(task control.Item) string {
	return session.TaskBranchName(control.Number(f.plan.ID), control.Number(task.ID))
}

// pushBranch pushes a commit on a new branch of the origin, as someone
// working outside engine does, and returns the commit.
func (f *opsFleet) pushBranch(branch, message string) string {
	f.t.Helper()
	h := f.hosts[f.names[0]]
	dir := filepath.Join(f.t.TempDir(), "elsewhere")
	h.git("", "clone", "--quiet", f.github.origin, dir)
	writeFile(f.t, filepath.Join(dir, "ELSEWHERE"), message+"\n")
	h.git(dir, "add", "ELSEWHERE")
	h.git(dir, "commit", "--quiet", "-m", message)
	h.git(dir, "push", "--quiet", "origin", "HEAD:refs/heads/"+branch)
	return h.git(dir, "rev-parse", "HEAD")
}

// originAt is the commit the branch is at on the origin, or "" when it has
// no such branch.
func (f *opsFleet) originAt(branch string) string {
	f.t.Helper()
	out, _ := f.hosts[f.names[0]].run(f.github.origin, nil, "git", "rev-parse", "--verify", "--quiet", "refs/heads/"+branch)
	return strings.TrimSpace(out)
}

// checkedOut reports whether any worktree of h's clone has the branch.
func checkedOut(h *opsHost, branch string) bool {
	return strings.Contains(h.git(h.clone(), "worktree", "list", "--porcelain")+"\n", "branch refs/heads/"+branch+"\n")
}

// handMade is a branch someone made outside engine: its commit in a host's
// clone and on the origin.
type handMade struct{ branch, local, remote string }

// wantUntouched fails unless the hand-made branch is where it was in h's
// clone and on the origin, and no worktree has it checked out.
func wantUntouched(t *testing.T, f *opsFleet, h *opsHost, b handMade) {
	t.Helper()
	if got := h.branchAt(b.branch); got != b.local {
		t.Errorf("the hand-made local %s moved to %q; want %s", b.branch, got, b.local)
	}
	if got := f.originAt(b.branch); got != b.remote {
		t.Errorf("the hand-made %s on origin moved to %q; want %s", b.branch, got, b.remote)
	}
	if checkedOut(h, b.branch) {
		t.Errorf("a worktree adopted the hand-made %s", b.branch)
	}
}

// A task whose engine/p<plan>-t<task> branch someone made by hand, locally
// and on origin, launches on that name's -2. Its session pushes work and
// its window dies; the task's next attempt resumes on the -2 the server
// recorded, with that work, and picks no new name. The hand-made branch is
// never adopted, moved or checked out.
func TestATaskBranchClashTakesTheNextNameAndResumesOnTheRecordedBranch(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac")
	mac := f.hosts["mac"]
	f.pass() // readiness
	task := f.task("Add a flag")
	base := f.taskBranch(task)
	remote := f.pushBranch(base, "Someone else's work")
	mac.git(mac.clone(), "branch", "--no-track", base, "origin/main")
	made := handMade{branch: base, local: mac.branchAt(base), remote: remote}
	if made.local == "" || made.local == remote {
		t.Fatalf("the hand-made local %s is at %q, origin's at %s", base, made.local, remote)
	}

	f.pass()
	first := f.current(task)
	if first.State != "running" || first.Branch != base+"-2" {
		t.Fatalf("the first attempt is %s on %q; want running on %s-2\n%s", first.State, first.Branch, base, f.logs)
	}
	s := runningSession(f, task)
	if s.branch != base+"-2" || mac.git(s.worktree, "symbolic-ref", "--short", "HEAD") != base+"-2" {
		t.Fatalf("the session runs on %q in %s; want %s-2", s.branch, s.worktree, base)
	}
	wantUntouched(t, f, mac, made)
	head := s.commit("flag.txt", "Add a flag")

	mac.tmux.end(s.name, 1, "killed\n")
	f.pass()
	if ended := f.attempts(task.ID)[0]; ended.State != "ended" || !ended.Crashed {
		t.Fatalf("the dead window left %+v", ended)
	}
	f.clock.add(time.Minute) // the resume's run is the newer
	f.passes(2)
	second := f.current(task)
	if second.ID == first.ID || second.State != "running" || second.Branch != base+"-2" {
		t.Fatalf("the resume is %+v; want a new attempt running on %s-2\n%s", second, base, f.logs)
	}
	resumed := f.session(task)
	if resumed.branch != base+"-2" || mac.git(resumed.worktree, "rev-parse", "HEAD") != head {
		t.Errorf("the resume opened %q at %s; want %s-2 at the pushed %s", resumed.branch,
			mac.git(resumed.worktree, "rev-parse", "HEAD"), base, head)
	}
	if got := mac.branchAt(base + "-3"); got != "" || f.originAt(base+"-3") != "" {
		t.Errorf("the resume picked a new name %s-3", base)
	}
	wantUntouched(t, f, mac, made)
}

// A host that keeps refusing a task's launch tells the operator once, with
// the refusal's reason, when the refusals have gone on for 30 minutes; none
// before, none after. The coordinator retries the same dispatch all along,
// and it runs once the host accepts it.
func TestALaunchRefusedFor30MinutesTellsTheOperatorOnceAndIsRetried(t *testing.T) {
	t.Parallel()
	f := newOpsFleet(t, "mac")
	mac := f.hosts["mac"]
	f.pass() // readiness
	task := f.task("Add a flag")
	blockWindow(mac, task)
	const lead = "Host mac has refused to start this execution for 30 minutes"
	told := func() []string { return containing(f.noticesOn(task.ID), lead) }
	f.pass()
	refused := f.current(task)
	for range 2 { // 10 and 20 minutes after the first refusal
		f.clock.add(10 * time.Minute)
		f.pass()
	}
	if got := told(); len(got) != 0 {
		t.Fatalf("20 minutes of refusals told the operator %q", got)
	}
	f.clock.add(10 * time.Minute)
	f.pass()
	got := told()
	if len(got) != 1 || !strings.Contains(got[0], "already has a window "+opsWindow(task)) || !strings.Contains(got[0], "keep retrying") {
		t.Fatalf("30 minutes of refusals told the operator %q; want one notice with the reason\n%s", got, f.logs)
	}
	for range 2 {
		f.clock.add(10 * time.Minute)
		f.pass()
	}
	at := f.current(task)
	if n := len(told()); n != 1 || at.ID != refused.ID || at.State != "dispatching" || at.Refusals != 6 {
		t.Fatalf("after 50 minutes: %d notices, %+v; want one, and the same dispatch refused 6 times", n, at)
	}
	unblock(mac, task)
	f.pass()
	if at = f.current(task); at.ID != refused.ID || at.State != "running" {
		t.Errorf("once the host accepts, the dispatch is %+v; want %s running", at, refused.ID)
	}
}
