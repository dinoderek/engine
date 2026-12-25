package cli

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/dinoderek/engine/internal/control"
)

// readTask is a task as the control server holds it now.
func readTask(t *testing.T, s *controlStack, id string) control.Item {
	t.Helper()
	got, err := s.operator().Call(context.Background(), control.Request{Op: "get", ID: id})
	if err != nil || got.Item == nil {
		t.Fatalf("get %s: %v", id, err)
	}
	return *got.Item
}

// sheetFits reports whether the open confirmation sheet lies inside the
// viewport, and how far the page scrolls sideways.
type sheetFit struct {
	Left, Right, Top, Bottom, Width, Height float64
	Wide                                    int
}

// controlOnAPhone stops a running task from the plan view at the size of a
// phone: the actions and the confirmation sheet fit the screen with 44px
// targets, nothing is sent until the stop is confirmed, and the confirmed
// stop holds the task on the control server.
func controlOnAPhone(t *testing.T, b *browser, s *controlStack, w *world, shots string) {
	b.viewport(390, 844, true)
	task := w.plansView.ID
	b.do("Runtime.evaluate", map[string]any{"expression": fmt.Sprintf("location.hash = '#/plans/%s'", w.rollout.ID)})
	stop := fmt.Sprintf(`[data-key="act-pane-%s-task-stop"]`, task)
	b.waitFor("the task's stop button", "document.querySelector('"+stop+"') !== null")
	if got := text(b, fmt.Sprintf(`[data-key="act-pane-%s-run"]`, w.rollout.ID)); got != "Run" {
		t.Errorf("the approved plan offers %q, want Run", got)
	}
	if r := tapTargets(b); r.Wide > r.Inner || len(r.Small) > 0 {
		t.Errorf("plan actions at 390x844: page %dpx wide in %dpx; controls under 44px: %s", r.Wide, r.Inner, strings.Join(r.Small, "; "))
	}
	b.screenshot(shots, "phone-actions")

	tapUntil(b, stop, "the confirmation sheet", "!document.getElementById('sheet-back').hidden")
	b.waitFor("the confirmation sheet", "!document.getElementById('sheet-back').hidden && document.activeElement.id === 'sheet-cancel'")
	sheet := text(b, "#sheet")
	for _, want := range []string{"Stop " + task + "?", "Plans view", "State: Running", "held until you resume it"} {
		if !strings.Contains(sheet, want) {
			t.Errorf("the sheet lacks %q: %q", want, sheet)
		}
	}
	var fit sheetFit
	b.value(`(() => { const r = document.getElementById('sheet').getBoundingClientRect();
		return { Left: r.left, Right: r.right, Top: r.top, Bottom: r.bottom, Width: window.innerWidth, Height: window.innerHeight,
			Wide: Math.max(document.documentElement.scrollWidth, document.body.scrollWidth) }; })()`, &fit)
	if fit.Left < 0 || fit.Right > fit.Width || fit.Top < 0 || fit.Bottom > fit.Height || fit.Wide > int(fit.Width) {
		t.Errorf("the sheet does not fit the phone: %+v", fit)
	}
	if r := tapTargets(b); len(r.Small) > 0 {
		t.Errorf("the sheet's controls under 44px: %s", strings.Join(r.Small, "; "))
	}
	b.screenshot(shots, "phone-confirm")
	if got := readTask(t, s, task); got.State != "running" || got.Held {
		t.Errorf("opening the sheet changed the task: %+v", got)
	}
	tap(b, "#sheet-cancel")
	b.waitFor("the sheet closed", "document.getElementById('sheet-back').hidden")
	if got := readTask(t, s, task); got.State != "running" || got.Held {
		t.Errorf("cancelling changed the task: %+v", got)
	}

	tapUntil(b, stop, "the confirmation sheet again", "!document.getElementById('sheet-back').hidden")
	tap(b, "#sheet-ok")
	b.waitFor("the task held", fmt.Sprintf("document.querySelector('[data-key=\"act-pane-%s-resume\"]') !== null && document.getElementById('sheet-back').hidden", task))
	if got := readTask(t, s, task); got.State != "todo" || !got.Held {
		t.Errorf("the confirmed stop left the task %+v, want todo and held", got)
	}
	if got := text(b, "#task-"+task); !strings.Contains(got, "Stopped; the task is held.") || !strings.Contains(got, "(held)") {
		t.Errorf("the row after the stop: %q", got)
	}
	b.screenshot(shots, "phone-stopped")

	// Resume goes straight through, from the item panel, which offers it
	// where no plan pane lists the task.
	b.do("Runtime.evaluate", map[string]any{"expression": fmt.Sprintf("location.hash = '#/sessions?panel=%s'", task)})
	resume := fmt.Sprintf(`[data-key="act-panel-%s-resume"]`, task)
	b.waitFor("the panel's resume button", "document.querySelector('"+resume+"') !== null")
	if r := tapTargets(b); r.Wide > r.Inner || len(r.Small) > 0 {
		t.Errorf("panel actions at 390x844: page %dpx wide in %dpx; controls under 44px: %s", r.Wide, r.Inner, strings.Join(r.Small, "; "))
	}
	// The overview can replace the panel controls between press and release.
	// Retry only a swallowed gesture, never a click whose write is pending.
	b.do("Runtime.evaluate", map[string]any{"expression": fmt.Sprintf(`{
		const onResume = e => {
			if (!e.target.closest(%q)) return;
			document.removeEventListener("click", onResume, true);
			window.resumeClicked = true;
		};
		document.addEventListener("click", onResume, true);
	}`, resume)})
	tapUntil(b, resume, "the panel receiving the resume click", "window.resumeClicked")
	b.waitFor("the resume to land", fmt.Sprintf("document.querySelector('[data-key=\"act-panel-%s-resume\"]') === null", task))
	if got := readTask(t, s, task); got.State != "todo" || got.Held {
		t.Errorf("the resume left the task %+v, want todo and not held", got)
	}
}

// moveARefusedDispatch moves, from the plan view at the size of a phone, a
// task whose host refused its launch: its row shows the refused line and
// offers stop and move; the move's sheet takes a host and leaves the harness
// to the task, and the confirmed move is recorded on the dispatch for the
// coordinator to end.
func moveARefusedDispatch(t *testing.T, b *browser, s *controlStack, w *world, shots string) {
	op := s.operator()
	created, err := op.Call(context.Background(), control.Request{Op: "create", Key: control.Secret(),
		Item: control.Item{Kind: "task", Repo: w.alpha.ID, Plan: w.rollout.ID, Title: "Refused launch", Body: "## Outcome\n\nWorks.\n\n## Tests\n\n- Unit.\n"}})
	if err != nil {
		t.Fatal(err)
	}
	task := created.Item.ID
	claimed, err := op.Call(context.Background(), control.Request{Op: "claim", ID: task, Body: "devbox", State: "claude", Key: control.Secret()})
	if err != nil {
		t.Fatalf("claim %s: %v", task, err)
	}
	// The plan is not coordinated, so no coordinator checks the launch: the
	// refusal is recorded as its host would answer it.
	at := *claimed.Attempt
	if _, err = s.service.Refused(control.Refusal{Attempt: at.ID, Version: claimed.Item.Version, Reason: "the worktree is locked", Cause: "transient"}); err != nil {
		t.Fatal(err)
	}
	b.do("Runtime.evaluate", map[string]any{"expression": fmt.Sprintf("location.hash = '#/plans/%s'", w.rollout.ID)})
	move := fmt.Sprintf(`[data-key="act-pane-%s-move"]`, task)
	b.waitFor("the refused task's move button", "document.querySelector('"+move+"') !== null")
	if got := text(b, "#task-"+task); !strings.Contains(got, "dispatching (refused 1 time since ") || !strings.Contains(got, ": the worktree is locked)") {
		t.Errorf("the refused task's row: %q", got)
	}
	if got := text(b, fmt.Sprintf(`[data-key="act-pane-%s-task-stop"]`, task)); got != "Stop" {
		t.Errorf("the refused task offers %q, want Stop beside Move", got)
	}
	tapUntil(b, move, "the move sheet", "!document.getElementById('sheet-back').hidden")
	b.waitFor("the move sheet", "!document.getElementById('sheet-back').hidden && document.activeElement.id === 'sheet-host'")
	if sheet := text(b, "#sheet"); !strings.Contains(sheet, "Move "+task+"?") || !strings.Contains(sheet, "Harness") || !strings.Contains(sheet, "without launching it again") {
		t.Errorf("the move sheet: %q", sheet)
	}
	if r := tapTargets(b); len(r.Small) > 0 {
		t.Errorf("the move sheet's controls under 44px: %s", strings.Join(r.Small, "; "))
	}
	typeInto(b, "#sheet-host", "mac")
	b.screenshot(shots, "phone-move")
	tap(b, "#sheet-ok")
	b.waitFor("the move to land", "document.getElementById('sheet-back').hidden")
	got, err := op.Call(context.Background(), control.Request{Op: "attempts", ID: task})
	if err != nil || len(got.Attempts) != 1 {
		t.Fatalf("attempts of %s: %+v %v", task, got.Attempts, err)
	}
	if moved := got.Attempts[0]; moved.Ending != control.EndMoved || moved.MoveHost != "mac" || moved.MoveHarness != "" || moved.State != "dispatching" {
		t.Errorf("the move recorded %+v, want its dispatch ending moved to mac, harness the task's", moved)
	}
	if got := text(b, "#task-"+task); !strings.Contains(got, "Moved; its refused dispatch ends on the next pass.") {
		t.Errorf("the row after the move: %q", got)
	}
}
