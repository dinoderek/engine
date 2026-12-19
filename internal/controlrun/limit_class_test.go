package controlrun

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/recovery"
	"github.com/dinoderek/engine/internal/remote"
	"github.com/dinoderek/engine/internal/session"
)

func limitRig(t *testing.T, mode recovery.Mode, reset time.Duration) (*recoveryRig, *diagHost) {
	t.Helper()
	r := newRecoveryRig(t, mode)
	r.c.Recovery = []RecoveryClass{LimitRecovery()}
	r.h.head = "head1"
	w := &r.h.status.Windows[0]
	w.Harness, w.State, w.ResetsAt = r.current(t).Harness, session.StateLimited, r.now.Add(reset).Unix()
	other := &diagHost{host: &host{status: hostops.Status{FreeSlots: 1, FreeHeavySlots: 1}, launches: map[string]hostops.ControlRequest{}}}
	r.c.Config.Hosts["mac"] = hosts.Host{Name: "mac", Harnesses: []string{"claude"}, MaxSessions: 2}
	r.c.Client = func(h hosts.Host) remote.Client {
		if h.Name == "mac" {
			return other
		}
		return r.h
	}
	r.c.Service.Hosts = readHosts(r.c, "devbox", "mac")
	return r, other
}

func waitForLimitReset(b recovery.Bundle) (hostops.Diagnosis, error) {
	reset := "reset:" + b.Items[0].ID
	answer, err := json.Marshal(recovery.Answer{Action: recovery.Wait, Target: b.Targets[0].Ref,
		Evidence: []string{reset}, Reason: "wait for the provider reset", Success: "the quota returns",
		NextCheck: int(b.Windows[0].Until.Sub(b.Now).Minutes())})
	return hostops.Diagnosis{Answer: string(answer)}, err
}

func TestLimitRecoveryWaitsForTheAuthoritativeResetThenResumes(t *testing.T) {
	t.Parallel()
	r, seat := limitRig(t, recovery.Auto, time.Hour)
	reset := r.now.Add(time.Hour)
	seat.answer = func(b recovery.Bundle) (hostops.Diagnosis, error) {
		if b.Now.Before(reset) {
			return waitForLimitReset(b)
		}
		return decide(recovery.Resume, 15)(b)
	}
	resumes := 0
	r.c.Resume = func(_ reconcile.Session, logged func(string) error) error {
		resumes++
		return logged(ResumeText)
	}
	r.pass(t)
	r.pass(t)
	if inc := r.only(t); inc.Rounds[0].Outcome != "wait" || !inc.Rounds[0].NextCheck.Equal(reset) {
		t.Fatalf("limit wait %+v", inc.Rounds)
	}
	r.advance(59 * time.Minute)
	r.pass(t)
	if resumes != 0 || seat.calls() != 1 || len(hostQuestions(r.c)) != 0 {
		t.Fatalf("before reset: %d resumes, %d diagnoses, questions %+v", resumes, seat.calls(), hostQuestions(r.c))
	}
	r.advance(time.Minute)
	for range 3 {
		r.pass(t)
		if resumes == 1 {
			break
		}
	}
	// The pass that resumes stores the resume, though it read the fleet
	// before it.
	at := r.current(t)
	if resume := "attempt:" + at.ID + "/resume/" + strconv.FormatInt(at.ResumeAt.UnixNano(), 10); !slices.Contains(storedEvents(t, r.c, r.task.ID), resume) {
		t.Fatalf("no %s in %v", resume, storedEvents(t, r.c, r.task.ID))
	}
	r.pass(t)
	r.pass(t)
	if resumes != 1 || len(r.h.typed) != 1 || r.current(t).ResumedFor != reset.Unix() {
		t.Fatalf("at reset: %d resumes, typed %v, attempt %+v", resumes, r.h.typed, r.current(t))
	}
	r.h.status.Windows[0].State, r.h.status.Windows[0].ResetsAt = session.StateWorking, 0
	r.pass(t)
	if inc := r.only(t); inc.State != control.IncidentClosed || inc.Actions[0].Status != control.ActionVerified {
		t.Fatalf("resume not verified: %+v", inc)
	}
}

func TestFarLimitMovesPinnedTasksOnlyAfterReleasingTheWriter(t *testing.T) {
	t.Parallel()
	for _, died := range []bool{false, true} {
		name := "live"
		if died {
			name = "dead"
		}
		t.Run(name, func(t *testing.T) {
			r, seat := limitRig(t, recovery.Auto, 48*time.Hour)
			first := r.current(t)
			seat.answer = decide(recovery.Move, 15)
			mutate(t, r.c.Service.Store, func(tx *control.Tx) error {
				item, _ := tx.Item(r.task.ID)
				item.Harness = first.Harness
				tx.PutItem(item)
				return nil
			})
			if died {
				r.h.status.Windows[0].Alive = false
				r.h.status.Runs[0].Limit = &hostops.RunLimit{ResetsAt: r.now.Add(48 * time.Hour).Unix()}
			}
			r.pass(t)
			if died && (r.current(t).Reason != control.EndVanished || !r.current(t).Limited) {
				t.Fatalf("limit death not recorded: %+v", r.current(t))
			}
			r.pass(t)
			if at := r.current(t); at.Reason != control.EndMoved || at.MoveHost != "mac" || at.MoveHarness != first.Harness || at.MovedBlind {
				t.Fatalf("limit move %+v", at)
			}
			r.until(t, 4, "the replacement launched", func() bool { return len(seat.launches) == 1 })
			at := r.current(t)
			if at.Host != "mac" || at.Harness != first.Harness || at.APIKeyName != "" ||
				seat.launches[at.RunID].Contains != "head1" || !slices.Contains(r.h.outcomes, hostops.RunMoved) {
				t.Fatalf("replacement %+v, release %v", at, r.h.outcomes)
			}
			claim(t, r.c, r.task)
			r.pass(t)
			if inc := r.only(t); inc.Actions[0].Status != control.ActionVerified {
				t.Fatalf("move not verified: %+v", inc)
			}
		})
	}
}

func TestStuckLimitEscalatesOnce(t *testing.T) {
	t.Parallel()
	r, seat := limitRig(t, recovery.Auto, -time.Minute)
	seat.answer = func(b recovery.Bundle) (hostops.Diagnosis, error) {
		if slices.Contains(b.Allowed, recovery.Resume) {
			return decide(recovery.Resume, 10)(b)
		}
		return decide(recovery.Escalate, 10)(b)
	}
	resumes := 0
	r.c.Resume = func(reconcile.Session, func(string) error) error { resumes++; return nil }
	r.pass(t)
	r.pass(t)
	r.advance(10 * time.Minute)
	for range 6 {
		r.pass(t)
	}
	if resumes != 1 || len(r.operatorNotes(t, "Recovery hands its limit incident")) != 1 || r.only(t).Escalated.IsZero() {
		t.Fatalf("stuck handling: %d resumes, incident %+v", resumes, r.only(t))
	}
}

func TestLimitAdvisePutsTheRecommendationInTheExistingChoice(t *testing.T) {
	t.Parallel()
	r, seat := limitRig(t, recovery.Advise, 48*time.Hour)
	seat.answer = decide(recovery.Wait, 15)
	first := r.current(t)
	r.pass(t)
	r.pass(t)
	r.pass(t)
	qs := hostQuestions(r.c)
	if len(qs) != 1 || qs[0].Recommended == nil || *qs[0].Recommended != 0 ||
		qs[0].Recommend != "Recovery recommends Wait for the reset." ||
		len(seat.launches) != 0 || r.current(t).ID != first.ID || r.current(t).State != "running" {
		t.Fatalf("advise changed the session or missed the recommendation: %+v, questions %+v", r.current(t), qs)
	}
}

func TestLimitLegacyKeepsTheQuestionAndResumeDelay(t *testing.T) {
	t.Parallel()
	r, seat := limitRig(t, recovery.Legacy, time.Hour)
	resumes := 0
	r.c.Resume = func(reconcile.Session, func(string) error) error { resumes++; return nil }
	r.pass(t)
	if len(hostQuestions(r.c)) != 1 {
		t.Fatal("legacy limit question missing")
	}
	r.advance(time.Hour)
	r.pass(t)
	if resumes != 0 {
		t.Fatal("legacy limit resumed at the reset")
	}
	r.advance(reconcile.ResumeDelay)
	r.pass(t)
	if resumes != 1 || seat.calls() != 0 || len(r.incidents(t)) != 0 {
		t.Fatalf("legacy limit: %d resumes, %d diagnoses", resumes, seat.calls())
	}
}

func keyedLimitRig(t *testing.T) (*recoveryRig, *diagHost) {
	t.Helper()
	c, local, task := keyedCoordinator(t)
	local.status.APIKeys = []hostops.KeyStatus{{Name: "project", Harness: "claude", Ready: true}}
	c.Config.APIKeys["project"] = hosts.APIKey{Hosts: []string{"devbox", "mac"}, Harnesses: []string{"claude"}}
	c.Service.CheckAPIKeyHost = c.Config.CheckAPIKeyHost
	pass(t, c)
	pass(t, c)
	claim(t, c, task)
	r := &recoveryRig{c: c, h: &diagHost{host: local, answer: decide(recovery.Move, 10)}, task: task, now: c.now()}
	other := &diagHost{host: &host{status: hostops.Status{FreeSlots: 1, FreeHeavySlots: 1}, launches: map[string]hostops.ControlRequest{}},
		answer: r.h.answer}
	c.Config.Hosts["mac"] = hosts.Host{Name: "mac", Harnesses: []string{"claude"}, MaxSessions: 2}
	c.Client = func(h hosts.Host) remote.Client {
		if h.Name == "mac" {
			return other
		}
		return r.h
	}
	c.Service.Now = func() time.Time { return r.now }
	c.Recovery = []RecoveryClass{LimitRecovery()}
	r.policy(recovery.Settings{Mode: recovery.Auto})
	w := &local.status.Windows[0]
	w.Harness, w.State, w.ResetsAt = task.Harness, session.StateLimited, r.now.Add(48*time.Hour).Unix()
	local.head = "keyed-head"
	return r, other
}

func TestLimitRecoveryKeepsTheExactNamedKeyAndHarness(t *testing.T) {
	t.Parallel()
	r, other := keyedLimitRig(t)
	first := r.current(t)
	r.pass(t)
	r.pass(t)
	if r.current(t).ID != first.ID || r.current(t).State != "running" {
		t.Fatal("moved to a subscription host")
	}
	other.status.APIKeys = []hostops.KeyStatus{{Name: "other", Harness: first.Harness, Ready: true}, {Name: first.APIKeyName, Harness: "other", Ready: true}}
	r.advance(10 * time.Minute)
	r.pass(t)
	r.pass(t)
	if r.current(t).State != "running" || len(other.launches) != 0 {
		t.Fatal("moved to a different key or harness")
	}
	other.status.APIKeys = append(other.status.APIKeys, hostops.KeyStatus{Name: first.APIKeyName, Harness: first.Harness, Ready: true})
	r.advance(10 * time.Minute)
	r.until(t, 7, "only the matching destination launched", func() bool { return len(other.launches) == 1 })
	at := r.current(t)
	if at.APIKeyName != first.APIKeyName || at.Harness != first.Harness || at.Host != "mac" ||
		other.launches[at.RunID].Spawn.APIKeyName != first.APIKeyName {
		t.Fatalf("replacement changed billing: %+v", at)
	}
}

func TestRejectedKeyEscalatesAndIsNotRetriedAfterLimitDeath(t *testing.T) {
	t.Parallel()
	r, other := keyedLimitRig(t)
	first := r.current(t)
	other.status.APIKeys = []hostops.KeyStatus{{Name: first.APIKeyName, Harness: first.Harness, Ready: true}}
	r.h.answer = decide(recovery.Resume, 10)
	other.answer = r.h.answer
	r.h.status.Windows[0].KeyAuth = session.KeyAuthRejected
	r.pass(t)
	r.pass(t)
	r.h.status.Runs[0].KeyAuth = session.KeyAuthRejected
	r.h.status.Runs[0].Limit = &hostops.RunLimit{ResetsAt: r.now.Add(time.Hour).Unix()}
	r.h.status.Windows, r.h.status.FreeSlots = nil, 2
	r.pass(t)
	r.advance(2 * time.Hour)
	for range 4 {
		r.pass(t)
	}
	at := r.current(t)
	if at.ID != first.ID || !at.APIKeyRejected || len(r.h.launches) != 1 || len(other.launches) != 0 ||
		len(r.operatorNotes(t, "Recovery hands its limit incident")) != 1 {
		t.Fatalf("rejected credential: %+v, launches %d + %d, incidents %+v", at, len(r.h.launches), len(other.launches), r.incidents(t))
	}
}

func TestAutoLimitCanSwitchAnUnpinnedSubscriptionHarnessInPlace(t *testing.T) {
	t.Parallel()
	r, _ := limitRig(t, recovery.Auto, 48*time.Hour)
	delete(r.c.Config.Hosts, "mac")
	local := r.c.Config.Hosts["devbox"]
	local.Harnesses = append(local.Harnesses, "codex")
	r.c.Host, r.c.Config.Hosts["devbox"] = local, local
	r.c.Config.Harnesses["codex"] = r.c.Config.Harnesses["claude"]
	r.c.Config.HarnessRatio["codex"] = 1
	r.h.answer = decide(recovery.Move, 10)
	first := r.current(t)
	r.pass(t)
	r.pass(t)
	if at := r.current(t); at.MoveHost != first.Host || at.MoveHarness != "codex" || at.Reason != control.EndMoved {
		t.Fatalf("no same-host move to the other harness: %+v", at)
	}
	ends := updatesOf(t, r.c, r.task.ID, "execution-ended")
	if len(ends) != 1 || !strings.Contains(ends[0].Body, "with its local worktree and branch") {
		t.Fatalf("same-host switch update: %+v", ends)
	}
	r.until(t, 4, "a new window opened on the other harness", func() bool { return r.current(t).ID != first.ID })
	if at := r.current(t); at.Host != first.Host || at.Harness != "codex" || at.APIKeyName != "" {
		t.Fatalf("replacement %+v", at)
	}
}

func TestPlannerLimitResumeKeepsThePlannerOnItsHost(t *testing.T) {
	t.Parallel()
	c, h, plan := plannerSetup(t)
	now := c.now()
	c.Service.Now = func() time.Time { return now }
	pass(t, c)
	at := currentKeyedAttempt(t, c, plan)
	w := &h.status.Windows[0]
	w.Harness, w.State, w.ResetsAt = at.Harness, session.StateLimited, now.Add(-time.Minute).Unix()
	seat := &diagHost{host: h, answer: decide(recovery.Resume, 10)}
	local := c.Config.Hosts["devbox"]
	local.Harnesses = append(local.Harnesses, "codex")
	c.Host, c.Config.Hosts["devbox"] = local, local
	c.Config.Harnesses["codex"] = c.Config.Harnesses["claude"]
	c.Config.HarnessRatio["codex"] = 1
	c.Client = func(hosts.Host) remote.Client { return seat }
	c.Recovery = []RecoveryClass{LimitRecovery()}
	c.Config.Recovery = recovery.Effective(recovery.Settings{Mode: recovery.Auto})
	resumes := 0
	c.Resume = func(reconcile.Session, func(string) error) error { resumes++; return nil }
	for range 3 {
		pass(t, c)
		c.state().wg.Wait()
	}
	if resumes != 1 || currentKeyedAttempt(t, c, plan).ID != at.ID || len(h.launches) != 1 {
		t.Fatalf("planner resumed %d times, with %d launches", resumes, len(h.launches))
	}
}

func TestLimitRecoveryAuthorizesOneProbeAndCarriesItsBudgetAcrossDeath(t *testing.T) {
	t.Parallel()
	r, seat := limitRig(t, recovery.Auto, time.Hour)
	first := r.current(t)
	r.policy(recovery.Settings{Mode: recovery.Auto, Limits: map[string]int{recovery.MaxDiagnoses: 2}})
	seat.answer = func(b recovery.Bundle) (hostops.Diagnosis, error) {
		if b.Budget.Rounds == 1 {
			return decide(recovery.Wait, 30)(b)
		}
		return decide(recovery.Resume, 10)(b)
	}
	r.h.status.Windows, r.h.status.FreeSlots = nil, 2
	r.h.status.Runs[0].Limit = &hostops.RunLimit{}
	r.pass(t)
	r.pass(t)
	r.advance(29 * time.Minute)
	r.pass(t)
	if len(r.h.launches) != 1 || len(seat.launches) != 0 {
		t.Fatal("the probe launched before the scheduled check")
	}
	r.advance(time.Minute)
	r.until(t, 5, "the dead execution resumed on its host", func() bool { return len(r.h.launches) == 2 })
	probe := r.current(t)
	if probe.Host != first.Host || probe.Harness != first.Harness || !r.h.launches[probe.RunID].Spawn.Resume {
		t.Fatalf("probe %+v", probe)
	}
	r.h.status.Windows, r.h.status.FreeSlots = nil, 2
	r.h.status.Runs[0].Limit = &hostops.RunLimit{}
	for range 3 {
		r.pass(t)
	}
	if len(r.operatorNotes(t, "its 2 diagnoses are spent")) != 1 || len(seat.launches) != 0 || len(r.h.launches) != 2 {
		t.Fatalf("the failed probe reset the budget: %+v", r.incidents(t))
	}
}

func TestKeyedLimitFallbackHonorsTheResetAndProbeInterval(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		reset time.Duration
		wait  time.Duration
	}{
		{"known reset", 2 * time.Hour, 2*time.Hour + reconcile.ResumeDelay},
		{"unknown reset", 0, reconcile.ProbeEvery},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, other := keyedLimitRig(t)
			first := r.current(t)
			r.h.answer, other.answer = decide(recovery.Escalate, 10), decide(recovery.Escalate, 10)
			other.status.APIKeys = []hostops.KeyStatus{{Name: first.APIKeyName, Harness: first.Harness, Ready: true}}
			var reset int64
			if tc.reset > 0 {
				reset = r.now.Add(tc.reset).Unix()
			}
			r.h.status.Windows, r.h.status.FreeSlots = nil, 2
			r.h.status.Runs[0].Limit = &hostops.RunLimit{ResetsAt: reset}
			r.pass(t)
			r.pass(t)
			if r.only(t).Escalated.IsZero() {
				t.Fatal("the limit fallback was not reached")
			}
			r.advance(tc.wait - time.Second)
			r.pass(t)
			if len(r.h.launches) != 1 || len(other.launches) != 0 {
				t.Fatal("the keyed task relaunched before the limit lifted")
			}
			r.advance(time.Second)
			r.pass(t)
			at := r.current(t)
			if at.ID == first.ID || at.Host != first.Host || at.Harness != first.Harness || at.APIKeyName != first.APIKeyName ||
				len(other.launches) != 0 {
				t.Fatalf("fallback did not resume the same billing and destination: %+v", at)
			}
		})
	}
}

func TestARefusedLimitProbeKeepsItsInPlaceDestination(t *testing.T) {
	t.Parallel()
	r, seat := limitRig(t, recovery.Auto, time.Hour)
	first := r.current(t)
	seat.answer = func(b recovery.Bundle) (hostops.Diagnosis, error) {
		if b.Budget.Rounds == 1 {
			return decide(recovery.Wait, 30)(b)
		}
		return decide(recovery.Resume, 10)(b)
	}
	r.h.status.Windows, r.h.status.FreeSlots = nil, 2
	r.h.status.Runs[0].Limit = &hostops.RunLimit{}
	r.h.refuse, r.h.refuseCause = "harness temporarily unlaunchable", hostops.CauseConfig
	r.pass(t)
	r.pass(t)
	r.advance(reconcile.ProbeEvery)
	r.until(t, 5, "the in-place probe was refused", func() bool {
		return r.current(t).Reason == control.EndRefused
	})
	refused := r.current(t)
	r.h.refuse = ""
	for range 3 {
		r.pass(t)
	}
	if len(seat.launches) != 0 || r.current(t).ID != refused.ID {
		t.Fatal("refusal dropped the in-place destination")
	}
	r.advance(max(control.RefusedHold, reconcile.ProbeEvery))
	r.until(t, 5, "the probe retried in place", func() bool { return len(r.h.launches) == 2 })
	if at := r.current(t); at.Host != first.Host || at.Harness != first.Harness || len(seat.launches) != 0 {
		t.Fatalf("probe changed destination: %+v", at)
	}
}
