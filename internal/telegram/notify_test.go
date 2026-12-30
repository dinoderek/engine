package telegram

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// notify turns the routine messages on or off.
func notify(t *testing.T, l *Loop, value string) {
	t.Helper()
	command(t, l.Service, control.Request{Op: control.OpReportSettingsChange, ReportSettings: map[string]string{"notifications": value}})
}

// another adds a task to task's plan, and is its ID.
func another(t *testing.T, l *Loop, task, title string) string {
	t.Helper()
	it := command(t, l.Service, control.Request{Op: "get", ID: task}).Item
	return command(t, l.Service, control.Request{Op: "create", Item: control.Item{Kind: "task", Repo: it.Repo, Plan: it.Plan, Title: title, Body: "## Outcome\nWorks"}}).Item.ID
}

// shared is a cause of task that is the same one on each task that has it.
func shared(task string) control.Cause {
	c := blocked(task)
	c.Shared = "fleet"
	return c
}

func said(calls []told) []string {
	var out []string
	for _, c := range calls {
		text := strings.TrimSuffix(c.text, "\n\nhttps://dashboard.test")
		if !c.silent {
			text = "♪ " + text
		}
		out = append(out, text)
	}
	return out
}

// Each kind of message, with only what needs the operator and with every one.
// A question, a request for a link and an answer to a command always go out.
func TestWhatEachSettingSends(t *testing.T) {
	t.Parallel()
	reason := func(reason string) func(*testing.T, *followedPlan) {
		return func(t *testing.T, p *followedPlan) {
			cause := control.Cause{Item: p.tasks[0], Reason: reason, Key: "k", Since: instant.Add(-time.Hour), Text: "It stands still.", Next: "engine attach"}
			p.start(p.tasks[0], "box")
			cause.Attempt = "a-" + p.tasks[0]
			if err := p.l.Service.SawCauses(p.plan, []control.Cause{cause}); err != nil {
				t.Fatal(err)
			}
			p.pass()
		}
	}
	for name, tc := range map[string]struct {
		do           func(*testing.T, *followedPlan)
		actions, all int
	}{
		"a question": {func(t *testing.T, p *followedPlan) {
			p.settings("plan_messages", "off")
			command(t, p.l.Service, control.Request{Op: "ask", ID: p.plan, Body: "Which?"})
			p.pass()
		}, 1, 1},
		"failed":            {reason(control.StuckFailed), 1, 2},
		"recovery gave up":  {reason(control.StuckRecovery), 1, 2},
		"blocked":           {reason(control.StuckBlocked), 1, 2},
		"waiting":           {reason(control.StuckWaiting), 1, 2},
		"quiet":             {reason(control.StuckQuiet), 1, 2},
		"refused":           {reason(control.StuckRefused), 1, 2},
		"a broken branch":   {reason(control.StuckBranch), 1, 2},
		"a plan's progress": {func(_ *testing.T, p *followedPlan) { p.pass(); p.start(p.tasks[0], "box"); p.pass() }, 0, 1},
		"a task's start and finish": {func(_ *testing.T, p *followedPlan) {
			p.settings("plan_messages", "task")
			p.pass()
			p.start(p.tasks[0], "box")
			p.pass()
			p.finish(p.tasks[0], "Did it")
			p.pass()
		}, 0, 2},
		"a plan's completion": {func(_ *testing.T, p *followedPlan) {
			p.settings("plan_messages", "off")
			p.pass()
			for _, id := range p.tasks {
				p.finish(id, "Did it")
			}
			p.finish(p.plan, "All of it")
			p.pass()
		}, 0, 1},
	} {
		for value, want := range map[string]int{control.NotifyActions: tc.actions, control.NotifyAll: tc.all} {
			t.Run(name+"/"+value, func(t *testing.T) {
				t.Parallel()
				p := newFollowed(t)
				p.settings("pinned_status", "off")
				p.settings("progress_times", "none")
				p.settings("notifications", value)
				tc.do(t, p)
				if got := said(p.f.told(t, "sendMessage")); len(got) != want {
					t.Errorf("sent %q, want %d", got, want)
				}
			})
		}
	}
}

// Reports at the times set before the setting existed go only with every message
// on, and one passed over is not sent once it is.
func TestSchedulesGoOnlyWithEveryMessageOn(t *testing.T) {
	t.Parallel()
	for _, key := range []string{"progress_times", "status_times"} {
		for value, want := range map[string]int{control.NotifyActions: 0, control.NotifyAll: 1} {
			r := newDigestRig(t)
			r.set("notifications", value)
			r.set(key, "08:00")
			change(t, r.l, func(tx *control.Tx) {
				it, _ := tx.Item(r.plan)
				it.State, it.Coordinating = "planned", true
				tx.PutItem(it)
			})
			ask(t, r.l, r.plan)
			r.reports()
			r.happens("One")
			r.at(8, 8, 0)
			if got := r.reports(); len(got) != want {
				t.Errorf("%s with %s: sent %q, want %d", key, value, said(got), want)
			}
			r.set("notifications", control.NotifyAll)
			if got := r.reports(); len(got) != want {
				t.Errorf("%s after %s: sent %q, want %d", key, value, said(got), want)
			}
		}
	}
}

// One proven cause is one alert: it names what it holds, is edited as that
// changes, and rings no more for an item that joins it.
func TestASharedCauseIsOneAlert(t *testing.T) {
	t.Parallel()
	l, f, task, holds := stuckLoop(t)
	notify(t, l, control.NotifyActions)
	second := another(t, l, task, "Second")
	holds(shared(task), shared(second))
	pass(t, l, instant)
	pass(t, l, instant.Add(time.Minute))
	f.calledWith(t, "two on one cause", 1, 0)
	want := "⚠️ Stuck: blocked · 2 items, one cause\nNo host is <able> to run it.\n\nHeld up: b-" + task + " Task, b-" + second + " Second\n\nNext: engine task move " + task
	if got := said(f.told(t, "sendMessage")); got[0] != "♪ "+want {
		t.Fatalf("alert\n%s\nwant\n%s", got[0], want)
	}
	holds(shared(task), shared(second), shared(another(t, l, task, "Third")))
	pass(t, l, instant.Add(2*time.Minute))
	f.calledWith(t, "a third", 1, 1)
	holds(shared(second))
	pass(t, l, instant.Add(3*time.Minute))
	f.calledWith(t, "down to one", 1, 2)
	if got := f.told(t, "editMessageText")[1].text; !strings.HasPrefix(got, "⚠️ Stuck: blocked · b-"+second+" Second\n") || strings.Contains(got, "Held up") {
		t.Errorf("one left: %s", got)
	}
	holds()
	pass(t, l, instant.Add(4*time.Minute))
	holds(shared(task))
	pass(t, l, instant.Add(5*time.Minute))
	f.calledWith(t, "cleared, and back within the damping", 1, 3)
	pass(t, l, instant.Add(5*time.Minute+realert))
	f.calledWith(t, "back for good", 2, 3)
}

// An entry that rang alone and turns out to share a cause does not ring again,
// through a restart, and nor does the change of the setting either way.
func TestNoAlertIsReplayed(t *testing.T) {
	t.Parallel()
	l, f, task, holds := stuckLoop(t)
	second := another(t, l, task, "Second")
	holds(shared(task), shared(second))
	pass(t, l, instant)
	f.calledWith(t, "every message on", 2, 0)
	notify(t, l, control.NotifyActions)
	pass(t, l, instant)
	pass(t, l, instant)
	f.calledWith(t, "routine off: one message takes the cause", 2, 1)
	restarted := (&followedPlan{T: t, l: l, f: f})
	restarted.restart()
	pass(t, l, instant)
	f.calledWith(t, "restarted", 2, 1)
	notify(t, l, control.NotifyAll)
	pass(t, l, instant)
	pass(t, l, instant)
	f.calledWith(t, "every message on again", 2, 1)
	holds()
	pass(t, l, instant)
	pass(t, l, instant)
	f.calledWith(t, "both messages end", 2, 3)
}

// A shared cause first told with routine off leaves no entry of its own to
// ring when every message is on.
func TestACauseToldIsNotToldAgainByEntry(t *testing.T) {
	t.Parallel()
	l, f, task, holds := stuckLoop(t)
	notify(t, l, control.NotifyActions)
	holds(shared(task), shared(another(t, l, task, "Second")))
	pass(t, l, instant)
	notify(t, l, control.NotifyAll)
	pass(t, l, instant)
	f.calledWith(t, "every message on", 1, 0)
	joined := another(t, l, task, "Third")
	holds(shared(task), shared(joined))
	pass(t, l, instant)
	pass(t, l, instant)
	f.calledWith(t, "another item on that cause", 1, 1)
	holds(shared(task), blocked(joined))
	pass(t, l, instant)
	f.calledWith(t, "another cause", 2, 2)
}

// A repair after the setting changed rings for none of the items that the alert
// told of, though recovery closes what it gave up on after the cause ends.
func TestARepairAfterTheSettingChangedRingsForNone(t *testing.T) {
	t.Parallel()
	l, f, task, holds := stuckLoop(t)
	notify(t, l, control.NotifyActions)
	other := another(t, l, task, "Second")
	signedOut := func(id string) control.Cause {
		c := blocked(id)
		c.Ways = []string{"signed-out/devbox/h"}
		return c
	}
	holds(signedOut(task), signedOut(other))
	if err := l.Service.Store.Write(t.Context(), func(tx *control.Tx) error {
		for i, id := range []string{task, other} {
			tx.PutIncident(control.Incident{ID: "i" + strconv.Itoa(i+1), IncidentKey: control.IncidentKey{Class: "dispatch", Cause: "start-held", Target: id}, Escalated: instant, Escalation: "the budget is spent"})
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	pass(t, l, instant)
	notify(t, l, control.NotifyAll)
	pass(t, l, instant)
	f.calledWith(t, "every message on", 1, 0)
	holds()
	pass(t, l, instant)
	f.calledWith(t, "repaired", 1, 1)
}

// A task that one shared cause held and then another is told of both: the alert
// on the first is no word of the second to the tasks that only it holds.
func TestAnotherSharedCauseRings(t *testing.T) {
	t.Parallel()
	l, f, task, holds := stuckLoop(t)
	notify(t, l, control.NotifyActions)
	needs := func(item, way string) control.Cause {
		c := blocked(item)
		c.Ways, c.Text = []string{way}, "It needs "+way+"."
		return c
	}
	second := another(t, l, task, "Second")
	holds(needs(task, "a sign-in"))
	pass(t, l, instant)
	holds(needs(task, "a binary"), needs(second, "a binary"))
	pass(t, l, instant)
	pass(t, l, instant)
	f.calledWith(t, "another cause", 2, 1)
	if got := f.told(t, "sendMessage")[1]; got.silent || !strings.Contains(got.text, "2 items, one cause") || !strings.Contains(got.text, "a binary") {
		t.Errorf("told %+v", got)
	}
}

// What waits only on a failed task is in that task's alert.
func TestADependentIsToldByItsCause(t *testing.T) {
	t.Parallel()
	l, f, task, _ := stuckLoop(t)
	notify(t, l, control.NotifyActions)
	it := command(t, l.Service, control.Request{Op: "get", ID: task}).Item
	plan := it.Plan
	held := command(t, l.Service, control.Request{Op: "create", Item: control.Item{Kind: "plan", Repo: it.Repo, Title: "Held", Body: "Later"}}).Item.ID
	if err := l.Service.Store.Write(t.Context(), func(tx *control.Tx) error {
		it, _ := tx.Item(task)
		it.State = "failed"
		tx.PutItem(it)
		it, _ = tx.Item(held)
		it.State, it.After, it.AfterNotice, it.AfterSince = "planned", []string{plan}, "n", instant.Add(-time.Hour)
		tx.PutItem(it)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	pass(t, l, instant)
	got := said(f.told(t, "sendMessage"))
	if len(got) != 1 || !strings.Contains(got[0], "Stuck: failed · b-"+task) || !strings.Contains(got[0], "Also held up: b-"+held+" Held") {
		t.Errorf("sent %q", got)
	}
	notify(t, l, control.NotifyAll)
	pass(t, l, instant)
	pass(t, l, instant)
	f.calledWith(t, "every message on", 1, 0)
}

// A failure that stops an item already told of rings, and takes no message from
// it: neither what waits on the failure nor an entry with an alert of its own.
func TestACauseTakesNoMessageOfWhatWaitsOnIt(t *testing.T) {
	t.Parallel()
	l := &Loop{}
	sent := map[string]control.StuckAlert{"t2/blocked": {ID: "t2/blocked"}, "t1/failed": {ID: "t1/failed"}}
	due := []alarm{{id: "cause/x", covers: []string{"t2/blocked", "t1/failed"}, own: []string{"t1/failed"}}, {id: "t1/failed"}}
	if err := l.takeOver(t.Context(), sent, due); err != nil || len(sent) != 2 {
		t.Errorf("taken over: %+v, %v", sent, err)
	}
}

// A question about the items of a shared cause tells it, in place of an alert,
// and comes silently when the alert rang before it. An item it leaves out rings.
func TestAQuestionCoversItsSharedCause(t *testing.T) {
	t.Parallel()
	for _, alertedFirst := range []bool{false, true} {
		l, f, task, _ := stuckLoop(t)
		notify(t, l, control.NotifyActions)
		plan, second := command(t, l.Service, control.Request{Op: "get", ID: task}).Item.Plan, another(t, l, task, "Second")
		refused := func(question, seconds int) {
			t.Helper()
			if err := l.Service.Store.Write(t.Context(), func(tx *control.Tx) error {
				since := instant.Add(-time.Hour)
				tx.PutHost("box", control.HostRecord{Refusals: map[string]control.RefusedAsk{"h": {Items: map[string]control.RefusedWait{
					task: {Since: since, Question: question}, second: {Since: since, Question: seconds}}}}})
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		if alertedFirst {
			refused(0, 0)
			pass(t, l, instant)
			f.calledWith(t, "the alert", 1, 0)
		}
		q := command(t, l.Service, control.Request{Op: "ask", ID: plan, Body: "Stop them?"}).Updates[0].ID
		refused(q, q)
		pass(t, l, instant)
		pass(t, l, instant)
		got := f.told(t, "sendMessage")
		if last := got[len(got)-1]; !strings.Contains(last.text, "Stop them?") || last.silent != alertedFirst || len(got) != map[bool]int{false: 1, true: 2}[alertedFirst] {
			t.Errorf("alerted first %v: %+v", alertedFirst, got)
		}
		if alertedFirst {
			continue
		}
		refused(q, 0)
		pass(t, l, instant)
		pass(t, l, instant)
		if got = f.told(t, "sendMessage"); len(got) != 2 || got[1].silent || !strings.Contains(got[1].text, "Second") {
			t.Errorf("one the question leaves out: %+v", got)
		}
	}
}

// What the operator chose to wait on, or a question covers, is owed no alert
// with routine off; with it on, the first comes silently.
func TestAnAnsweredCauseIsOwedNoAlertWithRoutineOff(t *testing.T) {
	t.Parallel()
	stuck := []control.Stuck{{ID: "t1/refused", Item: "t1", Reason: control.StuckRefused, Answered: true}, {ID: "t2/refused", Item: "t2", Reason: control.StuckRefused, Question: 7}}
	for _, routine := range []bool{false, true} {
		_, due := readAlarms(stuck, routine, "")
		if len(due) != 2 || due[0].owed != routine || due[0].silent != routine || due[1].owed {
			t.Errorf("routine %v: %+v", routine, due)
		}
	}
}

// Quiet hours silence an alert on a cause too.
func TestQuietHoursSilenceAnAlertWithRoutineOff(t *testing.T) {
	t.Parallel()
	l, f, task, holds := stuckLoop(t)
	notify(t, l, control.NotifyActions)
	command(t, l.Service, control.Request{Op: control.OpReportSettingsChange, ReportSettings: map[string]string{"quiet": "00:00-23:59"}})
	holds(shared(task), shared(another(t, l, task, "Second")))
	pass(t, l, instant)
	if got := f.told(t, "sendMessage"); len(got) != 1 || !got[0].silent {
		t.Errorf("in quiet hours: %+v", got)
	}
}

// A send that fails is tried again, and its cause rings once.
func TestAFailedAlertOnACauseIsRetried(t *testing.T) {
	t.Parallel()
	l, f, task, holds := stuckLoop(t)
	notify(t, l, control.NotifyActions)
	holds(shared(task), shared(another(t, l, task, "Second")))
	f.code = 429
	f.setFailures("sendMessage", 1)
	if err := l.Pass(t.Context(), instant); err == nil {
		t.Fatal("a failed send was not reported")
	}
	pass(t, l, instant)
	pass(t, l, instant)
	f.calledWith(t, "after a failed send", 2, 0)
}

// A failure that comes on top of a standing alert rings: recovery giving up on
// the item, and a cause of the whole fleet.
func TestAWorseCauseRingsBesideAStandingAlert(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		worse control.Cause
		rings string
	}{
		"recovery gave up": {control.Cause{Reason: control.StuckRecovery, Key: "r", Text: "Recovery gave up.", Next: "engine recovery status"}, "Stuck: recovery"},
		"the fleet fails":  {control.Cause{Reason: control.StuckBlocked, Key: "f", Shared: "scheduler", Text: "Every pass fails.", Next: "engine server status"}, "Next: engine server status"},
	} {
		l, f, task, holds := stuckLoop(t)
		notify(t, l, control.NotifyActions)
		holds(blocked(task))
		pass(t, l, instant)
		tc.worse.Item, tc.worse.Since = task, instant
		holds(blocked(task), tc.worse)
		pass(t, l, instant)
		pass(t, l, instant)
		got := said(f.told(t, "sendMessage"))
		if len(got) != 2 || !strings.HasPrefix(got[1], "♪ ") || !strings.Contains(got[1], tc.rings) {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestAnAlertSaysWhatRecoveryTriedAndNamesAFewItems(t *testing.T) {
	t.Parallel()
	a := control.Alert{ID: "cause/x"}
	for i := range heldNames + 2 {
		a.Entries = append(a.Entries, control.Stuck{Item: fmt.Sprintf("t%d", i), Name: fmt.Sprintf("n%d", i), Reason: control.StuckRecovery, Text: "Gave up.", Tried: "1 diagnosis, <restart>", Next: "engine recovery status"})
	}
	got := alertMessage(a, "")
	balanced(t, got)
	for _, want := range []string{"12 items, one cause", "n9, and 2 more", "<b>Recovery tried:</b> 1 diagnosis, &lt;restart&gt;", "Next: <code>engine recovery status</code>"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
}
