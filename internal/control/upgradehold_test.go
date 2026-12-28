package control

import (
	"testing"
	"time"
)

const (
	holdCommit  = "2a08a0c1f2a2b3c4d5e6f708192a3b4c5d6e7f80"
	otherCommit = "d8c1744aa2b3c4d5e6f708192a3b4c5d6e7f8091"
)

func hostRec(t *testing.T, s Service, name string) HostRecord {
	t.Helper()
	return mustSnapshot(t, s).Hosts[name]
}

func release(t *testing.T, s Service, host string, u UpgradeRequest) HostChange {
	t.Helper()
	return *call(t, s, op, Request{Op: "upgrade", State: UpgradeRelease, ID: host, Upgrade: &u}).Host
}

// A hold is durable: it survives a store reopen, as the server's restart
// after the upgrade's offline write reopens it, with the generation moved on.
func TestAnUpgradeHoldSurvivesAReopenAndMovesTheGeneration(t *testing.T) {
	t.Parallel()
	s := service(t)
	t0 := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return t0 }
	if err := s.HoldForUpgrade("run-a", holdCommit, []string{"devbox", "spare"}); err != nil {
		t.Fatal(err)
	}
	path := s.Store.path
	if err := s.Store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	s.Store = reopened
	for _, name := range []string{"devbox", "spare"} {
		rec := hostRec(t, s, name)
		if rec.Upgrade == nil || *rec.Upgrade != (UpgradeHold{Run: "run-a", Commit: holdCommit, Since: t0}) || rec.ReadyGen != 1 || !rec.LaunchPaused("key", t0) {
			t.Errorf("%s after reopen: %+v", name, rec)
		}
		if rec.Paused || rec.PausedBy() != "" {
			t.Errorf("%s: the hold set the operator's pause: %+v", name, rec)
		}
	}
	if err := s.HoldForUpgrade("", holdCommit, []string{"devbox"}); err == nil {
		t.Error("a hold with no run was taken")
	}
}

// A rerun replaces an interrupted run's holds; a repeat of the same run
// keeps its time. Neither touches the operator's or recovery's pause.
func TestARerunReplacesAnEarlierRunsHoldAndKeepsOtherPauses(t *testing.T) {
	t.Parallel()
	s, _ := onHosts(t)
	t0 := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	now := t0
	s.Now = func() time.Time { return now }
	pause(t, s, "pause", "devbox", "")
	if err := s.HoldForUpgrade("run-a", otherCommit, []string{"devbox", "spare"}); err != nil {
		t.Fatal(err)
	}
	now = t0.Add(time.Hour)
	if err := s.HoldForUpgrade("run-b", holdCommit, []string{"devbox", "spare"}); err != nil {
		t.Fatal(err)
	}
	now = t0.Add(2 * time.Hour)
	if err := s.HoldForUpgrade("run-b", holdCommit, []string{"spare"}); err != nil {
		t.Fatal(err)
	}
	devbox, spare := hostRec(t, s, "devbox"), hostRec(t, s, "spare")
	if devbox.Upgrade.Run != "run-b" || !devbox.Paused || devbox.PausedBy() != PausedByOperator || devbox.ReadyGen != 2 {
		t.Errorf("devbox: %+v", devbox)
	}
	if spare.Upgrade.Run != "run-b" || !spare.Upgrade.Since.Equal(t0.Add(time.Hour)) || spare.ReadyGen != 3 {
		t.Errorf("spare: %+v, %+v", spare, spare.Upgrade)
	}
	// Releasing the old run lifts nothing; the operator's pause outlives
	// the new run's release.
	if got := release(t, s, "devbox", UpgradeRequest{Run: "run-a"}); got.Released != nil || got.Upgrade == nil {
		t.Errorf("an earlier run's release: %+v", got)
	}
	got := release(t, s, "devbox", UpgradeRequest{Run: "run-b"})
	if got.Released == nil || got.Released.Run != "run-b" || got.Upgrade != nil || !got.Paused {
		t.Errorf("the run's release: %+v", got)
	}
	if rec := hostRec(t, s, "devbox"); rec.Upgrade != nil || !rec.Paused || rec.ReadyGen != 3 {
		t.Errorf("devbox after its release: %+v", rec)
	}
}

// A held host takes no dispatch; a release by commit, as a manual setup on
// that engine asks with its pseudo-version's 12 characters, lifts the hold,
// and a release of another commit or too short a prefix does not.
func TestAHeldHostRefusesDispatchUntilItsReleaseMatches(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	if err := s.HoldForUpgrade("run-a", holdCommit, []string{"devbox"}); err != nil {
		t.Fatal(err)
	}
	reject(t, s, op, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude"}, 409)
	if got := release(t, s, "devbox", UpgradeRequest{Commit: otherCommit}); got.Released != nil {
		t.Fatalf("another commit's release lifted %+v", got.Released)
	}
	if got := release(t, s, "devbox", UpgradeRequest{Commit: holdCommit[:6]}); got.Released != nil {
		t.Fatalf("a six-character prefix lifted %+v", got.Released)
	}
	if got := release(t, s, "devbox", UpgradeRequest{Commit: holdCommit[:12]}); got.Released == nil || got.Upgrade != nil {
		t.Fatalf("the commit's release: %+v", got)
	}
	if again := release(t, s, "devbox", UpgradeRequest{Commit: holdCommit}); again.Released != nil {
		t.Errorf("a second release lifted %+v", again.Released)
	}
	call(t, s, op, Request{Op: "claim", ID: task.ID, Body: "devbox", State: "claude"})
}

func TestAnUpgradeReleaseIsTheOperatorsAndWellFormed(t *testing.T) {
	t.Parallel()
	s := service(t)
	both := UpgradeRequest{Run: "r", Commit: holdCommit}
	reject(t, s, Actor{Name: "planner", Role: "planner"}, Request{Op: "upgrade", State: UpgradeRelease, ID: "devbox", Upgrade: &UpgradeRequest{Run: "r"}}, 403)
	for _, r := range []Request{
		{Op: "upgrade", State: UpgradeRelease, ID: "devbox"},
		{Op: "upgrade", State: UpgradeRelease, Upgrade: &UpgradeRequest{Run: "r"}},
		{Op: "upgrade", State: UpgradeRelease, ID: "devbox", Upgrade: &both},
		{Op: "upgrade", State: UpgradeRelease, ID: "devbox", Upgrade: &UpgradeRequest{Run: "r", Hosts: []string{"devbox"}}},
		{Op: "upgrade", State: UpgradeRelease, ID: "devbox", Upgrade: &UpgradeRequest{Run: "r", Changes: 1}},
		{Op: "upgrade", State: UpgradeStart, Upgrade: &UpgradeRequest{Run: "r"}},
		{Op: "host-resume", ID: "devbox", Upgrade: &UpgradeRequest{Run: "r"}},
	} {
		reject(t, s, op, r, 400)
	}
}

// The operator's resume is the override: it lifts an upgrade's hold on a
// host that is not otherwise paused, and says so.
func TestAResumeLiftsAnUpgradeHold(t *testing.T) {
	t.Parallel()
	s, _ := onHosts(t)
	if err := s.HoldForUpgrade("run-a", holdCommit, []string{"spare"}); err != nil {
		t.Fatal(err)
	}
	got := pause(t, s, "resume", "spare", "")
	if got.Paused || got.Upgrade != nil || got.Released == nil || got.Released.Run != "run-a" {
		t.Fatalf("resume: %+v", got)
	}
	if rec := hostRec(t, s, "spare"); rec.Upgrade != nil || rec.ReadyGen != 2 || rec.LaunchPaused("", s.now()) {
		t.Errorf("spare after resume: %+v", rec)
	}
	if again := pause(t, s, "resume", "spare", ""); again.Released != nil {
		t.Errorf("a second resume released %+v", again.Released)
	}
}
