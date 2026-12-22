package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// commitLocal commits a file in the worktree without pushing it, and
// returns the new head.
func (s *opsSession) commitLocal(file string) string {
	s.f.t.Helper()
	writeFile(s.f.t, filepath.Join(s.worktree, file), file+"\n")
	s.h.git(s.worktree, "add", file)
	s.h.git(s.worktree, "commit", "--quiet", "-m", "Add "+file)
	return s.headOf()
}

// ignored leaves a file git ignores in the worktree: it stays only as long
// as that worktree does, since removing a clean worktree deletes it.
func (s *opsSession) ignored() string {
	s.f.t.Helper()
	exclude := s.h.git(s.worktree, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude")
	writeFile(s.f.t, exclude, "/build-cache\n")
	path := filepath.Join(s.worktree, "build-cache")
	writeFile(s.f.t, path, "built\n")
	return path
}

// rejectPushes makes origin reject every push until the returned function
// runs.
func (f *opsFleet) rejectPushes() (accept func()) {
	f.t.Helper()
	hook := filepath.Join(f.github.origin, "hooks", "pre-receive")
	writeFile(f.t, hook, "#!/bin/sh\nexit 1\n")
	if err := os.Chmod(hook, 0o755); err != nil {
		f.t.Fatal(err)
	}
	return func() {
		if err := os.Remove(hook); err != nil {
			f.t.Fatal(err)
		}
	}
}

// startedTask is a claimed task's running session on a fleet of names.
func startedTask(t *testing.T, names ...string) (*opsFleet, control.Item, *opsSession) {
	t.Helper()
	f := newOpsFleet(t, names...)
	task := f.task("Add a flag")
	f.passes(2)
	s := f.session(task)
	s.must("tell", task.ID, "Started")
	return f, task, s
}

// resumedAt fails unless task has exactly n attempts, the last running from
// head on s's branch in s's worktree.
func (s *opsSession) resumedAt(task control.Item, n int, head string) {
	s.f.t.Helper()
	got := s.f.attempts(task.ID)
	if len(got) != n || got[n-1].State != "running" {
		s.f.t.Fatalf("attempts %+v, want %d, the last running\n%s", got, n, s.f.logs)
	}
	next := s.f.session(task)
	resumesOn(s.f.t, next, s.branch, head)
	if next.worktree != s.worktree || next.h != s.h {
		s.f.t.Errorf("resumed in %s on %s, want %s on %s", next.worktree, next.h.name, s.worktree, s.h.name)
	}
}

// A stop pushes what the session had not, before anything resumes, though
// the operator resumes it at once; the resume keeps the worktree.
func TestAStopWithUnpushedCommitsPushesThemAndResumesInItsWorktree(t *testing.T) {
	t.Parallel()
	f, task, s := startedTask(t, "mac")
	head := s.commitLocal("flag.txt")
	cache := s.ignored()
	f.mustOperator("task", "stop", task.ID)
	f.mustOperator("task", "resume", task.ID)
	f.pass()
	if got := f.attempts(task.ID); len(got) != 1 || f.originAt(s.branch) != head || s.h.tmux.window(s.name) != nil {
		t.Fatalf("after the release: attempts %+v, origin at %q, want %s and no resume yet\n%s", got, f.originAt(s.branch), head, f.logs)
	}
	f.pass()
	s.resumedAt(task, 2, head)
	if _, err := os.Stat(cache); err != nil {
		t.Errorf("the redispatch removed the stopped task's worktree: %v", err)
	}
	if notes := f.noticesOn(task.ID); len(notes) != 0 {
		t.Errorf("a stop that lost nothing raised %q", notes)
	}
}

// Origin rejects a stopped session's push: the task stays held with nothing
// lost and its operator is told once; a later pass pushes, however long the
// hold, and only then does it resume.
func TestAStopWhosePushIsRejectedPushesLaterAndThenResumes(t *testing.T) {
	t.Parallel()
	f, task, s := startedTask(t, "mac")
	head := s.commitLocal("flag.txt")
	accept := f.rejectPushes()
	f.mustOperator("task", "stop", task.ID)
	f.passes(3)
	if got := f.get(task.ID); !got.Held || got.State != "todo" || s.h.branchAt(s.branch) != head || s.h.tmux.window(s.name) != nil {
		t.Fatalf("after the rejected push: %+v, branch at %s", got, s.h.branchAt(s.branch))
	}
	if notes := f.noticesOn(task.ID); len(notes) != 1 || !strings.Contains(notes[0], "1 commit on "+s.branch) {
		t.Fatalf("notices %q, want one naming the commit", notes)
	}
	f.mustOperator("task", "resume", task.ID)
	f.passes(2)
	if got := f.attempts(task.ID); len(got) != 1 {
		t.Fatalf("resumed without its commits on origin: %+v", got)
	}
	accept()
	f.passes(2)
	if f.originAt(s.branch) != head {
		t.Fatalf("origin at %q, want %s", f.originAt(s.branch), head)
	}
	s.resumedAt(task, 2, head)
	if notes := f.noticesOn(task.ID); len(notes) != 1 {
		t.Errorf("notices %q, want the one", notes)
	}
}

// A stop whose host cannot be reached pushes once the host answers, and no
// resume starts before that.
func TestAStopOnAnUnreachableHostPushesOnceItReturns(t *testing.T) {
	t.Parallel()
	f, task, s := startedTask(t, "devbox", "mac")
	head := s.commitLocal("flag.txt")
	s.h.down = true
	f.mustOperator("task", "stop", task.ID)
	f.mustOperator("task", "resume", task.ID)
	f.passes(3)
	if got := f.attempts(task.ID); len(got) != 1 || f.originAt(s.branch) != "" {
		t.Fatalf("attempts %+v while the host is unread", got)
	}
	s.h.down = false
	f.passes(2)
	got := f.attempts(task.ID)
	if len(got) != 2 || got[1].State != "running" || f.originAt(s.branch) != head {
		t.Fatalf("attempts %+v, origin at %q\n%s", got, f.originAt(s.branch), f.logs)
	}
	resumesOn(t, f.session(task), s.branch, head)
}

// Uncommitted changes, beside commits it had not pushed, are still in the
// worktree the task resumes in, on their own host, though another has room.
func TestAStoppedTaskResumesWithItsUncommittedChanges(t *testing.T) {
	t.Parallel()
	f, task, s := startedTask(t, "mac", "devbox")
	head := s.commitLocal("flag.txt")
	draft := filepath.Join(s.worktree, "draft.txt")
	writeFile(t, draft, "draft\n")
	f.mustOperator("task", "stop", task.ID)
	f.clock.add(48 * time.Hour)
	f.passes(2)
	f.mustOperator("task", "resume", task.ID)
	f.pass()
	s.resumedAt(task, 2, head)
	if got, err := os.ReadFile(draft); err != nil || string(got) != "draft\n" || f.originAt(s.branch) != head {
		t.Errorf("draft %q, %v; origin at %q", got, err, f.originAt(s.branch))
	}
}

// A task an earlier engine stopped without pushing, then resumed into a
// dispatch its host refuses each pass, is pushed and starts on its own.
func TestATaskStrandedByAnUnpushedStopRecovers(t *testing.T) {
	t.Parallel()
	f, task, s := startedTask(t, "mac")
	head := s.commitLocal("flag.txt")
	accept := f.rejectPushes()
	f.mustOperator("task", "stop", task.ID)
	f.pass()
	released := func(done bool) {
		if err := f.store.Write(t.Context(), func(tx *control.Tx) error {
			at := tx.AttemptsFor(task.ID)[0]
			at.MoveReleased = done
			tx.PutAttempt(at)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	// The earlier engine dispatched without waiting for a recorded push.
	released(true)
	f.mustOperator("task", "resume", task.ID)
	f.passes(3)
	got := f.attempts(task.ID)
	if len(got) != 2 || got[1].State != "dispatching" || got[1].Refusals < 2 ||
		!strings.Contains(got[1].Refusal, "commits that origin lacks") || !strings.Contains(got[1].Refusal, " push origin "+s.branch) {
		t.Fatalf("not stranded: %+v", got)
	}
	released(false)
	accept()
	f.passes(2)
	if f.originAt(s.branch) != head {
		t.Fatalf("origin at %q, want %s", f.originAt(s.branch), head)
	}
	s.resumedAt(task, 2, head)
}
