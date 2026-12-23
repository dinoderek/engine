package reconcile

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

// refresh is what the refresh a merge turn asks for must test, or nil when
// q's repository has no map that says. Only the host's own judgement of a
// head behind its base makes it focused; a conflict, a moved head and an
// answer without a judgement need the full command, as does a contract that
// asks for it after every refresh.
func (q QueueItem) refresh(r hostops.Merged) *control.MergeRefresh {
	if q.Gates == nil {
		return nil
	}
	f := &control.MergeRefresh{Scope: control.ScopeFull, Reason: r.Reason}
	if r.Code != hostops.CodeBehind || r.Refresh == nil || r.Refresh.Scope != hostops.RefreshFocused || r.Refresh.Base == "" {
		return f
	}
	switch {
	case q.Gates.FullRefresh:
		f.Reason += "; the gate contract asks for the full command after every refresh"
	case q.Bind != nil && q.Request.Merge != nil && q.Request.Merge.Method == "rebase":
		f.Reason += "; a rebase delivery needs the full command"
	default:
		f.Scope, f.Base = control.ScopeFocused, r.Refresh.Base
	}
	return f
}

// quote is s as one shell word.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// validation says what to take in and how to validate it: f's scope, why,
// and the revalidate command that runs it.
func (q QueueItem) validation(f *control.MergeRefresh) string {
	flags := "--scope " + f.Scope
	if f.Scope == control.ScopeFocused {
		flags += " --base " + f.Base + " --focused " + quote(q.Gates.Focused)
	}
	command := fmt.Sprintf("engine revalidate %s --full %s %s %s", flags, quote(q.Gates.Full), q.Head, q.PR)
	if f.Scope == control.ScopeFocused {
		return fmt.Sprintf("Refresh scope: focused, the affected tests. Merge exactly %s in, with no edits. Before pushing, run %s. "+
			"It runs the full command itself if the affected tests cannot cover the change. After a conflict or any edit, run the full command and get a fresh review.", f.Base, command)
	}
	return fmt.Sprintf("Refresh scope: full. Merge the default branch in. Before pushing, run %s. After a conflict or any edit, get a fresh review.", command)
}

// taskTurnText is the merge turn of a task's PR, whose refreshed entry is to.
func taskTurnText(now time.Time, q QueueItem, to control.QueueEntry, r hostops.Merged, f *control.MergeRefresh) string {
	how := fmt.Sprintf("Merge the default branch in. Before pushing, run engine revalidate %s %s or the full repository gate, then complete review and CI.", q.Head, q.PR)
	if f != nil {
		how = q.validation(f) + " Then complete CI."
	}
	return fmt.Sprintf(
		"Other PRs may merge while you refresh: %s. %s Run engine task merge-ready for the new head within %s (by %s unless delayed for capacity; check the queue for the current deadline). If needed before expiry, run engine task merge-extend %s --body <reason> up to %d times for %s each.",
		reasonOf(r, f), how, to.TurnWindow(), now.Add(to.TurnWindow()).UTC().Format(time.RFC3339), q.Task, control.MaxTurnExtensions, TurnWait)
}

// reasonOf is why the head must refresh, with what f adds to it.
func reasonOf(r hostops.Merged, f *control.MergeRefresh) string {
	if f == nil {
		return r.Reason
	}
	return cmp.Or(f.Reason, r.Reason)
}

// finalTurnText is the merge turn of a final request whose PR is behind,
// conflicts or moved: the plan's branch must take the default branch in,
// and the new tip needs validation and fresh review before delivery.
func finalTurnText(q QueueItem, r hostops.Merged, f *control.MergeRefresh) string {
	how := "Merge the default branch into the plan's branch at " + q.Bind.Tip + " as a sync candidate, obtain fresh review and run the focused gate for an eligible clean sync or the full gate otherwise, integrate it with engine task integrate"
	if f != nil {
		how = "Make a sync candidate on the plan's branch at " + q.Bind.Tip + ". " + q.validation(f) + " Obtain fresh review of the sync, then integrate it with engine task integrate --form sync --scope full"
		if f.Scope == control.ScopeFocused {
			how += ", or --scope focused --refresh-base " + f.Base + " when the focused command is what passed"
		}
	}
	return fmt.Sprintf("Not delivered yet: %s. Only other merges on %s wait for your finalisation turn. An overdue turn kept for recovery pauses no merges. "+
		"%s, then request delivery again with engine task merge-ready for the new tip. "+
		"Your finalisation turn's deadline bounds this; extend it with engine task final-extend %s --body <reason>.",
		reasonOf(r, f), q.Host, how, q.Task)
}
