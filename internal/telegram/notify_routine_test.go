package telegram

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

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

// A late round told while every message was on is edited while it lasts, and
// once it is over.
func TestARoundAlreadyToldIsStillEdited(t *testing.T) {
	t.Parallel()
	r := newRoundsLoop(t)
	r.now = r.now.Add(24 * time.Hour)
	r.pass()
	r.f.calledWith(t, "late, with every message on", 1, 0)
	notify(t, r.Loop, control.NotifyActions)
	if err := r.Service.RoundSeen(r.a.Attempt, "https://apps.example/s2", ""); err != nil {
		t.Fatal(err)
	}
	r.pass()
	r.f.calledWith(t, "its session moved", 1, 1)
	r.ready("Look", nil)
	r.pass()
	r.pass()
	r.f.calledWith(t, "ready", 2, 2)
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
	r.ask(message(3, 99, "/progress 7d"))
	got := r.f.told(t, "sendMessage")
	if last := got[len(got)-1].text; !strings.Contains(last, "taken for you") || strings.Contains(last, "Decided for you") || !strings.Contains(last, fmt.Sprint(first)) {
		t.Fatalf("progress asked for: %s", last)
	}
	r.ask(message(4, 99, "/progress 1h"))
	got = r.f.told(t, "sendMessage")
	if last := got[len(got)-1].text; strings.Contains(last, "Keep it?") {
		t.Errorf("seen, and listed again: %s", last)
	}
	r.ask(message(5, 99, "/progress 7d"))
	got = r.f.told(t, "sendMessage")
	if last := got[len(got)-1].text; !strings.Contains(last, "Decided for you on") {
		t.Errorf("seen, and gone from what happened: %s", last)
	}

	r.set("progress_times", "none")
	second := r.decide("Drop it?", "yes", "revert")
	r.at(10, 9, 30)
	r.digests()
	r.set("progress_times", "09:00")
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

// The first report once routine is on again covers no time passed over.
func TestAReportPassedOverIsNotToldLater(t *testing.T) {
	t.Parallel()
	r := newReportRig(t, "09:00")
	r.happens("First")
	r.at(7, 9, 0)
	n := r.expect("every message on", 0, "First")
	r.set("notifications", control.NotifyActions)
	r.at(8, 8, 0)
	r.happens("Passed")
	r.at(8, 9, 0)
	n = r.expect("passed over", n)
	r.set("notifications", control.NotifyAll)
	r.at(8, 12, 0)
	r.happens("Told")
	r.at(9, 9, 0)
	n = r.expect("the next day", n, "Told")
	if sent := r.f.told(t, "sendMessage"); strings.Contains(sent[n-1].text, "Passed") {
		t.Errorf("replayed: %s", sent[n-1].text)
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
	// Until both arrive, none is seen.
	r.f.mu.Lock()
	calls := 0
	r.f.onCall = func(string, map[string]any) {
		if calls++; calls == 2 {
			r.f.failures["sendMessage"] = 1
		}
	}
	r.f.mu.Unlock()
	ask, _ := r.l.reportAsked(message(1, 99, "/progress 1h"), r.now)
	if err := r.l.answerReport(t.Context(), ask, r.now); err == nil {
		t.Fatal("a failed second message was not reported")
	}
	sent := r.f.count("sendMessage")
	r.ask(message(2, 99, "/progress 1h"))
	got := r.f.told(t, "sendMessage")[sent:]
	if len(got) != 2 || strings.Contains(got[0].text, "Question 3") || !strings.Contains(got[1].text, "taken for you") {
		t.Fatalf("%d messages: %+v", len(got), got)
	}
	r.ask(message(3, 99, "/progress 1h"))
	if n := r.f.count("sendMessage") - sent; n != 3 {
		t.Errorf("the decisions were sent again: %d messages", n)
	}
}

// With every message on the digest tells decisions, so a report asked for does
// not, and leaves them to it.
func TestADigestKeepsItsDecisionsFromReportsAskedFor(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t)
	r.at(7, 10, 0)
	r.decide("Keep it?", "no", "revert")
	r.ask(message(1, 99, "/status"))
	r.ask(message(2, 99, "/progress 1h"))
	for _, m := range r.f.told(t, "sendMessage") {
		if strings.Contains(m.text, "taken for you") {
			t.Errorf("told: %s", m.text)
		}
	}
	r.at(8, 9, 0)
	if got := r.digests(); len(got) != 1 || !strings.Contains(got[0], "Keep it?") {
		t.Errorf("the digest: %q", got)
	}
}
