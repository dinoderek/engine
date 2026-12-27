"use strict";
// Drives the real dashboard scripts through dom_shim.js and checks drop,
// delete, reopen and restore: the sheet that says what a change will do before
// it can be confirmed, the reply that outlives the item, and its undo.
const assert = require("node:assert/strict");
const path = require("node:path");
const { boot, withOverview } = require("./dom_shim.js");

const STATIC = path.join(__dirname, "..", "static");
const AT = "2026-11-07T09:00:00Z";
const row = (id, state, actions) => ({ id, title: "Task " + id, state, group: "in-progress", waiting: [], version: 3, actions });
const planOf = (...tasks) => ({ data: { plan: { id: "p24", repo: "r1", title: "Rollout", state: "executing" }, version: 5, actions: ["drop", "delete"],
  counts: { done: 0, in_progress: 1, ready: 0, blocked: 0 }, tasks }, fetched: AT });
const done = (state, undo, ...notes) => ({ status: 200, body: { data: { version: 4, undo, changes: [{ item: "t30", name: "eng-api-t30", state, notes }] } } });

// page runs a scenario against fx: the plan pane, the plan list's rows, what a
// preview answers and what each write does.
async function page(hash, fx, body) {
  Object.assign(fx, { posts: [], seen: [], rows: fx.rows || [] });
  const reply = (status, data) => ({ ok: status < 300, status, statusText: "x", json: async () => data });
  const fetchImpl = async (url, init) => {
    const u = new URL(url, "http://127.0.0.1");
    if (init && init.method === "POST") {
      const posted = { path: u.pathname, body: JSON.parse(init.body) };
      fx.posts.push(posted);
      const r = await fx.answer(posted);
      if (r instanceof Error) throw r;
      return reply(r.status, r.body);
    }
    if (u.pathname.endsWith("/preview")) {
      const r = await fx.preview(u.pathname + u.search);
      return reply(r.status, r.body);
    }
    if (u.pathname === "/api/plans") return reply(200, { data: { repos: [], states: [], total: fx.rows.length, plans: fx.rows }, fetched: AT });
    if (u.pathname === "/api/items/t30") return fx.offers ? reply(200, { data: { id: "t30", actions: fx.offers }, fetched: AT }) : reply(502, { error: "control server unavailable" });
    if (u.pathname === "/api/plans/p24") return reply(200, fx.plan);
    if (u.pathname === "/api/inbox") return reply(200, { data: { cards: [], questions: 0, stuck: 0 }, fetched: AT });
    if (u.pathname === "/api/sessions") return reply(200, { data: { sessions: [], feedback: 0 }, fetched: AT });
    return reply(404, { error: "not found" });
  };
  const p = boot(STATIC, hash, withOverview(fetchImpl, fx.seen));
  const $ = (id) => p.doc.getElementById(id);
  const t = {
    p, $,
    flush: async () => { for (let i = 0; i < 14; i++) await new Promise((r) => setImmediate(r)); },
    act: (id, op) => p.doc.querySelector('[data-key="act-pane-' + id + "-" + op + '"]'),
    click: async (el) => { el.click(); await t.flush(); },
    effects: () => $("sheet").querySelectorAll("li").map((li) => li.textContent),
  };
  await t.flush();
  await body(t);
}

const effects = (...list) => async () => ({ status: 200, body: { data: { effects: list }, fetched: AT } });

const scenarios = {
  async "a drop says what it will do, takes an optional reason, and shows the reply"() {
    const fx = { plan: planOf(row("t30", "running", ["task-stop", "drop", "delete"])), preview: async (url) => { fx.asked = url; return effects("Stops the session of t30 on devbox.", "t31 waits on it, and stays waiting.")(); } };
    fx.answer = () => { fx.plan = planOf(row("t30", "cancelled", ["reopen", "delete"])); return done("dropped", true, "Stopped its session on devbox.", "<b>t31</b> waits on it."); };
    await page("#/plans/p24", fx, async (t) => {
      await t.click(t.act("t30", "drop"));
      assert.equal(fx.asked, "/api/items/t30/preview?change=drop");
      const s = t.$("sheet").textContent;
      assert.ok(s.includes("Drop t30?") && s.includes("Task t30") && s.includes("State: Running"), s);
      assert.deepEqual(t.effects(), ["Stops the session of t30 on devbox.", "t31 waits on it, and stays waiting."]);
      assert.equal(t.p.doc.activeElement.id, "sheet-cancel", "the reason takes no focus");
      assert.equal(fx.posts.length, 0);
      t.$("sheet-why").value = " Split differently ";
      fx.seen.length = 0;
      await t.click(t.$("sheet-ok"));
      const { key, ...body } = fx.posts[0].body;
      assert.ok(key);
      assert.deepEqual([fx.posts[0].path, body], ["/api/items/t30/drop", { version: 3, why: "Split differently" }]);
      assert.equal(t.$("sheet-back").hidden, true);
      assert.equal(t.$("change").hidden, false);
      assert.equal(t.$("change-text").textContent, "eng-api-t30 is dropped. Stopped its session on devbox. <b>t31</b> waits on it.");
      assert.ok(fx.seen.some((u) => u.startsWith("/api/overview")), "the inbox, sessions and list are read again: " + fx.seen);
      assert.ok(t.act("t30", "reopen"), "the row offers what the server now lists");
    });
  },

  async "a drop with no reason leaves it out, and nothing is sent before the preview is read"() {
    let answer;
    const fx = { plan: planOf(row("t30", "todo", ["drop"])), preview: () => new Promise((r) => { answer = r; }), answer: () => done("dropped", true) };
    await page("#/plans/p24", fx, async (t) => {
      await t.click(t.act("t30", "drop"));
      assert.equal(t.$("sheet-ok").hasAttribute("disabled"), true);
      await t.click(t.$("sheet-ok"));
      assert.equal(fx.posts.length, 0);
      answer(await effects("No session is running.")());
      await t.flush();
      await t.click(t.$("sheet-ok"));
      assert.deepEqual(Object.keys(fx.posts[0].body).sort(), ["key", "version"]);
    });
  },

  async "a change the server would refuse cannot be confirmed, and a late preview fills no other sheet"() {
    let late;
    const fx = { plan: planOf(row("t30", "in-review", ["drop", "delete"])), answer: () => done("dropped", false),
      preview: async (url) => (url.endsWith("delete") ? { status: 409, body: { error: "t30 has a commit on its plan's branch" } } : new Promise((r) => { late = r; })) };
    await page("#/plans/p24", fx, async (t) => {
      await t.click(t.act("t30", "drop"));
      await t.click(t.$("sheet-cancel"));
      await t.click(t.act("t30", "delete"));
      assert.match(t.$("sheet").textContent, /Cannot delete it now: t30 has a commit on its plan's branch\./);
      late(await effects("Stops the session of t30 on devbox.")());
      await t.flush();
      assert.deepEqual(t.effects(), []);
      assert.equal(t.$("sheet-ok").hasAttribute("disabled"), true);
      assert.equal(fx.posts.length, 0);
    });
  },

  async "a deleted task's reply outlives its row, takes the focus, and its undo restores it"() {
    const kept = row("t30", "todo", ["drop", "delete"]);
    const fx = { plan: planOf(kept), preview: effects("No session is running.") };
    fx.answer = ({ path: to }) => {
      if (to.endsWith("/delete")) { fx.plan = planOf(); fx.offers = ["restore"]; return done("deleted", true); }
      fx.offers = ["drop", "delete"]; // applied, though its first answer is lost
      if (fx.posts.length === 2) return new Error("lost");
      fx.plan = planOf(kept);
      return done("restored", false, "It starts when you run it.");
    };
    await page("#/plans/p24", fx, async (t) => {
      t.act("t30", "delete").focus();
      await t.click(t.act("t30", "delete"));
      assert.equal(t.$("sheet").querySelectorAll("input").length, 0, "a delete takes no reason");
      await t.click(t.$("sheet-ok"));
      assert.equal(t.$("task-t30"), null);
      assert.equal(t.$("change-text").textContent, "eng-api-t30 is deleted.");
      assert.equal(t.p.doc.activeElement.id, "change-undo");
      await t.click(t.$("change-undo"));
      assert.match(t.$("change-text").textContent, /did not answer.*Try again/);
      assert.equal(t.$("change-undo").hidden, false);
      await t.click(t.$("change-undo"));
      assert.deepEqual(fx.posts.map((p) => p.path), ["/api/items/t30/delete", "/api/items/t30/restore", "/api/items/t30/restore"]);
      assert.equal(fx.posts[1].body.key, fx.posts[2].body.key, "a lost undo is resent, not repeated");
      assert.deepEqual(Object.keys(fx.posts[2].body), ["key"]);
      assert.equal(t.$("change-text").textContent, "eng-api-t30 is restored. It starts when you run it.");
      assert.equal(t.$("change-undo").hidden, true);
      assert.ok(t.$("task-t30"));
      await t.click(t.$("change-dismiss"));
      assert.equal(t.$("change").hidden, true);
    });
  },

  async "an undo does what the item then offers: a waiting delete that applied is restored"() {
    const fx = { plan: planOf(row("t30", "running", ["delete"])), preview: effects("No session is running."),
      answer: ({ path: to }) => (to.endsWith("/delete") ? done("deleting", true) : done("restored", false)) };
    await page("#/plans/p24", fx, async (t) => {
      await t.click(t.act("t30", "delete"));
      await t.click(t.$("sheet-ok"));
      assert.match(t.$("change-text").textContent, /is to be deleted\./);
      await t.click(t.$("change-undo"));
      assert.match(t.$("change-text").querySelector(".bad").textContent, /^Cannot undo it now: control server unavailable/);
      fx.offers = [];
      await t.click(t.$("change-undo"));
      assert.match(t.$("change-text").querySelector(".bad").textContent, /cannot be undone/);
      assert.equal(fx.posts.length, 1);
      fx.offers = ["restore"];
      await t.click(t.$("change-undo"));
      assert.equal(fx.posts[1].path, "/api/items/t30/restore");
      assert.match(t.$("change-text").textContent, /is restored\./);
    });
  },

  async "a second drop's undo is a request of its own, though the first undo got no answer"() {
    const fx = { offers: ["reopen"], plan: planOf(row("t30", "running", ["drop"])), preview: effects("No session is running.") };
    fx.answer = ({ path: to }) => (to.endsWith("/drop") ? done("dropping", true) : fx.posts.length === 2 ? new Error("lost") : done("reopened", false));
    await page("#/plans/p24", fx, async (t) => {
      for (let i = 0; i < 2; i++) {
        await t.click(t.act("t30", "drop"));
        await t.click(t.$("sheet-ok"));
        await t.click(t.$("change-undo"));
      }
      assert.deepEqual(fx.posts.map((p) => p.path.split("/").pop()), ["drop", "reopen", "drop", "reopen"]);
      assert.notEqual(fx.posts[1].body.key, fx.posts[3].body.key);
    });
  },

  async "an undo the server refuses says why"() {
    const fx = { offers: ["reopen"],  plan: planOf(row("t30", "todo", ["drop"])), preview: effects("No session is running."),
      answer: ({ path: to }) => (to.endsWith("/drop") ? done("dropping", true, "It will be dropped when its launch a5 ends.") : { status: 409, body: { error: "t30 is done, not dropped" } }) };
    await page("#/plans/p24", fx, async (t) => {
      await t.click(t.act("t30", "drop"));
      await t.click(t.$("sheet-ok"));
      assert.match(t.$("change-text").textContent, /^eng-api-t30 is to be dropped\. It will be dropped when/);
      await t.click(t.$("change-undo"));
      assert.match(t.$("change-text").querySelector(".bad").textContent, /t30 is done, not dropped/);
    });
  },

  async "reopen and restore go straight through and show the reply without an undo"() {
    const fx = { plan: planOf(row("t30", "cancelled", ["reopen", "delete"])), answer: () => done("reopened", false, "It was held before the drop, and still is.") };
    await page("#/plans/p24", fx, async (t) => {
      await t.click(t.act("t30", "reopen"));
      assert.equal(t.$("sheet-back").hidden, true);
      assert.deepEqual([fx.posts[0].path, Object.keys(fx.posts[0].body)], ["/api/items/t30/reopen", ["key"]]);
      assert.match(t.$("change-text").textContent, /is reopened\. It was held/);
      assert.equal(t.$("change-undo").hidden, true);
    });
  },

  async "a drop of an item changed meanwhile is refused and says so"() {
    const fx = { plan: planOf(row("t30", "todo", ["drop"])), preview: effects("No session is running.") };
    fx.answer = () => { fx.plan = planOf(Object.assign(row("t30", "todo", ["drop"]), { version: 4 })); return { status: 409, body: { error: "version is 4" } }; };
    await page("#/plans/p24", fx, async (t) => {
      await t.click(t.act("t30", "drop"));
      await t.click(t.$("sheet-ok"));
      assert.match(t.$("task-t30").textContent, /Not applied: version is 4\. t30 was changed by someone else \(version 3 to 4\)\./);
      assert.equal(t.$("change").hidden, true);
    });
  },

  async "the deleted list names plans, one-shots and tasks, and opens each"() {
    const fx = { plan: planOf(), rows: [
      { id: "p24", title: "Rollout", state: "deleted", updated: AT, slug: "o/r" },
      { id: "p8", task: "t9", name: "eng-fix-t9", title: "Fix it", state: "deleted" },
      { id: "t12", kind: "task", title: "Unused card", state: "deleted" }] };
    await page("#/plans?state=deleted", fx, async (t) => {
      assert.ok(fx.seen.some((u) => u.includes("state=deleted")), "the filter reaches the server: " + fx.seen);
      assert.equal(t.$("state").value, "deleted");
      const links = t.$("plans").querySelectorAll("a");
      assert.deepEqual(links.map((a) => a.firstElementChild.textContent), ["p24 Rollout", "eng-fix-t9 · one-shot · Fix it", "t12 · task · Unused card"]);
      assert.match(links[0].getAttribute("href"), /^#\/plans\/p24\?/);
      assert.match(links[1].getAttribute("href"), /panel=t9/);
      assert.match(links[2].getAttribute("href"), /panel=t12/);
      assert.match(links[0].textContent, /o\/r · Deleted · /);
      fx.rows.length = 0;
      t.p.doc.fire("visibilitychange");
      await t.flush();
      assert.equal(t.$("plans").textContent, "Nothing is deleted.");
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
