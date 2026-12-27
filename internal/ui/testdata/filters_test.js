"use strict";
// Drives the real dashboard scripts through dom_shim.js and checks the list
// filters: the Plans list's state and sort, the IDs before names, prerequisites
// by ID, and the Inbox's filters by plan state, task state, plan, kind and task.
const assert = require("node:assert/strict");
const path = require("node:path");
const { boot, Event, withOverview } = require("./dom_shim.js");

const STATIC = path.join(__dirname, "..", "static");
const AT = "2026-11-07T09:00:00Z";
const STATES = ["prepare", "approved", "waiting", "planned", "executing", "blocked", "done"];
const PLANS = {
  repos: [{ id: "r1", slug: "dinoderek/engine" }], states: STATES, total: 2,
  plans: [
    { id: "p24", repo: "r1", slug: "dinoderek/engine", title: "Control server rollout", state: "executing", running: true, updated: AT },
    { id: "p3", repo: "r1", slug: "dinoderek/engine", title: "Checkout", after: ["t8"], after_names: ["eng-api-t8"], state: "done" },
  ],
};
const PLAN = {
  plan: { id: "p24", repo: "r1", slug: "dinoderek/engine", title: "Control server rollout", state: "executing" }, version: 2, actions: ["stop"],
  counts: { done: 0, in_progress: 0, ready: 0, blocked: 1 },
  tasks: [{ id: "t31", title: "Docs", state: "todo", group: "blocked", waiting: [{ id: "t30", title: "API", state: "running", plan: "p24" }, { id: "t33", name: "eng-api-t33", one_shot: true, plan: "p32", state: "running" }], version: 1, actions: [] }],
};
const card = (update, kind, extra) => Object.assign({ id: String(update), update, kind, author: "t8", at: AT, body: "Body " + update, title: "Card " + update }, extra);
const CARDS = [
  card(5, "question", { item: "t8", title: "API", plan: "p24", plan_title: "Control server rollout", plan_state: "executing", running: true, task_state: "in-review" }),
  card(6, "question", { item: "p3", title: "Checkout", plan: "p3", plan_title: "Checkout", plan_state: "done", task: "t2", task_state: "failed" }),
  card(7, "question", { item: "", title: "Host mac", host: "mac" }),
  card(9, "stuck", { reason: "quiet", item: "t9", title: "Docs", plan: "p24", plan_title: "Control server rollout", plan_state: "executing", running: true, task_state: "running" }),
];

async function page(hash, body) {
  const seen = [];
  const reply = (data) => ({ ok: true, status: 200, statusText: "OK", json: async () => ({ data, fetched: AT }) });
  const fetchImpl = async (url) => {
    const u = new URL(url, "http://127.0.0.1");
    if (u.pathname === "/api/plans") return reply(PLANS);
    if (u.pathname === "/api/plans/p24") return reply(PLAN);
    if (u.pathname === "/api/inbox") return reply({ cards: CARDS, questions: 3, stuck: 1 });
    if (u.pathname === "/api/sessions") return reply({ sessions: [], feedback: 0 });
    return { ok: false, status: 404, statusText: "x", json: async () => ({ error: "not found" }) };
  };
  const p = boot(STATIC, hash, withOverview(fetchImpl, seen));
  const $ = (id) => p.doc.getElementById(id);
  const flush = async () => { for (let i = 0; i < 12; i++) await new Promise((r) => setImmediate(r)); };
  const t = {
    p, $, seen, flush,
    pick: async (id, value) => { $(id).value = value; $(id).dispatchEvent(new Event("change", { bubbles: true })); await flush(); },
    shown: () => $("cards").querySelectorAll("li").filter((li) => !li.hidden).map((li) => li.id),
  };
  await flush();
  await body(t);
}

const scenarios = {
  async "a one-shot question filters by task and keeps its plan thread anchor"() {
    CARDS.push(card(18, "question", { item: "p7", task: "t8", task_state: "needs-human", running: true, one_shot: true, name: "eng-api-t8", task_name: "eng-api-t8" }));
    try {
      await page("#/inbox?task=t8&tstate=needs-human", async (t) => {
        assert.deepEqual(t.shown(), ["card-18"]);
        const link = t.$("card-18").querySelector(".card-title");
        assert.match(link.getAttribute("href"), /panel=p7.*update=18/);
      });
    } finally { CARDS.pop(); }
  },

  async "the plan list shows running plans by last update, and every state can be picked"() {
    await page("#/plans", async (t) => {
      assert.ok(t.seen.includes("/api/overview?state=running&sort=updated"), "the defaults reach the server: " + t.seen);
      assert.equal(t.$("state").value, "running");
      assert.equal(t.$("sort").value, "updated");
      assert.deepEqual(t.$("state").querySelectorAll("option").map((o) => o.getAttribute("value")), ["running", "all", "deleted", ...STATES]);
      const first = t.$("plans").querySelector("a");
      assert.equal(first.querySelector(".id").textContent, "p24");
      assert.ok(first.textContent.startsWith("p24 Control server rollout"));
      assert.match(t.$("plans").textContent, /on eng-api-t8/);
      await t.pick("sort", "created");
      await t.pick("state", "all");
      assert.ok(t.p.win.location.hash.includes("state=all") && t.p.win.location.hash.includes("sort=created"), t.p.win.location.hash);
      // The list is read again once typing settles: wait for that read, not for a time.
      const reread = () => t.seen.some((u) => u.startsWith("/api/plans?") && u.includes("state=all") && u.includes("sort=created"));
      while (!reread()) await new Promise((r) => setTimeout(r, 10));
    });
  },

  async "a task row puts its ID before its title, and names a prerequisite by ID with the rest on hover"() {
    await page("#/plans/p24", async (t) => {
      const row = t.$("task-t31");
      const cell = row.querySelector('[data-label="Task"]');
      assert.equal(cell.querySelector(".id").textContent, "t31");
      assert.ok(cell.textContent.startsWith("t31 Docs"));
      const dep = row.querySelector('[data-key="dep-t31-t30"]');
      assert.equal(dep.textContent, "t30");
      assert.equal(dep.getAttribute("href"), "#/plans/p24/t30");
      const one = row.querySelector('[data-key="dep-t31-t33"]');
      assert.equal(one.textContent, "eng-api-t33");
      assert.equal(one.getAttribute("href"), "#/plans/p24?panel=t33");
      assert.equal(dep.getAttribute("title"), "API (running)");
      assert.ok(t.p.doc.querySelector('[data-key="act-pane-p24-stop"]'), "the plan's buttons are on its line");
    });
  },

  async "the inbox shows running plans' cards and a host's, and says how many it hides"() {
    await page("#/inbox", async (t) => {
      assert.deepEqual(t.shown(), ["card-5", "card-7", "card-9"]);
      assert.equal(t.$("inbox-hidden").hidden, false);
      assert.ok(t.$("inbox-hidden").textContent.startsWith("1 card is hidden"));
      assert.deepEqual(t.$("inbox-plan").querySelectorAll("option").map((o) => o.textContent), ["All", "p24 Control server rollout", "p3 Checkout"]);
      assert.deepEqual(t.$("inbox-task").querySelectorAll("option").map((o) => o.getAttribute("value")), ["", "t8", "t2", "t9"]);
      await t.pick("inbox-pstate", "all");
      assert.deepEqual(t.shown(), ["card-5", "card-6", "card-7", "card-9"]);
      assert.equal(t.$("inbox-hidden").hidden, true);
      assert.ok(t.p.win.location.hash.includes("pstate=all"));
    });
  },

  async "what is stuck shows whether its plan runs or not"() {
    CARDS.push(card(19, "stuck", { reason: "failed", item: "p3", title: "Checkout", plan: "p3", plan_title: "Checkout", plan_state: "approved" }));
    try {
      await page("#/inbox", async (t) => {
        assert.deepEqual(t.shown(), ["card-5", "card-7", "card-9", "card-19"]);
        await t.pick("inbox-pstate", "done");
        assert.ok(!t.shown().includes("card-19"), "a chosen plan state still filters it");
      });
    } finally { CARDS.pop(); }
  },

  async "the inbox filters by task state, plan, kind and task, and a task's ID shows only its cards"() {
    await page("#/inbox?pstate=all&tstate=failed", async (t) => assert.deepEqual(t.shown(), ["card-6"]));
    await page("#/inbox?pstate=done", async (t) => assert.deepEqual(t.shown(), ["card-6", "card-7"]));
    await page("#/inbox?plan=p24", async (t) => assert.deepEqual(t.shown(), ["card-5", "card-9"]));
    await page("#/inbox?type=stuck", async (t) => assert.deepEqual(t.shown(), ["card-9"]));
    await page("#/inbox", async (t) => {
      const only = t.$("card-6").querySelector(".id");
      assert.equal(only.textContent, "t2");
      only.click();
      await t.flush();
      assert.deepEqual(t.shown(), ["card-6"]);
      assert.equal(t.$("inbox-task").value, "t2");
      assert.equal(t.$("inbox-pstate").value, "all");
      t.$("inbox-hidden").querySelector("a").click();
      await t.flush();
      assert.deepEqual(t.shown(), ["card-5", "card-6", "card-7", "card-9"]);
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
