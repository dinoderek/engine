package control

import (
	"testing"
	"time"
)

func focusedSync(base, head, main byte) Evidence {
	ev := evidence(base, head)
	ev.Form, ev.RefreshBase = FormSync, sha(main)
	ev.Started, ev.Ended = ev.Started.Add(time.Hour), ev.Ended.Add(time.Hour)
	return ev
}

func (d *delivering) landSync(t *testing.T, a Actor, ev Evidence) {
	t.Helper()
	u := call(t, d.s, a, integrate(d.acc.ID, ev)).Updates[0]
	if u.Evidence.Form != FormRefresh || u.Evidence.PriorTree != sha('f') {
		t.Fatalf("focused sync needs the checked host form: %+v", u.Evidence)
	}
	if err := d.s.RecordIntegrated(d.acc.ID, u.ID, ev.Base, "verified clean sync"); err != nil {
		t.Fatal(err)
	}
}

func TestAcceptanceRefreshCarriesGateEvidenceAcrossRepeatedSyncs(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, _ := d.requested(t)

	first := focusedSync('c', 'd', '8')
	first.PriorTree = sha('1') // the server uses its prior evidence
	d.landSync(t, a, first)
	second := focusedSync('d', 'e', '9')
	second.Started, second.Ended = second.Started.Add(time.Hour), second.Ended.Add(time.Hour)
	d.landSync(t, a, second)

	final := second
	final.Base, final.Form, final.RefreshBase = second.RefreshBase, "", ""
	for name, change := range map[string]func(*Evidence){
		"different default branch": func(ev *Evidence) { ev.Base = sha('8') },
		"different tree":           func(ev *Evidence) { ev.Tree = sha('1') },
		"different invocation":     func(ev *Evidence) { ev.Ended = ev.Ended.Add(time.Minute) },
		"different command":        func(ev *Evidence) { ev.Runs = withGateCommand(*ev, "make lint").Runs },
	} {
		t.Run(name, func(t *testing.T) {
			ev := final
			change(&ev)
			reject(t, d.s, a, finalRequest(d.acc.ID, 'e', ev), 409)
		})
	}
	rebase := finalRequest(d.acc.ID, 'e', final)
	rebase.Merge.Method = "rebase"
	reject(t, d.s, a, rebase, 409)

	zone := time.FixedZone("offset", 3600)
	final.Started, final.Ended = final.Started.In(zone), final.Ended.In(zone)
	u := call(t, d.s, a, finalRequest(d.acc.ID, 'e', final)).Updates[0]
	if u.Evidence.Scope != ScopeFocused || u.Evidence.Started.Format(time.RFC3339) != second.Started.Format(time.RFC3339) {
		t.Fatalf("focused evidence recorded as %+v", u.Evidence)
	}
	inTx(t, d.s, func(tx *Tx) {
		if got := Tally(PlanEvidence(tx, d.plan.ID)).Focused.Count; got != 4 {
			t.Fatalf("counted %d focused runs, want two task gates and two refreshes", got)
		}
	})
	if err := d.s.RecordDelivered(d.acc.ID, u.ID, sha('e'), sha('7'), nil); err != nil {
		t.Fatal(err)
	}
	if got := d.item(t, d.plan.ID).Delivered.FullGates; got != 1 {
		t.Fatalf("ran %d full gates, want one", got)
	}
}

func TestOnlyAnEligibleAcceptanceSyncCanReuseGateEvidence(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a := d.accepting(t)
	call(t, d.s, a, finalTurn(d.acc.ID))
	d.inReview(t, a, d.acc.ID)
	sync := focusedSync('c', 'd', '8')
	reject(t, d.s, a, integrate(d.acc.ID, sync), 409) // no baseline

	call(t, d.s, a, finalRequest(d.acc.ID, 'c', fullGate('c')))
	plain := sync
	plain.RefreshBase = "" // no default-branch commit to check the merge with
	reject(t, d.s, a, integrate(d.acc.ID, plain), 409)
	reject(t, d.s, a, integrate(d.acc.ID, withGateCommand(sync, "make lint")), 409)
	stale := sync
	stale.Started, stale.Ended = fullGate('c').Started, fullGate('c').Ended
	reject(t, d.s, a, integrate(d.acc.ID, stale), 409)

	unlanded := sync
	call(t, d.s, a, integrate(d.acc.ID, unlanded))
	unlanded.Base, unlanded.Form, unlanded.RefreshBase = sync.RefreshBase, "", ""
	reject(t, d.s, a, finalRequest(d.acc.ID, 'd', unlanded), 409)

	editItem(t, d.s.Store, d.plan.ID, func(p *Item) { p.Gates.FullRefresh = true })
	reject(t, d.s, a, integrate(d.acc.ID, sync), 409)
	full := fullGate('d')
	full.Base, full.Form = sha('c'), FormSync
	call(t, d.s, a, integrate(d.acc.ID, full))
}

func withGateCommand(ev Evidence, command string) Evidence {
	ev.Runs = []GateRun{{Command: command, Result: RunPassed}}
	return ev
}

func TestAcceptanceRefreshDoesNotHideARecordedGateFailure(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	a, _ := d.requested(t)
	sync := focusedSync('c', 'd', '8')
	req := call(t, d.s, a, integrate(d.acc.ID, sync)).Updates[0]
	failed := sync
	failed.Form, failed.RefreshBase = "", ""
	failed.Runs = []GateRun{{Command: "make test-impacted", Result: RunFailed}}
	call(t, d.s, a, Request{Op: "final-release", ID: d.acc.ID, Body: "the focused gate failed on rerun", Evidence: &failed})
	if err := d.s.RecordIntegrated(d.acc.ID, req.ID, sync.Base, "the verified push landed during withdrawal"); err != nil {
		t.Fatal(err)
	}
	call(t, d.s, a, finalTurn(d.acc.ID))
	d.inReview(t, a, d.acc.ID)

	final := sync
	final.Base, final.Form, final.RefreshBase = sync.RefreshBase, "", ""
	reject(t, d.s, a, finalRequest(d.acc.ID, 'd', final), 409)
	later := focusedSync('d', 'e', '9')
	later.Started, later.Ended = later.Started.Add(time.Hour), later.Ended.Add(time.Hour)
	reject(t, d.s, a, integrate(d.acc.ID, later), 409)
}
