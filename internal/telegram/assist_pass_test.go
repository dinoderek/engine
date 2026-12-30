package telegram

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// What gets stuck while a pass sends a question rings in that pass with its
// button, as an alert's sound comes only once.
func TestAnAlertRingsWithItsButton(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	r.holds()
	r.pass()
	ask(t, r.l, command(t, r.l.Service, control.Request{Op: "get", ID: r.task}).Item.Plan)
	r.f.mu.Lock()
	r.f.onCall = func(method string, body map[string]any) {
		if text, _ := body["text"].(string); method == "sendMessage" && strings.Contains(text, "❓") {
			r.holds(control.Cause{Item: r.task, Reason: control.StuckRecovery, Key: "r", Since: instant, Text: "Recovery gave up.", Next: "engine recovery status"})
		}
	}
	r.f.mu.Unlock()
	r.pass()
	r.reads("the question", 12, "yes, no, "+startText)
	r.reads("what got stuck meanwhile", 13, startText, "Stuck")
	r.f.calledWith(t, "in one pass", 3, 1)
}

// A problem that ends or begins while a pass looks is told and offered as of one
// moment: its button never goes in an edit of its own, nor comes late.
func TestAPassTellsAndOffersAsOfOneMoment(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	r.pass()
	// Recording the problems reads the clock with its own read under way, so what
	// changes then is news to the read that follows. A pass records them twice,
	// the second time for the alerts.
	at := func(nth int, change func()) {
		asked := 0
		r.l.Service.Now = func() time.Time {
			if asked++; asked == nth {
				change()
			}
			return instant
		}
	}
	at(2, func() { r.holds() })
	r.pass()
	r.reads("over", theAlert, "", "No longer stuck")
	r.f.calledWith(t, "one edit says so", 1, 1)

	r.pass() // records that it is over
	at(1, func() { r.holds(blocked(r.task)) })
	reads := 0
	unsaved, err := r.l.look(t.Context(), instant, func(*control.Tx) error { reads++; return nil })
	r.ok(errors.Join(unsaved, err))
	if got := r.l.offers.alerts[r.task+"/blocked"]; reads != 2 || got == noOffer {
		t.Errorf("a problem that began after they were recorded: %d reads, offers %+v", reads, got)
	}
}
