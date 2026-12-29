"use strict";
// Drives the real dashboard scripts through dom_shim.js against fixture
// responses and checks the Progress page: its period and link, what it lists,
// and its timeline.
const assert = require("node:assert/strict");
const path = require("node:path");
const { boot, withOverview } = require("./dom_shim.js");

const STATIC = path.join(__dirname, "..", "static");
const FROM = "2026-11-06T09:00:00Z", TO = "2026-11-07T09:00:00Z";
const at = (h) => new Date(Date.parse(FROM) + h * 3600000).toISOString();
const phase = (name, from, to, waiting) => ({ phase: name, from: at(from), to: at(to), waiting });
const event = (kind, from, extra) => Object.assign({ kind, at: at(from) }, extra);
const ABOUT = { item: "t5", name: "eng-t5", title: "<b>Tests</b>" };

const REPORT = (extra) => Object.assign({
  from: FROM, to: TO, totals: { finished: 4, on_main: 2, on_plan_branch: 1, no_change: 1, plans: 1, one_shots: 1 }, counts: { reviews: 2, gates: 1, retries: 1, recoveries: 2 },
  delivered: [{ id: "r1", slug: "owner/demo", title: "Demo", work: [
    { id: "p1", name: "eng-p1", title: "Merging", completed: at(2), done: 1, total: 1, on_main: true, tasks: [{ id: "t2", name: "eng-t2", title: "Queue", result: "Merges at once", on_main: true, earlier: true }] },
    { id: "p3", name: "eng-p3", title: "Fix", one_shot: true, completed: at(3), done: 1, total: 1, on_main: true, tasks: [{ id: "t4", name: "eng-t4", title: "Fix", on_main: true }] },
    { id: "p6", name: "eng-p6", title: "Slow tests", done: 1, total: 2, on_main: false, tasks: [{ id: "t7", name: "eng-t7", title: "One" }] },
  ] }],
  events: [
    event("upgrade", 1, { headline: true, end: at(1.1), down: 90, upgrade: { changes: 3, titles: ["One", "Two"] } }),
    event("upgrade", 1, { headline: true, open: true, upgrade: { changes: 0 } }),
    event("server-down", 2, { headline: true, end: at(2.5), earlier: true }),
    event("plan-started", 3, { item: "p6", name: "eng-p6", title: "Slow tests" }),
    event("task-failed", 4, { ...ABOUT, text: "it broke" }),
    event("question", 5, { ...ABOUT, update: 40, question: "Which?", end: at(5.5) }),
    event("question", 6, { host: "mac", update: 41, question: "Lost.", open: true }),
    event("question", 6.5, { host: "mac", update: 43, question: "Back.", end: at(6.75), unanswered: true }),
    event("decision", 7, { ...ABOUT, update: 42, question: "Ship?", text: "Yes" }),
    event("host-unreachable", 8, { host: "mac", end: at(9) }),
    event("host-paused", 10, { host: "mac", open: true }),
    event("usage-limit", 11, { host: "mac", harness: "claude", end: at(11.001) }),
    event("session-died", 12, { ...ABOUT, host: "mac", text: "out of memory" }),
    event("session-moved", 13, { ...ABOUT, host: "mac" }),
    event("later-kind", 14, {}),
  ],
  hosts: [{ host: "mac", slots: 1, rows: [
    { sessions: [{ attempt: "a9", item: "t5", name: "eng-t5", title: "<b>Tests</b>", harness: "claude", started: at(-1), from: at(0), to: at(6), steps: [{ at: at(1), text: "Writing" }],
      phases: [phase("working", 0, 3), phase("reviewing", 3, 4), phase("queued", 4, 6, true)] }],
      empty: [{ from: at(6), to: at(8), code: "unrecorded" }, { from: at(8), to: at(24), code: "nothing-ready", detail: "2 tasks wait" }] },
    { extra: true, sessions: [{ attempt: "a10", item: "t7", name: "eng-t7", title: "One", harness: "codex", started: at(5), from: at(5), to: at(24), open: true, phases: [phase("limited", 5, 24)] }] },
  ] }],
}, extra);

async function page(hash, fx, body) {
  fx.log = [];
  const reply = (status, data) => ({ ok: status < 300, status, statusText: "x", json: async () => data });
  const fetchImpl = async (url) => {
    const u = new URL(url, "http://127.0.0.1");
    if (u.pathname === "/api/status") return reply(200, { data: fx.status, fetched: TO });
    if (u.pathname === "/api/progress") {
      fx.log.push(u.search);
      if (fx.fail) return reply(fx.fail, { error: "refused" });
      return reply(200, { data: fx.report || REPORT(), fetched: fx.fetched || TO });
    }
    const m = u.pathname.match(/^\/api\/items\/([pt]\d+)$/);
    if (m) return reply(200, { data: { id: m[1], kind: "task", repo: "r1", title: "T", state: "running", description_html: "" }, fetched: TO });
    return reply(404, { error: "not found" });
  };
  const p = boot(STATIC, hash, withOverview(fetchImpl));
  const $ = (id) => p.doc.getElementById(id);
  const t = {
    p, $, fx,
    flush: async () => { for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r)); },
    set: (id, value, type) => { $(id).value = value; $(id).dispatchEvent(new p.Event(type || "change", { bubbles: true })); },
    text: () => $("progress-results").textContent,
    all: (sel) => $("progress-results").querySelectorAll(sel),
  };
  await t.flush();
  await body(t);
}

const scenarios = {
  "Now does not offer a broken host": () => page("#/now", { status: {
    at: TO, hosts_at: FROM, sessions: 0, running: [], next: [],
    hosts: [{ name: "mac", slots: 1, free_slots: 1, heavy_slots: 1, heavy_busy: 0, free_heavy_slots: 1,
      broken: true, unlaunchable: { demo: "missing binary" } }],
  } }, async (t) => {
    const text = t.$("now-results").textContent;
    assert.ok(text.includes("Cannot launch demo — missing binary"));
    assert.ok(!text.includes("Light or heavy work"));
  }),
  "Now distinguishes heavy capacity and shows the host log": () => page("#/now", { status: {
    at: TO, hosts_at: FROM, sessions: 1, running: [], next: [{ id: "t5", title: "Build", reason: "needs a heavy slot", usable: 0 }],
    hosts: [{ name: "mac", slots: 3, free_slots: 2, heavy_slots: 1, heavy_busy: 1, free_heavy_slots: 0,
      log: [{ at: FROM, summary: "Back online" }], quota: [{ harness: "demo", minutes: 10080, used: 74 }] }],
  } }, async (t) => {
    const text = t.$("now-results").textContent;
    assert.ok(t.$("now-results").querySelector(".mark-ready"));
    for (const want of ["0 slots the next task can use", "needs a heavy slot", "Light work only", "Heavy 1 of 1 busy, 0 free", "Back online", "demo weekly 74%"]) {
      assert.ok(text.includes(want), want + " missing in " + text);
    }
  }),
  "Now shows a host held quiet, which takes no work": () => page("#/now", { status: {
    at: TO, hosts_at: FROM, sessions: 0, running: [], next: [],
    hosts: [{ name: "mac", slots: 3, free_slots: 2, heavy_slots: 1, heavy_busy: 0, free_heavy_slots: 1, quiet_hold: { by: "eng-speed-n9", until: TO } }],
  } }, async (t) => {
    const text = t.$("now-results").textContent;
    assert.ok(text.includes("Held quiet for eng-speed-n9 until "), text);
    assert.ok(!text.includes("Light or heavy work"), text);
  }),
  "the page reads the last day and says what it holds": () => page("#/progress", {}, async (t) => {
    assert.deepEqual(t.fx.log, ["?since=24h"]);
    assert.equal(t.$("progress").hidden, false);
    assert.equal(t.$("tab-progress").getAttribute("aria-current"), "page");
    for (const want of ["4 tasks finished: 2 on main, 1 waiting in plan branches, 1 without a change", "1 plan and 1 one-shot completed", "eng-p1 Merging", "eng-t2 Merges at once finished earlier", "eng-p6 Slow tests: 1 of 2 done, not on main yet",
      "Engine upgraded, 3 changes, server down 2 min", "and 1 more", "Engine upgrade still running at the end", "Server down for 30 min, since before this period", "Started eng-p6 Slow tests", "Failed eng-t5 <b>Tests</b>: it broke",
      "Asked on eng-t5: Which? Answered after 30 min", "Asked on mac: Lost. Not answered", "Asked on mac: Back. Closed unanswered after 15 min", "Decided for you on eng-t5: Ship? Yes", "mac unreachable for 1 h", "mac paused for 14 h and still",
      "claude at its usage limit on mac for under 1 min", "Session died on mac, out of memory: eng-t5", "Session moved off mac: eng-t5", "later-kind",
      "Also 2 review rounds, 1 gate run, 2 automatic recoveries, 1 merge queue retry.", "nothing ready 16 h, not recorded 2 h", "is not recorded before "]) {
      assert.ok(t.text().includes(want), want + " is not in " + t.text());
    }
    assert.equal((t.text().match(/eng-t4/g) || []).length, 1, "a one-shot is one line");
  }),
  "a bar draws its phases, is named, and opens its task": () => page("#/progress", {}, async (t) => {
    const bars = t.all(".slot-bar");
    assert.equal(bars.length, 2);
    const [x, width] = ["x", "width"].map((k) => t.all(".fill-reviewing").map((n) => n.getAttribute(k)));
    assert.deepEqual([x.at(-1), width.at(-1)], ["12.500%", "4.167%"]);
    assert.ok(t.all("rect").some((n) => n.getAttribute("fill") === "url(#phase-reviewing)"), "a phase has a pattern");
    assert.match(bars[0].getAttribute("aria-label"), /^eng-t5 <b>Tests<\/b>\. claude, .* to .*\. Working 3 h, Reviewing 1 h, Waiting to merge, no slot 2 h$/);
    assert.match(bars[1].getAttribute("aria-label"), / to now\. Usage limit 19 h$/);
    const key = t.all(".slot-key")[0].textContent;
    assert.equal(key, "WorkingReviewingUsage limitWaiting to merge, no slot");
    assert.ok(t.all("title").some((n) => n.textContent.startsWith("Nothing ready: 2 tasks wait\n") && n.textContent.endsWith(", 16 h")));
    bars[0].click();
    await t.flush();
    assert.equal(t.p.win.location.hash, "#/progress?panel=t5");
    assert.equal(t.$("panel").hidden, false);
  }),
  "every phase but working and the hollow wait has a pattern": () => {
    const names = ["working", "reviewing", "gating", "ci", "operator", "limited", "queued", "idle", "cleanup", "gap"];
    const phases = [...names.map((n, i) => phase(n, i, i + 1)), phase("queued", 10, 11, true)];
    const session = { attempt: "a9", item: "t5", name: "eng-t5", title: "One", harness: "claude", from: at(0), to: at(11), phases };
    return page("#/progress", { report: REPORT({ hosts: [{ host: "mac", slots: 1, rows: [{ sessions: [session] }] }] }) }, async (t) => {
      const drawn = new Set(t.all("rect").map((n) => n.getAttribute("fill")).filter(Boolean));
      const defined = t.all("pattern").map((n) => n.getAttribute("id"));
      const want = names.slice(1).map((n) => "phase-" + n);
      assert.deepEqual([...drawn].sort(), want.map((n) => "url(#" + n + ")").sort());
      assert.deepEqual(defined.sort(), want.sort());
      assert.equal(new Set(t.all("path").map((n) => n.getAttribute("d"))).size, want.length, "each its own");
    });
  },
  "the period is in the link and in every link of the page": () => page("#/progress", {}, async (t) => {
    t.set("progress-period", "7d");
    await t.flush();
    assert.equal(t.p.win.location.hash, "#/progress?period=7d");
    assert.equal(t.fx.log.at(-1), "?since=7d");
    assert.equal(t.$("tab-progress").getAttribute("href"), "#/progress?period=7d");
    assert.equal(t.all(".slot-bar")[0].getAttribute("href"), "#/progress?period=7d&panel=t5");
  }),
  "a custom period waits for its times, then is kept in UTC": () => page("#/progress", {}, async (t) => {
    assert.equal(t.$("progress-apply").hidden, true);
    t.set("progress-period", "custom");
    assert.equal(t.$("progress-since").parentNode.hidden, false);
    assert.equal(t.fx.log.length, 1);
    assert.equal(new Date(t.$("progress-since").value).toISOString(), "2026-11-06T09:00:00.000Z");
    t.$("progress-until").value = "";
    t.set("progress-form", "", "submit");
    await t.flush();
    assert.equal(t.fx.log.at(-1), "?since=2026-11-06T09%3A00%3A00.000Z");
    assert.equal(t.p.win.location.hash, "#/progress?since=2026-11-06T09%3A00%3A00.000Z");
    t.$("progress-since").value = "";
    t.set("progress-form", "", "submit");
    assert.equal(t.$("progress-note").textContent, "Choose when the period starts or ends.");
  }),
  "a period that has ended is read once, and one that runs again": async () => {
    const ended = "#/progress?since=2026-11-06T09:00:00Z&until=2026-11-07T09:00:00Z";
    const ahead = ended.replace("until=2026-11-07T09", "until=2026-11-07T23"); // the server answers to its now
    for (const [hash, reads] of [[ended, 1], [ahead, 2], ["#/progress?period=6h", 2]]) {
      await page(hash, { fetched: "2026-11-08T09:00:00Z" }, async (t) => {
        assert.equal(t.$("progress-period").value, hash.includes("until") ? "custom" : "6h");
        t.p.doc.fire("visibilitychange");
        await t.flush();
        assert.equal(t.fx.log.length, reads, hash);
      });
    }
  },
  "steps are drawn when switched on, and stay in the link": () => page("#/progress", {}, async (t) => {
    assert.equal(t.all(".slot-step").length, 0);
    t.$("progress-steps").checked = true;
    t.set("progress-steps", "", "change");
    await t.flush();
    assert.equal(t.all(".slot-step").length, 1);
    assert.ok(t.all(".slot-step")[0].textContent.endsWith(" Writing"));
    assert.equal(t.p.win.location.hash, "#/progress?steps=1");
  }),
  "the table lists every session and empty stretch, and stays open": () => page("#/progress?steps=1", {}, async (t) => {
    const details = () => t.all("details").at(-1);
    assert.equal(details().querySelectorAll("tr").length, 0);
    details().setAttribute("open", "");
    details().dispatchEvent(new t.p.Event("toggle"));
    const rows = details().querySelectorAll("tr").slice(1).map((r) => r.children.map((c) => c.textContent));
    assert.deepEqual(rows.map((r) => r[0] + "|" + r[1]), ["mac 1|eng-t5 <b>Tests</b>", "mac 1|Empty", "mac 1|Empty", "mac +|eng-t7 One"]);
    assert.ok(rows[0][3].endsWith(" Writing"));
    assert.equal(rows[2][3], "Nothing ready: 2 tasks wait");
    t.fx.report = REPORT({ counts: { reviews: 9 } });
    t.p.doc.fire("visibilitychange");
    await t.flush();
    assert.ok(t.text().includes("Also 9 review rounds."));
    assert.equal(details().querySelectorAll("tr").length, 5);
  }),
  "a long delivery folds its finished plans": () => {
    const tasks = Array.from({ length: 41 }, (_, i) => ({ id: "t" + (100 + i), name: "eng-t" + i, title: "One", on_main: true }));
    const work = [{ id: "p1", name: "eng-p1", title: "Big", completed: at(1), done: 41, total: 41, on_main: true, tasks }];
    return page("#/progress", { report: REPORT({ delivered: [{ id: "r1", slug: "owner/demo", work }], events: [], hosts: [], coarse: 60 }) }, async (t) => {
      assert.equal(t.all("summary")[0].textContent, "41 tasks");
      assert.ok(t.text().includes("owner/demo"));
      assert.ok(!t.text().includes("Events") && !t.text().includes("Slots"));
    });
  },
  "a failed read keeps the last report, a refused period does not": () => page("#/progress", {}, async (t) => {
    t.fx.fail = 502;
    t.p.doc.fire("visibilitychange");
    await t.flush();
    assert.equal(t.$("progress-note").textContent, "Stale: refused");
    assert.ok(t.text().includes("4 tasks finished"));
    assert.match(t.$("status").className, /stale/);
    t.fx.fail = 400;
    t.set("progress-period", "7d");
    await t.flush();
    assert.equal(t.$("progress-note").textContent, "Report unavailable: refused");
    assert.equal(t.text(), "");
  }),
};

(async () => {
  let failures = 0;
  for (const [name, run] of Object.entries(scenarios)) {
    try {
      await run();
      console.log("ok   " + name);
    } catch (err) {
      failures++;
      console.log("FAIL " + name + "\n" + err.stack);
    }
  }
  process.exit(failures ? 1 : 0);
})();
