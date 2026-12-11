package telegram

import (
	"html"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

var (
	zero, one = 0, 1
	taskT9    = &control.Item{Kind: "task", Title: "Render Telegram messages", State: "running"}
)

// fleetBody is the coordinator's unreachable question about mac.
const fleetBody = "mac has been unreachable since 2026-11-07 09:00 UTC. 2 tasks run there: t1, t2.\n\n" +
	"Wait: each resumes when the host returns. Move: `engine host move mac` resumes each task elsewhere. " +
	"Stop: `engine task stop` for each."

// goldens are one fixed update per template and the message each renders
// to, sent on its own with a dashboard link.
var goldens = []struct {
	name string
	u    control.Update
	want string
}{
	{"question", control.Update{ID: 5, Item: "t9", Author: "a3", Snapshot: taskT9, RequiresReply: true, Class: "product",
		Choices: []string{"Keep it", "Drop it"}, Recommended: &one,
		Parts: control.Parts{Lead: "Keep the old <b> flag?", Detail: "It is used by `engine ask` & two scripts."}},
		"❓ <b>Product</b> · t9 Render Telegram messages\nKeep the old &lt;b&gt; flag?\n\n<b>Recommend:</b> Drop it\n\n" +
			"<blockquote expandable>It is used by <code>engine ask</code> &amp; two scripts.</blockquote>\n\nhttps://dash.test"},
	{"fleet question", control.Update{ID: 6, Author: "coordinator", Host: "mac", RequiresReply: true, Class: "environment",
		Choices: []string{control.ChoiceWait, control.ChoiceMove, control.ChoiceStop}, Recommended: &zero, Body: fleetBody},
		"🔌 <b>mac unreachable</b>\nmac has been unreachable since 2026-11-07 09:00 UTC. 2 tasks run there: t1, t2.\n\n" +
			"<b>Wait for it:</b> each resumes when the host returns.\n" +
			"<b>Move its tasks:</b> <code>engine host move mac</code> resumes each task elsewhere.\n" +
			"<b>Stop its tasks:</b> <code>engine task stop</code> for each.\n\nhttps://dash.test"},
	{"rulings", control.Update{ID: 7, Item: "t9", Author: "a3", Snapshot: taskT9, Recipient: "operator",
		Body: "Weak card: two rulings.\n\nRuling (risk: review): Parts are JSON fields.\nUser notices: nothing.\nAlternative: an object.\nIf wrong: a PR.\n\n" +
			"Ruling (risk: review): Second.\nUser notices: x"},
		"ℹ️ <b>Rulings</b> · t9 Render Telegram messages · 2 rulings\nWeak card: two rulings.\n\n" +
			"<b>Ruling (risk: review):</b> Parts are JSON fields.\n<b>User notices:</b> nothing.\n<b>Alternative:</b> an object.\n<b>If wrong:</b> a PR.\n\n" +
			"<blockquote expandable>Ruling (risk: review): Second.\nUser notices: x</blockquote>\n\nhttps://dash.test"},
	{"warning", control.Update{ID: 8, Item: "t9", Author: "coordinator", Snapshot: taskT9,
		Parts: control.Parts{Notice: control.NoticeWarning, Lead: "Pane input may not be yours."}},
		"⚠️ <b>Warning</b> · t9 Render Telegram messages\nPane input may not be yours.\n\nhttps://dash.test"},
	{"session", control.Update{ID: 9, Item: "t9", Author: "coordinator", Snapshot: taskT9,
		Parts: control.Parts{Notice: control.NoticeSession, Lead: "The session died.", Next: "engine task resume t9", Detail: "tail"}},
		"⚠️ <b>Session</b> · t9 Render Telegram messages\nThe session died.\n\nNext: <code>engine task resume t9</code>\n\n" +
			"<blockquote expandable>tail</blockquote>\n\nhttps://dash.test"},
	{"plan complete", control.Update{ID: 10, Item: "p2", Author: "coordinator", Snapshot: &control.Item{Kind: "plan", Title: "Messages", State: "done"},
		Body: "Every task is complete.\nt1: One https://git.test/one\nt2: Two https://git.test/two"},
		"✅ <b>Plan p2 complete</b> · Messages · 2 tasks\nt1: One https://git.test/one\nt2: Two https://git.test/two\n\nhttps://dash.test"},
	{"host", control.Update{ID: 11, Author: "coordinator", Host: "mac", Body: "mac answers again."},
		"🔌 <b>Host</b> · mac\nmac answers again.\n\nhttps://dash.test"},
	{"generic", control.Update{ID: 12, Item: "t9", Author: "coordinator", Snapshot: taskT9, Body: "Waited 10m.\n\nPane log tail:\n$ ls"},
		"ℹ️ <b>Notice</b> · t9 Render Telegram messages\nWaited 10m.\n\n<blockquote expandable>Pane log tail:\n$ ls</blockquote>\n\nhttps://dash.test"},
	{"cleanup", control.Update{ID: 13, Item: "t9", Author: "coordinator", Snapshot: taskT9,
		Parts: control.Parts{Notice: control.NoticeCleanup, Lead: "Cleaned up, left a branch."}},
		"ℹ️ <b>Cleanup</b> · t9 Render Telegram messages\nCleaned up, left a branch.\n\nhttps://dash.test"},
}

func TestEachTemplateRendersItsGolden(t *testing.T) {
	seen := map[string]bool{}
	for _, g := range goldens {
		t.Run(g.name, func(t *testing.T) {
			got, _ := question(g.u, "https://dash.test")
			if got != g.want {
				t.Errorf("rendered\n%s\nwant\n%s", got, g.want)
			}
			balanced(t, got)
			if !strings.HasPrefix(got, stored(got)) {
				t.Errorf("a stored rendering reads as plain text: %q", got)
			}
		})
		seen[kindOf(g.u)] = true
	}
	for _, kind := range control.NoticeKinds {
		if !seen[kind] || templates[kind].render == nil {
			t.Errorf("notice kind %q has no template or no golden", kind)
		}
	}
}

// allowed are the tags a template writes.
var htmlTag = regexp.MustCompile(`<(/?)([a-z]+)( expandable)?>`)

// balanced fails unless text is Telegram HTML with only template tags, each
// closed in order, and no stray angle bracket.
func balanced(t *testing.T, text string) {
	t.Helper()
	var open []string
	rest := text
	for _, m := range htmlTag.FindAllStringSubmatchIndex(text, -1) {
		name := text[m[4]:m[5]]
		if !strings.Contains(" b i code blockquote ", " "+name+" ") {
			t.Fatalf("tag %q in %q", name, text)
		}
		if m[2] == m[3] {
			open = append(open, name)
		} else if len(open) == 0 || open[len(open)-1] != name {
			t.Fatalf("unbalanced </%s> in %q", name, text)
		} else {
			open = open[:len(open)-1]
		}
	}
	if len(open) != 0 {
		t.Fatalf("left open %q in %q", open, text)
	}
	rest = htmlTag.ReplaceAllString(rest, "")
	if strings.ContainsAny(rest, "<>") {
		t.Fatalf("stray bracket in %q", text)
	}
}

func TestHostileTextStaysEscapedBalancedAndWithinTheLimit(t *testing.T) {
	hostile := "<b>x</b> & </blockquote> `a<i>` \xed\xa0\x80 " + strings.Repeat("界 ", 2500)
	for _, u := range []control.Update{
		{ID: 1, Item: "t9", Author: "a3", Snapshot: &control.Item{Title: hostile}, RequiresReply: true, Class: "product",
			Choices: []string{"<b>"}, Recommended: &zero, Parts: control.Parts{Lead: "</blockquote>", Recommend: "&amp;", Next: "`<code>`", Detail: hostile}},
		{ID: 2, Item: "t9", Author: "coordinator", Snapshot: taskT9, Body: hostile + "\n\n" + hostile},
		{ID: 3, Item: "t9", Author: "a3", Snapshot: taskT9, Body: "Ruling (risk: review): " + hostile + "\n" + hostile},
		{ID: 4, Item: "p2", Author: "coordinator", Snapshot: &control.Item{Kind: "plan", State: "done"}, Body: "Every task is complete.\n" + strings.Repeat("t1: <x> & y\n", 400)},
	} {
		for _, dashboard := range []string{"", "https://dash.test"} {
			checkHostile(t, u, dashboard)
		}
		balanced(t, info(u, ""))
		if n := units(plain(info(u, ""))); n > entryLimit {
			t.Errorf("digest entry %d shows %d characters", u.ID, n)
		}
	}
}

// checkHostile fails unless u, full of hostile text, renders escaped,
// balanced, cut within the limit with its pointer, and with its buttons'
// text unchanged.
func checkHostile(t *testing.T, u control.Update, dashboard string) {
	t.Helper()
	text, keys := question(u, dashboard)
	balanced(t, text)
	if n := units(plain(text)); n > MessageLimit {
		t.Errorf("update %d shows %d characters", u.ID, n)
	}
	if !strings.Contains(text, "Cut at 4000 characters") || !strings.HasPrefix(text[strings.LastIndex(text, "\n\n"):], "\n\nCut at ") {
		t.Errorf("update %d is cut without its pointer: %q", u.ID, text[len(text)-200:])
	}
	if dashboard != "" && !strings.Contains(text, "on the dashboard: "+dashboard) {
		t.Errorf("update %d's pointer lacks the dashboard", u.ID)
	}
	if strings.Contains(text, "<b>x</b>") || strings.Contains(text, "<i>`") {
		t.Errorf("update %d let a tag through", u.ID)
	}
	for _, row := range keys.Rows {
		if row[0].Text != "<b>" {
			t.Errorf("button text changed: %q", row[0].Text)
		}
	}
}

func TestAMessageWithoutPartsShowsItsDerivedLeadAndFoldsTheRest(t *testing.T) {
	long := strings.Repeat("word ", 60)
	u := control.Update{ID: 3, Item: "t9", Author: "coordinator", Snapshot: taskT9, Body: long + "\n\nThe evidence."}
	p := control.PartsOf(u)
	got := info(u, "")
	want := "ℹ️ <b>Notice</b> · t9 Render Telegram messages\n" + html.EscapeString(p.Lead) +
		"\n\n<blockquote expandable>" + html.EscapeString(p.Detail) + "</blockquote>"
	if got != want || !strings.HasSuffix(p.Lead, "…") || !strings.Contains(p.Detail, "The evidence.") {
		t.Errorf("rendered %q, want %q", got, want)
	}
}

func TestButtonsCarryStylesAndTheChoicesUnchanged(t *testing.T) {
	coordinatorQ := control.Update{ID: 7, Author: "coordinator", Host: "mac", RequiresReply: true,
		Choices: []string{control.ChoiceWait, control.ChoiceMove, control.ChoiceStop}, Recommended: &zero, Body: fleetBody}
	limitQ := control.Update{ID: 8, Author: "coordinator", Host: "mac", RequiresReply: true,
		Choices: []string{control.ChoiceWaitReset, control.ChoiceMoveOne}, Recommended: &one, Body: "t1 is at claude's limit."}
	refusedQ := control.Update{ID: 9, Author: "coordinator", Host: "mac", RequiresReply: true,
		Choices: []string{control.ChoiceWaitFix, "Stop t1"}, Recommended: &zero, Body: "t1 cannot start."}
	agentQ := control.Update{ID: 10, Item: "t9", Author: "a3", RequiresReply: true,
		Choices: []string{"Stop the old path", "Move on"}, Recommended: &one, Body: "Which?"}
	for _, c := range []struct {
		u    control.Update
		want []string
	}{
		{coordinatorQ, []string{"success", "danger", "danger"}},
		{limitQ, []string{"", "success"}},
		{refusedQ, []string{"success", "danger"}},
		{agentQ, []string{"", "success"}},
	} {
		text, keys := question(c.u, "")
		if strings.Contains(text, "★") {
			t.Errorf("a star in %q", text)
		}
		for i, row := range keys.Rows {
			if len(row) != 1 || row[0].Text != c.u.Choices[i] || row[0].Style != c.want[i] || row[0].Data != callbackData(c.u.ID, i) {
				t.Errorf("question %d button %d: %+v, want style %q", c.u.ID, i, row, c.want[i])
			}
		}
	}
}

func TestKindOfPicksATemplateFromTheKindTheAuthorAndTheFields(t *testing.T) {
	plan := &control.Item{Kind: "plan", State: "done"}
	for _, c := range []struct {
		u    control.Update
		want string
	}{
		{control.Update{RequiresReply: true, Host: "mac"}, control.NoticeFleetQuestion},
		{control.Update{RequiresReply: true, Host: "mac", Item: "t1"}, control.NoticeQuestion},
		{control.Update{RequiresReply: true, Parts: control.Parts{Notice: control.NoticeHost}}, control.NoticeQuestion},
		{control.Update{Author: "a3", Parts: control.Parts{Notice: control.NoticeSession}}, control.NoticeSession},
		{control.Update{Author: "coordinator", Parts: control.Parts{Notice: "unknown"}}, control.NoticeGeneric},
		{control.Update{Author: "a3", Body: "Ruling (risk: review): x"}, control.NoticeRulings},
		{control.Update{Author: "operator", Body: "Ruling (risk: review): x"}, control.NoticeGeneric},
		{control.Update{Author: "a3", Host: "mac", Body: "note"}, control.NoticeGeneric},
		{control.Update{Author: "coordinator", Host: "mac"}, control.NoticeHost},
		{control.Update{Author: "coordinator", Item: "p1", Snapshot: plan, Body: control.PlanCompleteLead + "\nt1: x"}, control.NoticePlanComplete},
		{control.Update{Author: "coordinator", Item: "p1", Snapshot: plan, Body: "Released, with a background job still running."}, control.NoticeGeneric},
		{control.Update{Author: "coordinator", Item: "t1", Snapshot: &control.Item{Kind: "task"}, Body: control.PlanCompleteLead}, control.NoticeGeneric},
	} {
		if got := kindOf(c.u); got != c.want {
			t.Errorf("%+v: %q, want %q", c.u, got, c.want)
		}
	}
}

func TestHeadersFallBackAndCutTheTitle(t *testing.T) {
	for _, c := range []struct {
		u    control.Update
		want string
	}{
		{control.Update{Item: "t9", Author: "coordinator", Body: "x"}, "ℹ️ <b>Notice</b> · t9"},
		{control.Update{Author: "coordinator", Body: "x"}, "ℹ️ <b>Notice</b>"},
		{control.Update{Item: "t9", Author: "coordinator", Snapshot: &control.Item{Title: strings.Repeat("long ", 30)}, Body: "x"},
			"ℹ️ <b>Notice</b> · t9 long long long long long long long long long long long long long…"},
		{control.Update{Item: "t9", Author: "coordinator", Snapshot: &control.Item{Title: strings.Repeat("spaced \n\t ", 30)}, Body: "x"},
			"ℹ️ <b>Notice</b> · t9 spaced spaced spaced spaced spaced spaced spaced spaced spaced…"},
		{control.Update{Item: "t9", Author: "coordinator", RequiresReply: true, Body: "x"}, "❓ <b>Question</b> · t9"},
		{control.Update{Host: "mac", Author: "coordinator", RequiresReply: true, Body: "x", Choices: []string{"Other"}}, "🔌 <b>Host mac</b>"},
	} {
		text, _ := question(c.u, "")
		header, _, _ := strings.Cut(text, "\n")
		if header != c.want || units(plain(header)) > headerLimit {
			t.Errorf("header %q, want %q", header, c.want)
		}
	}
}

func TestACutLandsOutsideTagsWithAPointer(t *testing.T) {
	u := control.Update{ID: 4, Item: "t9", Author: "coordinator", Snapshot: taskT9,
		Parts: control.Parts{Lead: "Lead.", Detail: strings.Repeat("ab ", 1500)}}
	text := info(u, "")
	if !strings.HasSuffix(text, "…</blockquote>\n\nCut at "+strconv.Itoa(entryLimit)+" characters; read it whole with <code>engine updates t9</code>") {
		t.Errorf("cut %q", text[len(text)-150:])
	}
	fleet := control.Update{ID: 6, Author: "coordinator", Host: "mac", RequiresReply: true, Body: strings.Repeat("x", 5000)}
	if text, _ := question(fleet, ""); !strings.HasSuffix(text, "<code>engine inbox</code>") {
		t.Errorf("fleet cut %q", text[len(text)-150:])
	}
	if got := cutUnits("one two three", 9); got != "one two…" {
		t.Errorf("cut at a word: %q", got)
	}
	if got := cutUnits("one two three", 8); got != "one two…" {
		t.Errorf("cut at a word's end: %q", got)
	}
	if got := cutUnits("abcdefgh", 4); got != "abc…" {
		t.Errorf("cut mid-word: %q", got)
	}
	if got := cutUnits("😀😀😀", 4); got != "😀…" {
		t.Errorf("cut counts UTF-16: %q", got)
	}
}

func TestAFleetQuestionWithPartsShowsItsTasksLine(t *testing.T) {
	u := control.Update{ID: 6, Author: "coordinator", Host: "mac", RequiresReply: true, Class: "environment",
		Choices: []string{control.ChoiceWait, control.ChoiceMove}, Recommended: &zero,
		Parts: control.Parts{Notice: control.NoticeFleetQuestion, Lead: "mac has been unreachable. 2 tasks run there.",
			Detail: "Tasks: t1, t2.\n\nWait: each resumes. Move: `engine host move mac` moves them."}}
	text, _ := question(u, "")
	want := "🔌 <b>mac unreachable</b>\nmac has been unreachable. 2 tasks run there.\nTasks: t1, t2.\n\n" +
		"<b>Wait for it:</b> each resumes.\n<b>Move its tasks:</b> <code>engine host move mac</code> moves them."
	if text != want {
		t.Errorf("rendered\n%s\nwant\n%s", text, want)
	}
}

func TestARefusedLaunchFoldsItsReasonAndShowsItsItems(t *testing.T) {
	stop := "Stop: holds each task."
	for _, c := range []struct{ detail, want string }{
		{"Items: t1, t2.\n\nmac refused: exec: <claude> not found\n\nWait: fix the host. " + stop,
			"🔌 <b>mac refuses to launch</b>\n2 items cannot start.\nItems: t1, t2.\n\n<b>Wait for the fix:</b> fix the host.\n" +
				"<b>Stop them:</b> holds each task.\n\n<blockquote expandable>mac refused: exec: &lt;claude&gt; not found</blockquote>"},
		{"mac refused: boom\n\nWait: fix the host. " + stop,
			"🔌 <b>mac refuses to launch</b>\n2 items cannot start.\n\n<b>Wait for the fix:</b> fix the host.\n" +
				"<b>Stop them:</b> holds each task.\n\n<blockquote expandable>mac refused: boom</blockquote>"},
	} {
		u := control.Update{ID: 6, Author: "coordinator", Host: "mac", RequiresReply: true, Class: "environment",
			Choices: []string{control.ChoiceWaitFix, "Stop them"}, Recommended: &zero,
			Parts: control.Parts{Notice: control.NoticeFleetQuestion, Lead: "2 items cannot start.", Detail: c.detail}}
		if text, _ := question(u, ""); text != c.want {
			t.Errorf("rendered\n%s\nwant\n%s", text, c.want)
		}
	}
}

func TestFleetLinesFallBackWhenAChoiceHasNoLabel(t *testing.T) {
	u := control.Update{ID: 6, Author: "coordinator", Host: "mac", RequiresReply: true, Class: "environment",
		Choices: []string{control.ChoiceWait, "Reboot it"}, Recommended: &zero, Body: fleetBody}
	text, _ := question(u, "")
	if !strings.Contains(text, "<b>Recommend:</b> Wait for it") || !strings.Contains(text, "<blockquote expandable>Wait: each") {
		t.Errorf("fallback %q", text)
	}
	rest, lines := choiceLines("Before. Wait: a. Move: b. Stop: c.", []string{"Wait", "Move", "Stop"})
	if rest != "Before." || len(lines) != 3 || lines[2].text != "c." {
		t.Errorf("lines %q %+v", rest, lines)
	}
	if _, lines = choiceLines("Await: a.", []string{"Await x", "Wait"}); lines != nil {
		t.Errorf("a label inside a word matched: %+v", lines)
	}
}

func TestCodeSpansPairBackticks(t *testing.T) {
	for in, want := range map[string]string{
		"a`b`c": "a<code>b</code>c", "a`b": "a`b", "a`b`c`d": "a<code>b</code>c`d", "``": "<code></code>",
	} {
		if got := codeSpans(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}

func TestStoredTextIsEscapedUnlessRenderedAsHTML(t *testing.T) {
	if got := stored("t1 Title\n<b> & x"); got != "t1 Title\n&lt;b&gt; &amp; x" {
		t.Error(got)
	}
	if got := answered("t1 a < b", "Answered: <yes>"); got != "t1 a &lt; b\n\n✅ Answered: &lt;yes&gt;" {
		t.Error(got)
	}
	balanced(t, answered("t1 a < b", "Already answered"))
	long := "Answered: " + strings.Repeat("typed ", 150)
	if got := answered("t1 short", long); !strings.HasSuffix(got, html.EscapeString(long)) {
		t.Errorf("a short question cut its answer: %q", got)
	}
	full := info(control.Update{Item: "t9", Author: "coordinator", Body: strings.Repeat("x ", 3000)}, "")
	if got := answered(full, long); units(plain(got)) > telegramLimit || !strings.HasSuffix(got, "…") {
		t.Errorf("a full question's answer is not cut to fit: %d", units(plain(got)))
	}
}

func TestCallbacksRoundTrip(t *testing.T) {
	for _, id := range []int{1, 42, math.MaxInt} {
		for index := range 6 {
			data := callbackData(id, index)
			got, choice, ok := parseCallback(data)
			if len(data) > 64 || !ok || got != id || choice != index {
				t.Fatalf("callback %q: %d %d %t", data, got, choice, ok)
			}
		}
	}
	for _, data := range []string{"q:0:1", "q:1:6", "q:1:-1", "q:1:x", "x:1:0", "q:1:0:1", strings.Repeat("x", 65)} {
		if _, _, ok := parseCallback(data); ok {
			t.Fatalf("accepted %q", data)
		}
	}
	if clip("short", 1000) != "short" || clip("abcdef", 4) != "abc…" {
		t.Fatal("clip")
	}
}

func TestDigestMarksAcknowledgedEntriesAndLeavesThemRoom(t *testing.T) {
	got := digest([]control.TelegramDelivery{{Text: "one <x>"}, {Text: "ℹ️ <b>Notice</b> · t1", Settled: true}})
	if got != "ℹ️ <b>Engine notices</b>\n\none &lt;x&gt;\n\n✓ ℹ️ <b>Notice</b> · t1" {
		t.Fatal(got)
	}
	var rows []control.TelegramDelivery
	for range 400 {
		rows = append(rows, control.TelegramDelivery{Text: "short message"})
	}
	if digestFits(rows) {
		t.Fatal("oversized digest accepted")
	}
	for !digestFits(rows) {
		rows = rows[:len(rows)-1]
	}
	for i := range rows {
		rows[i].Settled = true
	}
	if units(plain(digest(rows))) > MessageLimit {
		t.Fatal("acknowledged digest exceeds the limit")
	}
	long := control.Update{Item: "t9", Author: "coordinator", Body: strings.Repeat("x ", 3000)}
	if !digestFits([]control.TelegramDelivery{{Text: info(long, "")}}) {
		t.Fatal("one long entry does not fit a digest of its own")
	}
}
