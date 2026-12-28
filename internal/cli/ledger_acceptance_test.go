package cli

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/hostops"
	"github.com/dinoderek/engine/internal/session"
)

// The mark shape of each task summary and each session state, as
// docs/dashboard-style.md assigns them.
var (
	taskShapes    = map[string]string{"done": "filled dot", "in-progress": "thick ring", "ready": "thin ring", "blocked": "filled square"}
	sessionShapes = map[string]string{"working": "thick ring", "waiting": "thin ring", "live": "thin ring",
		"limited": "filled square", "unknown": "filled square", "exited": "dash"}
)

// ledgerView is one view the suite audits: where it is, when it is ready,
// the attention selectors it must show, and the marks it must carry.
type ledgerView struct {
	name, hash, ready string
	attention         []string
	marks             map[string]string
}

// TestLedgerDashboardInBrowser proves the dashboard's style rules end to
// end on the real dashboard, in light and dark, at a desktop's and a
// phone's width: every colour role resolves to its value; every text
// clears 4.5:1 on its computed ground and every status mark 3:1; only an
// open question, needs feedback and stale data take the attention colours;
// each task summary and session state has its own mark beside its label;
// the panes sit on the ground with no box, and the phone panel fills the
// screen; only the operator's name is bold in a thread; text is in Inter,
// titles at 600, and only IDs, hosts and code in IBM Plex Mono; every
// control is a 44px target on a phone; and both fonts load from the page's
// origin, with no request leaving it. Each rule in the violations table,
// broken once, fails its check.
//
// TestDashboardInBrowser proves the rest in the browser: the theme control
// cycles and its choice holds from the first paint after a reload, and
// system follows the device (ui_style_test.go); the confirm sheet's
// surface and the inbox card's parts (ui_card_style_test.go); table heads,
// selected rows and row heights (ui_views_style_test.go). The unit checks
// of the stylesheet live in internal/ui.
func TestLedgerDashboardInBrowser(t *testing.T) {
	t.Parallel()
	path, ok := findBrowser()
	if !ok {
		t.Skip("no Chromium-family browser is installed")
	}
	s := newControlStack(t, "devbox", "mac")
	w := seedWorld(t, s)
	windows := ledgerWorld(t, s, w)
	for name, h := range s.hosts {
		h.set(windows[name], nil)
	}
	s.observe()
	d := startDashboard(t, s)
	b := launchBrowser(t, path)
	shots := os.Getenv(screenshotsVar)
	if shots == "" {
		shots = t.TempDir()
	}
	b.viewport(1280, 900, false)
	b.navigate(d.base + "/#/inbox")
	// Room for every request the suite's visits and refreshes make, so the
	// origin check sees the late ones too.
	b.do("Runtime.evaluate", map[string]any{"expression": "performance.setResourceTimingBufferSize(100000)"})
	views := ledgerViews(w)
	defer scheme(b, "")
	for _, size := range []struct {
		name          string
		width, height int
		phone         bool
	}{{"desktop", 1280, 900, false}, {"phone", 390, 844, true}} {
		b.viewport(size.width, size.height, size.phone)
		for _, theme := range []string{"light", "dark"} {
			scheme(b, theme)
			for _, v := range views {
				visit(b, v.hash, v.ready+fmt.Sprintf(" && getComputedStyle(document.body).backgroundColor === %q", rgbOf(ledgerRoles[theme]["ground"])))
				at := fmt.Sprintf("%s, %s, %s", v.name, theme, size.name)
				report(t, ledgerProblems(at, theme, size.phone, v, audit(b, theme)))
				if size.phone {
					fitsAPhone(t, b, at)
				}
				b.screenshot(shots, fmt.Sprintf("ledger-%s-%s-%s", size.name, theme, strings.ReplaceAll(v.name, " ", "-")))
			}
		}
	}
	violationsFail(t, b, views[1])
	staleInBothThemes(t, b, s, w, shots)
}

func report(t *testing.T, problems []string) {
	t.Helper()
	for _, p := range problems {
		t.Error(p)
	}
}

// ledgerWorld adds to the shared world the session states it lacks: a
// session stopped on a usage limit, one whose window has gone, and one on a
// host the observer does not know. It returns each host's windows.
func ledgerWorld(t *testing.T, s *controlStack, w *world) map[string][]hostops.Window {
	t.Helper()
	sd := &seeder{t: t, s: s, op: s.operator(), w: w, workers: map[string]control.Client{}}
	// Their own plan, which no open question holds.
	plan := sd.plan(w.beta, "Session states", "## Outcome\n\nEvery state shows.\n")
	sd.call(sd.op, control.Request{Op: "approve", ID: plan.ID, Version: plan.Version})
	sd.state(sd.op, plan.ID, "planned")
	card := "## Outcome\n\nWorks.\n"
	limited, gone, unseen := sd.task(plan, "Usage limit", card), sd.task(plan, "Audit log", card), sd.task(plan, "Rate limits", card)
	sd.run(limited, "mac", "@4")
	sd.run(gone, "devbox", "@5")
	sd.run(unseen, "offsite", "@1")
	initiative := sd.create(control.Item{Kind: "initiative", Word: "speed", Repo: w.alpha.ID, Title: "Twice as fast", Body: "# Goal\n\nServe a page in `10 ms`, see [the notes](https://example.test/notes).\n"})
	sd.create(control.Item{Kind: "plan", Repo: w.alpha.ID, Title: "Measure first", Body: "Draft.", Initiative: &control.InitiativeLink{ID: initiative.ID}})
	sd.call(sd.op, control.Request{Op: control.OpRound, ID: initiative.ID, Round: &control.RoundRequest{Kind: control.RoundReview}})
	sd.call(sd.op, control.Request{Op: "say", ID: initiative.ID, Body: "Mind the cost"})
	sd.create(control.Item{Kind: "initiative", Word: "quiet", Repo: w.beta.ID, Title: "Fewer alerts", Body: "Half as many."})
	w.speed = initiative
	windows := map[string][]hostops.Window{"devbox": w.windowsFor("devbox"), "mac": w.windowsFor("mac")}
	windows["mac"] = append(windows["mac"], hostops.Window{Name: fmt.Sprintf("beta-%d", control.Number(limited.ID)), ID: "@4", Alive: true, State: session.StateLimited})
	return windows
}

// ledgerViews are the views the suite audits: the inbox's open questions;
// a plan's task pane with every summary, beside a thread holding the
// operator's and an agent's messages and an open question; the sessions in
// every state, with feedback requests; a description with code; and the
// initiatives, with the page of one.
func ledgerViews(w *world) []ledgerView {
	return []ledgerView{
		{name: "inbox", hash: "#/inbox?pstate=all", ready: "document.querySelectorAll('#cards li').length === 2",
			attention: []string{".badge.question"}},
		{name: "plan and thread", hash: fmt.Sprintf("#/plans/%s/%s?state=all&panel=%s&tab=communications&update=%d", w.rollout.ID, w.plansView.ID, w.links.ID, w.linksQuestion),
			ready:     fmt.Sprintf("document.querySelectorAll('#messages li').length === 3 && document.querySelector('#task-%s.selected') !== null && document.querySelectorAll('#pane .count').length === 4", w.plansView.ID),
			attention: []string{".question.open"}, marks: taskShapes},
		{name: "sessions", hash: "#/sessions", ready: "document.querySelectorAll('#sessions tbody tr').length === 9",
			attention: []string{".sessions-head .need", "tr.needs-feedback td"}, marks: sessionShapes},
		{name: "description", hash: fmt.Sprintf("#/plans/%s?panel=%s", w.rollout.ID, w.rollout.ID), ready: "document.querySelector('#view-description pre code') !== null"},
		{name: "initiatives", hash: "#/initiatives", ready: "document.querySelectorAll('#initiative-list li').length === 2"},
		{name: "initiative", hash: "#/initiatives/" + w.speed.ID, ready: "document.querySelectorAll('#initiative-body h2').length === 6 && document.querySelectorAll('#initiative-messages li').length > 0"},
	}
}

// ledgerProblems are what is wrong in one view's audit: the roles, the
// contrast of every text and mark, the attention and font rules, the
// thread's weights, the titles, the fonts and requests, the marks and the
// panes.
func ledgerProblems(at, theme string, phone bool, v ledgerView, a ledgerAudit) []string {
	var out []string
	add := func(ok bool, format string, args ...any) {
		if !ok {
			out = append(out, at+": "+fmt.Sprintf(format, args...))
		}
	}
	for _, role := range slices.Sorted(maps.Keys(ledgerRoles[theme])) {
		add(a.Roles[role] == rgbOf(ledgerRoles[theme][role]), "role %s computes to %s, want %s", role, a.Roles[role], ledgerRoles[theme][role])
	}
	add(len(a.Unresolved) == 0 && strings.HasPrefix(a.Roles["scrim"], "rgba("), "roles unresolved %v, scrim %s", a.Unresolved, a.Roles["scrim"])
	add(a.Texts > 20, "only %d texts read", a.Texts)
	for _, list := range []struct {
		what     string
		problems []string
	}{
		{"text under 4.5:1", a.Contrast}, {"status marks under 3:1", a.Marks}, {"attention colours off their list", a.Amber},
		{"fonts off their role", a.Fonts}, {"bold in a thread beyond the operator's name", a.Bold}, {"titles off the title role", a.Titles},
		{"requests to another origin", a.Elsewhere},
	} {
		add(len(list.problems) == 0, "%s:\n  %s", list.what, strings.Join(list.problems, "\n  "))
	}
	for _, sel := range v.attention {
		add(slices.Contains(a.Attention, sel), "%s does not take the attention colours (they are on %v)", sel, a.Attention)
	}
	add(slices.Contains(a.Loaded, "Inter") && slices.Contains(a.Loaded, "IBM Plex Mono"), "loaded fonts %v", a.Loaded)
	if v.name == "plan and thread" {
		add(a.Operator > 0 && a.Others > 0, "the thread has %d operator and %d other authors, want both", a.Operator, a.Others)
	}
	out = append(out, markProblems(at, v.marks, a.States)...)
	return append(out, paneProblems(at, theme, phone, a.Panes)...)
}

// markProblems checks every mark on the view against its state's shape, and
// that the view shows every state it must.
func markProblems(at string, want map[string]string, marks []ledgerMark) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range marks {
		shape, ok := taskShapes[m.Kind]
		if !ok {
			shape, ok = sessionShapes[m.Kind]
		}
		seen[m.Kind] = true
		if !ok || m.Shape != shape || !m.First || !m.Hidden || m.Label == "" {
			out = append(out, fmt.Sprintf("%s: the %s mark is a %s (first %t, hidden %t) before %q; want a %s first in its label, hidden from screen readers", at, m.Kind, m.Shape, m.First, m.Hidden, m.Label, shape))
		}
		if m.Kind == "blocked" && m.Weight != "500" || m.Kind == "exited" && m.Line != "line-through" {
			out = append(out, fmt.Sprintf("%s: the %s label %q at weight %s, decoration %s", at, m.Kind, m.Label, m.Weight, m.Line))
		}
	}
	for _, state := range slices.Sorted(maps.Keys(want)) {
		if !seen[state] {
			out = append(out, fmt.Sprintf("%s: no %s mark", at, state))
		}
	}
	return out
}

// paneProblems checks every pane shown is on the ground with at most one
// ruled side and no radius, and that on a phone the item panel is fixed
// over the whole screen.
func paneProblems(at, theme string, phone bool, panes []ledgerPane) []string {
	var out []string
	ground := rgbOf(ledgerRoles[theme]["ground"])
	for _, p := range panes {
		if p.Ground != ground || p.Sides > 1 || p.Radius != "0px" {
			out = append(out, fmt.Sprintf("%s: #%s on %s with %d ruled sides and radius %s; want the ground %s, no box", at, p.ID, p.Ground, p.Sides, p.Radius, ground))
		}
		x := p.Box
		if p.ID == "panel" && phone && (p.Position != "fixed" || x[0] != 0 || x[1] != 0 || x[2] != x[4] || x[3] != x[5]) {
			out = append(out, fmt.Sprintf("%s: the phone panel is %s at %v, want fixed over the whole screen", at, p.Position, x))
		}
	}
	return out
}

// violations break each rule the audit checks once, in a stylesheet the
// page adopts, each paired with the problem it must raise.
var violations = []struct{ css, want string }{
	{".brand { color: var(--line); }", "text under 4.5:1"},
	{".mark-ready { border-color: var(--wash); }", "status marks under 3:1"},
	{".tab { color: var(--attention); }", "attention colours off their list"},
	{".status { font-family: \"IBM Plex Mono\", monospace; }", "fonts off their role"},
	{"#messages .author:not(.operator) { font-weight: 700; }", "bold in a thread beyond the operator's name"},
	{".panel h2 { font-weight: 400; }", "titles off the title role"},
	{".mark-done { border-radius: 0; }", "the done mark is a filled square"},
	{".group-blocked { font-weight: 400; }", "the blocked label"},
	{"#list { border: 1px solid var(--line); border-radius: 4px; }", "#list on"},
	{".question.open { color: var(--muted); background: none; }", ".question.open does not take the attention colours"},
	{":root { --wash: #f4f5f8; }", "role wash computes to"},
}

// violationsFail adopts each violation in turn on the plan and thread view,
// in light at a desktop's width, and expects its problem; with none adopted
// the view has none.
func violationsFail(t *testing.T, b *browser, v ledgerView) {
	b.viewport(1280, 900, false)
	scheme(b, "light")
	visit(b, v.hash, v.ready)
	for _, x := range violations {
		b.do("Runtime.evaluate", map[string]any{"expression": fmt.Sprintf("(() => { const s = new CSSStyleSheet(); s.replaceSync(%q); document.adoptedStyleSheets = [s]; })()", x.css)})
		problems := strings.Join(ledgerProblems("violated", "light", false, v, audit(b, "light")), "\n")
		if !strings.Contains(problems, x.want) {
			t.Errorf("with %s the audit found %q, want %q", x.css, problems, x.want)
		}
	}
	b.do("Runtime.evaluate", map[string]any{"expression": "document.adoptedStyleSheets = []"})
	report(t, ledgerProblems("no violation", "light", false, v, audit(b, "light")))
}

// staleInBothThemes takes the control server down under the sessions view
// with a thread open: the stale marker and both banners take the attention
// colours, readable, in light and in dark.
func staleInBothThemes(t *testing.T, b *browser, s *controlStack, w *world, shots string) {
	b.viewport(1280, 900, false)
	visit(b, fmt.Sprintf("#/sessions?panel=%s&tab=communications", w.links.ID), "document.querySelectorAll('#messages li').length === 3 && document.querySelectorAll('#sessions tbody tr').length === 9")
	s.stop()
	b.do("Runtime.evaluate", map[string]any{"expression": "document.dispatchEvent(new Event('visibilitychange'))"})
	b.waitFor("stale marks", "document.getElementById('status').classList.contains('stale') && !document.getElementById('panel-banner').hidden && document.querySelector('#sessions .banner') !== null")
	v := ledgerView{name: "stale sessions", attention: []string{".status.stale", ".banner", ".sessions-head .need", "tr.needs-feedback td", ".question.open"}, marks: sessionShapes}
	for _, theme := range []string{"light", "dark"} {
		scheme(b, theme)
		b.waitFor(theme+" colours", fmt.Sprintf("getComputedStyle(document.body).backgroundColor === %q", rgbOf(ledgerRoles[theme]["ground"])))
		report(t, ledgerProblems("stale sessions, "+theme, theme, false, v, audit(b, theme)))
		b.screenshot(shots, "ledger-stale-"+theme)
	}
}
