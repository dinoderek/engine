package telegram

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// roundsLoop is a paired loop with an initiative whose session, a, prepares
// its first round, on a clock the test moves. Plan messages are off.
type roundsLoop struct {
	*Loop
	t   *testing.T
	f   *botServer
	now time.Time
	in  control.Item
	a   control.Actor
}

func newRoundsLoop(t *testing.T) *roundsLoop {
	t.Helper()
	l, f, plan := testLoop(t)
	r := &roundsLoop{Loop: l, t: t, f: f, now: instant}
	l.Service.Now = func() time.Time { return r.now }
	l.Service.Sight = func(string) control.Sight {
		return control.Sight{State: "waiting", Address: "https://apps.example/s1"}
	}
	l.Service.CheckDocument = func(_, address string) error {
		if !strings.HasPrefix(address, "https://docs.example/") {
			return errors.New("not a document")
		}
		return nil
	}
	r.do(control.Request{Op: control.OpReportSettingsChange, ReportSettings: map[string]string{"plan_messages": "off"}})
	repo := r.do(control.Request{Op: "get", ID: plan}).Item.Repo
	r.in = *r.do(control.Request{Op: "create", Item: control.Item{Kind: control.KindInitiative, Repo: repo, Word: "goal", Title: "Be <fast>", Body: "Why"}}).Item
	r.do(control.Request{Op: control.OpSessionOpen, ID: r.in.ID})
	if err := l.Service.ReserveSession(r.in.ID, "box", "box", "claude", "c1"); err != nil {
		t.Fatal(err)
	}
	id := r.do(control.Request{Op: "get", ID: r.in.ID}).Item.Attempt
	r.a = control.Actor{Name: id, Role: "worker", Attempt: id}
	if err := l.Service.SessionOpened(id, "@1", ""); err != nil {
		t.Fatal(err)
	}
	r.next()
	return r
}

func (r *roundsLoop) do(q control.Request) control.Response {
	r.t.Helper()
	return command(r.t, r.Service, q)
}

// next has a plan end, and the session pointed to the round that makes.
func (r *roundsLoop) next() {
	r.t.Helper()
	p := r.do(control.Request{Op: "create", Item: control.Item{Kind: "plan", Repo: r.in.Repo, Title: "Step", Body: "Do it", Initiative: &control.InitiativeLink{ID: r.in.ID}}}).Item
	r.do(control.Request{Op: "approve", ID: p.ID})
	r.do(control.Request{Op: "drop", ID: p.ID, Body: "done with it"})
	r.do(control.Request{Op: "edit", ID: p.ID, Set: []string{"result", "lesson"}, Item: control.Item{Initiative: &control.InitiativeLink{Result: "Faster", Lesson: "Measure"}}})
	r.step(control.RoundBegun)
}

func (r *roundsLoop) round() (last control.Round) {
	r.t.Helper()
	inStore(r.t, r.Loop, func(tx *control.Tx) {
		all := tx.Rounds(r.in.ID)
		last = all[len(all)-1]
	})
	return last
}

func (r *roundsLoop) step(step string) {
	r.t.Helper()
	if err := r.Service.RoundStep(r.a.Attempt, r.round(), step, nil); err != nil {
		r.t.Fatal(err)
	}
}

func (r *roundsLoop) ready(summary string, change func(*control.RoundRequest)) {
	r.t.Helper()
	round := control.RoundRequest{Kind: control.RoundNext, Summary: summary, Document: "https://docs.example/d1"}
	if change != nil {
		change(&round)
	}
	if _, err := r.Service.Execute(r.a, control.Request{Op: control.OpRoundReady, ID: r.in.ID, Key: control.Secret(), Round: &round}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *roundsLoop) pass() { r.t.Helper(); pass(r.t, r.Loop, r.now) }

func (r *roundsLoop) last(method string) map[string]any {
	r.f.mu.Lock()
	defer r.f.mu.Unlock()
	calls := r.f.calls[method]
	return calls[len(calls)-1]
}

// opens are the addresses of a message's buttons, by their text.
func opens(body map[string]any) map[string]string {
	out := map[string]string{}
	keys, _ := body["reply_markup"].(map[string]any)
	rows, _ := keys["inline_keyboard"].([]any)
	for _, row := range rows {
		for _, b := range row.([]any) {
			b := b.(map[string]any)
			out[b["text"].(string)], _ = b["url"].(string)
		}
	}
	return out
}

func TestARoundInvitesOnceWithTwoButtonsAndIsCleared(t *testing.T) {
	t.Parallel()
	r := newRoundsLoop(t)
	r.pass()
	r.f.calledWith(t, "being prepared", 0, 0)
	r.ready("It is <faster>. Next: the cache", nil)
	r.pass()
	r.now = r.now.Add(5 * 24 * time.Hour)
	r.pass()
	r.f.calledWith(t, "ready, for days", 1, 0)
	sent := r.last("sendMessage")
	text := sent["text"].(string)
	if text != "ℹ️ <b>Next step</b> · b-goal-"+r.in.ID+" Be &lt;fast&gt;\nIt is &lt;faster&gt;. Next: the cache" || sent["disable_notification"] != false {
		t.Errorf("the invitation: %v", sent)
	}
	balanced(t, text)
	if got := opens(sent); len(got) != 2 || got["Open session"] != "https://apps.example/s1" || got["Open document"] != "https://docs.example/d1" {
		t.Errorf("its buttons: %v", got)
	}

	r.ready("It is slower", nil)
	r.pass()
	r.f.calledWith(t, "given again", 1, 1)
	if edit := r.last("editMessageText"); !strings.Contains(edit["text"].(string), "slower") || len(opens(edit)) != 2 {
		t.Errorf("the edit: %v", edit)
	}

	// The buttons follow the addresses, though the text stays.
	r.ready("It is slower", func(round *control.RoundRequest) { round.Document = "https://docs.example/d2" })
	r.pass()
	r.f.calledWith(t, "another document", 1, 2)
	if err := r.Service.RoundSeen(r.a.Attempt, "https://apps.example/s2", ""); err != nil {
		t.Fatal(err)
	}
	r.pass()
	r.pass()
	r.f.calledWith(t, "the session moved", 1, 3)
	if got := opens(r.last("editMessageText")); got["Open session"] != "https://apps.example/s2" || got["Open document"] != "https://docs.example/d2" {
		t.Errorf("its buttons now: %v", got)
	}

	r.next()
	r.pass()
	r.pass()
	r.f.calledWith(t, "the next one started", 1, 4)
	if edit := r.last("editMessageText"); !strings.HasSuffix(edit["text"].(string), "✅ Over: the next round started") || len(opens(edit)) != 0 {
		t.Errorf("cleared: %v", edit)
	}
	r.ready("Round two", nil)
	r.pass()
	r.f.calledWith(t, "the next is ready", 2, 4)
}

// A button Telegram refuses takes neither address with it.
func TestARefusedButtonLeavesBothAddressesAsText(t *testing.T) {
	t.Parallel()
	r := newRoundsLoop(t)
	r.f.badLink = true
	r.ready("Look", nil)
	r.pass()
	r.pass()
	r.f.calledWith(t, "refused, then sent", 2, 0)
	sent := r.last("sendMessage")
	if text := sent["text"].(string); !strings.HasSuffix(text, "\n\nSession: https://apps.example/s1\nDocument: https://docs.example/d1") || len(opens(sent)) != 0 {
		t.Errorf("sent again: %v", sent)
	}
	r.ready("Look again", nil)
	r.pass()
	r.f.calledWith(t, "edited as text at once", 2, 1)
}

func TestAFileOpensOnTheDashboardOrIsNamed(t *testing.T) {
	t.Parallel()
	for _, dashboard := range []string{"https://dashboard.test", ""} {
		r := newRoundsLoop(t)
		r.Dashboard = dashboard
		r.invitesWithAFile(dashboard)
	}
}

func (r *roundsLoop) invitesWithAFile(dashboard string) {
	t := r.t
	t.Helper()
	data := []byte("# Round")
	r.do(control.Request{Op: control.OpFilePut, ID: r.in.ID, File: &control.InitiativeFileRequest{Name: "round.md", Upload: "u1", Size: int64(len(data)), Hash: fmt.Sprintf("%x", sha256.Sum256(data)), Data: data}})
	r.ready("Look", func(q *control.RoundRequest) { q.Document, q.File = "", "round.md" })
	r.pass()
	sent := r.last("sendMessage")
	want := ""
	if dashboard != "" {
		want = dashboard + "/#/initiatives/" + r.in.ID
	}
	if got := opens(sent); got["Open document"] != want || !strings.Contains(sent["text"].(string), "<code>round.md</code>") {
		t.Errorf("with the dashboard %q: %v", dashboard, sent)
	}
}

func TestAnInvitationIsSilentInTheQuietSpanAndRetried(t *testing.T) {
	t.Parallel()
	r := newRoundsLoop(t)
	r.do(control.Request{Op: control.OpReportSettingsChange, ReportSettings: map[string]string{"quiet": "00:00-23:59"}})
	r.ready("Look", nil)
	r.f.setFailures("sendMessage", 1)
	if err := r.Pass(t.Context(), r.now); err == nil {
		t.Fatal("a failed send was not reported")
	}
	r.pass()
	r.pass()
	r.f.calledWith(t, "sent once it could be", 2, 0)
	if r.last("sendMessage")["disable_notification"] != true {
		t.Error("it rang in the quiet span")
	}
}

// A prompt that holds up the preparation, and a round that is late, are each
// told once, naming the session when it has no address.
func TestAWaitingPromptAndALateRoundAreToldOnce(t *testing.T) {
	t.Parallel()
	r := newRoundsLoop(t)
	seen := func(address, waits string) {
		t.Helper()
		if err := r.Service.RoundSeen(r.a.Attempt, address, waits); err != nil {
			t.Fatal(err)
		}
	}
	seen("", "permission to run a command")
	r.now = r.now.Add(control.RoundPrompt)
	r.pass()
	r.pass()
	r.f.calledWith(t, "a prompt", 1, 0)
	if text := r.last("sendMessage")["text"].(string); !strings.Contains(text, "it waits for permission to run a command") || !strings.Contains(text, "b-goal-"+r.in.ID+", in the harness&#39;s apps") {
		t.Errorf("the prompt: %q", text)
	}
	seen("https://apps.example/s1", "")
	r.pass()
	r.f.calledWith(t, "answered", 1, 1)

	r.now = r.now.Add(control.RoundLate)
	r.pass()
	r.now = r.now.Add(control.RoundLate)
	r.pass()
	r.f.calledWith(t, "late", 2, 1)
	if sent := r.last("sendMessage"); !strings.Contains(sent["text"].(string), "<b>Round late</b>") || opens(sent)["Open session"] != "https://apps.example/s1" {
		t.Errorf("late: %v", sent)
	}
	r.do(control.Request{Op: control.OpSessionClose, ID: r.in.ID})
	r.pass()
	if edit := r.last("editMessageText"); !strings.Contains(edit["text"].(string), "engine initiative session open "+r.in.ID) {
		t.Errorf("its session is closed: %v", edit)
	}
	r.do(control.Request{Op: "delete", ID: r.in.ID})
	r.pass()
	if edit := r.last("editMessageText"); !strings.HasSuffix(edit["text"].(string), "✅ Called off") {
		t.Errorf("deleted: %v", edit)
	}
	inStore(t, r.Loop, func(tx *control.Tx) {
		if left := tx.RoundAlerts(); len(left) != 0 {
			t.Errorf("alerts kept: %+v", left)
		}
	})
}
