package control

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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

// These actions are work even within one initiative. Check the
// documented grant against live actors as well as checking the class above.
func TestSessionsManagePlanningAndRecoveryAcrossInitiatives(t *testing.T) {
	t.Parallel()
	reference, err := os.ReadFile(filepath.Join("..", "..", "docs", "permissions.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"Record a verified plan approval", "Hold a host quiet", "Open or close planning conversations", "Resume a task held by recovery", "Drop a plan with an open planning conversation"} {
		row := "\n| " + action + " | "
		if text := string(reference); strings.Count(text, row) != 1 || !strings.Contains(text, row+"Any work session |") {
			t.Errorf("permissions.md must grant %q to every work session", action)
		}
	}

	w, log, _, assignment := assigned(t)
	sessions := w.sessions()
	sessions["assignment"] = assignment
	far := newIdea(t, w.s, w.far, "Remote draft")
	call(t, w.s, op, Request{Op: OpPlanningOpen, ID: far.ID})
	for role, a := range sessions {
		storeWrite(t, w.s, func(tx *Tx) {
			changeItem(tx, w.strange.ID, func(it *Item) { it.Held, it.HeldBy = true, HeldByRecovery })
		})
		checkAccessLog(t, log, w.s, a, Request{Op: "task-resume", ID: w.strange.ID, Key: Secret()})
		if task := itemOf(t, w.s, w.strange.ID); task.Held || task.HeldBy != "" {
			t.Errorf("%s left a recovery hold: %+v", role, task)
		}
		draft := newIdea(t, w.s, w.other, "Draft for "+role)
		for _, operation := range []string{OpPlanningOpen, OpPlanningClose} {
			reject(t, w.s, a, Request{Op: operation, ID: far.ID}, 403)
			checkAccessLog(t, log, w.s, a, Request{Op: operation, ID: draft.ID, Key: Secret()})
		}
		planning := startPlanning(t, w.s, a, w.other, draft)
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
	local := newIdea(t, w.s, w.in, "Local draft")
	for _, operation := range []string{OpPlanningOpen, OpPlanningClose} {
		checkAccessLog(t, log, w.s, w.main, Request{Op: operation, ID: local.ID, Key: Secret()})
	}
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

func TestEachSessionRecordsOnlyItsOwnVerifiedApproval(t *testing.T) {
	t.Parallel()
	w, log, _, assignment := assigned(t)
	sessions := w.sessions()
	sessions["assignment"] = assignment
	now := w.s.now()
	w.s.Now = func() time.Time { return now }
	remote := newPlanIn(t, w.s, op, w.far, false)
	for role, a := range sessions {
		draft := newPlanIn(t, w.s, op, w.other, false)
		words := "Start " + draft.ID
		r := quoting(draft.ID, words)
		reject(t, w.s, a, Request{Op: "approve", ID: draft.ID}, 403)
		now = now.Add(time.Minute)
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		var owner string
		storeWrite(t, w.s, func(tx *Tx) {
			changeAttempt(tx, a.Attempt, func(at *Attempt) {
				at.PaneKey = hex.EncodeToString(pub)
				owner = at.Item
			})
		})
		call(t, w.s, a, Request{Op: "pane-input", Body: words})
		reject(t, w.s, a, r, 409)
		call(t, w.s, a, entered(priv, a.Attempt, "Private. "+words, now, now))
		reject(t, w.s, a, quoting(remote.ID, words), 403)
		other := w.executor
		if other == a {
			other = w.main
		}
		reject(t, w.s, other, r, 409)
		r.Key = Secret()
		for _, result := range []string{accessCommitted, accessReplayed} {
			line := log.one(t, func() { call(t, w.s, a, r) })
			if line.Op != "approve" || line.Access != accessNarrow || line.Result != result || line.Attempt != a.Attempt || len(line.Targets) == 0 || line.Targets[0].ID != draft.ID {
				t.Errorf("%s: %+v", role, line)
			}
		}
		approved := call(t, w.s, op, Request{Op: "plan-detail", ID: draft.ID}).Approval
		if approved == nil || approved.Attempt != a.Attempt || approved.Text != words || approved.Source+approved.Initiative != owner || strings.Contains(approved.Shown, "Private") || !itemOf(t, w.s, draft.ID).Coordinating {
			t.Fatalf("%s: %+v", role, approved)
		}
	}
}

func TestEachSessionHoldsAHostQuietUnderItsOwnIdentity(t *testing.T) {
	t.Parallel()
	w, log, _, assignment := assigned(t)
	sessions := w.sessions()
	sessions["assignment"] = assignment
	w.s.Hosts = func() HostStatus { return HostStatus{At: w.s.now(), Hosts: []HostRow{{Name: "devbox"}}} }
	for role, a := range sessions {
		other := w.main
		if a == other {
			other = w.planning
		}
		end := Request{Op: OpHostQuietEnd, ID: "devbox"}
		for _, r := range []Request{quietFor("devbox", time.Hour), end} {
			r.Key = Secret()
			for _, result := range []string{accessCommitted, accessReplayed} {
				line := log.one(t, func() { call(t, w.s, a, r) })
				if line.Host != "devbox" || line.Op != r.Op || line.Attempt != a.Attempt || line.Access != accessNarrow || line.Result != result {
					t.Errorf("%s: %+v", role, line)
				}
			}
			held := call(t, w.s, a, Request{Op: OpHostQuietShow, ID: "devbox"}).Host.Quiet
			if r.Op == OpHostQuietEnd {
				if held != nil {
					t.Fatal(held)
				}
				continue
			}
			if held == nil || held.key() == "" || held.By == "the operator" {
				t.Fatalf("%s: %+v", role, held)
			}
			reject(t, w.s, other, end, 403)
			reject(t, w.s, other, quietFor("devbox", time.Hour), 409)
		}
	}
}

func TestQuietShowsOccupancyWithoutForeignWorkOrPrivateReasons(t *testing.T) {
	t.Parallel()
	w := newAccessWorld(t)
	kept, _ := openSession(t, w.s, w.far)
	task := newTask(t, w.s, w.far.Repo, approve(t, w.s, newPlanIn(t, w.s, op, w.far, false)).ID)
	_, foreign := working(t, w.s, task)
	show := Request{Op: OpHostQuietShow, ID: "devbox"}
	end := Request{Op: OpHostQuietEnd, ID: "devbox"}
	start := quietFor("devbox", time.Hour)
	start.Body = "Private measurement"
	hidden := func(row HostSession) bool { return row.Name == "another repository" && row.State != "" }
	for _, holder := range []Actor{kept, foreign, w.main, op} {
		original := call(t, w.s, holder, start).Host.Quiet
		got := call(t, w.s, w.executor, show).Host
		if got.Quiet.Why != "" || !slices.ContainsFunc(got.Running, hidden) || !slices.ContainsFunc(got.Kept, hidden) {
			t.Fatalf("unexpected host view: %+v", got)
		}
		if holder == kept || holder == foreign {
			if got.Quiet.By != "another repository" || got.Quiet.key() != "" || !got.Quiet.Until.Equal(original.Until) {
				t.Fatal(got.Quiet)
			}
			for _, request := range []Request{start, end} {
				request.Key = Secret()
				if _, err := w.s.Execute(w.executor, request); err == nil || !strings.Contains(err.Error(), "held quiet for another repository until") {
					t.Errorf("foreign conflict: %v", err)
				}
			}
		}
		if full := call(t, w.s, op, show).Host.Quiet; *full != *original || full.Why != start.Body {
			t.Fatal(full)
		}
		call(t, w.s, holder, end)
	}
}

func TestQuietReleaseAuditsTheHeldHostAfterFleetRemoval(t *testing.T) {
	t.Parallel()
	w, log := auditedWorld(t)
	name := "devbox"
	w.s.Hosts = func() HostStatus { return HostStatus{At: w.s.now(), Hosts: []HostRow{{Name: name}}} }
	call(t, w.s, w.executor, quietFor(name, time.Hour))
	end := Request{Op: OpHostQuietEnd, ID: name, Key: Secret()}
	name = "spare"
	for _, result := range []string{accessCommitted, accessReplayed} {
		line := log.one(t, func() { call(t, w.s, w.executor, end) })
		if line.Host != end.ID || line.Result != result {
			t.Fatal(line)
		}
	}
}

func TestQuietAuditOmitsUnconfirmedHostNamesEvenOnRelease(t *testing.T) {
	t.Parallel()
	w, log := auditedWorld(t)
	w.s.Hosts = func() HostStatus { return HostStatus{} }
	const raw = "private request text"
	for _, r := range []Request{quietFor(raw, time.Hour), {Op: OpHostQuietEnd, ID: raw}} {
		r.Key = Secret()
		for _, result := range []string{accessCommitted, accessReplayed} {
			line := log.one(t, func() { call(t, w.s, w.executor, r) })
			if line.Host != "" || line.Result != result || strings.Contains(Encode(line), raw) {
				t.Fatalf("unverified host: %+v", line)
			}
		}
	}
}
