package telegram

import (
	"fmt"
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
// on.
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
	holds(shared(task), blocked(another(t, l, task, "Third")))
	pass(t, l, instant)
	f.calledWith(t, "another cause", 2, 1)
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
}

// A question about one item of a shared cause tells it, in place of an alert,
// and comes silently when the alert rang before it.
func TestAQuestionCoversItsSharedCause(t *testing.T) {
	t.Parallel()
	for _, alertedFirst := range []bool{false, true} {
		l, f, task, _ := stuckLoop(t)
		notify(t, l, control.NotifyActions)
		plan, second := command(t, l.Service, control.Request{Op: "get", ID: task}).Item.Plan, another(t, l, task, "Second")
		refused := func(question int) {
			t.Helper()
			if err := l.Service.Store.Write(t.Context(), func(tx *control.Tx) error {
				since := instant.Add(-time.Hour)
				tx.PutHost("box", control.HostRecord{Refusals: map[string]control.RefusedAsk{"h": {Items: map[string]control.RefusedWait{
					task: {Since: since, Question: question}, second: {Since: since}}}}})
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		if alertedFirst {
			refused(0)
			pass(t, l, instant)
			f.calledWith(t, "the alert", 1, 0)
		}
		refused(command(t, l.Service, control.Request{Op: "ask", ID: plan, Body: "Stop them?"}).Updates[0].ID)
		pass(t, l, instant)
		pass(t, l, instant)
		got := f.told(t, "sendMessage")
		if last := got[len(got)-1]; !strings.Contains(last.text, "Stop them?") || last.silent != alertedFirst || len(got) != map[bool]int{false: 1, true: 2}[alertedFirst] {
			t.Errorf("alerted first %v: %+v", alertedFirst, got)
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

// With routine off a plan's messages are passed over, not kept back: turning
// them on tells only what happens next.
func TestPlansPassedOverAreNotReplayed(t *testing.T) {
	t.Parallel()
	p := newFollowed(t)
	p.settings("plan_messages", "task")
	p.pass()
	p.settings("notifications", control.NotifyActions)
	p.start(p.tasks[0], "box")
	p.finish(p.tasks[0], "Did it")
	p.pass()
	p.restart()
	p.settings("notifications", control.NotifyAll)
	p.pass()
	p.f.calledWith(t, "the first task, while off", 0, 0)
	p.start(p.tasks[1], "box")
	p.pass()
	p.f.calledWith(t, "the second, while on", 1, 0)
}

// A plan message sent before goes on being edited, without a sound.
func TestAStandingPlanMessageIsStillEdited(t *testing.T) {
	t.Parallel()
	p := newFollowed(t)
	p.start(p.tasks[0], "box")
	p.pass()
	p.f.calledWith(t, "every message on", 1, 0)
	p.settings("notifications", control.NotifyActions)
	p.finish(p.tasks[0], "Did it")
	p.pass()
	p.pass()
	p.f.calledWith(t, "routine off", 1, 1)
	for _, id := range p.tasks[1:] {
		p.finish(id, "Did it")
	}
	p.finish(p.plan, "All of it")
	p.pass()
	p.f.calledWith(t, "the plan done", 1, 2)
	if left := p.records(); len(left) != 0 {
		t.Errorf("records kept: %+v", left)
	}
}

// Rounds that need the operator still come, and the rest do not.
func TestOnlyARoundThatNeedsTheOperatorIsSent(t *testing.T) {
	t.Parallel()
	r := newRoundsLoop(t)
	notify(t, r.Loop, control.NotifyActions)
	r.now = r.now.Add(24 * time.Hour)
	r.pass()
	r.f.calledWith(t, "late, with a session at work", 0, 0)
	r.ready("Look", nil)
	r.pass()
	r.f.calledWith(t, "ready", 1, 0)
	r.next()
	r.pass()
	r.f.calledWith(t, "over", 1, 1)
}

// Reports due with routine off are passed over, and the decisions wait, unseen,
// for a progress report asked for or for the digest once it is on again.
func TestDecisionsWaitForAReportWhileRoutineIsOff(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	r.set("notifications", control.NotifyActions)
	r.set("progress_times", "09:00")
	r.set("status_times", "09:00")
	r.at(7, 8, 0)
	r.digests()
	first := r.decide("Keep it?", "no", "revert")
	for day := 7; day < 10; day++ {
		r.at(day, 9, 30)
		r.digests()
	}
	r.f.calledWith(t, "three mornings", 0, 0)

	r.ask(message(1, 99, "/status"))
	if got := r.f.told(t, "sendMessage"); len(got) != 1 || !strings.Contains(got[0].text, "1 decision taken for you: /progress lists") {
		t.Fatalf("status: %+v", got)
	}
	r.f.setFailures("sendMessage", 1)
	ask, _ := r.l.reportAsked(message(2, 99, "/progress 1h"), r.now)
	if err := r.l.answerReport(t.Context(), ask, r.now); err == nil {
		t.Fatal("a failed answer was not reported")
	}
	r.ask(message(3, 99, "/progress 1h"))
	got := r.f.told(t, "sendMessage")
	if last := got[len(got)-1].text; strings.Count(last, "Keep it?") != 1 || !strings.Contains(last, fmt.Sprint(first)) {
		t.Fatalf("progress asked for: %s", last)
	}
	r.ask(message(4, 99, "/progress 1h"))
	got = r.f.told(t, "sendMessage")
	if last := got[len(got)-1].text; strings.Contains(last, "Keep it?") {
		t.Errorf("seen, and listed again: %s", last)
	}

	r.set("progress_times", "none")
	r.set("status_times", "none")
	second := r.decide("Drop it?", "yes", "revert")
	r.at(10, 9, 30)
	r.digests()
	sent := r.f.count("sendMessage")
	r.set("notifications", control.NotifyAll)
	r.digests()
	if r.f.count("sendMessage") != sent {
		t.Fatal("turning routine on replayed what was passed over")
	}
	r.at(11, 9, 30)
	digests := r.digests()
	if last := digests[len(digests)-1]; !strings.Contains(last, fmt.Sprint(second)) || strings.Contains(last, "Keep it?") {
		t.Errorf("the next digest: %s", last)
	}
}

// Decisions too long for the report come in a message of their own.
func TestManyUnseenDecisionsTakeASecondMessage(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	r.set("notifications", control.NotifyActions)
	for i := range 15 {
		r.decide(fmt.Sprintf("Question %d %s?", i, strings.Repeat("long ", 60)), "yes", "revert")
	}
	r.ask(message(1, 99, "/progress 1h"))
	got := r.f.told(t, "sendMessage")
	if len(got) != 2 || strings.Contains(got[0].text, "Question 3") || !strings.Contains(got[1].text, "taken for you") {
		t.Fatalf("%d messages: %+v", len(got), got)
	}
	r.ask(message(2, 99, "/progress 1h"))
	if n := r.f.count("sendMessage"); n != 3 {
		t.Errorf("the decisions were sent again: %d messages", n)
	}
}
