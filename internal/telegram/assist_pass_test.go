package telegram

import (
	"database/sql"
	"errors"
	"path/filepath"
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

// at has change happen as the problems are recorded for the nth time from now.
// That reads the clock with its own read under way, so what changes then is
// news to the read that follows.
func (r *assistRig) at(nth int, change func()) {
	asked := 0
	r.l.Service.Now = func() time.Time {
		if asked++; asked == nth {
			change()
		}
		return instant
	}
}

// A problem that ends or begins while a pass looks is told and offered as of one
// moment: its button never goes in an edit of its own, nor comes late.
func TestAPassTellsAndOffersAsOfOneMoment(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	r.pass()
	// A pass records the problems twice, the second time for the alerts.
	r.at(2, func() { r.holds() })
	r.pass()
	r.reads("over", theAlert, "", "No longer stuck")
	r.f.calledWith(t, "one edit says so", 1, 1)

	r.pass() // records that it is over
	r.at(1, func() { r.holds(blocked(r.task)) })
	reads := 0
	unsaved, err := r.l.look(t.Context(), instant, func(*control.Tx) error { reads++; return nil })
	r.ok(errors.Join(unsaved, err))
	if got := r.l.offers.alerts[r.task+"/blocked"]; reads != 2 || got == noOffer {
		t.Errorf("a problem that began after they were recorded: %d reads, offers %+v", reads, got)
	}
}

// A question answered while a pass looks shows its answer in one edit, which
// takes its buttons.
func TestAQuestionAnsweredWhileAPassLooksIsEditedOnce(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	q := ask(t, r.l, command(t, r.l.Service, control.Request{Op: "get", ID: r.task}).Item.Plan)
	r.pass()
	r.reads("asked", 12, "yes, no, "+startText)
	edits := len(r.f.calls["editMessageText"])
	r.at(1, func() { command(t, r.l.Service, control.Request{Op: "resolve", ReplyTo: q.ID, Body: "yes"}) })
	r.pass()
	r.reads("answered", 12, "", "Answered: yes")
	r.f.calledWith(t, "one edit says so", 2, edits+1)
	if n := len(r.f.calls["editMessageReplyMarkup"]); n != 0 {
		t.Errorf("%d edits of the buttons alone", n)
	}
}

// While the store takes no record of the problems, all is told without the
// button, the pass reports the failure, and a later one adds the button.
func TestWhatCannotBeOfferedYetIsStillTold(t *testing.T) {
	t.Parallel()
	r := newAssistRig(t, control.NotifyActions)
	r.holds()
	r.pass()
	path := filepath.Join(t.TempDir(), "full.db")
	r.ok(r.l.Service.Store.Backup(t.Context(), path))
	store, err := control.Open(path)
	r.ok(err)
	t.Cleanup(func() { _ = store.Close() })
	r.l.Service.Store = store
	db, err := sql.Open("sqlite", path)
	r.ok(err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("CREATE TRIGGER full BEFORE INSERT ON interventions BEGIN SELECT RAISE(ABORT, 'disk full'); END")
	r.ok(err)

	ask(t, r.l, command(t, r.l.Service, control.Request{Op: "get", ID: r.task}).Item.Plan)
	r.holds(control.Cause{Item: r.task, Reason: control.StuckRecovery, Key: "r", Since: instant, Text: "Recovery gave up.", Next: "engine recovery status"})
	// Both halves of the pass report it: the questions' and the alerts'.
	if err := r.l.Pass(t.Context(), instant); err == nil || strings.Count(err.Error(), "disk full") != 2 {
		t.Errorf("the pass reports %v", err)
	}
	r.reads("the question", 12, "yes, no")
	r.reads("the alert", 13, "", "Stuck")
	_, err = db.Exec("DROP TRIGGER full")
	r.ok(err)
	r.pass()
	r.reads("the question, once there is room", 12, "yes, no, "+startText)
	r.reads("the alert, once there is room", 13, startText, "Stuck")
	r.f.calledWith(t, "nothing rings again", 3, 2)
}
