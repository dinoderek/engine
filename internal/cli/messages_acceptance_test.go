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
	"github.com/dinoderek/engine/internal/reconcile"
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

// A question and a notice with long detail arrive with their header, lead,
// recommendation and next step in view and the rest in an expandable
// blockquote, whole; only a message over the limit is cut, with the
// dashboard pointer.
func TestAMessageShowsItsLeadAndFoldsItsDetailAndOnlyAnOverlongOneIsCut(t *testing.T) {
	t.Parallel()
	m := newMail(t)
	why := evidence(1100)
	lead := "Lint is red on main itself; fix it in this task?"
	m.must("ask", m.task.ID, lead, "--why", why, "--class", "gates", "--choice", "Fix it here", "--choice", "Wait for main", "--recommend", "0")
	detail := evidence(1500)
	m.notice(m.task.ID, control.NoticeOf(control.NoticeSession, "alpha-2 has waited for input for 20m without asking through the server.", detail, "engine task stop "+m.task.ID))
	m.pass()
	sends := m.sends()
	if len(sends) != 2 {
		t.Fatalf("sent %d messages; want the question alone and a digest", len(sends))
	}
	head := "❓ <b>Gates</b> · " + m.task.Name + " Docs pass"
	want := head + "\n" + lead + "\n\n<b>Recommend:</b> Fix it here\n\n<blockquote expandable>" + html.EscapeString(why) + "</blockquote>\n\n" + dashboardURL
	check(t, textOf(sends[0]) == want, "the question reads\n%q\nwant\n%q", textOf(sends[0]), want)

	got := entries(textOf(sends[1]))
	wantNotice := "⚠️ <b>Session</b> · " + m.task.Name + " Docs pass\nalpha-2 has waited for input for 20m without asking through the server.\n\n" +
		"Next: <code>engine task stop " + m.task.ID + "</code>\n\n<blockquote expandable>" + html.EscapeString(detail) + "</blockquote>"
	check(t, len(got) == 1 && got[0] == wantNotice, "the digest's entries\n%q\nwant\n%q", got, wantNotice)
	for _, c := range sends {
		check(t, !strings.Contains(textOf(c), "Cut at"), "a message under the limit was cut: %q", textOf(c))
	}

	// A notice past the whole-message limit is cut at a word inside its
	// blockquote, and says where the whole text is.
	long := evidence(6000)
	m.notice(m.task.ID, control.NoticeOf(control.NoticeSession, "alpha-2 died with a long tail.", long, ""))
	m.pass()
	sends = m.sends()
	if len(sends) != 3 {
		t.Fatalf("sent %d messages; want a second digest", len(sends))
	}
	cut := textOf(sends[2])
	check(t, strings.HasPrefix(cut, "ℹ️ <b>Engine notices</b>\n\n⚠️ <b>Session</b> · "+m.task.Name+" Docs pass\nalpha-2 died with a long tail.\n\n<blockquote expandable>"),
		"the cut digest opens %q", header(cut))
	pointer := " characters; the whole message is on the dashboard: " + dashboardURL
	check(t, strings.Contains(cut, "…</blockquote>\n\nCut at ") && strings.HasSuffix(cut, pointer), "the cut digest ends %q", cut[max(0, len(cut)-200):])
	check(t, visibleText(cut) <= 4000 && visibleText(cut) > 3900, "the cut digest shows %d characters; want just under 4000", visibleText(cut))
	check(t, strings.Count(cut, "<blockquote expandable>") == 1 && strings.Count(cut, "</blockquote>") == 1, "the cut leaves a tag open: %q", cut)

	// A notice just under the limit is sent whole.
	whole := evidence(3800)
	m.notice(m.task.ID, control.NoticeOf(control.NoticeSession, "alpha-2 died with a shorter tail.", whole, ""))
	m.pass()
	sends = m.sends()
	last := textOf(sends[len(sends)-1])
	check(t, len(sends) == 4 && strings.HasSuffix(last, "\n\n<blockquote expandable>"+html.EscapeString(whole)+"</blockquote>") &&
		!strings.Contains(last, "Cut at") && visibleText(last) > 3800, "a digest of %d characters was cut: %q", visibleText(last), last[max(0, len(last)-200):])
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

// One update of every notice kind that reaches the operator renders through
// its own template, which opens with its one-line header: icon, kind, item
// or host, title.
func TestEveryNoticeKindRendersThroughItsTemplateWithAOneLineHeader(t *testing.T) {
	t.Parallel()
	m := newMail(t)
	task, plan := m.task.Name+" Docs pass", m.plan.ID
	if _, err := m.worker.Call(context.Background(), control.Request{Op: "pane-input", Body: "merge it", Key: control.Secret()}); err != nil {
		t.Fatal(err)
	}
	m.must("ask", m.task.ID, "Merge the docs pass?", "--class", "review", "--choice", "Hold", "--choice", "Merge now", "--recommend", "1")
	m.unreachable()
	m.must("tell", m.task.ID, "Ruling (risk: review): Keep the old column.\nUser notices: nothing.\nAlternative: drop it.\nIf wrong: a migration.", "--operator")
	now := m.s.clock.now()
	m.notice(m.task.ID, reconcile.WaitText(reconcile.Session{Name: "alpha-2", Host: "devbox", WaitingSince: now.Add(-20 * time.Minute)}, "alpha-2", now))
	m.notice(plan, control.NoticeOf(control.NoticePlanComplete, control.PlanCompleteLead, m.task.ID+": Docs pass https://example.test/o/r/change/7", ""))
	m.tmuxRestarted()
	m.notice(m.task.ID, control.NoticeOf(control.NoticeGeneric, "https://example.test/o/r/change/7 left the merge queue.", "A required check failed: test.", ""))
	m.pass()

	want := map[string]string{
		control.NoticeWarning:       "⚠️ <b>Warning</b> · " + task,
		control.NoticeQuestion:      "❓ <b>Review</b> · " + task,
		control.NoticeFleetQuestion: "🔌 <b>devbox unreachable</b>",
		control.NoticeRulings:       "ℹ️ <b>Rulings</b> · " + task + " · 1 ruling",
		control.NoticeSession:       "⚠️ <b>Session</b> · " + task,
		control.NoticePlanComplete:  "✅ <b>Plan " + m.plan.Name + " complete</b> · Phone messages · 1 task",
		control.NoticeHost:          "🔌 <b>Host</b> · devbox",
		control.NoticeGeneric:       "ℹ️ <b>Notice</b> · " + task,
	}
	// A cleanup leftover never reaches the operator (the cleanup test), so
	// every other kind is here, and a new kind fails this test until it is.
	for _, kind := range control.NoticeKinds {
		_, ok := want[kind]
		check(t, ok != (kind == control.NoticeCleanup), "notice kind %q is not covered", kind)
	}
	got := headers(m.sends())
	for kind, h := range want {
		check(t, slices.Contains(got, h), "no %s message opens %q; the headers sent:\n%s", kind, h, strings.Join(got, "\n"))
	}
	check(t, len(got) == len(want), "%d headers sent; want one per kind:\n%s", len(got), strings.Join(got, "\n"))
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

// An agent's message to the operator is its own silent message, sent as
// soon as it is written, while the coordinator's notices share one digest a
// minute.
func TestAnAgentsOperatorMessageArrivesAloneWhileNoticesShareADigest(t *testing.T) {
	t.Parallel()
	m := newMail(t)
	m.must("tell", m.task.ID, "Docs are green; the PR waits in the merge queue.", "--operator")
	m.notice(m.task.ID, control.NoticeOf(control.NoticeGeneric, "First notice.", "", ""))
	m.notice(m.plan.ID, control.NoticeOf(control.NoticeGeneric, "Second notice.", "", ""))
	m.pass()
	sends := m.sends()
	if len(sends) != 2 {
		t.Fatalf("sent %d messages; want the agent's alone and one digest", len(sends))
	}
	alone, digest := sends[0], sends[1]
	check(t, textOf(alone) == "ℹ️ <b>Notice</b> · "+m.task.Name+" Docs pass\nDocs are green; the PR waits in the merge queue.\n\n"+dashboardURL,
		"the agent's message reads %q", textOf(alone))
	check(t, alone.Body["disable_notification"] == true && len(buttons(alone)) == 0, "the agent's message is not silent and bare: %v", alone.Body)
	got := entries(textOf(digest))
	check(t, digest.Body["disable_notification"] == true && len(got) == 2 &&
		strings.HasSuffix(got[0], "\nFirst notice.") && strings.HasSuffix(got[1], "\nSecond notice."), "the digest: %q", textOf(digest))

	// Within the minute, the next agent message goes at once and the next
	// notice waits for the minute to pass.
	m.must("tell", m.task.ID, "One more thing.", "--operator")
	m.notice(m.task.ID, control.NoticeOf(control.NoticeGeneric, "Third notice.", "", ""))
	m.passAfter(30 * time.Second)
	sends = m.sends()
	check(t, len(sends) == 3 && strings.Contains(textOf(sends[2]), "One more thing.") && !strings.Contains(textOf(sends[2]), "Third"),
		"30 seconds on: %d sends, the last %q", len(sends), textOf(sends[len(sends)-1]))
	m.passAfter(30 * time.Second)
	sends = m.sends()
	check(t, len(sends) == 4 && strings.HasPrefix(textOf(sends[3]), "ℹ️ <b>Engine notices</b>") && strings.HasSuffix(textOf(sends[3]), "\nThird notice."),
		"a minute on: %d sends, the last %q", len(sends), textOf(sends[len(sends)-1]))
}
