package cli

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// The dashboard agrees with the CLI through the scenario, in a Chromium
// browser: at each stage, from integration to delivery, the plan pane
// shows the mode, branch, progress, waits and validation engine plan show
// gives, and each task's row how far it landed and where it waits, as
// engine task show gives them.
func TestTheDashboardAgreesWithTheCLIThroughTheScenario(t *testing.T) {
	t.Parallel()
	path, ok := findBrowser()
	if !ok {
		t.Skip("no Chromium-family browser is installed")
	}
	sc := newScenario(t)
	d := startDashboardOn(t, sc.url, sc.token)
	// The first integration does real Git work. Don't hold an idle
	// browser or a browser slot until there is a page to check.
	var b *browser
	var stages []string
	sc.observe = func(stage string) {
		if b == nil {
			b = launchBrowser(t, path)
			b.viewport(1280, 900, false)
		}
		stages = append(stages, stage)
		sc.wantDashboardAgrees(b, d.base, stage)
	}
	sc.integrateTasks()
	sc.wantDelivered(sc.deliver())
	sc.observe("delivered")
	if len(stages) != 4 {
		t.Fatalf("compared the dashboard at %q; want four stages", stages)
	}
}

// wantDashboardAgrees loads the plan's pane and fails unless its delivery
// facts and task notes are the CLI's.
func (sc *scenario) wantDashboardAgrees(b *browser, base, stage string) {
	t := sc.t
	t.Helper()
	p := sc.progress()
	want := dashboardFacts(p)
	if stage == "the turn held" || stage == "the final request queued" {
		host := sc.opsFleet.session(sc.acc).h.name
		if !strings.Contains(p.Turn, sc.acc.ID+" on "+host+" pauses other merges on this host only") {
			t.Fatalf("%s: wrong host or reservation in %q", stage, p.Turn)
		}
	}
	// A new query loads the page afresh, not only its hash.
	b.navigate(fmt.Sprintf("%s/?stage=%s#/plans/%s?state=all", base, url.QueryEscape(stage), sc.plan.ID))
	b.waitFor(stage, fmt.Sprintf("[...document.querySelectorAll('#pane .delivery > div')].some((r) => r.innerText.includes(%q))", want["Progress"]))
	var facts map[string]string
	b.value("Object.fromEntries([...document.querySelectorAll('#pane .delivery > div')].map((r) => [r.querySelector('dt').innerText.trim(), r.querySelector('dd').innerText.trim()]))", &facts)
	if fmt.Sprint(facts) != fmt.Sprint(want) {
		t.Errorf("%s: the pane shows\n %v\nwant the CLI's\n %v", stage, facts, want)
	}
	for _, task := range []control.Item{sc.a, sc.b, sc.c, sc.acc} {
		note := taskNote(sc.show(task))
		got := text(b, "#task-"+task.ID+` td[data-label="State"]`)
		if note != "" && !strings.Contains(got, note) || note == "" && deliveryWords(got) {
			t.Errorf("%s: %s's state %q, want %q", stage, task.ID, got, note)
		}
	}
}

// waitPhrases are the dashboard's words for each wait.
var waitPhrases = map[string]string{
	control.WaitUncreatedBranch: "Branch not created yet", control.WaitMissingBranch: "Branch missing from origin",
	control.WaitMovedBranch: "Branch moved outside engine", control.WaitIntegration: "In the integration queue",
	control.WaitRefresh: "Refreshing on a new tip", control.WaitFinalTurn: "Finalisation turn held by",
	control.WaitFullGate: "Awaiting acceptance validation", control.WaitMerge: "Awaiting merge", control.WaitConsumers: "Awaited by",
}

// deliveryWords reports whether a row's state names how far a task landed
// or where it waits.
func deliveryWords(state string) bool {
	for _, w := range append([]string{"Integrated", "Delivered", "Waiting for the finalisation turn"}, slices.Collect(maps.Values(waitPhrases))...) {
		if strings.Contains(state, w) {
			return true
		}
	}
	return false
}

// dashboardFacts are the plan pane's delivery facts for the CLI's progress.
func dashboardFacts(p control.DeliveryProgress) map[string]string {
	short := func(s string) string {
		if len(s) < 12 {
			return "—"
		}
		return s[:12]
	}
	waits := []string{}
	for _, w := range p.Waiting {
		text := waitPhrases[w.Reason]
		if w.Item != "" {
			text += " " + w.ItemName
		}
		if w.Task != "" {
			text += " (" + w.TaskName + ")"
		}
		waits = append(waits, text)
	}
	if len(waits) == 0 {
		waits = []string{"Nothing"}
	}
	gates := func(g control.GateTally, word string) string {
		noun := " gates"
		if g.Count == 1 {
			noun = " gate"
		}
		return fmt.Sprintf("%d %s%s (%s)", g.Count, word, noun, dashboardDuration(g.Seconds))
	}
	facts := map[string]string{
		"Mode": "Plan delivery", "Branch": p.Branch, "Base": short(p.Base), "Tip": short(p.Tip),
		"Progress":   fmt.Sprintf("%d integrated · %d delivered · %d tasks", p.Integrated, p.Delivered, p.Tasks),
		"Waiting":    strings.Join(waits, "\n"),
		"Validation": gates(p.Validation.Focused, "focused") + " · " + gates(p.Validation.Full, "full"),
	}
	if p.Turn != "" {
		facts["Finalisation"] = p.Turn
	}
	return facts
}

// dashboardDuration is seconds as the dashboard writes them.
func dashboardDuration(s int64) string {
	h, m, sec := s/3600, s%3600/60, s%60
	switch {
	case h > 0:
		return fmt.Sprintf("%dh %dm", h, m)
	case m > 0 && sec > 0:
		return fmt.Sprintf("%dm %ds", m, sec)
	case m > 0:
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%ds", sec)
}

// taskNote is a task's row note for how far it landed and where it waits.
func taskNote(task control.Item) string {
	var parts []string
	if landed := map[string]string{control.LandedIntegrated: "Integrated", control.LandedDelivered: "Delivered"}[task.Landed]; landed != "" {
		parts = append(parts, landed)
	}
	switch {
	case task.DeliveryWait == control.WaitFinalTurn:
		parts = append(parts, "Waiting for the finalisation turn")
	case task.DeliveryWait != "":
		parts = append(parts, waitPhrases[task.DeliveryWait])
	}
	return strings.Join(parts, " · ")
}
