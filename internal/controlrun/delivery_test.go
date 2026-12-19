package controlrun

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
)

func TestDeliveryKickoffNamesRoleAndRecordedBase(t *testing.T) {
	t.Parallel()
	in := &control.Integration{Branch: "engine-delivery/example", Tip: "recorded-tip"}
	for _, tt := range []struct {
		role       string
		acceptance bool
	}{
		{"task", false},
		{"final acceptance task", true},
	} {
		t.Run(tt.role, func(t *testing.T) {
			want := " For plan delivery as the " + tt.role + " (integration branch engine-delivery/example, recorded tip recorded-tip), read the engine skill's references/delivery.md before working."
			if got := deliveryKickoff(in, tt.acceptance); got != want {
				t.Errorf("kickoff addition = %q, want %q", got, want)
			}
		})
	}
}

// The plan's branch is created from main before its first task starts, and
// each task starts from the recorded tip. Three independent tasks request
// integration on that tip at once: one integrates per pass, and each other
// gets an integrate turn naming the new tip, including a refresh that a
// sibling landing first made stale again. The acceptance task then starts
// from the last tip. Local and SSH hosts lead to the same records.
func TestPlanTasksIntegrateOneAtATimeAndRefreshOnTheNewTip(t *testing.T) {
	t.Parallel()
	var digests []string
	for _, viaSSH := range []bool{false, true} {
		t.Run(fmt.Sprintf("ssh=%v", viaSSH), func(t *testing.T) {
			digests = append(digests, integrateThree(t, viaSSH))
		})
	}
	if len(digests) == 2 && digests[0] != digests[1] {
		t.Errorf("local and SSH hosts differ:\nlocal %s\nssh   %s", digests[0], digests[1])
	}
}

// integrateThree runs the three tasks' integrations and returns what the
// coordinator recorded, with commits named by their role.
func integrateThree(t *testing.T, viaSSH bool) string {
	d := newDelivery(t, viaSSH)
	pass(t, d.c)
	if d.item(d.plan.ID).State != "planned" || len(d.h.launches) != 0 {
		t.Fatalf("the first pass: plan %s, launches %d", d.item(d.plan.ID).State, len(d.h.launches))
	}
	d.started()
	in := d.integration()
	if in.Base != d.o.main || in.Tip != d.o.main || d.o.tip(in.Branch) != d.o.main || in.Call != nil {
		t.Fatalf("branch %+v on origin at %q, want created at main %s", in, d.o.tip(in.Branch), d.o.main)
	}
	for _, r := range d.h.launches {
		if !startedAt(r, in.Branch, d.o.main, "as the task", in.Branch, d.o.main, "references/delivery.md before working.") {
			t.Fatalf("a task started from %q at %q: %s", r.BaseBranch, r.BaseTip, r.Spawn.Kickoff)
		}
	}
	one, two, three := d.worker(d.one), d.worker(d.two), d.worker(d.three)
	head1 := d.request(one, d.one, "shared.txt", "one\n")
	d.request(two, d.two, "shared.txt", "two\n") // conflicts with one's
	d.request(three, d.three, "three.txt", "three\n")
	pass(t, d.c)
	if got := d.item(d.one.ID); got.State != "done" || got.Integrated == nil || got.Integrated.Commit != head1 || len(d.g.integrates) != 1 {
		t.Fatalf("one: %+v after %d integrate calls, want integrated by one call", got, len(d.g.integrates))
	}
	if d.o.tip(in.Branch) != head1 || d.integration().Tip != head1 {
		t.Fatalf("origin's branch at %s, recorded %s; want %s", d.o.tip(in.Branch), d.integration().Tip, head1)
	}
	for _, task := range []control.Item{d.two, d.three} {
		u, ok := lastUpdate(t, d.c, task.ID, control.KindIntegrateTurn)
		if e, queued := entry(t, d.c, task.ID); !ok || !strings.Contains(u.Body, head1) || !queued || e.Phase != control.QueueRefresh {
			t.Fatalf("%s: turn %q, entry %+v", task.ID, u.Body, e)
		}
	}
	head2 := d.request(two, d.two, "shared.txt", "one\ntwo\n")
	d.request(three, d.three, "three.txt", "three\n")
	pass(t, d.c)
	if got := d.item(d.two.ID); got.Integrated == nil || got.Integrated.Commit != head2 || d.integration().Tip != head2 {
		t.Fatalf("two: %+v, tip %s", got, d.integration().Tip)
	}
	if u, _ := lastUpdate(t, d.c, d.three.ID, control.KindIntegrateTurn); !strings.Contains(u.Body, head2) {
		t.Fatalf("three's refresh on %s was not turned again: %q", head1, u.Body)
	}
	head3 := d.request(three, d.three, "three.txt", "three\n")
	pass(t, d.c)
	if d.integration().Tip != head3 || d.o.tip(in.Branch) != head3 || len(d.g.integrates) != 3 {
		t.Fatalf("tip %s on origin %s after %d calls, want %s after 3", d.integration().Tip, d.o.tip(in.Branch), len(d.g.integrates), head3)
	}
	pass(t, d.c)
	told := func(r hostops.ControlRequest) bool {
		return startedAt(r, in.Branch, head3, "as the final acceptance task", in.Branch, head3, "references/delivery.md before working.")
	}
	if !slices.ContainsFunc(d.launchesOf(d.acc), func(base string) bool { return base == head3 }) || !slices.ContainsFunc(slices.Collect(maps.Values(d.h.launches)), told) {
		t.Fatalf("the acceptance task started from %v, want %s, told to deliver the plan", d.launchesOf(d.acc), head3)
	}
	if d.item(d.plan.ID).State != "planned" {
		t.Errorf("the plan is %s: only its delivery completes it", d.item(d.plan.ID).State)
	}
	names := map[string]string{d.o.main: "main", head1: "head1", head2: "head2", head3: "head3"}
	var digest []string
	for _, task := range []control.Item{d.plan, d.one, d.two, d.three} {
		digest = append(digest, fmt.Sprint(task.ID, d.kinds(task.ID)))
	}
	for _, r := range d.g.integrates {
		digest = append(digest, names[r.ExpectedTip]+">"+names[r.Head])
	}
	return strings.Join(digest, " ")
}

// launchesOf are the tips task's launches started from.
func (d *delivery) launchesOf(task control.Item) []string {
	st, _ := snapshotOf(d.c.Service.Store)
	var out []string
	for _, at := range st.Attempts {
		if at.Item == task.ID {
			out = append(out, d.h.launches[at.RunID].BaseTip)
		}
	}
	return out
}

// startedAt reports whether r starts from branch at tip, its kickoff
// saying every one of words.
func startedAt(r hostops.ControlRequest, branch, tip string, words ...string) bool {
	if r.BaseBranch != branch || r.BaseTip != tip {
		return false
	}
	for _, w := range words {
		if !strings.Contains(r.Spawn.Kickoff, w) {
			return false
		}
	}
	return true
}

// An independent task delivered before conversion is not another terminal.
func TestConvertedPlanDispatchesTheRemainingAcceptanceTask(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	if err := d.c.Service.Store.Write(t.Context(), func(tx *control.Tx) error {
		for _, task := range []control.Item{d.one, d.two, d.three} {
			task.State = "done"
			tx.PutItem(task)
		}
		prior := d.one
		prior.ID = tx.NextID("t")
		prior.State = "done"
		tx.PutItem(prior)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		pass(t, d.c)
	}
	for _, r := range d.h.launches {
		if strings.Contains(r.Spawn.Kickoff, "as the final acceptance task") && r.Spawn.Task == control.Number(d.acc.ID) {
			checkReviewKickoff(t, r.Spawn, d.acc, d.item(d.acc.ID).Attempt, "Reviewer model: reviewer, effort high. Reviewer harness: claude.")
			return
		}
	}
	t.Fatal("remaining acceptance task did not receive finalisation instructions")
}
