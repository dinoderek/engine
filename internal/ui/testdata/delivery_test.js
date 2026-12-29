"use strict";
// Drives the real dashboard scripts through dom_shim.js and checks a plan in
// plan delivery's facts on the plan pane: mode, branch, progress, waits and
// validation, each task's landing and wait, and nothing in task delivery.
const assert = require("node:assert/strict");
const path = require("node:path");
const { boot, withOverview } = require("./dom_shim.js");

const STATIC = path.join(__dirname, "..", "static");
const PLANS = { repos: [{ id: "r1", slug: "owner/demo" }], states: ["executing"], total: 1, plans: [] };
const SHA = (c) => c.repeat(40);
const plan = (delivery) => ({
  plan: { id: "p2", repo: "r1", slug: "owner/demo", title: "Shared branch", state: "executing" }, version: 2, actions: [],
  counts: { done: 1, in_progress: 1, ready: 0, blocked: 0 },
  tasks: [
    { id: "t3", title: "Schema", state: "done", group: "done", waiting: [], version: 1, actions: [], landed: delivery ? "integrated" : undefined },
    { id: "t4", title: "Reader", state: "in-review", group: "in-progress", waiting: [], version: 1, actions: [], delivery_wait: delivery ? "final-turn" : undefined },
  ],
  delivery,
});
const PROGRESS = {
  turn: "t7 on box pauses other merges on this host only.",
  branch: "engine-delivery/p2-0a1b2c3d", base: SHA("a"), tip: SHA("b"), tasks: 2, integrated: 1, delivered: 0,
  waiting: [{ reason: "integration-queue", task: "t4" }, { reason: "final-turn", task: "t4", item: "p7", item_name: "api-p7", task_name: "api-read-t4" }, { reason: "consumers", item: "p9", item_name: "api-p9" }],
  validation: { focused: { count: 1, seconds: 300 }, full: { count: 2, seconds: 3725 } },
};

async function page(detail, body) {
  const reply = (data) => ({ ok: true, status: 200, statusText: "OK", json: async () => ({ data, fetched: "2026-12-01T09:00:00Z" }) });
  const fetchImpl = async (url) => {
    const u = new URL(url, "http://127.0.0.1");
    if (u.pathname === "/api/plans") return reply(PLANS);
    if (u.pathname === "/api/plans/p2") return reply(detail);
    if (u.pathname === "/api/inbox") return reply({ cards: [], questions: 0, messages: 0 });
    if (u.pathname === "/api/sessions") return reply({ sessions: [], feedback: 0 });
    return { ok: false, status: 404, statusText: "x", json: async () => ({ error: "not found" }) };
  };
  const p = boot(STATIC, "#/plans/p2", withOverview(fetchImpl, []));
  for (let i = 0; i < 12; i++) await new Promise((r) => setImmediate(r));
  await body(p, (id) => p.doc.getElementById(id));
}

const scenarios = {
  async "a cancelled task and prerequisite read as dropped"() {
    const detail = plan();
    detail.tasks[1].state = "cancelled";
    detail.tasks[1].group = "done";
    Object.assign(detail.tasks[0], { state: "todo", group: "blocked" });
    detail.tasks[0].waiting = [{ id: "t9", title: "Probe", state: "cancelled", plan: "p2" }];
    await page(detail, async (p, $) => {
      const text = $("pane").textContent;
      const wait = $("task-t3").querySelector('[data-key="dep-t3-t9"]').getAttribute("title");
      assert.ok(/dropped/i.test($("task-t4").textContent), $("task-t4").textContent);
      assert.equal(wait, "Probe (dropped)");
      assert.ok(!/cancelled/i.test(text), text);
    });
  },

  async "a plan counts and names its tasks that changed nothing"() {
    const detail = plan(Object.assign({}, PROGRESS, { no_change: 1 }));
    detail.tasks[1].landed = "no-change";
    await page(detail, async (p, $) => {
      assert.ok($("pane").querySelector(".delivery").textContent.includes("0 delivered · 1 without a change · 2 tasks"));
      assert.ok($("task-t4").textContent.includes("No change"), $("task-t4").textContent);
    });
  },

  async "a turn nobody holds names no holder"() {
    await page(plan(Object.assign({}, PROGRESS, { waiting: [{ reason: "final-turn", task: "t4", task_name: "api-read-t4" }] })), async (p, $) => {
      assert.equal($("pane").querySelector(".waiting").textContent, "Waiting for the finalisation turn (api-read-t4)");
    });
  },

  async "a plan in plan delivery shows its facts above its tasks"() {
    await page(plan(PROGRESS), async (p, $) => {
      const rows = $("pane").querySelector(".delivery").children.map((r) => [r.querySelector("dt").textContent, r.querySelector("dd").textContent]);
      assert.deepEqual(rows, [
        ["Mode", "Plan delivery"],
        ["Branch", "engine-delivery/p2-0a1b2c3d"],
        ["Base", "aaaaaaaaaaaa"],
        ["Tip", "bbbbbbbbbbbb"],
        ["Progress", "1 integrated · 0 delivered · 2 tasks"],
        ["Finalisation", PROGRESS.turn],
        ["Waiting", "In the integration queue (t4)Finalisation turn held by api-p7 (api-read-t4)Awaited by api-p9"],
        ["Validation", "1 focused gate (5m) · 2 full gates (1h 2m)"],
      ]);
      assert.equal($("pane").querySelector(".delivery").querySelectorAll("code")[1].getAttribute("title"), SHA("a"));
      assert.ok($("task-t3").querySelector('[data-label="State"]').textContent.endsWith("Integrated"));
      assert.ok($("task-t4").querySelector('[data-label="State"]').textContent.endsWith("Waiting for the finalisation turn"));
    });
  },

  async "a task-delivery plan shows none of them"() {
    await page(plan(undefined), async (p, $) => {
      assert.equal($("pane").querySelector(".delivery"), null);
      assert.ok($("task-t3").querySelector('[data-label="State"]').textContent.endsWith("Done"));
    });
  },

  async "durations read as hours and minutes, or minutes and seconds"() {
    await page(plan(undefined), async (p) => {
      const d = p.win.engine.delivery.duration;
      assert.deepEqual([0, 45, 60, 305, 3600, 3725].map(d), ["0s", "45s", "1m", "5m 5s", "1h 0m", "1h 2m"]);
    });
  },
};

(async () => {
  let failed = 0;
  for (const [name, fn] of Object.entries(scenarios)) {
    try {
      let timer;
      const limit = new Promise((_, reject) => { timer = setTimeout(() => reject(new Error("timed out")), 5000); });
      await Promise.race([fn(), limit]);
      clearTimeout(timer);
      console.log("ok   " + name);
    } catch (err) {
      failed++;
      console.log("FAIL " + name + "\n" + (err && err.stack || err));
    }
  }
  process.exit(failed ? 1 : 0);
})();
