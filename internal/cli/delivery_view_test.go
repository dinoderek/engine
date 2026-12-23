package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
)

// deliveryWorld is a plan in plan delivery whose branch went from base to
// tip by one's integration, with two rebuilding on the new tip, acc waiting
// on both and a plan waiting for its delivery; beside it, a task-delivery
// plan.
type deliveryWorld struct {
	plan, old, waiter   control.Item
	one, two, acc, task control.Item
	base, tip           string
}

func sha(c byte) string { return strings.Repeat(string(c), 40) }

// focusedGate is a passing five-minute focused gate of head on base.
func focusedGate(base, head string) *control.Evidence {
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	return &control.Evidence{Base: base, Head: head, Tree: sha('f'), Scope: control.ScopeFocused, Verdict: "APPROVED", Text: "focused gate green",
		Runs: []control.GateRun{{Command: "make test-impacted", Result: control.RunPassed}}, Started: at, Ended: at.Add(5 * time.Minute)}
}

func seedDelivery(t *testing.T, s *controlStack) *deliveryWorld {
	t.Helper()
	sd := &seeder{t: t, s: s, op: s.operator(), w: &world{attempts: map[string]control.Attempt{}, windows: map[string]string{}}, workers: map[string]control.Client{}}
	w := &deliveryWorld{base: sha('a'), tip: sha('b')}
	repo := sd.repo("Demo", "owner/demo")
	gates := control.GateContract{Focused: "make test-impacted", Full: "make test", Checks: []string{"ci"}}
	repo = *sd.call(sd.op, control.Request{Op: "gates", ID: repo.ID, Version: repo.Version, Item: control.Item{Gates: &gates}}).Item
	sd.call(sd.op, control.Request{Op: "delivery", ID: repo.ID, Version: repo.Version, Item: control.Item{Delivery: control.DeliveryPlan}})
	w.plan = sd.plan(repo, "Shared branch", "Agreed")
	w.one = sd.task(w.plan, "Schema", "## Outcome\nx")
	w.two = sd.task(w.plan, "Reader", "## Outcome\nx")
	w.acc = sd.task(w.plan, "Accept", "## Outcome\nx", w.one.ID, w.two.ID)
	plan := *sd.call(sd.op, control.Request{Op: "approve", ID: w.plan.ID, Version: w.plan.Version}).Item
	sd.call(sd.op, control.Request{Op: "state", ID: plan.ID, Version: plan.Version, State: "planned"})
	sd.call(sd.op, control.Request{Op: "run", ID: plan.ID})
	if err := s.service.RecordBranch(plan.ID, w.base, w.base); err != nil {
		t.Fatal(err)
	}
	var first int
	for i, task := range []control.Item{w.one, w.two} {
		sd.run(task, "devbox", fmt.Sprintf("engine-%d", i))
		sd.state(sd.workers[task.ID], task.ID, "in-review")
		req := sd.call(sd.workers[task.ID], control.Request{Op: control.KindIntegrateRequest, ID: task.ID, Evidence: focusedGate(w.base, sha(byte('b'+i)))})
		if i == 0 {
			first = req.Updates[0].ID
		}
	}
	if err := s.service.RecordIntegrated(w.one.ID, first, w.base, "pushed"); err != nil {
		t.Fatal(err)
	}
	w.old = sd.create(control.Item{Kind: "plan", Repo: repo.ID, Title: "Task by task", Body: "Agreed", Delivery: control.DeliveryTask})
	w.task = sd.task(w.old, "Old style", "## Outcome\nx")
	w.waiter = sd.create(control.Item{Kind: "plan", Repo: repo.ID, Title: "After delivery", Body: "Agreed", Delivery: control.DeliveryTask})
	waiter := *sd.call(sd.op, control.Request{Op: "approve", ID: w.waiter.ID, Version: w.waiter.Version}).Item
	sd.call(sd.op, control.Request{Op: "run", ID: waiter.ID, Item: control.Item{After: []string{w.plan.ID}}})
	return w
}

// engineJSON runs engine's CLI against s as the operator and decodes its
// output.
func engineJSON(t *testing.T, s *controlStack, args ...string) control.Response {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(s.token), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errOut bytes.Buffer
	env := Env{Out: &out, Err: &errOut, Home: t.TempDir(), Getenv: func(k string) string {
		return map[string]string{"ENGINE_SERVER_URL": s.url(), "ENGINE_SERVER_TOKEN_FILE": path}[k]
	}}
	if code := Run(args, env); code != 0 {
		t.Fatalf("%v: exit %d: %s", args, code, &errOut)
	}
	var got control.Response
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("%v: %v in %s", args, err, &out)
	}
	return got
}

func TestPlanShowAndPsShowPlanDeliveryAndLeaveTaskDeliveryAsItWas(t *testing.T) {
	t.Parallel()
	s := newControlStack(t, "devbox")
	w := seedDelivery(t, s)
	p := engineJSON(t, s, "plan", "show", w.plan.ID).Item.Progress
	if p == nil || p.Branch != w.plan.Integration.Branch || p.Base != w.base || p.Tip != w.tip || p.Tasks != 3 || p.Integrated != 1 || p.Delivered != 0 {
		t.Fatalf("plan show's progress %+v", p)
	}
	waits := []control.DeliveryWait{{Reason: control.WaitRefresh, Task: w.two.ID, TaskName: w.two.Name}, {Reason: control.WaitConsumers, Item: w.waiter.ID, ItemName: w.waiter.Name}}
	if fmt.Sprint(p.Waiting) != fmt.Sprint(waits) {
		t.Fatalf("plan show's waits %+v, want %+v", p.Waiting, waits)
	}
	if want := (control.Validation{Focused: control.GateTally{Count: 2, Seconds: 600}}); p.Validation != want {
		t.Fatalf("plan show's validation %+v", p.Validation)
	}
	rows := map[string]control.Item{}
	for _, it := range engineJSON(t, s, "ps").Items {
		rows[it.ID] = it
	}
	if rows[w.one.ID].Landed != control.LandedIntegrated || rows[w.two.ID].DeliveryWait != control.WaitRefresh || rows[w.acc.ID].Landed != "" {
		t.Fatalf("ps: %+v", rows)
	}
	if rows[w.waiter.ID].Status != "waiting" || rows[w.waiter.ID].Progress != nil {
		t.Fatalf("ps's waiting task-delivery plan: %+v", rows[w.waiter.ID])
	}
	// A task-delivery plan and its task read as before: none of the fields.
	for _, args := range [][]string{{"plan", "show", w.old.ID}, {"task", "show", w.task.ID}} {
		raw := engineRaw(t, s, args...)
		for _, field := range []string{`"progress"`, `"landed"`, `"delivery_wait"`} {
			if strings.Contains(raw, field) {
				t.Errorf("%v shows %s: %s", args, field, raw)
			}
		}
	}
	if task := rows[w.task.ID]; task.Landed != "" || task.DeliveryWait != "" {
		t.Fatalf("ps's task-delivery task: %+v", task)
	}
}

// engineRaw is engineJSON's output as text.
func engineRaw(t *testing.T, s *controlStack, args ...string) string {
	t.Helper()
	b, err := json.Marshal(engineJSON(t, s, args...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestTheDashboardShowsPlanDeliveryAsTheCLIDoes reads a plan's delivery
// facts with plan show, then finds the same mode, branch, progress, waits
// and validation on its plan pane, in light and dark, readable and in the
// fonts their roles allow; a task-delivery plan's pane has none.
func TestTheDashboardShowsPlanDeliveryAsTheCLIDoes(t *testing.T) {
	t.Parallel()
	path, ok := findBrowser()
	if !ok {
		t.Skip("no Chromium-family browser is installed")
	}
	s := newControlStack(t, "devbox")
	w := seedDelivery(t, s)
	p := engineJSON(t, s, "plan", "show", w.plan.ID).Item.Progress
	d := startDashboard(t, s)
	b := launchBrowser(t, path)
	shots := os.Getenv(screenshotsVar)
	if shots == "" {
		shots = t.TempDir()
	}
	b.viewport(1280, 900, false)
	b.navigate(d.base + "/#/plans?state=all")
	view := ledgerView{name: "plan delivery", hash: "#/plans/" + w.plan.ID + "?state=all", ready: "document.querySelector('#pane .delivery') !== null",
		marks: map[string]string{"done": "", "in-progress": "", "blocked": ""}}
	visit(b, view.hash, view.ready)
	var facts map[string]string
	b.value("Object.fromEntries([...document.querySelectorAll('#pane .delivery > div')].map((r) => [r.querySelector('dt').innerText.trim(), r.querySelector('dd').innerText.trim()]))", &facts)
	mode := map[string]string{control.DeliveryPlan: "Plan delivery"}[engineJSON(t, s, "plan", "show", w.plan.ID).Item.Delivery]
	want := map[string]string{
		"Mode":       mode,
		"Branch":     p.Branch,
		"Base":       p.Base[:12],
		"Tip":        p.Tip[:12],
		"Progress":   fmt.Sprintf("%d integrated · %d delivered · %d tasks", p.Integrated, p.Delivered, p.Tasks),
		"Waiting":    fmt.Sprintf("Refreshing on a new tip (%s)\nAwaited by %s", p.Waiting[0].TaskName, p.Waiting[1].ItemName),
		"Validation": fmt.Sprintf("%d focused gates (10m) · %d full gates (0s)", p.Validation.Focused.Count, p.Validation.Full.Count),
	}
	if fmt.Sprint(facts) != fmt.Sprint(want) {
		t.Errorf("the pane's delivery facts\n %v\nwant the CLI's\n %v", facts, want)
	}
	for id, note := range map[string]string{w.one.ID: "Integrated", w.two.ID: "Refreshing on a new tip"} {
		if got := text(b, "#task-"+id+` td[data-label="State"]`); !strings.Contains(got, note) {
			t.Errorf("%s's state %q, want %q", id, got, note)
		}
	}
	for _, size := range []struct {
		name          string
		width, height int
		phone         bool
	}{{"desktop", 1280, 900, false}, {"phone", 390, 844, true}} {
		b.viewport(size.width, size.height, size.phone)
		for _, theme := range []string{"light", "dark"} {
			scheme(b, theme)
			visit(b, view.hash, view.ready+fmt.Sprintf(" && getComputedStyle(document.body).backgroundColor === %q", rgbOf(ledgerRoles[theme]["ground"])))
			at := "plan delivery, " + theme + ", " + size.name
			report(t, ledgerProblems(at, theme, size.phone, view, audit(b, theme)))
			if size.phone {
				fitsAPhone(t, b, at)
			}
			b.screenshot(shots, "plan-delivery-"+size.name+"-"+theme)
		}
	}
	scheme(b, "")
	b.viewport(1280, 900, false)
	visit(b, "#/plans/"+w.old.ID+"?state=all", "document.querySelector('#pane h2') !== null && document.querySelector('#pane h2').innerText.includes('Task by task')")
	if got := text(b, "#pane .delivery"); got != "" {
		t.Errorf("a task-delivery plan shows delivery facts: %q", got)
	}
}
