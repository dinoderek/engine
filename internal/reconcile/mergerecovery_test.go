package reconcile

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/recovery"
)

// recovered is q with recovery handling every queue cause.
func recovered(q QueueItem) QueueItem {
	q.Recovers = slices.Clone(QueueCauses)
	return q
}

// The give-ups recovery handles keep the entry, marked overdue with why,
// in the queue's order, telling no one: recovery decides what follows.
// A cause recovery does not handle still refuses.
func TestARecoveredGiveUpHoldsTheEntryInPlace(t *testing.T) {
	head := queued(2, 2, control.QueueCheck)
	failing := head
	failing.Failures = GhFailures - 1
	away := head
	away.FailSince = t0.Add(-HostWait)
	unknown := head
	unknown.WaitSince = t0.Add(-MergeableWait)
	for _, c := range []struct {
		cause string
		q     QueueItem
		p     Probe
		why   string
	}{
		{CauseChecks, headFor(head, ChecksWait), said(hostops.CodePendingChecks, "check test is still running"), "check test is still running"},
		{CauseMergeable, unknown, said(hostops.CodePendingMergeable, "?"), "mergeable"},
		{CauseHost, away, Probe{Unreachable: true}, "unreachable"},
		{CauseGh, failing, Probe{Err: "gh: auth"}, "gh: auth"},
	} {
		t.Run(c.cause, func(t *testing.T) {
			acts := Answer(t0, recovered(c.q), c.p)
			if got := shows(acts); got != "queue t2 queued" {
				t.Fatalf("got %q", got)
			}
			to := acts[0].Step.To
			if to.Overdue != c.cause || !strings.Contains(to.Reason, c.why) || to.CheckedAt != t0 || to.Seq != c.q.Seq || acts[0].Step.Kind != "" {
				t.Fatalf("held %+v", acts[0].Step)
			}
			others := c.q
			others.Recovers = slices.DeleteFunc(slices.Clone(QueueCauses), func(s string) bool { return s == c.cause })
			if got := shows(Answer(t0, others, c.p)); got != "queue t2 end merge-refused notice" {
				t.Fatalf("another cause's recovery held it: %q", got)
			}
		})
	}
}

// An overdue refresh is marked once and then left out of the merge order,
// so the next entry becomes head.
func TestARecoveredRefreshIsMarkedOnceAndYields(t *testing.T) {
	late := recovered(turned(queued(2, 2, control.QueueCheck), TurnWait))
	late.TurnSeconds = 8815
	if acts := DecideQueue(QueueView{Now: t0, Entries: []QueueItem{late}}); len(acts) != 0 {
		t.Fatal("recovery started early", acts)
	}
	late.TurnAt = t0.Add(-8815 * time.Second)
	late.Reason = "the branch is behind its base"
	acts := DecideQueue(QueueView{Now: t0, Entries: []QueueItem{late, queued(3, 3, control.QueueWaiting)}})
	if got := shows(acts); got != "queue t2 refresh" || acts[0].Step.To.Overdue != CauseRefresh || !strings.Contains(acts[0].Step.To.Reason, "not refreshed") ||
		!strings.HasPrefix(acts[0].Step.To.Reason, late.Reason) {
		t.Fatalf("got %q %+v", got, acts)
	}
	late.QueueEntry = *acts[0].Step.To
	if got := shows(DecideQueue(QueueView{Now: t0, Entries: []QueueItem{late, queued(3, 3, control.QueueWaiting)}})); got != "queue t3 check" {
		t.Fatalf("the held refresh blocked the queue: %q", got)
	}
}

// A held entry is no longer overdue once a reply is within bounds, or once
// it leaves the head for a question.
func TestAHeldEntryClearsWhenItsBoundNoLongerHolds(t *testing.T) {
	held := recovered(queued(2, 2, control.QueueCheck))
	held.Overdue, held.Reason = CauseChecks, "its checks were pending"
	// A failed call says nothing of the PR: the bound still holds.
	for name, p := range map[string]Probe{"an unreachable call": {Unreachable: true}, "a gh error": {Err: "gh: auth"}} {
		if to := Answer(t0, held, p)[0].Step.To; to == nil || to.Overdue != CauseChecks || to.Reason != held.Reason {
			t.Errorf("%s cleared the bound: %+v", name, to)
		}
	}
	for name, to := range map[string]*control.QueueEntry{
		"merge-turn":      Answer(t0, held, said(hostops.CodeBehind, "main moved"))[0].Step.To,
		"pending mergers": Answer(t0, held, said(hostops.CodePendingMergeable, "?"))[0].Step.To,
		"a question":      DecideQueue(QueueView{Now: t0, Entries: []QueueItem{asked(held)}})[0].Step.To,
	} {
		if to == nil || to.Overdue != "" || to.Reason == "its checks were pending" {
			t.Errorf("%s: %+v", name, to)
		}
	}
}

// overdueView is plan p1 with task t7 in review on attempt a7, its merge
// request held for cause, and task t8 queued in time.
func overdueView(cause string) View {
	t := with(task(7, "in-review"), working())
	t.Current.RunID = "run-7"
	t.Queue = &control.QueueEntry{Task: "t7", Request: 40, PR: fmt.Sprintf("https://github.com/o/r/pull/%d", 7), Head: strings.Repeat("a", 40),
		Phase: control.QueueWaiting, CheckedAt: t0.Add(-time.Minute), Overdue: cause, Reason: "check test is still running"}
	fine := with(task(8, "in-review"), working())
	fine.Queue = &control.QueueEntry{Task: "t8", Request: 41, Phase: control.QueueWaiting}
	return view(plan("planned"), t, fine)
}

func TestMergeTriggerSeesHeldRequestsAndOverdueTurns(t *testing.T) {
	v := overdueView(CauseChecks)
	got := MergeTrigger{}.Observe(v)
	want := control.IncidentKey{Class: "merge", Cause: CauseChecks, Target: "t7", Generation: "a7"}
	if len(got) != 1 || got[0].IncidentKey != want || got[0].Run != "run-7" || !strings.Contains(got[0].Evidence.Summary, "merge request 40") {
		t.Fatalf("observed %+v", got)
	}
	if strings.Contains(got[0].Evidence.Summary, "still running") {
		t.Error("the summary carries the queue's latest reading: each reading would be new evidence")
	}
	turn := overdueView("")
	turn.Tasks[0].FinalTurn = &control.FinalTurn{Task: "t7", Plan: "p1", Attempt: "a7", Deadline: t0}
	if got := (MergeTrigger{}).Observe(turn); len(got) != 1 || got[0].Cause != CauseFinalTurn {
		t.Fatalf("turn %+v", got)
	}
	turn.Tasks[0].FinalTurn = &control.FinalTurn{Task: "t7", Plan: "p1", Attempt: "a7", Handoff: control.Handoff{Offer: 9}}
	if got := (MergeTrigger{}).Observe(turn); len(got) != 0 {
		t.Fatalf("a turn only offered is overdue: %+v", got)
	}
	turn.Tasks[0].FinalTurn.Deadline = t0.Add(time.Second)
	running := overdueView(CauseChecks)
	running.Tasks[0].State = "running"
	integrating := overdueView(CauseChecks)
	integrating.Tasks[0].Queue.Plan = "p1"
	for name, v := range map[string]View{"a turn in time": turn, "a task not in review": running, "an integration request": integrating} {
		if got := (MergeTrigger{}).Observe(v); len(got) != 0 {
			t.Errorf("%s observed %+v", name, got)
		}
	}
	if (MergeTrigger{}).Replaces(got[0], Action{Kind: QueueStep, Item: "t7"}) {
		t.Error("the merge class replaces a pass action: the queue holds its own give-ups")
	}
}

// Only progress recovery did not make verifies: a merge, or a request at
// another reviewed head. A reading back within bounds, another bound, a
// renewal at the same head, a rework's return to running and a new attempt
// are not.
func TestMergeTriggerVerifiesOnlyAMergeOrANewHead(t *testing.T) {
	head := strings.Repeat("a", 40)
	inc := control.Incident{ID: "i1", IncidentKey: control.IncidentKey{Class: "merge", Cause: CauseChecks, Target: "t7", Generation: "a7"},
		Evidence: control.RecoveryEvidence{Refs: []string{"item:t7", "request:40@" + head}}}
	if got := (MergeTrigger{}).Observe(overdueView(CauseChecks)); !slices.Contains(got[0].Evidence.Refs, "request:40@"+head) {
		t.Fatalf("the observation names no request: %+v", got[0].Evidence)
	}
	sameHead := overdueView("")
	sameHead.Tasks[0].Queue.Request = 44
	left := overdueView("")
	left.Tasks[0].Queue = nil
	reworked := overdueView(CauseChecks)
	reworked.Tasks[0].State, reworked.Tasks[0].Queue = "running", nil
	resumed := overdueView(CauseChecks)
	resumed.Tasks[0].Current.ID = "a9"
	for name, v := range map[string]View{"held": overdueView(CauseChecks), "within bounds": overdueView(""), "another bound": overdueView(CauseMergeable),
		"renewed at the same head": sameHead, "left the queue": left, "reworked": reworked, "resumed": resumed, "gone": view(plan("planned"))} {
		if met, found := (MergeTrigger{}).Verified(v, inc, control.RecoveryAction{}); met || found == "" {
			t.Errorf("%s verified: %v %q", name, met, found)
		}
	}
	newHead := overdueView("")
	newHead.Tasks[0].Queue.Request, newHead.Tasks[0].Queue.Head = 44, strings.Repeat("b", 40)
	merged := overdueView("")
	merged.Tasks[0].State, merged.Tasks[0].Queue = "done", nil
	for name, v := range map[string]View{"a new head": newHead, "merged": merged} {
		if met, _ := (MergeTrigger{}).Verified(v, inc, control.RecoveryAction{}); !met {
			t.Errorf("%s: not verified", name)
		}
	}
	turn := inc
	turn.Cause, turn.Evidence.Refs = CauseFinalTurn, []string{"turn:30"}
	if met, _ := (MergeTrigger{}).Verified(newHead, turn, control.RecoveryAction{}); met {
		t.Error("a turn verified on a request")
	}
	if met, _ := (MergeTrigger{}).Verified(merged, turn, control.RecoveryAction{}); !met {
		t.Error("a delivered turn did not verify")
	}
}

func TestMergeTriggerRechecksTheTaskIsStillHeld(t *testing.T) {
	d := Decision{Item: "t7", Cause: CauseChecks, Action: recovery.Wake}
	if why := (MergeTrigger{}).Recheck(overdueView(CauseChecks), d); why != "" {
		t.Fatalf("refused a held task: %s", why)
	}
	// Held for another cause meanwhile, the decision is about the wrong one.
	for _, v := range []View{overdueView(""), overdueView(CauseHost)} {
		if why := (MergeTrigger{}).Recheck(v, d); !strings.Contains(why, "no longer held for checks-pending") {
			t.Fatalf("recheck %q", why)
		}
	}
	turn := overdueView("")
	turn.Tasks[0].FinalTurn = &control.FinalTurn{Task: "t7", Attempt: "a7", Deadline: t0.Add(-time.Minute)}
	d.Cause = CauseFinalTurn
	if why := (MergeTrigger{}).Recheck(turn, d); why != "" {
		t.Fatalf("refused a held turn: %s", why)
	}
	if why := (MergeTrigger{}).Recheck(overdueView(CauseChecks), d); why == "" {
		t.Fatal("a turn decision passed without a turn")
	}
	if why := (MergeTrigger{}).Recheck(overdueView(""), Decision{Host: "devbox", Action: recovery.Wait}); why != "" {
		t.Fatalf("a host decision: %q", why)
	}
}

func TestMergeProbeReadsTheQueueAndTheHost(t *testing.T) {
	v := overdueView(CauseChecks)
	pr := v.MergeProbe(Decision{Probe: recovery.PRChecks, Target: recovery.NewTarget(recovery.ItemTarget, "t7")})
	if !pr.OK || !strings.Contains(pr.Untrusted, "check test is still running") || pr.At != t0 {
		t.Fatalf("pr %+v", pr)
	}
	v.Tasks[0].Queue.CheckedAt = time.Time{}
	for name, d := range map[string]Decision{
		"uncalled":  {Probe: recovery.PRChecks, Target: recovery.NewTarget(recovery.ItemTarget, "t7")},
		"unqueued":  {Probe: recovery.PRChecks, Target: recovery.NewTarget(recovery.ItemTarget, "t9")},
		"no host":   {Probe: recovery.HostStatus, Target: recovery.NewTarget(recovery.HostTarget, "gone")},
		"another":   {Probe: recovery.Readiness, Target: recovery.NewTarget(recovery.HostTarget, "devbox")},
		"unreached": {Probe: recovery.HostStatus, Target: recovery.NewTarget(recovery.HostTarget, "far")},
	} {
		if r := v.MergeProbe(d); r.OK || r.Untrusted == "" {
			t.Errorf("%s: %+v", name, r)
		}
	}
	v.Fleet.Hosts = append(v.Fleet.Hosts, HostLoad{Name: "far", Unreachable: "ssh: timeout"})
	if r := v.MergeProbe(Decision{Probe: recovery.HostStatus, Target: recovery.NewTarget(recovery.HostTarget, "devbox")}); !r.OK || !strings.Contains(r.Untrusted, "reachable") {
		t.Fatalf("host %+v", r)
	}
	if r := v.MergeProbe(Decision{Probe: recovery.HostStatus, Target: recovery.NewTarget(recovery.HostTarget, "far")}); r.OK || !strings.Contains(r.Untrusted, "ssh: timeout") {
		t.Fatalf("unreachable host %+v", r)
	}
}

// A merge incident's evidence holds the request's reviewed head, the
// queue's clocks and grants, and its latest reading, as untrusted text.
func TestMergeEvidenceHoldsTheQueuesClocksAndGrants(t *testing.T) {
	v := overdueView(CauseChecks)
	v.Tasks[0].Queue.Extensions, v.Tasks[0].Queue.Failures = 2, 1
	v.Tasks[0].FinalTurn = &control.FinalTurn{Deadline: t0, Extensions: 1}
	inc := control.Incident{ID: "i1", IncidentKey: control.IncidentKey{Class: "merge", Cause: CauseChecks, Target: "t7", Generation: "a7"}}
	b := v.Evidence(inc, autoPolicy(), EvidenceInput{})
	m := b.Items[0].Merge
	if m == nil || m.ReviewedHead != strings.Repeat("a", 40) || m.Overdue != CauseChecks || m.RefreshGrants != 2 || m.GhFailures != 1 ||
		m.TurnDeadline != t0 || m.TurnGrants != 1 || m.Untrusted != "check test is still running" {
		t.Fatalf("merge evidence %+v", m)
	}
	if !slices.Equal(b.Probes, []recovery.ProbeName{recovery.PRChecks, recovery.HostStatus}) {
		t.Fatalf("probes %v", b.Probes)
	}
	if MergeCause("other") != "other" || mergeFix("other") == "" || mergeFix(CauseFinalTurn) != "Fix it" || MergeAdvice("other") == "" ||
		!strings.Contains(MergeCause(CauseGh), "3 times") || !strings.Contains(MergeAdvice(CauseHost), "Nothing is yours to push") {
		t.Error("cause texts")
	}
}
