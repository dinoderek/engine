package cli

import (
	"context"
	"fmt"
	"html"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/dinoderek/engine/internal/control"
)

// Each test here proves one objective of operator messages end to end: a
// session's CLI and the coordinator write through the control server, and
// the Telegram loop engine serve runs delivers to a fake Bot API.

// evidence is a why of n characters or fewer, in sentences, with text a
// template must escape.
func evidence(n int) string {
	const sentence = "The lint lane fails on main <at> 904b7af & on this branch. "
	return strings.TrimSpace(strings.Repeat(sentence, n/len(sentence)))
}

// A question with long evidence, a stuck plan and a plan's completion
// arrive with what matters in view and the rest in an expandable
// blockquote, whole; only a message over the limit is cut, with the
// dashboard pointer.
func TestAMessageShowsItsLeadAndFoldsItsDetailAndOnlyAnOverlongOneIsCut(t *testing.T) {
	t.Parallel()
	m := newMail(t)
	why := evidence(1100)
	lead := "Lint is red on main itself; fix it in this task?"
	m.must("ask", m.task.ID, lead, "--why", why, "--class", "gates", "--choice", "Fix it here", "--choice", "Wait for main", "--recommend", "0")
	m.s.holds(m.plan.ID, m.s.blockedPlan(m.plan.ID))
	task := m.task.ID + ": Docs <pass> https://example.test/o/r/change/7"
	m.planDone(strings.TrimSpace(strings.Repeat(task+"\n", 20)))
	m.pass()
	sends := m.sends()
	if len(sends) != 3 {
		t.Fatalf("sent %d messages; want the question, the completion and the stuck plan", len(sends))
	}
	want := "❓ <b>Gates</b> · " + m.task.Name + " Docs pass\n" + lead + "\n\n<b>Recommend:</b> Fix it here\n\n<blockquote expandable>" + html.EscapeString(why) + "</blockquote>\n\n" + dashboardURL
	check(t, textOf(sends[0]) == want, "the question reads\n%q\nwant\n%q", textOf(sends[0]), want)
	shown := html.EscapeString(task)
	want = "ℹ️ <b>Engine notices</b>\n\n✅ <b>Plan " + m.plan.Name + " complete</b> · Phone messages · 20 tasks" + strings.Repeat("\n"+shown, 12) +
		"\n\n<blockquote expandable>" + shown + strings.Repeat("\n"+shown, 7) + "</blockquote>"
	check(t, textOf(sends[1]) == want, "the completion reads\n%q\nwant\n%q", textOf(sends[1]), want)
	want = "⚠️ <b>Stuck: blocked</b> · " + m.plan.Name + " Phone messages\nNo host can run it.\n\nNext: <code>engine plan show " + m.plan.ID + "</code>\n\n" + dashboardURL
	check(t, textOf(sends[2]) == want, "the stuck plan reads\n%q\nwant\n%q", textOf(sends[2]), want)

	// A completion past the whole-message limit is cut inside its
	// blockquote, and says where the whole text is.
	m.planDone(strings.Repeat(task+"\n", 200))
	m.pass()
	sends = m.sends()
	if len(sends) != 4 {
		t.Fatalf("sent %d messages; want a second digest", len(sends))
	}
	long := textOf(sends[3])
	pointer := " characters; the whole message is on the dashboard: " + dashboardURL
	check(t, strings.Contains(long, "…</blockquote>\n\nCut at ") && strings.HasSuffix(long, pointer), "the cut digest ends %q", long[max(0, len(long)-200):])
	check(t, visibleText(long) <= 4000 && visibleText(long) > 3900, "the cut digest shows %d characters; want just under 4000", visibleText(long))
	check(t, strings.Count(long, "<blockquote expandable>") == 1 && strings.Count(long, "</blockquote>") == 1, "the cut leaves a tag open: %q", long)
}

// engine ask refuses a lead over its limit, naming the fix, and stores a
// lead and its --why as parts; the build skill carries the word limits.
func TestAnAskIsStructuredAtTheSource(t *testing.T) {
	t.Parallel()
	m := newMail(t)
	before := len(m.call(control.Request{Op: "updates", ID: m.task.ID}).Updates)
	long := strings.Repeat("a", 219) + " b"
	code, out := m.engine("ask", m.task.ID, long, "--class", "product", "--choice", "Keep", "--choice", "Drop")
	check(t, code != 0 && strings.Contains(out, "lead has 221 characters; the limit is 220") &&
		strings.Contains(out, "move the rest into the why (`engine ask --why`)"), "a 221-character lead: exit %d: %s", code, out)
	check(t, len(m.call(control.Request{Op: "updates", ID: m.task.ID}).Updates) == before, "the refused ask wrote an update")

	lead := strings.Repeat("Keep the old column ", 10) + "or drop it?" + strings.Repeat("!", 9)
	why := evidence(1100)
	asked := m.must("ask", m.task.ID, lead, "--why", why, "--class", "product", "--choice", "Keep", "--choice", "Drop", "--recommend", "0")
	check(t, len(asked) == 1, "engine ask wrote %d updates", len(asked))
	for name, us := range map[string][]control.Update{
		"updates": m.call(control.Request{Op: "updates", ID: m.task.ID}).Updates,
		"inbox":   m.call(control.Request{Op: "inbox"}).Updates,
	} {
		q, ok := question(us, asked[0].ID)
		check(t, ok && utf8.RuneCountInString(q.Lead) == 220 && q.Lead == lead && q.Detail == why && q.Recommend == "" && q.Next == "" &&
			q.Body == control.JoinParts(q.Parts) && q.RequiresReply, "%s: the question reads %+v", name, q)
	}

	text := skill(t, "build", "hard-stops.md")
	for _, want := range []string{"One decision per question.", "(the lead, at most 30 words)", "the evidence (at most 150 words)",
		"choices of at most 4 words", "`engine ask <id> <lead> --why <evidence>`"} {
		check(t, strings.Contains(text, want), "the build skill's hard stops lack %q", want)
	}
}

// unreachable has devbox stay unreachable past UnreachableAsk, so the
// coordinator asks the operator about it, as its passes do.
func (m *mail) unreachable() {
	m.t.Helper()
	alive := func(*control.Tx, control.Attempt) bool { return true }
	for range 2 {
		if err := m.s.service.SawReach("devbox", false, alive); err != nil {
			m.t.Fatal(err)
		}
		m.s.clock.add(control.UnreachableAsk)
	}
}

// tmuxRestarted has devbox's tmux server restart under the task's live
// session, as a coordinator pass reads it.
func (m *mail) tmuxRestarted() {
	m.t.Helper()
	err := m.s.service.Store.Write(context.Background(), func(tx *control.Tx) error {
		at, _ := tx.Attempt(m.sd.w.attempts[m.task.ID].ID)
		at.LiveAt = m.s.clock.now()
		tx.PutAttempt(at)
		return nil
	})
	gone := func(*control.Tx, control.Attempt) bool { return false }
	for _, start := range []int64{100, 200} {
		if err == nil {
			_, err = m.s.service.SawTmux("devbox", control.TmuxRead{Known: true, Start: start}, gone)
		}
	}
	if err != nil {
		m.t.Fatal(err)
	}
}

// headers are the one-line header of every message sent, and of every
// entry of a digest.
func headers(sends []botCall) []string {
	var out []string
	for _, c := range sends {
		if t := textOf(c); strings.HasPrefix(t, "ℹ️ <b>Engine notices</b>") {
			for _, e := range entries(t) {
				out = append(out, header(e))
			}
		} else {
			out = append(out, header(t))
		}
	}
	return out
}

// Questions, a plan's completion and stuck work reach Telegram, each under
// its own one-line header; every other notice kind and an agent's message
// to the operator are commentary, a host's in its log, and send nothing.
func TestOnlyWhatNeedsTheOperatorOrEndsAPlanReachesTelegram(t *testing.T) {
	t.Parallel()
	m := newMail(t)
	if _, err := m.worker.Call(context.Background(), control.Request{Op: "pane-input", Body: "merge it", Key: control.Secret()}); err != nil {
		t.Fatal(err)
	}
	m.must("ask", m.task.ID, "Merge the docs pass?", "--class", "review", "--choice", "Hold", "--choice", "Merge now", "--recommend", "1")
	m.unreachable()
	m.must("tell", m.task.ID, "Ruling (risk: review): Keep the old column.\nUser notices: nothing.\nAlternative: drop it.\nIf wrong: a migration.", "--operator")
	m.tmuxRestarted()
	m.planDone(m.task.ID + ": Docs pass https://example.test/o/r/change/7")
	m.s.holds(m.plan.ID, m.s.blockedPlan(m.plan.ID))
	quiet := 0
	for _, kind := range control.NoticeKinds {
		switch {
		case control.NoticeClass(kind) == control.ClassQuestion, control.NoticeClass(kind) == control.ClassHost, kind == control.NoticePlanComplete:
		default:
			m.notice(m.task.ID, control.NoticeOf(kind, "A "+kind+" note.", "", ""))
			quiet++
		}
	}
	m.pass()
	m.pass()

	want := []string{
		"❓ <b>Review</b> · " + m.task.Name + " Docs pass",
		"🔌 <b>devbox unreachable</b>",
		"✅ <b>Plan " + m.plan.Name + " complete</b> · Phone messages · 1 task",
		"⚠️ <b>Stuck: blocked</b> · " + m.plan.Name + " Phone messages",
	}
	got := headers(m.sends())
	check(t, slices.Equal(got, want), "the headers sent:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	for _, q := range m.call(control.Request{Op: "inbox"}).Updates {
		check(t, q.RequiresReply, "the inbox holds update %d: %q", q.ID, q.Body)
	}
	read := 0
	for _, u := range m.call(control.Request{Op: "updates", ID: m.task.ID}).Updates {
		if strings.HasSuffix(u.Body, " note.") {
			read++
		}
	}
	check(t, quiet >= 5 && read == quiet, "the task's thread holds %d of the %d notices", read, quiet)
	log := m.call(control.Request{Op: "host-log", ID: "devbox"}).Updates
	check(t, len(log) > 0 && log[0].Notice == control.NoticeHost, "devbox's log: %+v", log)
}

// The recommended choice's button is styled success, a coordinator choice
// that stops or moves work danger, and no star marks either; a choice over
// 28 characters is refused, and every choice the coordinator asks fits.
func TestAQuestionAnswersInOneTap(t *testing.T) {
	t.Parallel()
	m := newMail(t)
	code, out := m.engine("ask", m.task.ID, "Rename it?", "--choice", strings.Repeat("x", 29), "--choice", "No")
	check(t, code != 0 && strings.Contains(out, "choice 0 has 29 characters; the limit is 28"), "a 29-character choice: exit %d: %s", code, out)
	longest := strings.Repeat("y", 28)
	m.must("ask", m.task.ID, "Merge the docs pass?", "--class", "review", "--choice", "Hold", "--choice", "Merge now", "--choice", longest, "--recommend", "1")

	// The coordinator's three fleet questions: an unreachable host, two
	// sessions at a usage limit, and a host refusing to launch.
	second := m.sd.task(m.plan, "Changelog", "## Outcome\n\nA changelog.\n")
	m.sd.run(second, "devbox", "@5")
	waiting := m.sd.task(m.plan, "Release notes", "## Outcome\n\nNotes.\n")
	m.unreachable()
	limited := control.LimitRead{Host: "devbox", Harness: "claude", Tasks: []string{m.task.ID, second.ID}, Room: true, Wait: true}
	if err := m.s.service.SawLimits("devbox", []control.LimitRead{limited}); err != nil {
		t.Fatal(err)
	}
	refused := []control.RefusedRead{{Item: waiting.ID, Host: "devbox", Harness: "claude", Reason: "claude is signed out"}}
	for range 2 {
		if err := m.s.service.SawRefusals([]string{"devbox"}, refused); err != nil {
			t.Fatal(err)
		}
		m.s.clock.add(control.RefusedAskAfter)
	}
	m.pass()

	want := map[string]string{
		"Hold": "", "Merge now": "success", longest: "",
		control.ChoiceWait: "success", control.ChoiceMove: "danger", control.ChoiceStop: "danger",
		control.ChoiceWaitReset: "success", control.ChoiceMoveThem: "danger",
		control.ChoiceWaitFix: "success", "Stop " + waiting.ID: "danger",
	}
	got := map[string]string{}
	for _, c := range m.sends() {
		check(t, !strings.Contains(textOf(c), "★"), "a star marks %q", textOf(c))
		for i, b := range buttons(c) {
			label, _, _ := strings.Cut(b, "=")
			got[label] = styles(c)[i]
		}
	}
	check(t, fmt.Sprint(got) == fmt.Sprint(want), "the buttons and their styles: %v\nwant %v", got, want)
	asked := 0
	for _, q := range m.call(control.Request{Op: "inbox"}).Updates {
		if q.RequiresReply && q.Author == "coordinator" {
			asked++
			for _, c := range q.Choices {
				check(t, utf8.RuneCountInString(c) <= 28, "the coordinator's choice %q has %d characters", c, utf8.RuneCountInString(c))
			}
		}
	}
	check(t, asked == 3, "the coordinator asked %d fleet questions; want 3", asked)
}

// Plans that complete share one silent digest a minute.
func TestPlanCompletionsShareADigest(t *testing.T) {
	t.Parallel()
	m := newMail(t)
	m.planDone("t1: First")
	m.planDone("t2: Second")
	m.pass()
	sends := m.sends()
	if len(sends) != 1 {
		t.Fatalf("sent %d messages; want one digest", len(sends))
	}
	got := entries(textOf(sends[0]))
	check(t, sends[0].Body["disable_notification"] == true && len(buttons(sends[0])) == 0 && len(got) == 2 &&
		strings.HasSuffix(got[0], "\nt1: First") && strings.HasSuffix(got[1], "\nt2: Second"), "the digest: %q", textOf(sends[0]))

	m.planDone("t3: Third")
	m.passAfter(30 * time.Second)
	check(t, len(m.sends()) == 1, "30 seconds on: %d sends", len(m.sends()))
	m.passAfter(30 * time.Second)
	sends = m.sends()
	check(t, len(sends) == 2 && strings.HasSuffix(textOf(sends[1]), "\nt3: Third"), "a minute on: %d sends, the last %q", len(sends), textOf(sends[len(sends)-1]))
}
