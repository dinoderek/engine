package setup

import "github.com/dinoderek/engine/internal/harness"

// upgradeHold lifts the host's upgrade hold once every required step above
// passed: every step but the readiness sweep, which is per repo and which
// the coordinator probes again, past the old engine's results, before it
// places work there. Run by an
// upgrade (Deps.Upgrade), it lifts that run's hold, and a server that does
// not lift it leaves the step open. Run by the operator, it lifts the hold
// of this engine's commit, the fix after an upgrade's setup of the host
// stayed open; a server it cannot ask leaves a note, since most setups
// find no hold.
func (r *runner) upgradeHold() (harness.Outcome, error) {
	if r.opened > r.readinessOpen {
		return harness.Passed("kept while the items above are open"), nil
	}
	run, commit := r.d.Upgrade, ""
	if run == "" {
		if r.d.Info.Dirty() || len(r.d.Info.Commit()) < shortRev {
			return harness.Passed("this engine is no pushed commit's build, so it lifts no upgrade hold"), nil
		}
		commit = r.d.Info.Commit()
	}
	if r.d.Release == nil {
		if run != "" {
			return harness.Open("no control server answers to lift the hold", r.rerun()), nil
		}
		return harness.Passed("no control server is configured"), nil
	}
	lifted, err := r.d.Release(r.host.Name, run, commit)
	switch {
	case err != nil && run != "":
		return harness.Open("the server did not lift the hold: "+err.Error(), r.rerun()), nil
	case err != nil:
		return harness.Passed("could not ask the server about an upgrade hold: " + err.Error()), nil
	case lifted:
		return harness.Changed("lifted; the coordinator probes the host's repos again, past the old engine's results, before it places work there"), nil
	}
	return harness.Passed("none to lift"), nil
}
