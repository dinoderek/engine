package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dinoderek/engine/internal/control"
	"github.com/dinoderek/engine/internal/gate"
)

func seedGatePage(t *testing.T, w *timingsWorld) {
	t.Helper()
	err := w.store.Write(context.Background(), func(tx *control.Tx) error {
		for _, id := range []string{"t12", "t13", "t14", "t15"} {
			tx.PutItem(control.Item{ID: id, Kind: "task", Repo: "r1", Plan: "p10", State: "done"})
		}
		put := func(task, route string, r gate.Record) {
			r.Run.Branch = "feature"
			tx.PutGateRun(control.StoredGateRun{RepoID: "r1", Task: task, Run: r.Run, Arrival: route, Stored: r.Run.Started}, r, r.Run.Started.Add(90*24*time.Hour))
		}
		at := timingsStart.Add(3 * time.Hour)
		partial := timingsRecord("tie-a", at, 1, 70)
		partial.Lanes[0].Level = gate.LevelLane
		partial.Packages, partial.Tests, partial.Coverage = nil, nil, nil
		put("t12", control.ArrivalSummary, partial)
		partial.Run.Run = "tie-b"
		put("t12", control.ArrivalSummary, partial)
		put("t12", control.ArrivalSubmitted, timingsRecord("tie-b", at, 1, 70))
		broken := timingsRecord("broken", at.Add(time.Minute), 2, 50)
		broken.Run.Result, broken.Run.Seconds, broken.Run.Lanes = gate.Fail, 12, "b,c,unit"
		broken.Lanes[0].Seconds = 8
		broken.Lanes = append(broken.Lanes,
			gate.Lane{Name: "b", Result: gate.Pass, Seconds: 5, Level: gate.LevelLane},
			gate.Lane{Name: "c", Result: gate.Pass, Seconds: 4, Level: gate.LevelLane})
		put("t12", control.ArrivalArchived, broken)
		other := timingsRecord("other-scope", at, 1.25, 90)
		other.Packages[0].Name = "internal/y"
		put("t13", control.ArrivalSubmitted, other)
		put("t14", control.ArrivalSubmitted, timingsRecord("expired", at.Add(-100*24*time.Hour), 1, 75))
		tx.DeleteExpiredGateRows(at, 100)
		sealed, _ := tx.GateRunOf("r1", "run-6")
		sealed.Sealed = at
		sealed.Load = &gate.Load{Peak: 0.125, End: &gate.Sample{}}
		sealed.Judgement = &gate.Judgement{Baseline: 7, Drift: []gate.Drift{{Kind: gate.KindTest, Lane: "unit", Name: "internal/x TestA", Seconds: 5, Baseline: 1, Runs: 6}}}
		tx.UpdateGateRun(sealed)
		return tx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (w *timingsWorld) command(t *testing.T, args ...string) (string, error) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), self, append([]string{"timings"}, args...)...)
	cmd.Env = append(processEnv(), engineProcessVar+"=1", "HOME="+t.TempDir(), "ENGINE_SERVER_URL="+w.server.URL, "ENGINE_SERVER_TOKEN_FILE="+w.getenv("ENGINE_SERVER_TOKEN_FILE"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func gateJS(b *browser, script string) {
	b.t.Helper()
	if _, err := b.eval(script); err != nil {
		b.t.Fatal(err)
	}
}

func chooseGate(b *browser, name, value string) {
	b.t.Helper()
	gateJS(b, fmt.Sprintf(`{const e=document.querySelector("#gate-%s"); e.value=%q; e.dispatchEvent(new Event("change"))}`, name, value))
}

func gateReady(b *browser, want string) {
	b.t.Helper()
	b.waitFor(want, fmt.Sprintf(`document.querySelector("#gate-results").innerText.includes(%q)`, want))
}

// Compare the same values in display order on both surfaces. JSON checks
// use the unformatted wire values, including the signs before rounding.
func gateAgreement(b *browser, w *timingsWorld, args, values, raw []string) {
	t := b.t
	t.Helper()
	plain, err := w.command(t, args...)
	if err != nil {
		t.Fatalf("%v: %v %s", args, err, plain)
	}
	wire, err := w.command(t, append(args, "--json")...)
	var report control.GateReport
	if err != nil || json.Unmarshal([]byte(wire), &report) != nil || report.View != args[1] || report.Repo != args[0] {
		t.Fatalf("%v: %v %s", args, err, wire)
	}
	compact, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if report.View == "slow" {
		checkSlowRows(t, report.Slow, plain, text(b, "#gate-results"))
	}
	orderedGateValues(t, string(compact), raw)
	orderedGateValues(t, plain, values)
	orderedGateValues(t, text(b, "#gate-results"), values)
	t.Logf("%s agree in JSON, text and Chromium: %v", args, values)
}

func checkSlowRows(t *testing.T, rows []control.SlowEntry, plain, page string) {
	t.Helper()
	for _, tc := range []struct {
		median  float64
		samples int
		display string
	}{{1.25, 1, "1.2s"}, {1, 9, "1.0s"}} {
		found := false
		for _, row := range rows {
			if row.Key != "test:unit:internal/x TestA" || row.Median != tc.median || row.Samples != tc.samples {
				continue
			}
			found = true
			values := fmt.Sprintf("test %s %d mac %s", tc.display, tc.samples, row.Scope)
			for _, pair := range [][2]string{{plain, values + " " + row.Key}, {page, row.Key + " " + values}} {
				if !strings.Contains(strings.Join(strings.Fields(pair[0]), " "), pair[1]) {
					t.Fatalf("missing slow row %q in %s", pair[1], pair[0])
				}
			}
		}
		if !found {
			t.Fatalf("missing slow observation %+v in %v", tc, rows)
		}
	}
}

func orderedGateValues(t *testing.T, body string, values []string) {
	t.Helper()
	rest := body
	for _, v := range values {
		_, after, ok := strings.Cut(rest, v)
		if !ok {
			t.Fatalf("missing or out of order %q in %s", v, body)
		}
		rest = after
	}
}

func gateTimings(b *browser, w *timingsWorld) {
	b.tabTo("#gate-results summary", 20)
	b.press("Enter")
	gateReady(b, "provisional")
	gateJS(b, `document.querySelectorAll("#gate-results details").forEach(e=>e.open=true)`)
	gateReady(b, "+400%")
	gateAgreement(b, w, []string{"r1", "runs"}, []string{"broken", "fail", "12.0s", "unknown/0.00", "tie-b", "tie-a", "run-6", "unknown/0.12", "TestA", "+400%", "tests-expired"}, []string{"broken", `"result":"fail"`, `"seconds":12`, `"seconds":8`, `"start_load":null`, "tie-b", "tie-a", "run-6", "TestA", `"seconds":5`, `"baseline":1`, `"peak_load":0.125`, "tests-expired"})
	chooseGate(b, "view", "slow")
	key := "test:unit:internal/x TestA"
	gateReady(b, key)
	gateAgreement(b, w, []string{"r1", "slow"}, []string{"lane:unit", "package:unit:internal/x", key}, []string{"lane:unit", "package:unit:internal/x", key, `"median":1`, `"samples":9`})
	gateJS(b, `Array.from(document.querySelectorAll("#gate-results button")).find(e=>e.textContent.includes("TestA")).click()`)
	gateReady(b, "Trend · "+key)
	gateAgreement(b, w, []string{"r1", "trend", key}, []string{"expired", "tests-expired", "run-0", "run-6", "5.0s", "tie-a", "lane-only", "tie-b", "broken", "fail"}, []string{"expired", `"seconds":null`, "tests-expired", "run-0", "run-6", `"seconds":5`, "tie-a", "lane-only", "tie-b", "broken", "fail"})
	chooseGate(b, "view", "stragglers")
	gateReady(b, "Stragglers")
	gateAgreement(b, w, []string{"r1", "stragglers"}, []string{"run-6", "5.0s", "1.0s", "6"}, []string{"run-6", `"seconds":5`, `"reference":1`, `"samples":6`})
}

func gatePortfolio(b *browser, w *timingsWorld) {
	chooseGate(b, "view", "coverage")
	gateReady(b, "+3.00 pp")
	b.waitFor("seven coverage points", `document.querySelectorAll("#gate-results svg circle").length===7`)
	gateAgreement(b, w, []string{"r1", "coverage"}, []string{"trunk", "gh", "run-6", "run-0", "t15", "no-task-measurement", "t14", "no-baseline", "t13", "different-scope", "t12", "-10.00 pp", "t11", "+3.00 pp", "83/100", "dirty", "80/100"}, []string{"trunk", "run-6", "run-0", "t15", "no-task-measurement", "t14", "no-baseline", "t13", "different-scope", "t12", `"points":-10`, "t11", `"points":3`})
	gateJS(b, `document.querySelector("#gate-limit").value=2; document.querySelector("#gate-form").requestSubmit()`)
	gateReady(b, "Next page")
	gateJS(b, `document.querySelector("#gate-results button").click()`)
	gateReady(b, "run-4")
	gateJS(b, `document.querySelector("#gate-limit").value=20`)
	chooseGate(b, "view", "adoption")
	gateReady(b, "p10")
	b.do("Page.bringToFront", nil)
	b.waitFor("visible refresh", `document.visibilityState==="visible"`)
	gateJS(b, `window.savedFetch=fetch; window.gateCalls=[];
 window.fetch=(url,...opts)=>{gateCalls.push(url);return savedFetch(url,...opts)};`)
	gateJS(b, `
 document.dispatchEvent(new Event("visibilitychange")); window.fetch=savedFetch;
 if(!gateCalls.some(url=>url.startsWith("/api/overview"))||gateCalls.some(url=>url.startsWith("/api/gate-adoption"))) throw new Error("refresh requests "+JSON.stringify(gateCalls));
 `)
	gateAgreement(b, w, []string{"r1", "adoption"}, []string{"p10", "submitted 3", "archived 2", "summary 1", "unit", "coverage", "lane summary 1", "coverage submitted 3, archived 2"}, []string{"p10", `"archived":2,"submitted":3,"summary":1`, `"highest":"coverage"`, `"lane":{"summary":1}`})
	chooseGate(b, "repo", "r2")
	gateReady(b, "no-completed-plan")
	gateAgreement(b, w, []string{"r2", "adoption"}, []string{"owner/other", "no-completed-plan"}, []string{"owner/other", "no-completed-plan"})
}

func gateOutage(b *browser, w *timingsWorld) {
	for _, status := range []int{400, 404} {
		gateJS(b, fmt.Sprintf(`window.realFetch=fetch; window.fetch=async (url,opts)=>url.startsWith("/api/gate-report?")
 ?new Response(JSON.stringify({error:"older server %d"}),{status:%d}):realFetch(url,opts)`, status, status))
		chooseGate(b, "view", "slow")
		b.waitFor("older server", fmt.Sprintf(`document.querySelector("#gate-note").innerText.includes("unavailable · older server %d")`, status))
		gateJS(b, `window.fetch=realFetch`)
		chooseGate(b, "view", "adoption")
		gateReady(b, "no-completed-plan")
	}
	// Hold a successful response until after the next repository has rendered.
	gateJS(b, `window.originalFetch=fetch; window.fetch=async (...args)=>{
 const res=await originalFetch(...args);
 if(String(args[0]).startsWith("/api/gate-report?repo=r1")) await new Promise(resolve=>window.releaseGate=resolve);
 return res; }`)
	chooseGate(b, "view", "runs")
	gateReady(b, "No runs")
	gateAgreement(b, w, []string{"r2", "runs"}, []string{"0 runs selected"}, []string{`"window":0`, `"runs":[]`})
	chooseGate(b, "repo", "r1")
	b.waitFor("held reply", "!!window.releaseGate")
	chooseGate(b, "repo", "r2")
	gateReady(b, "No runs")
	gateJS(b, `window.fetch=originalFetch; releaseGate()`)
	w.server.Close()
	for _, args := range [][]string{{"r2", "runs"}, {"r2", "runs", "--json"}} {
		if out, err := w.command(b.t, args...); err == nil {
			b.t.Fatalf("outage succeeded: %s", out)
		}
	}
	gateJS(b, `document.querySelector("#gate-form").requestSubmit()`)
	b.waitFor("stale report", `document.querySelector("#gate-note").innerText.includes("Stale")`)
	gateReady(b, "No runs")
	chooseGate(b, "repo", "r1")
	b.waitFor("unavailable", `document.querySelector("#gate-note").innerText.includes("unavailable") && !document.querySelector("#gate-results").innerText`)
}

func TestGatesInBrowser(t *testing.T) {
	// Serial because both child commands inherit the fake gh on PATH.
	path, ok := findBrowser()
	if !ok {
		t.Skip("no Chromium-family browser is installed")
	}
	bin := t.TempDir()
	syscall.ForkLock.RLock()
	err := os.WriteFile(filepath.Join(bin, "gh"), []byte("#!/bin/sh\necho '{\"defaultBranchRef\":{\"name\":\"trunk\"}}'\n"), 0o700)
	syscall.ForkLock.RUnlock()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	w := newTimingsWorld(t)
	seedGatePage(t, w)
	d := startDashboardOn(t, w.server.URL, w.token)
	b := launchBrowser(t, path)
	b.viewport(390, 844, true)
	b.navigate(d.base + "/#/gates")
	b.waitFor("repository picker", `document.querySelector("#gate-repo").options.length===3`)
	gateJS(b, `document.querySelector("#gate-limit").value=""`)
	chooseGate(b, "repo", "r1")
	b.waitFor("invalid limit", `document.querySelector("#gate-note").innerText.startsWith("Limit")`)
	gateJS(b, `document.querySelector("#gate-limit").value=20; document.querySelector("#gate-form").requestSubmit()`)
	gateReady(b, "broken")
	b.waitFor("narrow layout", `document.documentElement.scrollWidth<=innerWidth`)
	gateTimings(b, w)
	gatePortfolio(b, w)
	gateOutage(b, w)
}
