package cli

import (
	"fmt"
	"os"
	"strings"
	"testing"
)

// changer drives the dashboard on a phone 375px wide against the fleet.
type changer struct {
	*opsFleet
	b     *browser
	shots string
}

func (c *changer) open(hash string) {
	c.t.Helper()
	c.b.do("Runtime.evaluate", map[string]any{"expression": fmt.Sprintf("location.hash = %q", hash)})
}

// act is the selector of op's button on the item's row or panel.
func act(scope, id, op string) string {
	return fmt.Sprintf(`[data-key="act-%s-%s-%s"]`, scope, id, op)
}

func (c *changer) fits(view string) {
	c.t.Helper()
	if r := tapTargets(c.b); r.Wide > r.Inner || len(r.Small) > 0 {
		c.t.Errorf("%s at 375px: page %dpx wide in %dpx; controls under 44px: %s", view, r.Wide, r.Inner, strings.Join(r.Small, "; "))
	}
	c.b.screenshot(c.shots, strings.ReplaceAll(view, " ", "-"))
}

// sheet opens op's sheet and waits until it says what op will do.
func (c *changer) sheet(scope, id, op string, says ...string) {
	c.t.Helper()
	tapUntil(c.b, act(scope, id, op), "the sheet", "!document.getElementById('sheet-back').hidden")
	c.b.waitFor("what the change will do", "!document.getElementById('sheet-ok').disabled")
	got := text(c.b, "#sheet")
	for _, want := range says {
		if !strings.Contains(got, want) {
			c.t.Errorf("the %s sheet lacks %q: %q", op, want, got)
		}
	}
	var fit sheetFit
	c.b.value(`(() => { const r = document.getElementById('sheet').getBoundingClientRect();
		return { Left: r.left, Right: r.right, Top: r.top, Bottom: r.bottom, Width: window.innerWidth, Height: window.innerHeight }; })()`, &fit)
	if fit.Left < 0 || fit.Right > fit.Width || fit.Top < 0 || fit.Bottom > fit.Height {
		c.t.Errorf("the %s sheet does not fit: %+v", op, fit)
	}
	c.fits("the " + op + " sheet")
}

// replied waits for the reply to the last change, which must lie on screen.
func (c *changer) replied(says string) {
	c.t.Helper()
	c.b.waitFor("the reply "+says, fmt.Sprintf(`(() => { const n = document.getElementById('change'), r = n.getBoundingClientRect();
		return !n.hidden && n.innerText.includes(%q) && r.top >= 0 && r.bottom <= window.innerHeight + 1; })()`, says))
}

// Drop, undo, delete and restore from a phone: each sheet says what will
// happen before anything is sent, the reply offers the way back, a dropped
// task's question leaves the inbox, and deleted work shows only under its
// own filter. First the journey through an initiative.
func TestWorkIsDroppedDeletedAndBroughtBackFromAPhone(t *testing.T) {
	t.Parallel()
	path, ok := findBrowser()
	if !ok {
		t.Skip("no Chromium-family browser is installed")
	}
	f := newOpsFleet(t, "mac")
	task := f.task("Add a flag")
	waits := f.task("Use the flag", task.ID)
	f.passes(2)
	s := f.session(task)
	n := f.github.open(s.branch, s.commit("flag.txt", "Add a flag"), "Add a flag", "A flag.")
	s.inReview(n)
	s.must("ask", task.ID, "Which colour?")
	shots := os.Getenv(screenshotsVar)
	if shots == "" {
		shots = t.TempDir()
	}
	d := startDashboardOn(t, f.url, f.token)
	c := &changer{opsFleet: f, b: launchBrowser(t, path), shots: shots}
	b := c.b
	b.viewport(375, 812, true)
	b.navigate(d.base + "/#/inbox")
	b.waitFor("the task's question", "document.body.innerText.includes('Which colour?')")
	c.initiative()

	c.open("#/plans/" + f.plan.ID)
	c.sheet("pane", task.ID, "drop", "Drop "+task.ID+"?", "Add a flag", "State: Needs human", "Stops the session", f.github.url(n), waits.ID+" waits on it", "Reason")
	if got := f.get(task.ID).State; got != "needs-human" {
		t.Fatalf("opening the sheet left the task %s", got)
	}
	typeInto(b, "#sheet-why", "Not needed")
	tap(b, "#sheet-ok")
	c.replied("is dropped.")
	c.fits("the reply to a drop")
	if got := f.get(task.ID); got.State != "cancelled" || got.Dropped == nil || got.Dropped.Why != "Not needed" {
		t.Fatalf("the drop left %+v", got)
	}
	c.open("#/inbox")
	b.waitFor("the question gone, the reply still there", "!document.getElementById('inbox').hidden && !document.getElementById('inbox').innerText.includes('Which colour?') && !document.getElementById('change').hidden")
	f.passes(4)
	if pr := f.github.pr(n); pr.State != "CLOSED" {
		t.Errorf("the dropped task's PR is %s", pr.State)
	}

	tap(b, "#change-undo")
	c.replied("is reopened.")
	if got := f.get(task.ID); got.State != "todo" {
		t.Fatalf("the undo left the task %s", got.State)
	}
	tap(b, "#change-dismiss")

	c.open("#/plans?state=all&panel=" + f.plan.ID)
	c.sheet("panel", f.plan.ID, "delete", "Delete "+f.plan.ID+"?", "Harden", task.ID)
	tap(b, "#sheet-ok")
	c.replied("is deleted.")
	c.open("#/plans?state=all")
	row := fmt.Sprintf(`[data-key="plan-%s"]`, f.plan.ID)
	b.waitFor("the deleted plan gone from All", "document.getElementById('plans').innerText.trim() !== '' && !document.querySelector('"+row+"')")
	c.open("#/plans?state=deleted")
	b.waitFor("the deleted plan under Deleted", "document.querySelector('"+row+"') !== null")
	tap(b, "#change-dismiss")
	c.fits("the deleted plans")
	c.open("#/plans?state=deleted&panel=" + f.plan.ID)
	tapUntil(b, act("panel", f.plan.ID, "restore"), "the reply to a restore", "!document.getElementById('change').hidden")
	c.replied("is restored.")
	if plan, got := f.get(f.plan.ID), f.get(task.ID); plan.State != "planned" || plan.Deleted != nil || got.State != "todo" {
		t.Errorf("restored, the plan is %s and its task %s", plan.State, got.State)
	}
	c.open("#/plans?state=deleted")
	b.waitFor("nothing deleted", "document.getElementById('plans').innerText.includes('Nothing is deleted.')")
}
