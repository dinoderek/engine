package cli

import (
	"fmt"
	"strings"
	"testing"
)

// roleProbe resolves a role token to the form the browser computes colours
// in, by colouring a probe with it: role('wash') is "rgb(243, 245, 248)" in
// light.
const roleProbe = `const role = (name) => { const p = document.createElement('span'); p.style.color = 'var(--' + name + ')';
	document.body.append(p); const c = getComputedStyle(p).color; p.remove(); return c; };`

// cardLook is what the browser computes for a question's card in the inbox.
type cardLook struct {
	Roles                           map[string]string
	Ground, Sides, Rule             string
	Chip, ChipGround                string
	Stuck, StuckGround              string
	Recommended, Choice, ChoiceRule string
	Note, NoteSides, NoteRule       string
}

// check compares the card's look in theme with the style's.
func (look cardLook) check(t *testing.T, theme string) {
	t.Helper()
	r := look.Roles
	if look.Ground != "rgba(0, 0, 0, 0)" || look.Sides != "0px 0px 0px 0px" || look.Rule != "1px "+r["line"] {
		t.Errorf("%s: the card has ground %s, sides and radius %s, rule %s; want no box, only a %s hairline under it", theme, look.Ground, look.Sides, look.Rule, r["line"])
	}
	if look.Chip != r["attention"] || look.ChipGround != r["attention-ground"] {
		t.Errorf("%s: the question chip is %s on %s, want the attention roles %s on %s", theme, look.Chip, look.ChipGround, r["attention"], r["attention-ground"])
	}
	if look.Stuck != r["ink"] || look.StuckGround != r["wash"] {
		t.Errorf("%s: the stuck chip is %s on %s, want ink %s on wash %s", theme, look.Stuck, look.StuckGround, r["ink"], r["wash"])
	}
	if look.Recommended != r["wash"] || look.Choice != r["ground"] || look.ChoiceRule != "1px "+r["line"] {
		t.Errorf("%s: the recommended choice on %s, another on %s ruled %s; want wash, ground and a %s hairline", theme, look.Recommended, look.Choice, look.ChoiceRule, r["line"])
	}
	if look.Note != r["wash"] || look.NoteSides != "0px 0px 0px" || look.NoteRule != "1px "+r["muted"] {
		t.Errorf("%s: the note field on %s, sides %s, rule %s; want wash, underlined in %s", theme, look.Note, look.NoteSides, look.NoteRule, r["muted"])
	}
}

// sheetLook is what it computes for the open confirm sheet: its surface,
// the dimmed page behind it, and what a pointer over the page reaches.
type sheetLook struct {
	Roles                map[string]string
	Ground, Border, Back string
	Hit                  string
	Focus                []string
}

// inboxAndSheetLook checks the Ledger inbox card and confirm sheet in light
// and dark: a card has no box of its own, only a hairline under it; its
// question chip takes the attention roles and a stuck plan's is ink on wash; its choices are hairline rows
// with the recommended one on wash; and its note field is wash, underlined.
// The confirm sheet has the ground and a line border over the dimmed page,
// which a pointer cannot reach and Tab does not leave the sheet for.
func inboxAndSheetLook(t *testing.T, b *browser, w *world, q phoneQuestions, shots string) {
	b.viewport(1280, 900, false)
	defer scheme(b, "")
	card := fmt.Sprintf("#card-%d", q.first)
	b.do("Runtime.evaluate", map[string]any{"expression": "location.hash = '#/inbox?pstate=all'"})
	b.do("Runtime.evaluate", map[string]any{"expression": "document.dispatchEvent(new Event('visibilitychange'))"})
	b.waitFor("the question with choices and the stuck plan", fmt.Sprintf("document.querySelector('%s .choice.recommended') !== null && document.querySelector('.badge.stuck') !== null", card))
	for _, theme := range []string{"light", "dark"} {
		scheme(b, theme)
		b.waitFor(theme+" colours", fmt.Sprintf("getComputedStyle(document.body).backgroundColor === %q", roleColours[theme].ground))
		var look cardLook
		b.value(fmt.Sprintf(`(() => { %s
			const card = document.querySelector(%q), c = getComputedStyle(card);
			const chip = getComputedStyle(card.querySelector('.badge.question'));
			const stuck = getComputedStyle(document.querySelector('.badge.stuck'));
			const rec = getComputedStyle(card.querySelector('.choice.recommended'));
			const other = getComputedStyle(card.querySelector('.choice:not(.recommended)'));
			const note = getComputedStyle(card.querySelector('.note'));
			return { Roles: Object.fromEntries(['ground', 'ink', 'wash', 'line', 'muted', 'attention', 'attention-ground'].map((r) => [r, role(r)])),
				Ground: c.backgroundColor, Sides: [c.borderTopWidth, c.borderRightWidth, c.borderLeftWidth, c.borderBottomLeftRadius].join(' '),
				Rule: c.borderBottomWidth + ' ' + c.borderBottomColor,
				Chip: chip.color, ChipGround: chip.backgroundColor, Stuck: stuck.color, StuckGround: stuck.backgroundColor,
				Recommended: rec.backgroundColor, Choice: other.backgroundColor, ChoiceRule: other.borderBottomWidth + ' ' + other.borderBottomColor,
				Note: note.backgroundColor, NoteSides: [note.borderTopWidth, note.borderRightWidth, note.borderLeftWidth].join(' '),
				NoteRule: note.borderBottomWidth + ' ' + note.borderBottomColor }; })()`, roleProbe, card), &look)
		look.check(t, theme)
		b.screenshot(shots, "inbox-"+theme)
	}

	b.do("Runtime.evaluate", map[string]any{"expression": fmt.Sprintf("location.hash = '#/plans/%s'", w.rollout.ID)})
	stop := fmt.Sprintf(`[data-key="act-pane-%s-task-stop"]`, w.plansView.ID)
	tapUntil(b, stop, "the confirm sheet", "!document.getElementById('sheet-back').hidden")
	b.waitFor("the confirm sheet", "!document.getElementById('sheet-back').hidden && document.activeElement.id === 'sheet-cancel'")
	for _, theme := range []string{"light", "dark"} {
		scheme(b, theme)
		b.waitFor(theme+" colours", fmt.Sprintf("getComputedStyle(document.body).backgroundColor === %q", roleColours[theme].ground))
		for i := 0; i < 4; i++ {
			b.press("Tab")
		}
		var look sheetLook
		b.value(fmt.Sprintf(`(() => { %s
			const sheet = getComputedStyle(document.getElementById('sheet'));
			const at = document.getElementById('tab-plans').getBoundingClientRect();
			const hit = document.elementFromPoint(at.left + at.width / 2, at.top + at.height / 2);
			return { Roles: { ground: role('ground'), line: role('line'), scrim: role('scrim') },
				Ground: sheet.backgroundColor, Back: getComputedStyle(document.getElementById('sheet-back')).backgroundColor,
				Border: [sheet.borderTopWidth, sheet.borderRightWidth, sheet.borderBottomWidth, sheet.borderLeftWidth].join(' ') + ' ' + sheet.borderTopColor,
				Hit: hit ? hit.id : '', Focus: [document.getElementById('sheet').contains(document.activeElement) ? 'inside' : document.activeElement.id] }; })()`, roleProbe), &look)
		r := look.Roles
		if look.Ground != r["ground"] || look.Border != "1px 1px 1px 1px "+r["line"] {
			t.Errorf("%s: the sheet on %s bordered %s, want the ground %s with a %s line", theme, look.Ground, look.Border, r["ground"], r["line"])
		}
		if look.Back != r["scrim"] || !strings.HasPrefix(look.Back, "rgba(") {
			t.Errorf("%s: the page behind the sheet is under %s, want the translucent scrim %s", theme, look.Back, r["scrim"])
		}
		if look.Hit != "sheet-back" || strings.Join(look.Focus, "") != "inside" {
			t.Errorf("%s: a pointer over the Plans tab reaches %q and Tab moved focus to %v; want the scrim, and focus inside the sheet", theme, look.Hit, look.Focus)
		}
		b.screenshot(shots, "sheet-"+theme)
	}
	b.press("Escape")
	b.waitFor("the sheet closed", "document.getElementById('sheet-back').hidden")
}
