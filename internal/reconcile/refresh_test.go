package reconcile

import (
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

var judged = strings.Repeat("b", 40)

// scoped is a behind reply whose map asks for scope.
func scoped(scope, why string) hostops.Merged {
	return hostops.Merged{Code: hostops.CodeBehind, Reason: why, Refresh: &hostops.Refresh{Scope: scope, Base: judged}}
}

// The update an executor reads names the scope, why, and the command that
// runs it, for a task's PR and a plan's final one.
func TestAMergeTurnNamesItsRefreshScopeAndReason(t *testing.T) {
	t.Parallel()
	gates := &control.GateContract{Focused: "make it's=$TASK_BASE", Full: "make test"}
	fullGates := &control.GateContract{Focused: "make some", Full: "make test", FullRefresh: true}
	conflict := hostops.Merged{Code: hostops.CodeConflict, Reason: "the PR conflicts with main"}
	rebase := final(9, 9, control.QueueCheck)
	rebase.Request.Merge = &control.MergeRequest{Method: "rebase"}
	for _, c := range []struct {
		name   string
		q      QueueItem
		gates  *control.GateContract
		r      hostops.Merged
		scope  string
		reason string
	}{
		{"related", queued(2, 2, control.QueueCheck), gates, scoped(hostops.RefreshFocused, `shared area "api"`), control.ScopeFocused, `shared area "api"`},
		{"migrations on both sides", queued(2, 2, control.QueueCheck), gates, scoped(hostops.RefreshFull, `exclusive area "db"`), control.ScopeFull, "exclusive"},
		{"a conflict", queued(2, 2, control.QueueCheck), gates, conflict, control.ScopeFull, "conflicts"},
		{"a moved head", queued(2, 2, control.QueueCheck), gates, hostops.Merged{Code: hostops.CodeHeadMoved, Reason: "moved"}, control.ScopeFull, "moved"},
		{"an answer without a judgement", queued(2, 2, control.QueueCheck), gates, hostops.Merged{Code: hostops.CodeBehind, Reason: "main moved"}, control.ScopeFull, "main moved"},
		{"a contract that wants every refresh full", queued(2, 2, control.QueueCheck), fullGates, scoped(hostops.RefreshFocused, "shared"), control.ScopeFull, "shared; the gate contract asks for the full command"},
		{"a plan's, related", final(9, 9, control.QueueCheck), gates, scoped(hostops.RefreshFocused, "shared"), control.ScopeFocused, "shared"},
		{"a plan's, full", final(9, 9, control.QueueCheck), gates, scoped(hostops.RefreshFull, "always-full"), control.ScopeFull, "always-full"},
		{"a plan's rebase", rebase, gates, scoped(hostops.RefreshFocused, "shared"), control.ScopeFull, "a rebase delivery needs the full command"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			c.q.Gates = c.gates
			s := Answer(t0, c.q, Probe{Reply: c.r})[0].Step
			f := s.Refresh
			if s.Kind != control.MergeTurn || f == nil || f.Scope != c.scope || !strings.Contains(f.Reason, c.reason) || !strings.Contains(s.Text, f.Reason) {
				t.Fatalf("refresh %+v:\n%s", f, s.Text)
			}
			command := "engine revalidate --scope full --full 'make test' " + c.q.Head + " " + c.q.PR
			base := ""
			if c.scope == control.ScopeFocused {
				base = judged
				command = "engine revalidate --scope focused --base " + judged + ` --focused 'make it'\''s=$TASK_BASE' --full 'make test' ` + c.q.Head + " " + c.q.PR
			}
			if f.Base != base || !strings.Contains(s.Text, command) || !strings.Contains(s.Text, "Refresh scope: "+c.scope) {
				t.Errorf("base %q, text lacks %q:\n%s", f.Base, command, s.Text)
			}
			if c.q.Bind != nil && (!strings.Contains(s.Text, "Only other merges on devbox wait") || !strings.Contains(s.Text, "kept for recovery pauses no merges")) {
				t.Errorf("wrong reservation: %s", s.Text)
			}
			if c.q.Bind != nil && strings.Contains(s.Text, "--refresh-base "+judged) != (c.scope == control.ScopeFocused) {
				t.Errorf("the plan's sync is told the wrong evidence:\n%s", s.Text)
			}
		})
	}
}

// A strict repository, or a map that says nothing of refreshes, names no
// scope: the turn reads as it always has.
func TestAStrictMergeTurnNamesNoScope(t *testing.T) {
	t.Parallel()
	for _, q := range []QueueItem{queued(2, 2, control.QueueCheck), final(9, 9, control.QueueCheck)} {
		s := Answer(t0, q, said(hostops.CodeBehind, "main moved"))[0].Step
		if s.Refresh != nil || strings.Contains(s.Text, "scope:") || strings.Contains(s.Text, "--scope") {
			t.Errorf("refresh %+v:\n%s", s.Refresh, s.Text)
		}
	}
}
