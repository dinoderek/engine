package reconcile

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/recovery"
)

// dead is task n in state, whose current attempt a<n> on devbox ended for
// reason, as set marks it.
func dead(n int, state, reason string, set func(*control.Attempt)) Item {
	t := task(n, state)
	t.Current = control.Attempt{ID: "a" + t.ID[1:], Item: t.ID, Host: "devbox", Harness: "claude", RunID: "run-" + t.ID, State: "ended",
		Window: "@1", Reason: reason, Started: t0.Add(-time.Hour), Ended: t0.Add(-time.Minute)}
	if set != nil {
		set(&t.Current)
	}
	t.Attempt = t.Current.ID
	t.Vanished = reason == control.EndVanished || reason == control.EndEarlyDeath
	t.Resume = t.Vanished
	return t
}

func didCrash(at *control.Attempt) { at.Crashed = true }
func early(at *control.Attempt)    { at.Early = true }
func lostAt(at *control.Attempt)   { at.HostLost = true }

// Only a death legacy would dispatch again at once waits on recovery, as
// its own cause; a usage limit, a stop, the cap and a hold do not. A
// released death stays observed until it is dispatched, holding nothing.
func TestADeathWaitsOnRecoveryAsItsCause(t *testing.T) {
	cases := map[string]struct {
		item Item
		want string
	}{
		"crash":           {dead(2, "running", control.EndVanished, didCrash), CauseCrash},
		"early death":     {dead(2, "todo", control.EndEarlyDeath, early), CauseEarlyDeath},
		"OOM crash":       {dead(2, "running", control.EndVanished, func(at *control.Attempt) { at.Crashed, at.OOM = true, true }), CauseOOM},
		"OOM early death": {dead(2, "todo", control.EndEarlyDeath, func(at *control.Attempt) { at.Early, at.OOM = true, true }), CauseOOM},
		"upgrade":         {dead(2, "running", control.EndVanished, func(at *control.Attempt) { at.Upgraded = true }), CauseUpgrade},
		"usage limit":     {dead(2, "running", control.EndVanished, func(at *control.Attempt) { at.Limited, at.Crashed = true, true }), ""},
		"stop":            {dead(2, "running", control.EndVanished, nil), ""},
		"cap":             {dead(2, "failed", control.EndFailed, didCrash), ""},
		"second early":    {dead(2, "failed", control.EndFailed, early), ""},
		"moved":           {dead(2, "running", control.EndMoved, nil), ""},
		"running":         {with(task(2, "running"), working()), ""},
		"held":            {func() Item { t := dead(2, "todo", control.EndEarlyDeath, early); t.Held = true; return t }(), ""},
	}
	for name, c := range cases {
		obs := DeathTrigger{}.Observe(view(plan("planned"), c.item))
		got := ""
		if len(obs) == 1 {
			got = obs[0].Cause
		}
		if got != c.want || len(obs) > 1 {
			t.Errorf("%s: %+v, want cause %q", name, obs, c.want)
			continue
		}
		if got != "" && (obs[0].Target != "t2" || obs[0].Generation != "a2" || obs[0].Attempt != "a2" || !slices.Equal(obs[0].Holds, []string{"t2"})) {
			t.Errorf("%s: keyed %+v", name, obs[0])
		}
	}
	released := dead(2, "running", control.EndVanished, didCrash)
	released.Revival.Action = "resume"
	if obs := (DeathTrigger{}).Observe(view(plan("planned"), released)); len(obs) != 1 || len(obs[0].Holds) != 0 || obs[0].Generation != "a2" {
		t.Errorf("a released death: %+v", obs)
	}
}

// A planner that died without writing a task waits on recovery while its
// plan is approved with no task; one that wrote tasks does not.
func TestAPlannersEarlyDeathWaitsOnRecovery(t *testing.T) {
	p := plan("approved")
	p.Current = control.Attempt{ID: "a1", Item: "p1", Host: "devbox", State: "ended", Reason: control.EndEarlyDeath, Early: true}
	if obs := (DeathTrigger{}).Observe(view(p)); len(obs) != 1 || obs[0].Cause != CauseEarlyDeath || obs[0].Target != "p1" {
		t.Fatalf("observations %+v", obs)
	}
	if obs := (DeathTrigger{}).Observe(view(p, task(2, "todo"))); len(obs) != 0 {
		t.Errorf("a plan with tasks: %+v", obs)
	}
	p.State = "planned"
	if obs := (DeathTrigger{}).Observe(view(p)); len(obs) != 0 {
		t.Errorf("a planned plan: %+v", obs)
	}
}

// A host-wide loss is one observation for its host, keyed by when it was
// settled, holding every item lost there; a crash elsewhere is its own.
// Deaths close together on one host are referenced as related, outside
// the summary, so one dispatched again is no new evidence.
func TestAHostWideLossIsOneObservation(t *testing.T) {
	settled := func(at *control.Attempt) { at.HostLost, at.LostAt = true, t0.Add(-2*time.Minute) }
	v := view(plan("planned"), dead(2, "running", control.EndVanished, settled), dead(3, "todo", control.EndEarlyDeath, settled),
		dead(4, "running", control.EndVanished, didCrash))
	obs := DeathTrigger{}.Observe(v)
	if len(obs) != 2 {
		t.Fatalf("observations %+v", obs)
	}
	crash, loss := obs[0], obs[1]
	if loss.Cause != CauseHostLoss || loss.Target != "" || loss.Host != "devbox" || loss.Generation != "2026-11-07T08:58:00Z" ||
		!slices.Equal(loss.Holds, []string{"t2", "t3"}) || !slices.Equal(loss.Evidence.Refs, []string{"host:devbox"}) {
		t.Errorf("the loss: %+v", loss)
	}
	if crash.Cause != CauseCrash || strings.Contains(crash.Evidence.Summary, "t3") || !slices.Equal(crash.Evidence.Refs, []string{"item:t4", "attempt:a4", "item:t2", "item:t3"}) {
		t.Errorf("the crash: %+v", crash)
	}
	other := v
	other.Tasks = other.Tasks[:1]
	if got := (DeathTrigger{}).Observe(other); got[0].Evidence.Summary != loss.Evidence.Summary || !slices.Equal(got[0].Evidence.Refs, loss.Evidence.Refs) {
		t.Errorf("the loss's evidence differs by view: %+v", got[0].Evidence)
	}
}

// The incident replaces only the dispatch of the items it holds.
func TestADeathReplacesOnlyTheDispatchItHolds(t *testing.T) {
	o := Observation{Holds: []string{"t2"}}
	cases := map[string]struct {
		a    Action
		want bool
	}{
		"its dispatch":     {Action{Kind: Dispatch, Item: "t2"}, true},
		"another dispatch": {Action{Kind: Dispatch, Item: "t3"}, false},
		"its notice":       {Action{Kind: Notice, Item: "t2"}, false},
	}
	for name, c := range cases {
		if got := (DeathTrigger{}).Replaces(o, c.a); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// After a death, a resume, restart or move is verified only once a newer
// execution claimed its work, on the old host for a restart and elsewhere
// for a move; a host's resume once nothing lost there still waits.
func TestADeathsActionIsVerifiedOnlyByAClaimedReplacement(t *testing.T) {
	again := func(host string, claimed bool) Item {
		t := with(task(2, "running"), working())
		t.Current.ID, t.Current.Host, t.Claimed = "a9", host, claimed
		return t
	}
	act := func(a recovery.Action) control.RecoveryAction {
		return control.RecoveryAction{Action: string(a), Target: "t2", Seen: control.ActionSeen{Attempt: "a2", Host: "devbox"}}
	}
	item := control.Incident{IncidentKey: control.IncidentKey{Class: "death", Cause: CauseCrash, Target: "t2", Generation: "a2"}}
	cases := map[string]struct {
		t    Item
		a    control.RecoveryAction
		want bool
		says string
	}{
		"not dispatched yet":  {dead(2, "running", control.EndVanished, didCrash), act(recovery.Resume), false, "not been dispatched again"},
		"not claimed":         {again("devbox", false), act(recovery.Resume), false, "has not claimed"},
		"resumed":             {again("mac", true), act(recovery.Resume), true, "claimed its work"},
		"restarted elsewhere": {again("mac", true), act(recovery.Restart), false, "but on host mac"},
		"restarted":           {again("devbox", true), act(recovery.Restart), true, "on host devbox"},
		"moved onto its host": {again("devbox", true), act(recovery.Move), false, "but on host devbox"},
		"moved":               {again("mac", true), act(recovery.Move), true, "on host mac"},
		"gone":                {task(5, "todo"), act(recovery.Resume), false, "no longer in the plan"},
		"held after the hold": {func() Item {
			t := dead(2, "todo", control.EndVanished, didCrash)
			t.Held, t.HeldBy = true, "recovery"
			return t
		}(), act(recovery.Hold), true, "held"},
		"hold not yet in place": {dead(2, "running", control.EndVanished, didCrash), act(recovery.Hold), false, "not held"},
	}
	for name, c := range cases {
		ok, says := DeathTrigger{}.Verified(view(plan("planned"), c.t), item, c.a)
		if ok != c.want || !strings.Contains(says, c.says) {
			t.Errorf("%s: %v %q", name, ok, says)
		}
	}
	loss := control.Incident{IncidentKey: control.IncidentKey{Class: "death", Cause: CauseHostLoss, Host: "devbox"}}
	host := control.RecoveryAction{Action: "resume", Target: "devbox"}
	if ok, says := (DeathTrigger{}).Verified(view(plan("planned"), dead(2, "running", control.EndVanished, lostAt)), loss, host); ok || !strings.Contains(says, "t2 still wait") {
		t.Errorf("a loss still waiting: %v %q", ok, says)
	}
	if ok, _ := (DeathTrigger{}).Verified(view(plan("planned"), again("devbox", false)), loss, host); !ok {
		t.Error("a loss whose items were all dispatched again is not verified")
	}
}

// A decision is refused once its death no longer waits on recovery, a
// host is resumed only after a host-wide loss with an item still lost
// there, and a planner is never held.
func TestADeathsDecisionIsRecheckedAgainstTheDeath(t *testing.T) {
	waiting := dead(2, "running", control.EndVanished, didCrash)
	released := waiting
	released.Revival.Action = "resume"
	p := plan("approved")
	p.Current = control.Attempt{ID: "a1", Item: "p1", Host: "devbox", State: "ended", Reason: control.EndEarlyDeath, Early: true}
	item := func(id string, a recovery.Action) Decision {
		return Decision{Class: recovery.Death, Cause: CauseCrash, Action: a, Target: recovery.NewTarget(recovery.ItemTarget, id), Item: id}
	}
	host := func(cause string) Decision {
		return Decision{Class: recovery.Death, Cause: cause, Action: recovery.Resume, Target: recovery.NewTarget(recovery.HostTarget, "devbox"), Host: "devbox"}
	}
	cases := map[string]struct {
		v    View
		d    Decision
		want string
	}{
		"waiting":           {view(plan("planned"), waiting), item("t2", recovery.Resume), ""},
		"released":          {view(plan("planned"), released), item("t2", recovery.Resume), "no longer waits"},
		"planner hold":      {view(p), item("p1", recovery.Hold), "only a task is held"},
		"planner restart":   {view(p), item("p1", recovery.Restart), ""},
		"host, not a loss":  {view(plan("planned"), waiting), host(CauseCrash), "only a host-wide loss"},
		"host, none lost":   {view(plan("planned"), waiting), host(CauseHostLoss), "no item lost on host devbox"},
		"host, one lost":    {view(plan("planned"), dead(3, "running", control.EndVanished, lostAt)), host(CauseHostLoss), ""},
		"host wait":         {view(plan("planned"), waiting), Decision{Action: recovery.Wait, Target: recovery.NewTarget(recovery.HostTarget, "devbox")}, ""},
		"an item not there": {view(plan("planned")), item("t9", recovery.Resume), ""},
	}
	for name, c := range cases {
		if got := (DeathTrigger{}).Recheck(c.v, c.d); !strings.Contains(got, c.want) || (c.want == "") != (got == "") {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// A death's restart or move is rechecked against where its next dispatch
// could land, never against a running session it no longer has.
func TestADeathsRestartOrMoveNeedsALanding(t *testing.T) {
	d := Decision{Class: recovery.Death, Item: "t2", Attempt: "a2", Run: "run-t2", Target: recovery.NewTarget(recovery.ItemTarget, "t2")}
	v := moveView(dead(2, "running", control.EndVanished, didCrash))
	v.Root.Coordinating = true
	for _, a := range []recovery.Action{recovery.Restart, recovery.Move} {
		d.Action = a
		if why := v.Recheck(d); why != "" {
			t.Errorf("%s: %q", a, why)
		}
	}
	v.Fleet.Hosts = v.Fleet.Hosts[:1]
	if why := v.Recheck(d); !strings.Contains(why, "no other host can take t2") {
		t.Errorf("a move with nowhere to go: %q", why)
	}
	d.Class = recovery.Session
	if why := v.Recheck(d); !strings.Contains(why, "no running session to replace") {
		t.Errorf("another class's move of an ended session: %q", why)
	}
}

// Revival is the newest applied resume, restart or move, or any proposal,
// of the open death incident about the item's current attempt, or of its
// host's loss.
func TestARevivalComesFromTheIncidentAboutTheDeath(t *testing.T) {
	crash := dead(2, "running", control.EndVanished, didCrash)
	lost := dead(3, "running", control.EndVanished, lostAt)
	inc := func(key control.IncidentKey, acts ...control.RecoveryAction) control.Incident {
		key.Class = "death"
		return control.Incident{IncidentKey: key, Actions: acts}
	}
	on := func(target, action, status string) control.RecoveryAction {
		return control.RecoveryAction{Key: target + action + status, Target: target, Action: action, Status: status}
	}
	ofCrash := control.IncidentKey{Cause: CauseCrash, Target: "t2", Generation: "a2"}
	cases := map[string]struct {
		t    Item
		incs []control.Incident
		want string
	}{
		"applied restart":  {crash, []control.Incident{inc(ofCrash, on("t2", "restart", control.ActionApplied))}, "t2restartapplied"},
		"verified move":    {crash, []control.Incident{inc(ofCrash, on("t2", "move", control.ActionVerified))}, "t2moveverified"},
		"proposed hold":    {crash, []control.Incident{inc(ofCrash, on("t2", "hold", control.ActionProposed))}, ""},
		"intent":           {crash, []control.Incident{inc(ofCrash, on("t2", "resume", control.ActionIntent))}, ""},
		"failed":           {crash, []control.Incident{inc(ofCrash, on("t2", "resume", control.ActionFailed))}, ""},
		"applied hold":     {crash, []control.Incident{inc(ofCrash, on("t2", "hold", control.ActionApplied))}, ""},
		"an older death":   {crash, []control.Incident{inc(control.IncidentKey{Cause: CauseCrash, Target: "t2", Generation: "a1"}, on("t2", "resume", control.ActionApplied))}, ""},
		"another class":    {crash, []control.Incident{{IncidentKey: control.IncidentKey{Class: "session", Target: "t2", Generation: "a2"}, Actions: []control.RecoveryAction{on("t2", "restart", control.ActionApplied)}}}, ""},
		"newest wins":      {crash, []control.Incident{inc(ofCrash, on("t2", "move", control.ActionApplied), on("t2", "resume", control.ActionProposed))}, "t2moveapplied"},
		"its host resumed": {lost, []control.Incident{inc(control.IncidentKey{Cause: CauseHostLoss, Host: "devbox"}, on("devbox", "resume", control.ActionApplied))}, "devboxresumeapplied"},
		"it alone moved":   {lost, []control.Incident{inc(control.IncidentKey{Cause: CauseHostLoss, Host: "devbox"}, on("t3", "move", control.ActionApplied))}, "t3moveapplied"},
		"another's loss":   {lost, []control.Incident{inc(control.IncidentKey{Cause: CauseHostLoss, Host: "mac"}, on("mac", "resume", control.ActionApplied))}, ""},
	}
	for name, c := range cases {
		if got := Revival(c.t, c.incs, false); got.Key != c.want {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// A proposal releases only while recovery advises, as one of advise's.
	held := []control.Incident{inc(ofCrash, on("t2", "hold", control.ActionProposed))}
	if got := Revival(crash, held, true); got.Key != "t2holdproposed" {
		t.Errorf("advised hold: %+v", got)
	}
}

// After a death, an applied restart dispatches on the dead session's host
// and harness, a move anywhere else, preferring the most available memory
// after an OOM kill, and a resume or a proposal where legacy places it.
func TestARevivedDeathIsPlacedAsItsActionSays(t *testing.T) {
	revived := func(action, status string, oom bool) Item {
		t := dead(2, "running", control.EndVanished, func(at *control.Attempt) { at.Crashed, at.OOM, at.Harness = true, oom, "codex" })
		t.Revival = control.RecoveryAction{Action: action, Status: status, Target: "t2"}
		return t
	}
	cases := map[string]struct {
		t    Item
		want string
	}{
		"restart":      {revived("restart", control.ActionApplied, false), "dispatch t2 devbox codex true"},
		"move":         {revived("move", control.ActionApplied, false), "dispatch t2 big claude true"},
		"move, OOM":    {revived("move", control.ActionApplied, true), "dispatch t2 roomy claude true"},
		"resume":       {revived("resume", control.ActionApplied, false), "dispatch t2 devbox claude true"},
		"proposed":     {revived("move", control.ActionProposed, true), "dispatch t2 devbox claude true"},
		"not released": {revived("", "", false), "dispatch t2 devbox claude true"},
	}
	for name, c := range cases {
		v := moveView(c.t)
		v.Fleet.Hosts[0].FreeSlots, v.Fleet.Hosts[0].FreeHeavySlots = 3, 3
		v.Fleet.Hosts[1] = HostLoad{Name: "big", Harnesses: []string{"claude", "codex"}, FreeSlots: 2, FreeHeavySlots: 2}
		v.Fleet.Hosts = append(v.Fleet.Hosts, HostLoad{Name: "roomy", Harnesses: []string{"claude", "codex"}, FreeSlots: 1, FreeHeavySlots: 1})
		v.Fleet.Hosts[2].Status.MemoryAvailable = 32 << 30
		v.Fleet.Hosts[1].Status.MemoryAvailable = 1 << 30
		if got := shows(Decide(v)); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// A death released waits, holding nothing, as does a loss whose items are
// all released; one still held does not wait.
func TestAReleasedDeathOnlyWaits(t *testing.T) {
	held := dead(2, "running", control.EndVanished, didCrash)
	released := held
	released.Revival.Action = "resume"
	for name, c := range map[string]struct {
		t    Item
		want bool
	}{"held": {held, false}, "released": {released, true}} {
		if obs := (DeathTrigger{}).Observe(view(plan("planned"), c.t)); obs[0].Waits != c.want {
			t.Errorf("%s: %+v", name, obs[0])
		}
	}
	lostHeld, lostReleased := dead(2, "running", control.EndVanished, lostAt), dead(3, "running", control.EndVanished, lostAt)
	lostReleased.Revival.Action = "resume"
	if obs := (DeathTrigger{}).Observe(view(plan("planned"), lostHeld, lostReleased)); obs[0].Waits || !slices.Equal(obs[0].Holds, []string{"t2"}) {
		t.Errorf("a loss with one held: %+v", obs[0])
	}
	lostHeld.Revival.Action = "resume"
	if obs := (DeathTrigger{}).Observe(view(plan("planned"), lostHeld, lostReleased)); !obs[0].Waits {
		t.Errorf("a loss all released: %+v", obs[0])
	}
}

// In advise, any ended round releases the death, as a proposal of its
// outcome; a round still running does not, nor does one in auto.
func TestAnAdvisedRoundReleasesTheDeathOnceItEnds(t *testing.T) {
	crash := dead(2, "running", control.EndVanished, didCrash)
	inc := control.Incident{IncidentKey: control.IncidentKey{Class: "death", Cause: CauseCrash, Target: "t2", Generation: "a2"},
		Rounds: []control.RecoveryRound{{Key: "r1", Ended: t0, Outcome: "wait"}}}
	if got := Revival(crash, []control.Incident{inc}, true); got.Key != "r1" || got.Action != Advised || got.Status != control.ActionProposed {
		t.Errorf("an ended advised round: %+v", got)
	}
	if got := Revival(crash, []control.Incident{inc}, false); got.Key != "" {
		t.Errorf("an ended round in auto: %+v", got)
	}
	inc.Rounds = append(inc.Rounds, control.RecoveryRound{Key: "r2"})
	if got := Revival(crash, []control.Incident{inc}, true); got.Key != "r1" {
		t.Errorf("a later round running after one ended: %+v", got)
	}
	inc.Rounds = []control.RecoveryRound{{Key: "r1"}}
	if got := Revival(crash, []control.Incident{inc}, true); got.Key != "" {
		t.Errorf("a running round: %+v", got)
	}
}

// A host-wide loss's incident holds only what that loss ended: a later
// loss on the same host is another incident's, and its resume releases
// nothing of it.
func TestALossIncidentHoldsOnlyItsOwnLoss(t *testing.T) {
	first := LossGeneration(t0.Add(-2 * time.Hour))
	if LossGeneration(time.Time{}) != "" || first != "2026-11-07T07:00:00Z" {
		t.Fatalf("generations %q", first)
	}
	resumed := control.Incident{IncidentKey: control.IncidentKey{Class: "death", Cause: CauseHostLoss, Host: "devbox", Generation: first},
		Actions: []control.RecoveryAction{{Key: "k", Target: "devbox", Action: "resume", Status: control.ActionApplied}}}
	old := dead(2, "running", control.EndVanished, func(at *control.Attempt) { at.HostLost, at.LostAt = true, t0.Add(-2*time.Hour) })
	later := dead(3, "running", control.EndVanished, func(at *control.Attempt) { at.HostLost, at.LostAt = true, t0.Add(-2*time.Minute) })
	if got := Revival(old, []control.Incident{resumed}, false); got.Key != "k" {
		t.Errorf("the loss's own item: %+v", got)
	}
	if got := Revival(later, []control.Incident{resumed}, false); got.Key != "" {
		t.Errorf("a later loss's item: %+v", got)
	}
	if left := view(plan("planned"), old, later).lostOn(resumed); !slices.Equal(left, []string{"t2"}) {
		t.Errorf("lost in the first loss: %v", left)
	}
	// Each loss still waiting is its own incident, holding its own items.
	obs := DeathTrigger{}.Observe(view(plan("planned"), old, later))
	if len(obs) != 2 || obs[0].Generation != first || !slices.Equal(obs[0].Holds, []string{"t2"}) || !slices.Equal(obs[1].Holds, []string{"t3"}) {
		t.Errorf("two losses: %+v", obs)
	}
	// A host incident of another class holds no loss.
	other := resumed
	other.Class = "host"
	if left := view(plan("planned"), old).lostOn(other); len(left) != 0 {
		t.Errorf("another class's host incident: %v", left)
	}
}

// A death whose dispatch recovery withholds leaves its slot to the next
// ready task.
func TestAWithheldDeathLeavesItsSlotToTheNextTask(t *testing.T) {
	held := dead(2, "todo", control.EndEarlyDeath, early)
	v := view(plan("planned"), held, task(3, "todo"))
	v.Fleet = fleet(1)
	if got := shows(Decide(v)); got != "dispatch t2 devbox claude true" {
		t.Fatalf("unwithheld: %q", got)
	}
	v.Tasks[0].Withheld = true
	if got := shows(Decide(v)); got != "dispatch t3 devbox claude false" {
		t.Errorf("withheld: %q", got)
	}
}
