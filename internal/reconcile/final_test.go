package reconcile

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

// final is task n's entry as its plan's final request standing on the turn
// it holds.
func final(n, seq int, phase string) QueueItem {
	q := queued(n, seq, phase)
	q.Bind = &hostops.PlanMerge{Branch: "engine-delivery/p1-0123abcd", Tip: q.Head, Checks: []string{"test"}}
	return q
}

// showFinal is an action as show gives it, with a final outcome's fields.
func showFinal(a Action) string {
	line := show(a)
	switch a.Kind {
	case Deliver:
		line += " " + a.Head[:4] + " " + a.Commit[:4]
	case FinalRefuse:
		line += " " + a.Text
		if a.Parts.Lead != "" {
			line += " notice"
		}
		if a.Fix != "" {
			line += " fix: " + a.Fix
		}
	case MergedOutside:
		line += " " + a.Text
	case Merge:
		if a.Bind != nil {
			line += " bound"
		}
	}
	return line
}

func showFinals(acts []Action) string {
	var out []string
	for _, a := range acts {
		out = append(out, showFinal(a))
	}
	return strings.Join(out, "\n")
}

// While a turn is held, only the holder's final request becomes the head
// and merges, bound to its plan; its refresh has no deadline of its own. A
// final request whose turn ended never merges.
func TestTheHoldersFinalRequestAloneMergesWhileItHoldsTheTurn(t *testing.T) {
	waitingQ, check := control.QueueWaiting, control.QueueCheck
	unbound := final(9, 9, waitingQ)
	unbound.Bind, unbound.Unbound = nil, true
	for _, c := range []struct {
		name    string
		entries []QueueItem
		holder  string
		want    []string
	}{
		{"the holder's request becomes head before earlier task requests", []QueueItem{queued(2, 2, waitingQ), final(9, 9, waitingQ)}, "t9", []string{"queue t9 check"}},
		{"the holder's head merges, bound", []QueueItem{queued(2, 2, waitingQ), final(9, 9, check)}, "t9", []string{"merge t9 bound"}},
		{"another head returns to the queue first", []QueueItem{queued(2, 2, check), final(9, 9, waitingQ)}, "t9", []string{"queue t2 queued"}},
		{"its refresh waits for the turn's deadline", []QueueItem{turned(final(9, 9, check), 3*TurnWait)}, "t9", nil},
		{"an unbound final request never merges", []QueueItem{unbound}, "", nil},
		{"an unbound head returns to the queue", []QueueItem{func() QueueItem { q := unbound; q.Phase = check; return q }(), queued(2, 2, waitingQ)}, "", []string{"queue t9 queued"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := showFinals(DecideQueue(QueueView{Now: t0, Entries: c.entries, Final: map[string]string{"devbox": c.holder}}))
			if want := strings.Join(c.want, "\n"); got != want {
				t.Errorf("got\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// A final request's merge ends in a delivery or a refusal of the request,
// never in a task's completion; pending work and turns are a task's.
func TestAnswerRoutesAFinalRequestsOutcomes(t *testing.T) {
	head := final(9, 9, control.QueueCheck)
	failing := head
	failing.Failures = GhFailures - 1
	away := head
	away.FailSince = t0.Add(-HostWait)
	commit := strings.Repeat("c", 40)
	landed := hostops.Merged{Code: hostops.CodeMerged, Head: head.Head, Commit: commit, Reason: "merged"}
	for _, c := range []struct {
		name string
		q    QueueItem
		p    Probe
		want string
	}{
		{"a landed merge delivers", head, Probe{Reply: landed}, "deliver t9 aaaa cccc"},
		{"a red check refuses, silently", head, said(hostops.CodeRed, "check test is not green"), "final-refuse t9 check test is not green"},
		{"a missing check tells the operator", head, said(hostops.CodeMissingCheck, "test has not run"), "final-refuse t9 test has not run notice"},
		{"a wrong source tells the operator", head, said(hostops.CodeWrongSource, "wrong source"), "final-refuse t9 wrong source notice"},
		{"a closed PR tells the operator", head, said(hostops.CodeClosed, "the PR is closed"), "final-refuse t9 the PR is closed notice"},
		{"a branch rule is the operator's to lift", head, said(hostops.CodeBlocked, "review required"), "notice fix: Ask the operator with engine ask"},
		{"a merge at another head is reported", head, said(hostops.CodeMergedOutside, "merged at f00"), "merged-outside t9 merged at f00"},
		{"a merge elsewhere is reported too", head, said(hostops.CodeMergedElsewhere, "merged at f00"), "merged-outside t9 merged at f00"},
		{"pending checks wait", head, said(hostops.CodePendingChecks, "running"), "queue t9 queued"},
		{"a behind PR gets a turn", head, said(hostops.CodeBehind, "main moved"), "queue t9 refresh merge-turn"},
		{"repeated host failures refuse, telling the operator", failing, Probe{Err: "gh: bad credentials"}, "notice fix: The operator is told"},
		{"a long unreachable host refuses, telling the operator", away, Probe{Unreachable: true}, "unreachable for"},
		{"a host gone from the config refuses", head, Probe{Missing: true}, "not in hosts.toml"},
		{"a host's failure needs no repair", failing, Probe{Err: "unverified"}, "Nothing needs repair, and a merge that landed meanwhile is read back"},
		{"a refusal of the plan's PR leaves the advice to repair", head, said(hostops.CodeClosed, "closed"), "closed notice"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := showFinals(Answer(t0, c.q, c.p))
			if !strings.Contains(got, c.want) || strings.Contains(got, "done") || (strings.Contains(c.name, "PR") && strings.Contains(got, "fix:")) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

// A final request's turn says to sync the plan's branch, gate it fully and
// request again within the finalisation turn.
func TestAFinalRequestsTurnAsksForAFullyGatedSync(t *testing.T) {
	acts := Answer(t0, final(9, 9, control.QueueCheck), said(hostops.CodeBehind, "main moved"))
	text := acts[0].Step.Text
	for _, want := range []string{"main moved", "sync candidate", "full gate", "engine task integrate", "merge-ready", "final-extend t9"} {
		if !strings.Contains(text, want) {
			t.Errorf("the turn %q does not say %q", text, want)
		}
	}
	if acts[0].Step.To.TurnAt != t0 || acts[0].Step.To.Phase != control.QueueRefresh {
		t.Errorf("the turn's entry %+v", acts[0].Step.To)
	}
}

// A delivered plan stays coordinated until its cleanup is done.
func TestADeliveredPlanStaysCoordinatedUntilCleanedUp(t *testing.T) {
	root := Item{Item: control.Item{ID: "p1", Kind: "plan", State: "done", Delivered: &control.PlanDelivery{Head: "h"}}}
	task := Item{Item: control.Item{ID: "t2", Kind: "task", State: "done", Integrated: &control.TaskIntegration{Commit: "c"}}}
	stops := func(v View) bool { return strings.Contains(shows(cleanup(v)), "stop p1") }
	if stops(view(root, task)) {
		t.Fatal("stopped with the branch and the task's worktree left")
	}
	root.Delivered.BranchDeleted = true
	if stops(view(root, task)) {
		t.Fatal("stopped with the task's worktree left")
	}
	root.Delivered.ReleasedTasks = []string{"t2"}
	if !stops(view(root, task)) {
		t.Fatal("not stopped once cleaned up")
	}
}
