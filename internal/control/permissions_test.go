package control

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The reference travels with both plugins. Verify the complete index, including
// the extra checks for kept sessions and the one request-specific exception.
func TestPermissionsReferenceMatchesAccess(t *testing.T) {
	t.Parallel()
	path := filepath.Join("..", "..", "plugins", "engine", "skills", "engine", "references", "permissions.md")
	link := filepath.Join("..", "..", "docs", "permissions.md")
	if target, err := os.Readlink(link); err != nil || filepath.Clean(filepath.Join(filepath.Dir(link), target)) != path {
		t.Fatalf("%s must link to the plugin reference, got %q (%v)", link, target, err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	rows := []string{"| Class or exception | Operations or effective class |", "| --- | --- |"}
	row := func(label string, ops []string) {
		names := slices.Clone(ops)
		slices.Sort(names)
		rows = append(rows, "| "+label+" | "+strings.Join(names, ", ")+" |")
	}
	for _, class := range slices.Sorted(maps.Keys(accessOps)) {
		row(string(class), accessOps[class])
	}
	row("Kept session checks", slices.Collect(maps.Keys(sessionRights)))
	row("Retry a failed task", []string{string(accessFor(Request{Op: "state", State: "todo"}))})
	_, rest, start := strings.Cut(string(b), "<!-- LINT.IfChange(session_access) -->\n\n")
	got, _, end := strings.Cut(rest, "\n\n<!-- LINT.ThenChange(../../../../../internal/control/access.go:session_access) -->")
	if want := strings.Join(rows, "\n"); !start || !end || got != want {
		t.Fatalf("Update the permission index in %s to match access.go:\n%s", path, want)
	}
}

// Both actions are work even when limited to an initiative. Check the
// documented grant against live actors as well as checking the class above.
func TestSessionsResumeRecoveryAndDropPlansAcrossInitiatives(t *testing.T) {
	t.Parallel()
	reference, err := os.ReadFile(filepath.Join("..", "..", "docs", "permissions.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"Resume a task held by recovery", "Drop a plan with an open planning conversation"} {
		row := "\n| " + action + " | "
		if text := string(reference); strings.Count(text, row) != 1 || !strings.Contains(text, row+"Any work session |") {
			t.Errorf("permissions.md must grant %q to every work session", action)
		}
	}

	w, log, _, assignment := assigned(t)
	sessions := w.sessions()
	sessions["assignment"] = assignment
	other, _ := openSession(t, w.s, w.other)
	for role, a := range sessions {
		storeWrite(t, w.s, func(tx *Tx) {
			changeItem(tx, w.strange.ID, func(it *Item) { it.Held, it.HeldBy = true, HeldByRecovery })
		})
		checkAccessLog(t, log, w.s, a, Request{Op: "task-resume", ID: w.strange.ID, Key: Secret()})
		if task := itemOf(t, w.s, w.strange.ID); task.Held || task.HeldBy != "" {
			t.Errorf("%s left a recovery hold: %+v", role, task)
		}
		draft := newIdea(t, w.s, w.other, "Draft for "+role)
		planning := startPlanning(t, w.s, other, w.other, draft)
		checkAccessLog(t, log, w.s, a, Request{Op: "drop", ID: draft.ID, Key: Secret()})
		if plan := itemOf(t, w.s, draft.ID); plan.Dropped == nil || plan.Dropped.By != a.Name {
			t.Errorf("%s drop: %+v", role, plan)
		}
		reject(t, w.s, planning, Request{Op: "get", ID: draft.ID}, 403)
	}
	w.alive(t)
}

func TestLocalResumesAndCancellationsAreAudited(t *testing.T) {
	t.Parallel()
	w, log := auditedWorld(t)
	storeWrite(t, w.s, func(tx *Tx) {
		changeItem(tx, w.next.ID, func(it *Item) { it.Held, it.HeldBy = true, HeldByRecovery })
	})
	checkAccessLog(t, log, w.s, w.executor, Request{Op: "task-resume", ID: w.next.ID, Key: Secret()})
	checkAccessLog(t, log, w.s, w.main, Request{Op: "cancel", ID: w.idea.ID, Key: Secret()})
	reject(t, w.s, w.planning, Request{Op: "get", ID: w.idea.ID}, 403)
}

func checkAccessLog(t *testing.T, log *accessLog, s Service, a Actor, r Request) {
	t.Helper()
	for _, result := range []string{accessCommitted, accessReplayed} {
		line := log.one(t, func() { call(t, s, a, r) })
		if line.Op != r.Op || line.Attempt != a.Attempt || line.Access != accessWork || line.Result != result ||
			len(line.Targets) == 0 || line.Targets[0].ID != r.ID || line.Request != receiptID(a, r)[:12] {
			t.Errorf("want %s of %s on %s by %s, got %+v", result, r.Op, r.ID, a.Attempt, line)
		}
	}
}
