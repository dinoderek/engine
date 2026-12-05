package cli

import (
	"fmt"
	"strings"
	"testing"
)

// paneLook is what the browser computes for one pane: its ground, the
// widths of its four borders (top, right, bottom, left) with its radius,
// and the colour of a side hairline.
type paneLook struct{ Ground, Borders, Hairline string }

// viewLook is what it computes across the plans, sessions and panel views.
type viewLook struct {
	Roles                        map[string]string
	List, Pane, Panel, Sessions  paneLook
	Selected, SessionSelected    string
	CurrentLink                  string
	Head, SessionsHead           string
	Operator, Other, Anchored    string
	Rows, SessionRows            []float64
	Code, CodeGround, Pre, PreBy string
}

// paneOf reads a pane's look by element ID; the side argument names the
// border whose colour is its hairline.
const paneOf = `const pane = (id, side) => { const c = getComputedStyle(document.getElementById(id));
	return { Ground: c.backgroundColor, Hairline: side ? c['border' + side + 'Color'] : '',
		Borders: [c.borderTopWidth, c.borderRightWidth, c.borderBottomWidth, c.borderLeftWidth, c.borderTopLeftRadius].join(' ') }; };
	const label = (n) => { const c = getComputedStyle(n); return [c.fontWeight, c.fontSize, c.lineHeight, c.color].join(' '); };`

// viewsLook checks the Ledger plan list, task pane, sessions table, item
// panel, thread and rendered Markdown in light and dark: every pane is on
// the ground with no box, only hairlines; the selected row is on wash; a
// table head is in the label role; rows are at least 40px; in a thread the
// operator's name is bold in ink, another author's muted, and the anchored
// message on wash; code in a description is mono on wash. At a phone's
// width, checked in dark, the tables stack and the panel fills the
// screen on the ground.
func viewsLook(t *testing.T, b *browser, w *world, shots string) {
	b.viewport(1280, 900, false)
	defer scheme(b, "")
	thread := fmt.Sprintf("#/plans/%s/%s?state=all&panel=%s&tab=communications&update=%d", w.rollout.ID, w.plansView.ID, w.links.ID, w.linksQuestion)
	for _, theme := range []string{"light", "dark"} {
		scheme(b, theme)
		visit(b, thread, fmt.Sprintf("document.querySelector('#plans li a') !== null && document.querySelectorAll('#messages li').length === 3 && document.querySelector('#task-%s.selected') !== null && document.querySelector('.message.anchored') !== null && getComputedStyle(document.body).backgroundColor === %q",
			w.plansView.ID, roleColours[theme].ground))
		var look viewLook
		b.value(fmt.Sprintf(`(() => { %s %s
			const authors = [...document.querySelectorAll('#messages .author')];
			return { Roles: Object.fromEntries(['ground', 'wash', 'line', 'ink', 'muted'].map((r) => [r, role(r)])),
				List: pane('list', 'Right'), Pane: pane('pane', ''), Panel: pane('panel', 'Left'),
				Selected: getComputedStyle(document.querySelector('#task-%s td')).backgroundColor,
				Head: label(document.querySelector('#pane th')),
				Operator: label(authors.find((a) => a.classList.contains('operator'))),
				Other: label(authors.find((a) => !a.classList.contains('operator'))),
				Anchored: getComputedStyle(document.querySelector('.message.anchored')).backgroundColor,
				Rows: [...document.querySelectorAll('#pane tbody tr, #plans li:has(a)')].map((r) => r.getBoundingClientRect().height) }; })()`,
			roleProbe, paneOf, w.plansView.ID), &look)
		b.screenshot(shots, "views-"+theme)
		visit(b, fmt.Sprintf("#/sessions?panel=%s&tab=communications&update=%d", w.plansView.ID, w.plansViewSay),
			fmt.Sprintf("document.querySelector('#session-%s a[aria-current]') !== null && document.querySelector('.message.anchored') !== null", w.plansView.ID))
		b.value(fmt.Sprintf(`(() => { %s %s
			return { Sessions: pane('sessions', ''), SessionsHead: label(document.querySelector('#sessions th')),
				SessionSelected: getComputedStyle(document.querySelector('#sessions tr:has(a[aria-current]) td')).backgroundColor,
				CurrentLink: getComputedStyle(document.querySelector('#sessions a[aria-current]')).textDecorationThickness,
				SessionRows: [...document.querySelectorAll('#sessions tbody tr')].map((r) => r.getBoundingClientRect().height) }; })()`, roleProbe, paneOf), &look)
		visit(b, fmt.Sprintf("#/plans/%s?panel=%s", w.rollout.ID, w.rollout.ID), "document.querySelector('#view-description pre code') !== null")
		b.value(`(() => { const code = getComputedStyle(document.querySelector('#view-description td code')), pre = getComputedStyle(document.querySelector('#view-description pre'));
			return { Code: code.fontFamily, CodeGround: code.backgroundColor, Pre: pre.backgroundColor, PreBy: pre.borderTopWidth + ' ' + getComputedStyle(document.querySelector('#view-description pre code')).fontFamily }; })()`, &look)
		checkViews(t, theme, look)
		b.screenshot(shots, "description-"+theme)
	}
	phonePanes(t, b, w, shots)
}

// visit moves the page to hash and waits until ready holds.
func visit(b *browser, hash, ready string) {
	b.t.Helper()
	b.do("Runtime.evaluate", map[string]any{"expression": fmt.Sprintf("location.hash = %q", hash)})
	b.waitFor(hash, ready)
}

func checkViews(t *testing.T, theme string, look viewLook) {
	t.Helper()
	r := look.Roles
	for name, p := range map[string]struct {
		got                paneLook
		borders, hairlines string
	}{
		"plan list":      {look.List, "0px 1px 0px 0px 0px", r["line"]},
		"task pane":      {look.Pane, "0px 0px 0px 0px 0px", ""},
		"item panel":     {look.Panel, "0px 0px 0px 1px 0px", r["line"]},
		"sessions table": {look.Sessions, "0px 0px 0px 0px 0px", ""},
	} {
		if p.got.Ground != r["ground"] || p.got.Borders != p.borders || p.got.Hairline != p.hairlines {
			t.Errorf("%s: the %s is on %s with borders and radius %s in %q; want the ground %s with borders %s, hairlines in %q", theme, name, p.got.Ground, p.got.Borders, p.got.Hairline, r["ground"], p.borders, p.hairlines)
		}
	}
	if look.Selected != r["wash"] || look.SessionSelected != r["wash"] || look.Anchored != r["wash"] {
		t.Errorf("%s: the selected task row on %s, the selected session on %s, the anchored message on %s; want wash %s", theme, look.Selected, look.SessionSelected, look.Anchored, r["wash"])
	}
	// A selected session that needs feedback keeps its attention ground, so
	// its current link is marked by a heavier underline, not by colour alone.
	if look.CurrentLink != "2px" {
		t.Errorf("%s: the current session link's underline is %s thick, want 2px", theme, look.CurrentLink)
	}
	if want := "600 12px 16px " + r["muted"]; look.Head != want || look.SessionsHead != want {
		t.Errorf("%s: table heads %q and %q, want the label role %q", theme, look.Head, look.SessionsHead, want)
	}
	if look.Operator != "600 12px 16px "+r["ink"] || look.Other != "400 12px 16px "+r["muted"] {
		t.Errorf("%s: the operator's name %q, another author %q; want bold in ink, the other muted", theme, look.Operator, look.Other)
	}
	if len(look.Rows) < 7 || len(look.SessionRows) == 0 {
		t.Errorf("%s: measured %d plan and task rows and %d session rows; want the plan list, six tasks and the sessions", theme, len(look.Rows), len(look.SessionRows))
	}
	for _, h := range append(look.Rows, look.SessionRows...) {
		if h < 40 {
			t.Errorf("%s: plan and task rows %v, session rows %v; want each at least 40px", theme, look.Rows, look.SessionRows)
			break
		}
	}
	if !strings.HasPrefix(look.Code, `"IBM Plex Mono",`) || look.CodeGround != r["wash"] || look.Pre != r["wash"] || look.PreBy != `0px "IBM Plex Mono", ui-monospace, SFMono-Regular, Menlo, monospace` {
		t.Errorf("%s: code in %s on %s, a block on %s with border and font %s; want mono on wash %s, no box", theme, look.Code, look.CodeGround, look.Pre, look.PreBy, r["wash"])
	}
}

// phonePanes checks the views at a phone's width: the task and sessions
// tables stack, and the item panel fills the screen on the ground, with no
// border, and no control under 44px.
func phonePanes(t *testing.T, b *browser, w *world, shots string) {
	b.viewport(390, 844, true)
	defer b.viewport(1280, 900, false)
	visit(b, "#/sessions", "document.querySelectorAll('#sessions tbody tr').length > 0")
	stacked := "getComputedStyle(document.querySelector('%s thead')).display === 'none' && getComputedStyle(document.querySelector('%s td')).display === 'block'"
	var ok bool
	b.value(fmt.Sprintf(stacked, "#sessions", "#sessions"), &ok)
	check(t, ok, "the sessions table does not stack at a phone's width")
	visit(b, fmt.Sprintf("#/plans/%s?panel=%s&tab=communications", w.rollout.ID, w.links.ID), "document.querySelectorAll('#messages li').length === 3")
	b.value(fmt.Sprintf(stacked, "#pane", "#pane"), &ok)
	check(t, ok, "the task table does not stack at a phone's width")
	var panel struct {
		Box                    []float64
		Ground, Borders, Wants string
	}
	b.value(fmt.Sprintf(`(() => { %s %s const p = pane('panel', ''), r = document.getElementById('panel').getBoundingClientRect();
		return { Box: [r.left, r.top, r.width, r.height, window.innerWidth, window.innerHeight], Ground: p.Ground, Borders: p.Borders, Wants: role('ground') }; })()`, roleProbe, paneOf), &panel)
	x := panel.Box
	if len(x) != 6 || x[0] != 0 || x[1] != 0 || x[2] != x[4] || x[3] != x[5] || panel.Ground != panel.Wants || panel.Borders != "0px 0px 0px 0px 0px" {
		t.Errorf("the phone panel: box %v, on %s with borders %s; want the whole screen on the ground %s, no border", x, panel.Ground, panel.Borders, panel.Wants)
	}
	fitsAPhone(t, b, "the item panel")
	b.screenshot(shots, "phone-panel")
}
