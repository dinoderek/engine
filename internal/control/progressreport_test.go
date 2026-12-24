package control

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func emptyProgressRead(t *testing.T, s Service, ops map[string]bool) {
	t.Helper()
	got := call(t, s, op, Request{Op: OpProgress}).Progress
	if got == nil || got.Delivered == nil || got.Events == nil || got.Hosts == nil || !got.To.Equal(fixtureNow()) || got.To.Sub(got.From) != ProgressPeriod {
		t.Errorf("the migrated store's progress: %+v", got)
	}
	ops[OpProgress] = true
}

func reportFor(t *testing.T, s Service, since, until time.Time) ProgressReport {
	t.Helper()
	return *call(t, s, op, Request{Op: OpProgress, Since: since, Until: until}).Progress
}

func TestPeriodTimeTakesDatesTimesAndAges(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Time{
		"":                          {},
		"2026-10-24":                time.Date(2026, 10, 24, 0, 0, 0, 0, time.UTC),
		"2026-10-25T01:30:00+01:00": time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC),
		"2d":                        now.Add(-48 * time.Hour),
		"90m":                       now.Add(-90 * time.Minute),
	} {
		if got, ok := PeriodTime(v, now); !ok || !got.Equal(want) {
			t.Errorf("%q: %v, %v; want %v", v, got, ok, want)
		}
	}
	for _, v := range []string{"yesterday", "0d", "-2d", "-1h", "0s", "7"} {
		if got, ok := PeriodTime(v, now); ok {
			t.Errorf("%q is %v", v, got)
		}
	}
}

func TestAProgressPeriodIsAtMostAMonthAndNeverReversed(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	at := *now
	zero := time.Time{}
	month := 31 * 24 * time.Hour
	for _, c := range []struct{ since, until, from, to time.Time }{
		{zero, zero, at.Add(-24 * time.Hour), at},
		{at.Add(-time.Hour), zero, at.Add(-time.Hour), at},
		{zero, at.Add(-time.Hour), at.Add(-25 * time.Hour), at.Add(-time.Hour)},
		{at.Add(-time.Hour), at.Add(time.Hour), at.Add(-time.Hour), at}, // the future has nothing to report
		{at.Add(-month), zero, at.Add(-month), at},
		{at.Add(-month - time.Hour), zero, at.Add(-month - time.Hour), at}, // across a change of clock
	} {
		if got := reportFor(t, s, c.since, c.until); !got.From.Equal(c.from) || !got.To.Equal(c.to) {
			t.Errorf("%v to %v: %v to %v", c.since, c.until, got.From, got.To)
		}
	}
	for _, c := range [][2]time.Time{{at, zero}, {at.Add(time.Hour), zero}, {at.Add(-time.Hour), at.Add(-2 * time.Hour)}, {at.Add(-month - 2*time.Hour), zero}} {
		reject(t, s, op, Request{Op: OpProgress, Since: c[0], Until: c[1]}, 400)
	}
	reject(t, s, op, Request{Op: OpProgress, ID: "r1"}, 400)
	reject(t, s, op, Request{Op: "list", Until: at}, 400)
	reject(t, s, op, Request{Op: "list", Since: at}, 400)
}

func TestOnlyTheOperatorReadsProgress(t *testing.T) {
	t.Parallel()
	s := service(t)
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	worker, _ := dispatch(t, s, task)
	reject(t, s, worker, Request{Op: OpProgress}, 403)
}

// workOf is a report's delivered work, one line a plan and task.
func workOf(r ProgressReport) []string {
	var out []string
	for _, repo := range r.Delivered {
		for _, w := range repo.Work {
			line := w.ID
			if w.OneShot {
				line += " one-shot"
			}
			if !w.Completed.IsZero() {
				line += " completed"
			}
			if !w.OnMain {
				line += " on branch"
			}
			out = append(out, line)
			for _, task := range w.Tasks {
				line = "  " + task.ID + " " + task.Result
				if task.Earlier {
					line += " (earlier)"
				}
				out = append(out, strings.TrimRight(line, " "))
			}
		}
	}
	return out
}

func eventOf(t *testing.T, r ProgressReport, kind string) ProgressEvent {
	t.Helper()
	i := slices.IndexFunc(r.Events, func(e ProgressEvent) bool { return e.Kind == kind })
	if i < 0 {
		t.Fatalf("no %s event: %+v", kind, r.Events)
	}
	return r.Events[i]
}

func kindsOf(r ProgressReport) []string {
	var out []string
	for _, e := range r.Events {
		out = append(out, e.Kind)
	}
	return out
}

// complete finishes item, on main, with a result line.
func complete(t *testing.T, s Service, id, result string) {
	t.Helper()
	if err := s.RecordMerged(id, "https://example.test/pr/1", "Merged", 0, nil); err != nil {
		t.Fatal(err)
	}
	editItem(t, s.Store, id, func(i *Item) { i.Result = result })
}

func TestProgressListsAPlansTasksAsTheyFinishAndThePlanOnceDone(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	t0 := *now
	repo, plan := repoPlan(t, s)
	one, two := newTask(t, s, repo.ID, plan.ID), newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	call(t, s, op, Request{Op: "run", ID: plan.ID})
	*now = t0.Add(time.Hour)
	complete(t, s, one.ID, "Merges faster")
	r := reportFor(t, s, t0, t0.Add(2*time.Hour))
	if len(r.Delivered) != 0 {
		t.Errorf("a period counts what happened as it ended: %v", workOf(r))
	}
	*now = t0.Add(2 * time.Hour)
	r = reportFor(t, s, t0, time.Time{})
	if got := workOf(r); !reflect.DeepEqual(got, []string{plan.ID, "  " + one.ID + " Merges faster"}) || r.Totals != (ProgressTotals{Finished: 1, OnMain: 1}) {
		t.Fatalf("got %q, %+v", got, r.Totals)
	}
	if w := r.Delivered[0].Work[0]; w.Done != 1 || w.Total != 2 || r.Delivered[0].Slug != "owner/demo" || w.Name != "demo-"+plan.ID {
		t.Errorf("the plan %+v", r.Delivered[0])
	}
	if e := eventOf(t, r, ProgressPlanStarted); e.Item != plan.ID || e.Headline {
		t.Errorf("the start %+v", e)
	}
	complete(t, s, two.ID, "")
	finish(t, s, plan.ID)
	*now = t0.Add(3 * time.Hour)
	r = reportFor(t, s, t0.Add(2*time.Hour), time.Time{})
	if got := workOf(r); !reflect.DeepEqual(got, []string{plan.ID + " completed", "  " + two.ID}) || r.Totals != (ProgressTotals{Finished: 1, OnMain: 1, Plans: 1}) {
		t.Fatalf("got %q, %+v", got, r.Totals)
	}
	// An earlier period still reads as it was.
	if w := reportFor(t, s, t0, t0.Add(2*time.Hour)).Delivered[0].Work[0]; w.Done != 1 || !w.Completed.IsZero() {
		t.Errorf("the earlier period now shows %+v", w)
	}
}

func TestAPlanRunAgainIsNotStartedAgain(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	repo, first := repoPlan(t, s)
	plan := *call(t, s, op, Request{Op: "create", Item: Item{Kind: "plan", Repo: repo.ID, Title: "Next", Body: "Next"}}).Item
	approve(t, s, first)
	approve(t, s, plan)
	call(t, s, op, Request{Op: "run", ID: plan.ID, Item: Item{After: []string{first.ID}}}) // waits
	*now = now.Add(time.Minute)
	if got := kindsOf(reportFor(t, s, time.Time{}, time.Time{})); len(got) != 0 {
		t.Fatalf("a plan that waits has started: %q", got)
	}
	call(t, s, op, Request{Op: "run", ID: plan.ID})
	*now = now.Add(time.Minute)
	restart := *now
	call(t, s, op, Request{Op: "stop", ID: plan.ID})
	call(t, s, op, Request{Op: "run", ID: plan.ID})
	*now = now.Add(time.Minute)
	if got := kindsOf(reportFor(t, s, time.Time{}, time.Time{})); !slices.Equal(got, []string{ProgressPlanStarted}) {
		t.Errorf("events %q", got)
	}
	if got := kindsOf(reportFor(t, s, restart, time.Time{})); len(got) != 0 {
		t.Errorf("a resumed plan was started: %q", got)
	}
}

func TestPlanDeliveryCountsATaskOnceAndListsItAgainWhenDelivered(t *testing.T) {
	t.Parallel()
	d := newDelivering(t)
	start := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
	now := start
	d.s.Now = func() time.Time { return now }
	worker := d.accepting(t)
	for _, id := range []string{d.one.ID, d.two.ID} {
		editItem(t, d.s.Store, id, func(i *Item) { i.Result = "Result of " + id })
	}
	now = start.Add(time.Hour)
	r := reportFor(t, d.s, start, time.Time{})
	want := []string{d.plan.ID + " on branch", "  " + d.one.ID + " Result of " + d.one.ID, "  " + d.two.ID + " Result of " + d.two.ID}
	if got := workOf(r); !reflect.DeepEqual(got, want) || r.Totals != (ProgressTotals{Finished: 2, OnPlanBranch: 2}) {
		t.Fatalf("got %q, %+v; want %q", got, r.Totals, want)
	}
	call(t, d.s, worker, finalTurn(d.acc.ID))
	d.inReview(t, worker, d.acc.ID)
	req := call(t, d.s, worker, finalRequest(d.acc.ID, 'c', fullGate('c'))).Updates[0]
	if err := d.s.RecordDelivered(d.acc.ID, req.ID, sha('c'), sha('7'), nil); err != nil {
		t.Fatal(err)
	}
	now = start.Add(2 * time.Hour)
	r = reportFor(t, d.s, start.Add(time.Hour), time.Time{})
	got := workOf(r)
	slices.Sort(got)
	want = []string{"  " + d.one.ID + " Result of " + d.one.ID + " (earlier)", "  " + d.two.ID + " Result of " + d.two.ID + " (earlier)", "  " + d.acc.ID, d.plan.ID + " completed"}
	slices.Sort(want)
	if !reflect.DeepEqual(got, want) || r.Totals != (ProgressTotals{Finished: 1, OnMain: 1, Plans: 1}) {
		t.Fatalf("got %q, %+v; want %q", got, r.Totals, want)
	}
	// Over both, each task counts once, now on main; the first still shows the branch.
	if r = reportFor(t, d.s, start, time.Time{}); r.Totals != (ProgressTotals{Finished: 3, OnMain: 3, Plans: 1}) {
		t.Errorf("both periods: %+v", r.Totals)
	}
	if r = reportFor(t, d.s, start, start.Add(time.Hour)); r.Totals != (ProgressTotals{Finished: 2, OnPlanBranch: 2}) {
		t.Errorf("the first period, read later: %+v", r.Totals)
	}
}

func TestProgressListsAOneShotAFailureAndTheQuestions(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	t0 := *now
	repo, plan := repoPlan(t, s)
	shot := *call(t, s, op, Request{Op: "do", Item: Item{Kind: "task", Repo: repo.ID, Title: "Quick fix", Word: "quick", Body: "## Outcome\n\nWorks.\n\n## Tests\n\nProve it."}}).Item
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	worker, _ := dispatch(t, s, task)
	*now = t0.Add(10 * time.Minute)
	ask := Request{Op: "ask", ID: task.ID, Recipient: "operator", RequiresReply: true, Body: "Which one?"}
	answered := call(t, s, worker, ask).Updates[0]
	*now = t0.Add(40 * time.Minute)
	call(t, s, op, Request{Op: "resolve", ID: task.ID, ReplyTo: answered.ID, Body: "The first"})
	ask.Body = "And now?"
	call(t, s, worker, ask)
	complete(t, s, shot.ID, "Fixed")
	finish(t, s, shot.Plan)
	*now = t0.Add(50 * time.Minute)
	edit(t, s.Store, func(tx *Tx) {
		q := tx.AppendUpdate(op, Request{ID: task.ID, Recipient: "operator", RequiresReply: true}, "ask", "Ship it?", *now)
		s.recordDecision(tx, q, DeciderRecommendation, Request{Body: "Yes", DecisionWhy: "It works", Undo: "None"})
	})
	it := itemOf(t, s, task.ID)
	call(t, s, op, Request{Op: "state", ID: task.ID, Version: it.Version, State: "failed", Body: "gave up"})
	*now = t0.Add(time.Hour)
	r := reportFor(t, s, t0, time.Time{})
	if got := workOf(r); !reflect.DeepEqual(got, []string{shot.Plan + " one-shot completed", "  " + shot.ID + " Fixed"}) || r.Totals != (ProgressTotals{Finished: 1, OnMain: 1, OneShots: 1}) {
		t.Errorf("got %q, %+v", got, r.Totals)
	}
	if got, want := kindsOf(r), []string{ProgressQuestion, ProgressQuestion, ProgressDecision, ProgressQuestion, ProgressTaskFailed}; !slices.Equal(got, want) {
		t.Fatalf("events %q, want %q", got, want)
	}
	if q := r.Events[0]; q.Question != "Which one?" || q.Item != task.ID || q.End.Sub(q.At) != 30*time.Minute || q.Open {
		t.Errorf("the answered question %+v", q)
	}
	if q := r.Events[1]; q.Question != "And now?" || !q.Open || !q.End.IsZero() {
		t.Errorf("the open question %+v", q)
	}
	if e := r.Events[2]; e.Question != "Ship it?" || e.Text != "Yes" || e.Item != task.ID {
		t.Errorf("the decision %+v", e)
	}
	if e := r.Events[4]; e.Item != task.ID || e.Title != task.Title || e.Text != "" {
		t.Errorf("the failure %+v", e)
	}
}

func TestProgressShowsUpgradesWithTheirOutagesAndTheOthersAlone(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	t0 := *now
	change := UpgradeRun{UpgradeRecord: UpgradeRecord{Start: t0.Add(time.Hour), End: t0.Add(70 * time.Minute)}, After: sha('b'), Titles: []string{"Newer"}, Changes: 3}
	outage := func(tx *Tx, from, to time.Duration, upgrade time.Time) {
		o := Outage{Start: t0.Add(from), End: t0.Add(to), Upgrade: upgrade}
		tx.exec("INSERT INTO outages(start,data) VALUES(?,?)", o.Start.Format(timeLayout), tx.encode(o))
	}
	edit(t, s.Store, func(tx *Tx) {
		tx.exec("INSERT INTO upgrades(start,data) VALUES(?,?)", change.Start.Format(timeLayout), tx.encode(change))
		outage(tx, -48*time.Hour, -47*time.Hour, time.Time{}) // over before the period
		outage(tx, -time.Hour, 10*time.Minute, time.Time{})   // across its start
		outage(tx, 62*time.Minute, 64*time.Minute, change.Start)
		outage(tx, 2*time.Hour, 3*time.Hour, time.Time{})
	})
	*now = t0.Add(4 * time.Hour)
	r := reportFor(t, s, t0, time.Time{})
	if got := kindsOf(r); !slices.Equal(got, []string{ProgressServerDown, ProgressUpgrade, ProgressServerDown}) {
		t.Fatalf("events %q", got)
	}
	if e := r.Events[0]; !e.Earlier || !e.Headline || !e.At.Equal(t0.Add(-time.Hour)) || !e.End.Equal(t0.Add(10*time.Minute)) {
		t.Errorf("the outage across the start %+v", e)
	}
	if e := r.Events[1]; e.Down != 120 || !e.Headline || e.Upgrade == nil || !reflect.DeepEqual(*e.Upgrade, change) || !e.End.Equal(change.End) {
		t.Errorf("the upgrade %+v", e)
	}
	if e := r.Events[2]; e.Earlier || e.Open || e.End.Sub(e.At) != time.Hour {
		t.Errorf("the outage %+v", e)
	}
	// One still running at the period's end is open.
	if e := reportFor(t, s, t0.Add(100*time.Minute), t0.Add(150*time.Minute)).Events; len(e) != 1 || !e[0].Open || !e[0].End.IsZero() {
		t.Errorf("the running outage %+v", e)
	}
}

func TestProgressListsAHostsSpells(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	t0 := *now
	saw := func(minute int, u SlotUse) {
		t.Helper()
		*now = t0.Add(time.Duration(minute) * time.Minute)
		if u.Host, u.Slots = "mac", 2; s.SawSlots([]SlotUse{u}) != nil {
			t.Fatal("not recorded")
		}
	}
	saw(-10, SlotUse{Paused: true})
	saw(5, SlotUse{Limited: []string{"claude"}})
	saw(10, SlotUse{Unreachable: true}) // says nothing of the limit
	saw(20, SlotUse{Limited: []string{"claude", "codex"}})
	saw(30, SlotUse{Limited: []string{"codex"}})
	saw(40, SlotUse{Paused: true}) // an upgrade's hold
	saw(50, SlotUse{})
	edit(t, s.Store, func(tx *Tx) {
		recordRun(tx, UpgradeRecord{Start: t0.Add(39 * time.Minute), End: t0.Add(52 * time.Minute)}, nil)
	})
	*now = t0.Add(time.Hour)
	r := reportFor(t, s, t0, time.Time{})
	var got []string
	for _, e := range r.Events {
		if e.Kind == ProgressUpgrade {
			continue
		}
		line := e.Kind + " " + e.Harness + " " + e.At.Sub(t0).String() + "-" + e.End.Sub(t0).String()
		if e.Earlier {
			line += " earlier"
		}
		got = append(got, line)
	}
	want := []string{"host-paused  0s-5m0s earlier", "usage-limit claude 5m0s-30m0s", "host-unreachable  10m0s-20m0s", "usage-limit codex 20m0s-40m0s"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Sessions that died, moved or never ran, the counted events and the steps.
func TestProgressReadsThePeriodsSessions(t *testing.T) {
	t.Parallel()
	s, now := retentionClock(t)
	t0 := *now
	repo, plan := repoPlan(t, s)
	task := newTask(t, s, repo.ID, plan.ID)
	approve(t, s, plan)
	put := func(tx *Tx, id, host, reason string, from, to int, more func(*Attempt)) {
		at := Attempt{ID: id, Item: task.ID, Host: host, Harness: "claude", State: "ended", Reason: reason, Started: t0.Add(time.Duration(from) * time.Minute), Ended: t0.Add(time.Duration(to) * time.Minute)}
		if more != nil {
			more(&at)
		}
		tx.PutAttempt(at)
	}
	edit(t, s.Store, func(tx *Tx) {
		put(tx, "a900", "mac", "", -90, -60, nil) // over before the period
		put(tx, "a901", "mac", EndMoved, -30, 10, nil)
		put(tx, "a902", "devbox", EndRefused, 10, 12, nil)
		put(tx, "a903", "devbox", EndVanished, 12, 20, func(at *Attempt) { at.OOM, at.Window = true, "@1" })
		put(tx, "a906", "devbox", EndVanished, 21, 23, nil) // never launched
		put(tx, "a904", "devbox", "", 20, 0, func(at *Attempt) { at.State, at.Ended = "running", time.Time{} })
		put(tx, "a905", "devbox", "", 25, 0, func(at *Attempt) { at.State, at.Ended = "dispatching", time.Time{} })
		it := tx.item(task.ID)
		it.State, it.Attempt = "running", "a904"
		tx.PutItem(it)
		tx.AppendUpdate(op, Request{ID: task.ID}, KindStep, "Writing tests", t0.Add(15*time.Minute))
		tx.AppendUpdate(op, Request{ID: task.ID}, KindStep, "Fixing them", t0.Add(30*time.Minute))
		turn := tx.AppendUpdate(op, Request{ID: task.ID}, "merge-request", "Ready", t0.Add(32*time.Minute))
		tx.AppendUpdate(op, Request{ID: task.ID, ReplyTo: turn.ID}, MergeTurn, "Refresh", t0.Add(36*time.Minute))
		for i, end := range []int{-5, 28} {
			tx.PutReview(ReviewRound{ID: []string{"v1", "v2"}[i], Task: task.ID, Repo: repo.ID, Round: i + 1, Started: t0.Add(time.Duration(end-3) * time.Minute), Finished: t0.Add(time.Duration(end) * time.Minute)})
		}
		tx.PutIncident(Incident{ID: "i1", IncidentKey: IncidentKey{Class: "c"}, State: IncidentClosed, Closed: t0.Add(50 * time.Minute),
			Actions: []RecoveryAction{{Status: ActionVerified, Applied: t0.Add(5 * time.Minute)}, {Status: ActionSuperseded}, {Status: ActionVerified, Applied: t0.Add(-5 * time.Minute)}}})
	})
	*now = t0.Add(time.Hour)
	r := reportFor(t, s, t0, time.Time{})
	if want := (ProgressCounts{Reviews: 1, Retries: 1, Recoveries: 1}); r.Counts != want {
		t.Errorf("counts %+v, want %+v", r.Counts, want)
	}
	if got := kindsOf(r); !slices.Equal(got, []string{ProgressMoved, ProgressDied}) {
		t.Fatalf("events %q", got)
	}
	if e := r.Events[0]; e.Host != "mac" || e.Item != task.ID {
		t.Errorf("the move %+v", e)
	}
	if e := r.Events[1]; e.Host != "devbox" || e.Text != "out of memory" {
		t.Errorf("the death %+v", e)
	}
	if len(r.Hosts) != 2 || r.Hosts[0].Host != "devbox" || r.Hosts[1].Host != "mac" || len(r.Hosts[0].Rows) != 1 || len(r.Hosts[1].Rows) != 1 {
		t.Fatalf("hosts %+v", r.Hosts)
	}
	moved, on := r.Hosts[1].Rows[0].Sessions, r.Hosts[0].Rows[0].Sessions
	if len(moved) != 1 || moved[0].Attempt != "a901" || !moved[0].From.Equal(t0) || !moved[0].Started.Equal(t0.Add(-30*time.Minute)) || moved[0].Open {
		t.Errorf("the moved session %+v", moved)
	}
	if len(on) != 2 || on[0].Attempt != "a903" || on[1].Attempt != "a904" || !on[1].Open || !on[1].To.Equal(*now) {
		t.Fatalf("devbox's sessions %+v", on)
	}
	if len(on[0].Steps) != 1 || on[0].Steps[0].Text != "Writing tests" || len(on[1].Steps) != 1 {
		t.Errorf("steps %+v and %+v", on[0].Steps, on[1].Steps)
	}
	if !slices.ContainsFunc(on[1].Phases, func(p ProgressPhase) bool {
		return p.Phase == PhaseQueued && p.Waiting && p.To.Sub(p.From) == 4*time.Minute
	}) {
		t.Errorf("phases %+v", on[1].Phases)
	}
}
