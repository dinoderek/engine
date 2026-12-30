package telegram

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

func initiativeStatus() control.StatusReport {
	in := &control.InitiativeRef{ID: "n9", Name: "eng-goal-n9", Title: "Reach <the> goal"}
	session := []control.SummarySession{{ID: "t3", Host: "mac", Observed: "working", Title: "One", Started: reportTo.Add(-time.Hour)}}
	return control.StatusReport{At: reportTo, HostsAt: reportTo,
		Waiting: []control.WaitingRound{{Initiative: *in, Kind: control.RoundInvites, Since: reportTo.Add(-3 * time.Hour), Text: "The next step is ready: Pick one"}},
		Running: []control.SummaryPlan{{Name: "eng-p2", Title: "Build", Total: 2, Initiative: in, Sessions: session}, {Name: "eng-p3", Title: "Alone", Total: 1}, {Name: "eng-p4", Title: "Test", Total: 1, Initiative: in}}}
}

// A round that waits stands under its own heading, never under Stuck, in the
// answer to /status and in the pinned message, which shows no age.
func TestTheStatusShowsRoundsThatWaitAndGroupsPlans(t *testing.T) {
	t.Parallel()
	const running = "<b>Running</b>\n<i>Initiative eng-goal-n9 · Reach &lt;the&gt; goal</i>\n    <b>eng-p2</b> 0 of 2 · Build\n"
	asked := statusMessage(statusReport{StatusReport: initiativeStatus()}, "https://dash.test", time.UTC)
	pinned := statusText(statusReport{StatusReport: initiativeStatus()}, "https://dash.test", "", false)
	for text, waits := range map[string]string{asked: "Pick one · 3 h", pinned: "Pick one\n"} {
		balanced(t, text)
		for _, want := range []string{"0 stuck · 1 waiting for you", "<b>Waiting for you</b>\neng-goal-n9 Reach &lt;the&gt; goal · The next step is ready: " + waits, running, "    <b>eng-p4</b> 0 of 1 · Test\n<b>eng-p3</b> 0 of 1 · Alone"} {
			if !strings.Contains(text, want) {
				t.Errorf("no %q in\n%s", want, text)
			}
		}
		if strings.Contains(text, "<b>Stuck</b>") {
			t.Errorf("it shows stuck work:\n%s", text)
		}
	}
}

// However long, the report still says that a round waits.
func TestALongStatusStillNamesTheRoundsThatWait(t *testing.T) {
	t.Parallel()
	r := busyStatus(60)
	r.Waiting = initiativeStatus().Waiting
	for i := range r.Running {
		r.Running[i].Initiative = &control.InitiativeRef{ID: fmt.Sprintf("n%d", i%2), Name: "eng-n", Title: strings.Repeat("long ", 50)}
	}
	text := statusMessage(statusReport{StatusReport: r}, "", time.UTC)
	balanced(t, text)
	if !strings.Contains(text, "<b>Waiting for you</b>\neng-goal-n9") {
		t.Errorf("it folded the round away:\n%s", text)
	}
}

func TestProgressGroupsAnInitiativesPlans(t *testing.T) {
	t.Parallel()
	in := initiativeStatus().Running[0].Initiative
	task := func(name string) []control.ProgressTask { return []control.ProgressTask{{Name: name, Title: "Do it"}} }
	r := control.ProgressReport{From: reportTo.Add(-time.Hour), To: reportTo, Delivered: []control.ProgressRepo{{Title: "Demo", Work: []control.ProgressWork{
		{Name: "eng-p2", Title: "Build", Completed: reportTo, Initiative: in, Tasks: task("eng-t3")},
		{Name: "eng-p3", Title: "Alone", Total: 2, Done: 1, OnMain: true, Tasks: task("eng-t4")},
		{Name: "eng-p4", Title: "Fix", OneShot: true, Completed: reportTo, Initiative: in, Tasks: task("eng-t5")},
	}}}}
	text := join(progressSections(r, "https://dash.test", time.UTC))
	balanced(t, text)
	want := "<i>Demo</i>\n<i>Initiative eng-goal-n9 · Reach &lt;the&gt; goal</i>\n    ✓ eng-p2 Build\n        ✓ eng-t3 Do it\n    ✓ eng-t5 Do it\n… eng-p3 Alone: 1 of 2\n    ✓ eng-t4 Do it"
	if !strings.Contains(text, want) {
		t.Errorf("no\n%s\n\nin\n%s", want, text)
	}
}
