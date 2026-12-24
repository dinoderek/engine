package controlrun

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/reconcile"
	"github.com/dinoderek/engine/internal/remote"
)

// relaxPlan sets a map on the plan's repository. The plan's tasks change
// the root's file0.txt to file2.txt, in area feature; incoming paths pick
// their row of the table, and an unlisted one needs the full command.
func (d *delivery) relaxPlan() control.Item {
	d.t.Helper()
	repo := d.item(d.plan.Repo)
	return execute(d.t, d.c.Service, control.Request{Op: "repo-behind", ID: repo.ID, Version: repo.Version, State: "relaxed",
		Item: control.Item{BehindRule: &control.BehindRule{Unlisted: control.UnlistedRefuse, Full: []string{"build"}, Exclusive: []string{"db"}, Paths: map[string][]string{
			"file": {"feature"}, "ui/": {"ui"}, "db/": {"db"}, "go.mod": {"build"},
		}}}})
}

// behindFinal is a delivery requested at a tip that lacks two commits of
// main changing file, the last while the request was made.
func behindFinal(t *testing.T, relaxed bool, file string) (*delivery, control.Actor, control.Item) {
	t.Helper()
	d := newDelivery(t, false)
	d.integrateAll()
	repo := d.item(d.plan.Repo)
	if relaxed {
		repo = d.relaxPlan()
	}
	w := d.worker(d.acc)
	d.takeTurn(w)
	d.deliver(w, gate)
	d.o.change(d.o.main, file, "one\n", "main")
	d.o.change(d.o.tip("main"), file+"x", "two\n", "main")
	return d, w, repo
}

// wantDeliveredBehind fails unless the plan was delivered by one merge,
// recorded as made while behind as want says.
func (d *delivery) wantDeliveredBehind(want control.MergedBehind) {
	d.t.Helper()
	want.Head = d.integration().Tip
	plan := d.item(d.plan.ID)
	merged := d.updatesOf(d.acc.ID, control.MergeMerged)
	if plan.State != "done" || plan.Delivered == nil || plan.Delivered.Commit != d.o.tip("main") || len(d.g.gh.merges) != 1 || len(merged) != 1 {
		d.t.Fatalf("plan %s, delivery %+v, merges %v, merged %+v", plan.State, plan.Delivered, d.g.gh.merges, merged)
	}
	if b := plan.Delivered.Behind; b == nil || *b != want || merged[0].Behind == nil || *merged[0].Behind != want {
		d.t.Fatalf("recorded %+v, want %+v", plan.Delivered.Behind, want)
	}
}

func TestALowRiskPlanIsDeliveredWhileBehind(t *testing.T) {
	t.Parallel()
	d, _, repo := behindFinal(t, true, "ui/a")
	base := d.o.tip("main")
	pass(t, d.c)
	d.wantDeliveredBehind(control.MergedBehind{Base: base, Commits: 2, Parent: base, Rule: repo.Version})
	if len(d.updatesOf(d.acc.ID, control.MergeTurn)) != 0 {
		t.Error("a low-risk delivery was handed back")
	}
}

// What the table does not merge gets a turn that names its scope; strict
// mode hands every behind head back, naming none.
func TestAPlanBehindItsBaseIsHandedBackWithItsScope(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		relaxed     bool
		file, scope string
		why         string
	}{
		"related":     {true, "file9", control.ScopeFocused, `shared area "feature"`},
		"build":       {true, "go.mod", control.ScopeFull, `always-full area "build"`},
		"unlisted":    {true, "other", control.ScopeFull, "unlisted path"},
		"strict mode": {false, "ui/a", "", "commits behind"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d, _, _ := behindFinal(t, c.relaxed, c.file)
			base := d.o.tip("main")
			pass(t, d.c)
			d.wantUndelivered(name)
			u, ok := lastUpdate(t, d.c, d.acc.ID, control.MergeTurn)
			if !ok || !strings.Contains(u.Body, c.why) || d.holder() != d.acc.ID || len(d.g.gh.merges) != 0 {
				t.Fatalf("turn %v %q, holder %q, merges %v", ok, u.Body, d.holder(), d.g.gh.merges)
			}
			if c.scope == "" {
				if u.Refresh != nil || strings.Contains(u.Body, "--scope focused --base") {
					t.Fatalf("a strict turn names a scope: %+v %s", u.Refresh, u.Body)
				}
				return
			}
			if u.Refresh == nil || u.Refresh.Scope != c.scope || !strings.Contains(u.Refresh.Reason, c.why) || !strings.Contains(u.Body, "engine revalidate --scope "+c.scope) {
				t.Fatalf("refresh %+v: %s", u.Refresh, u.Body)
			}
			if focused := c.scope == control.ScopeFocused; focused != (u.Refresh.Base == base) || focused != strings.Contains(u.Body, "--focused 'make focused'") {
				t.Errorf("base %q: %s", u.Refresh.Base, u.Body)
			}
		})
	}
}

// Migrations on both sides need the full command.
func TestAPlanAndMainBothMigratingNeedTheFullCommand(t *testing.T) {
	t.Parallel()
	d := newDelivery(t, false)
	d.integrateAll()
	repo := d.item(d.plan.Repo)
	execute(t, d.c.Service, control.Request{Op: "repo-behind", ID: repo.ID, Version: repo.Version, State: "relaxed",
		Item: control.Item{BehindRule: &control.BehindRule{Full: []string{"build"}, Exclusive: []string{"db"},
			Paths: map[string][]string{"file": {"db"}, "go.mod": {"build"}}}}})
	w := d.worker(d.acc)
	d.takeTurn(w)
	d.deliver(w, gate)
	d.o.change(d.o.main, "file9", "one\n", "main")
	pass(t, d.c)
	if u, _ := lastUpdate(t, d.c, d.acc.ID, control.MergeTurn); u.Refresh == nil || u.Refresh.Scope != control.ScopeFull || !strings.Contains(u.Body, "exclusive area") {
		t.Fatalf("turn %+v", u)
	}
}

// A focused sync of a related change is itself delivered behind a later
// low-risk commit: its evidence keeps the base it tested, and the record
// says what it landed on.
func TestAFocusedDeliveryLandsOnANewerBase(t *testing.T) {
	t.Parallel()
	d, w, repo := behindFinal(t, true, "file9")
	pass(t, d.c)
	u, _ := lastUpdate(t, d.c, d.acc.ID, control.MergeTurn)
	if u.Refresh == nil || u.Refresh.Scope != control.ScopeFocused {
		t.Fatalf("turn %+v", u)
	}
	main, prior := u.Refresh.Base, d.integration().Tip
	d.syncFocused(w, main)
	pass(t, d.c)
	tip := d.integration().Tip
	if tip == prior {
		t.Fatalf("the sync did not land: %v", d.kinds(d.acc.ID))
	}
	d.o.change(d.o.tip("main"), "ui/late", "three\n", "main")
	base := d.o.tip("main")
	d.requestFocused(w, main)
	pass(t, d.c)
	d.wantDeliveredBehind(control.MergedBehind{Base: base, Commits: 1, Parent: base, Rule: repo.Version})
	if got := d.item(d.plan.ID).Delivered; got.Base != main {
		t.Errorf("the delivery's tested base %s, want %s", got.Base, main)
	}
}

// syncFocused has the acceptance task request its clean sync with main's
// commit on the focused gate.
func (d *delivery) syncFocused(w control.Actor, main string) {
	d.t.Helper()
	tip := d.integration().Tip
	tree := d.o.git(d.o.work, "merge-tree", "--write-tree", tip, main)
	sync := d.o.git(d.o.work, "commit-tree", tree, "-p", tip, "-p", main, "-m", "sync")
	d.o.git(d.o.work, "push", "--quiet", d.o.bare, "+"+sync+":refs/heads/engine/sync")
	ev := d.focusedEvidence(tip, sync)
	ev.Form, ev.RefreshBase = control.FormSync, main
	d.execute(w, control.Request{Op: control.KindIntegrateRequest, ID: d.acc.ID, Evidence: &ev})
}

// requestFocused requests delivery at the tip on its focused sync with main.
func (d *delivery) requestFocused(w control.Actor, main string) {
	d.t.Helper()
	tip := d.integration().Tip
	ev := d.focusedEvidence(main, tip)
	d.execute(w, control.Request{Op: "merge-request", ID: d.acc.ID, Evidence: &ev,
		Merge: &control.MergeRequest{PR: finalPRURL, Head: tip, Method: "squash", Verdict: "APPROVED"}})
}

func (d *delivery) focusedEvidence(base, head string) control.Evidence {
	start := gate.Add(3 * time.Hour)
	return control.Evidence{Base: base, Head: head, Tree: d.o.git(d.o.work, "rev-parse", head+"^{tree}"), Scope: control.ScopeFocused,
		Runs: []control.GateRun{{Command: "make focused", Result: control.RunPassed}}, Verdict: "APPROVED", Text: "focused gate green",
		Started: start, Ended: start.Add(time.Minute)}
}

// The operator's approval delivers a strict repository's plan while behind,
// also when it comes after the turn; a rebase never does.
func TestAnApprovedPlanIsDeliveredWhileBehind(t *testing.T) {
	t.Parallel()
	d, _, _ := behindFinal(t, false, "ui/a")
	pass(t, d.c)
	d.wantUndelivered("before the approval")
	execute(t, d.c.Service, control.Request{Op: "merge-approve", ID: d.acc.ID, MergeHead: d.integration().Tip, Body: "the gate is long"})
	approved, _ := lastUpdate(t, d.c, d.acc.ID, control.KindMergeApproved)
	base := d.o.tip("main")
	pass(t, d.c)
	d.wantDeliveredBehind(control.MergedBehind{Base: base, Commits: 2, Parent: base, Approval: approved.ID})
}

func TestARebaseDeliveryNeverMergesBehind(t *testing.T) {
	t.Parallel()
	d, _, _ := behindFinal(t, true, "ui/a")
	mutate(t, d.c.Service.Store, func(tx *control.Tx) error {
		u, _ := control.PendingMerge(tx, d.acc.ID)
		u.Merge.Method = "rebase"
		tx.PutUpdate(u)
		return nil
	})
	pass(t, d.c)
	d.wantUndelivered("a rebase")
	if u, _ := lastUpdate(t, d.c, d.acc.ID, control.MergeTurn); u.Refresh == nil || u.Refresh.Scope != control.ScopeFull || d.g.mergeRequests[0].Behind != nil {
		t.Fatalf("turn %+v, call %+v", u, d.g.mergeRequests)
	}
}

// The merge is made and its reply lost, then the repository goes strict:
// the next call reads the merge back under the rule it was made on.
func TestALostReplyOfAPlanMergedBehindIsDeliveredOnce(t *testing.T) {
	t.Parallel()
	d, _, repo := behindFinal(t, true, "ui/a")
	base := d.o.tip("main")
	d.g.gh.loseMerge = true
	pass(t, d.c)
	d.wantUndelivered("after the lost reply")
	execute(t, d.c.Service, control.Request{Op: "repo-behind", ID: repo.ID, Version: repo.Version, State: "strict"})
	later(d.c, reconcile.CheckEvery)
	pass(t, d.c)
	pass(t, d.c)
	d.wantDeliveredBehind(control.MergedBehind{Base: base, Commits: 2, Parent: base, Rule: repo.Version})
}

func TestABaseThatMovesDuringAPlansMergeIsRecorded(t *testing.T) {
	t.Parallel()
	d, _, repo := behindFinal(t, true, "ui/a")
	judged := d.o.tip("main")
	d.c.Client = d.movingBase(t)
	pass(t, d.c)
	parent := d.o.git(d.o.bare, "rev-parse", "main^")
	if parent == judged {
		t.Fatal("main did not move during the merge")
	}
	d.wantDeliveredBehind(control.MergedBehind{Base: judged, Commits: 2, Parent: parent, Rule: repo.Version})
}

// A red or missing named check stops a delivery the rule would allow.
func TestARelaxedPlanStillNeedsItsNamedChecks(t *testing.T) {
	t.Parallel()
	for name, checks := range map[string]string{"red": redRollup, "missing": strings.Replace(greenRollup, `"test"`, `"other"`, 1)} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d, _, _ := behindFinal(t, true, "ui/a")
			d.g.gh.prs[finalPRNumber].checks = checks
			pass(t, d.c)
			d.wantUndelivered(name)
			if u := d.integration().Unread; u != nil {
				t.Errorf("the answered call left %+v to read back", u)
			}
			if refused, _ := lastUpdate(t, d.c, d.acc.ID, control.MergeRefused); !strings.Contains(refused.Body, "check test") || d.holder() != "" || len(d.g.gh.merges) != 0 {
				t.Fatalf("refused %q, holder %q, merges %v", refused.Body, d.holder(), d.g.gh.merges)
			}
		})
	}
}

// A map stored before maps said what an unlisted path is, naming nothing
// always full, lets no plan's final PR merge behind: strict checks hold, and the operator's
// approval still works.
func TestAnOldMapNeverDeliversAPlanWhileBehind(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"ui/a", "go.mod"} {
		d := newDelivery(t, false)
		d.integrateAll()
		repo := d.item(d.plan.Repo)
		execute(t, d.c.Service, control.Request{Op: "repo-behind", ID: repo.ID, Version: repo.Version, State: "relaxed",
			Item: control.Item{BehindRule: &control.BehindRule{Paths: map[string][]string{"file": {"feature"}, "ui/": {"ui"}, "go.mod": {"build"}}}}})
		mutate(t, d.c.Service.Store, func(tx *control.Tx) error {
			old, _ := tx.Item(repo.ID)
			old.BehindRule.Unlisted = ""
			tx.PutItem(old)
			return nil
		})
		w := d.worker(d.acc)
		d.takeTurn(w)
		d.deliver(w, gate)
		d.o.change(d.o.main, file, "one\n", "main")
		pass(t, d.c)
		d.wantUndelivered(file)
		if u, ok := lastUpdate(t, d.c, d.acc.ID, control.MergeTurn); !ok || u.Refresh != nil || len(d.g.gh.merges) != 0 || d.g.mergeRequests[0].Behind != nil {
			t.Fatalf("%s: turn %v %+v, merges %v, call %+v", file, ok, u, d.g.gh.merges, d.g.mergeRequests)
		}
		execute(t, d.c.Service, control.Request{Op: "merge-approve", ID: d.acc.ID, MergeHead: d.integration().Tip, Body: "the gate is long"})
		pass(t, d.c)
		if got := d.item(d.plan.ID).Delivered; got == nil || got.Behind == nil || got.Behind.Approval == 0 {
			t.Fatalf("%s: approved, delivery %+v", file, got)
		}
	}
}

// A merge made outside engine, onto a base the table refuses, is never
// delivered, however often the same head is requested again.
func TestAMergeOutsideIsNotClaimedByALaterRequest(t *testing.T) {
	t.Parallel()
	d, w, _ := behindFinal(t, true, "file9")
	pass(t, d.c)
	u, _ := lastUpdate(t, d.c, d.acc.ID, control.MergeTurn)
	main := u.Refresh.Base
	d.syncFocused(w, main)
	pass(t, d.c)
	d.o.change(d.o.tip("main"), "go.mod", "three\n", "main")
	d.requestFocused(w, main)
	if out, err := d.g.gh.run("", nil, "gh", "pr", "merge", "42", "-R", "owner/demo", "--squash", "--match-head-commit", d.integration().Tip, "--subject", "x", "--body", "y"); err != nil {
		t.Fatal(out, err)
	}
	for range 2 {
		pass(t, d.c)
		refused, ok := lastUpdate(t, d.c, d.acc.ID, control.MergeRefused)
		if !ok || !strings.Contains(refused.Body, "The operator decides") || d.integration().Unread != nil {
			t.Fatalf("refused %v %q, unread %+v", ok, refused.Body, d.integration().Unread)
		}
		d.wantUndelivered("merged outside")
		d.takeTurn(w)
		d.requestFocused(w, main)
		later(d.c, reconcile.CheckEvery)
	}
}

// A host that refuses the permission made no merge, so one made by hand
// meanwhile is not claimed once the host is upgraded.
func TestARefusedPermissionIsNotReadBack(t *testing.T) {
	t.Parallel()
	d, w, _ := behindFinal(t, true, "file9")
	pass(t, d.c)
	u, _ := lastUpdate(t, d.c, d.acc.ID, control.MergeTurn)
	main := u.Refresh.Base
	d.syncFocused(w, main)
	pass(t, d.c)
	d.o.change(d.o.tip("main"), "go.mod", "three\n", "main")
	d.requestFocused(w, main)
	upgraded := d.c.Client
	d.c.Client = func(hosts.Host) remote.Client { return &outdatedHost{d.g} }
	for range reconcile.GhFailures {
		pass(t, d.c)
		later(d.c, reconcile.CheckEvery)
	}
	if refused, ok := lastUpdate(t, d.c, d.acc.ID, control.MergeRefused); !ok || !strings.Contains(refused.Body, "engine setup") || d.integration().Unread != nil {
		t.Fatalf("refused %v %q, unread %+v", ok, refused.Body, d.integration().Unread)
	}
	if out, err := d.g.gh.run("", nil, "gh", "pr", "merge", "42", "-R", "owner/demo", "--squash", "--match-head-commit", d.integration().Tip, "--subject", "x", "--body", "y"); err != nil {
		t.Fatal(out, err)
	}
	d.c.Client = upgraded
	d.takeTurn(w)
	d.execute(w, control.Request{Op: "state", ID: d.acc.ID, Version: d.item(d.acc.ID).Version, State: "in-review", Item: control.Item{PR: finalPRURL}})
	d.requestFocused(w, main)
	pass(t, d.c)
	d.wantUndelivered("a merge made by hand")
	if refused, _ := lastUpdate(t, d.c, d.acc.ID, control.MergeRefused); !strings.Contains(refused.Body, "The operator decides") {
		t.Fatalf("refused %q", refused.Body)
	}
}

// outdatedHost is a host whose engine predates the permission.
type outdatedHost struct{ *gitHost }

func (o *outdatedHost) ControlMerge(r hostops.MergeRequest) (hostops.Merged, error) {
	if r.Behind != nil {
		return hostops.Merged{}, &remote.OutdatedError{Host: "devbox", Op: "merge", Feature: "plan merge while behind"}
	}
	return o.gitHost.ControlMerge(r)
}

func TestOnlyAKnownOutcomeSettlesAPermission(t *testing.T) {
	t.Parallel()
	fresh, readback := &hostops.MergeBehind{Approval: 5}, &hostops.MergeBehind{Readback: &hostops.LandedBehind{Approval: 5}}
	for name, c := range map[string]struct {
		behind *hostops.MergeBehind
		p      reconcile.Probe
		want   bool
	}{
		"a refusal by code":   {readback, reconcile.Probe{Reply: hostops.Merged{Code: hostops.CodeRed}}, true},
		"merged":              {fresh, reconcile.Probe{Reply: hostops.Merged{Code: hostops.CodeMerged}}, false},
		"refused":             {fresh, reconcile.Probe{Err: "outdated", Refused: true}, true},
		"no host":             {fresh, reconcile.Probe{Missing: true}, true},
		"a refused readback":  {readback, reconcile.Probe{Err: "outdated", Refused: true}, false},
		"a readback, no host": {readback, reconcile.Probe{Missing: true}, false},
		"a failed call":       {fresh, reconcile.Probe{Err: "timeout"}, false},
		"unreachable":         {fresh, reconcile.Probe{Unreachable: true}, false},
	} {
		if got := noMerge(c.behind, c.p); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// movingBase is the delivery's host, on whose GitHub main moves just before
// each merge is made.
func (d *delivery) movingBase(t *testing.T) func(hosts.Host) remote.Client {
	deps := d.g.gh.deps()
	deps.Run = func(dir string, env []string, name string, args ...string) (string, error) {
		if name == "gh" && args[0] == "pr" && args[1] == "merge" {
			d.o.change(d.o.tip("main"), "ui/during", "moved\n", "main")
		}
		return d.g.gh.run(dir, env, name, args...)
	}
	moving := &movingHost{gitHost: d.g, deps: deps}
	return func(hosts.Host) remote.Client { return moving }
}

type movingHost struct {
	*gitHost
	deps hostops.Deps
}

func (m *movingHost) ControlMerge(r hostops.MergeRequest) (hostops.Merged, error) {
	return hostops.Merge(m.deps, r)
}

// With no map file nothing is an exception: a plan lands on a base that
// changed the same unlisted file, however many commits ahead it is. A limit
// the operator set hands it back.
func TestAPlanFarBehindIsDeliveredUpToTheMapsLimit(t *testing.T) {
	t.Parallel()
	for name, limit := range map[string]int{"no map file": 0, "at the limit": 12, "past the limit": 11} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d := newDelivery(t, false)
			d.integrateAll()
			repo := d.item(d.plan.Repo)
			repo = execute(t, d.c.Service, control.Request{Op: "repo-behind", ID: repo.ID, Version: repo.Version, State: "relaxed",
				Item: control.Item{BehindRule: &control.BehindRule{CommitLimit: limit}}})
			w := d.worker(d.acc)
			d.takeTurn(w)
			d.deliver(w, gate)
			for i := range 12 {
				d.o.change(d.o.tip("main"), "shared", fmt.Sprintf("%d\n", i), "main")
			}
			base := d.o.tip("main")
			pass(t, d.c)
			if limit == 11 {
				d.wantUndelivered(name)
				if u, _ := lastUpdate(t, d.c, d.acc.ID, control.MergeTurn); u.Refresh == nil || u.Refresh.Scope != control.ScopeFull || !strings.Contains(u.Body, "the limit is 11 commits") {
					t.Fatalf("turn %+v", u)
				}
				return
			}
			d.wantDeliveredBehind(control.MergedBehind{Base: base, Commits: 12, Parent: base, Rule: repo.Version})
		})
	}
}
