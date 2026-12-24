package controlrun

import (
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/hosts"
	"github.com/dinoderek/engine/internal/remote"
)

// accepted is a plan whose acceptance task holds the turn after a recorded
// full pass on the tip, before the coordinator acts on it.
func accepted(t *testing.T, viaSSH bool) (*delivery, control.Actor) {
	t.Helper()
	d := newDelivery(t, viaSSH)
	d.integrateAll()
	w := d.worker(d.acc)
	d.takeTurn(w)
	d.deliver(w, gate)
	return d, w
}

// edit has the acceptance task commit file on the tip and request its
// integration with evidence at scope, whose attestation it returns.
func (d *delivery) edit(w control.Actor, file, content, scope string, after time.Duration) control.Evidence {
	d.t.Helper()
	tip := d.integration().Tip
	head := d.o.change(tip, file, content, "engine/acceptance")
	ev := control.Evidence{Base: tip, Head: head, Tree: d.o.git(d.o.work, "rev-parse", head+"^{tree}"), Scope: scope,
		Runs: []control.GateRun{{Command: "make docs-check", Result: control.RunPassed}}, Verdict: "APPROVED", Text: "static checks green",
		Started: gate.Add(after), Ended: gate.Add(after + time.Minute)}
	if scope == control.ScopeFocused {
		ev.Runs[0].Command = "make focused"
	}
	d.execute(w, control.Request{Op: control.KindIntegrateRequest, ID: d.acc.ID, Evidence: &ev})
	return ev
}

// again requests delivery at the tip on the evidence of its last step.
func (d *delivery) again(w control.Actor, ev control.Evidence, base string) {
	d.t.Helper()
	ev.Base = base
	d.execute(w, control.Request{Op: "merge-request", ID: d.acc.ID, Evidence: &ev,
		Merge: &control.MergeRequest{PR: finalPRURL, Head: ev.Head, Method: "squash", Verdict: "APPROVED"}})
}

// After one full pass, a code edit runs the focused gate and a Markdown one
// no test, and the plan is delivered on that chain, in process and over
// ssh, a lost reply included.
func TestLaterAcceptanceEditsAreDeliveredOnOneFullGate(t *testing.T) {
	t.Parallel()
	for name, viaSSH := range map[string]bool{"local": false, "ssh": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			d, w := accepted(t, viaSSH)
			code := d.edit(w, "fix.sh", "echo fixed\n", control.ScopeFocused, 2*time.Hour)
			pass(t, d.c)
			if got := d.integration().Tip; got != code.Head {
				t.Fatalf("the code edit is not the tip %s: %v", got, d.kinds(d.acc.ID))
			}
			docs := d.edit(w, "docs/guide.md", "# Guide\n", control.ScopeDocs, 3*time.Hour)
			d.g.loseNext = true
			pass(t, d.c)
			if in := d.integration(); in.Call == nil || in.Tip == docs.Head {
				t.Fatalf("a lost reply settled before its proof was read back: %+v", in)
			}
			pass(t, d.c)
			last := d.g.integrates[len(d.g.integrates)-1]
			if got := d.integration().Tip; got != docs.Head || last.Form != hostops.FormEdit || !last.DocsOnly || !last.VerifyOnly {
				t.Fatalf("tip %s after %+v", got, last)
			}
			d.again(w, docs, d.o.tip("main"))
			pass(t, d.c)
			got := d.item(d.plan.ID).Delivered
			if got == nil || got.Head != docs.Head || got.FullGates != 1 || len(d.g.gh.merges) != 1 {
				t.Fatalf("delivery %+v, merges %v", got, d.g.gh.merges)
			}
		})
	}
}

func TestACodeEditClaimedAsDocumentationIsRefused(t *testing.T) {
	t.Parallel()
	d, w := accepted(t, false)
	before := d.integration().Tip
	d.edit(w, "fix.sh", "echo fixed\n", control.ScopeDocs, 2*time.Hour)
	pass(t, d.c)
	if u, _ := lastUpdate(t, d.c, d.acc.ID, control.KindIntegrateRefused); !strings.Contains(u.Body, "changes only Markdown") || d.integration().Tip != before {
		t.Fatalf("refused %q, tip %s", u.Body, d.integration().Tip)
	}
}

// In strict mode a chain's evidence is no leave to be behind: naming main's
// new commit without taking it in is refused.
func TestAnEditsEvidenceDoesNotHideAMovedBase(t *testing.T) {
	t.Parallel()
	d, w := accepted(t, false)
	docs := d.edit(w, "docs/guide.md", "# Guide\n", control.ScopeDocs, 2*time.Hour)
	pass(t, d.c)
	d.o.change(d.o.main, "elsewhere.txt", "x\n", "main")
	d.again(w, docs, d.o.tip("main"))
	pass(t, d.c)
	d.wantUndelivered("behind")
	if u, ok := lastUpdate(t, d.c, d.acc.ID, control.MergeTurn); !ok || !strings.Contains(u.Body, "1 commits behind") || len(d.g.gh.merges) != 0 {
		t.Fatalf("turn %v %q, merges %v", ok, u.Body, d.g.gh.merges)
	}
}

// staleHost is a host whose engine predates acceptance edits.
type staleHost struct{ *gitHost }

func (s *staleHost) Integrate(hostops.IntegrateRequest) (hostops.Integrated, error) {
	return hostops.Integrated{}, &remote.OutdatedError{Host: "devbox", Op: "integrate", Feature: "focused or documentation-only evidence"}
}

func TestAnOlderHostRefusesAnEditWithTheWayOut(t *testing.T) {
	t.Parallel()
	d, w := accepted(t, false)
	d.edit(w, "docs/guide.md", "# Guide\n", control.ScopeDocs, 2*time.Hour)
	d.c.Client = func(hosts.Host) remote.Client { return &staleHost{gitHost: d.g} }
	pass(t, d.c)
	if u, _ := lastUpdate(t, d.c, d.acc.ID, control.KindIntegrateRefused); !strings.Contains(u.Body, "engine setup") || !strings.Contains(u.Body, "Run the full gate") {
		t.Fatalf("refused %q", u.Body)
	}
}
