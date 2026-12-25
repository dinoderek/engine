"use strict";
// Drives the real dashboard scripts through dom_shim.js against fixture
// responses and checks the Inbox tab: its cards, the answers it sends, drafts
// that survive a reload, and a conflict that keeps the typed text.
const assert = require("node:assert/strict");
const path = require("node:path");
const { boot, Event, withOverview } = require("./dom_shim.js");

const STATIC = path.join(__dirname, "..", "static");
const AT = "2026-11-07T09:00:00Z";
const card = (update, kind, extra = {}) => Object.assign({
  id: String(update), update, kind, item: "t8", title: "API", repo: "r1", repo_slug: "dinoderek/engine", state: "in-review", author: "t8", at: AT,
  body: "Merge it?",
}, extra);
const QUESTION = card(5, "question", {
  class: "review", choices: ["Hold", "Merge", "Close"], recommended: 1, pr: "https://example.test/o/r/change/8",
  latest: { item: "t8", update: 9, author: "t8", kind: "say", at: AT, summary: "Pushing the fix" },
});
const PLAIN = card(7, "question", { item: "p3", title: "Rollout", task: "t8", body: "<b>Open?</b>", class: "product" });
// OTHER is a question of another task; STUCK a task that waits for input.
const OTHER = card(3, "question", { item: "t9", title: "Docs", body: "Which flag?" });
const STUCK = {
  id: "t9/waiting", kind: "stuck", reason: "waiting", item: "t9", title: "Docs", repo: "r1", repo_slug: "dinoderek/engine", state: "running", at: AT,
  body: "Its session waits for input.", lead: "Its session waits for input.", next: "engine attach t9",
};
const inboxOf = (cards) => ({ data: { cards, questions: cards.filter((c) => c.kind === "question").length, stuck: cards.filter((c) => c.kind === "stuck").length }, fetched: AT });

// memory is a localStorage; reloading a page hands it the same one.
function memory() {
  const m = new Map();
  return {
    getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, String(v)), removeItem: (k) => m.delete(k),
    key: (i) => [...m.keys()][i] ?? null, get length() { return m.size; }, keys: () => [...m.keys()],
  };
}

async function page(hash, fx, body) {
  fx.posts = [];
  fx.loads = 0;
  fx.storage = fx.storage || memory();
  fx.badge = [];
  const reply = (status, data) => ({ ok: status < 300, status, statusText: "x", json: async () => data });
  const fetchImpl = async (url, init) => {
    const u = new URL(url, "http://127.0.0.1");
    if (init && init.method === "POST") {
      fx.posts.push({ path: u.pathname, body: JSON.parse(init.body) });
      const r = fx.answer(u.pathname, JSON.parse(init.body));
      if (r instanceof Error) throw r;
      return reply(r.status, r.body);
    }
    if (u.pathname === "/api/inbox") {
      fx.loads++;
      if (fx.down) return reply(502, { error: "control server unreachable" });
      return reply(200, fx.inbox);
    }
    if (u.pathname === "/api/sessions") return reply(200, { data: { sessions: [], feedback: 0 }, fetched: AT });
    if (u.pathname === "/api/plans") return reply(200, { data: { repos: [], states: [], total: 0, plans: [] }, fetched: AT });
    return reply(404, { error: "not found" });
  };
  const navigator = { setAppBadge: async (n) => { fx.badge.push(n); }, clearAppBadge: async () => { fx.badge.push(0); }, clipboard: fx.clipboard };
  const p = boot(STATIC, hash, withOverview(fetchImpl), { localStorage: fx.storage, navigator });
  const $ = (id) => p.doc.getElementById(id);
  const t = {
    p, $, fx,
    flush: async () => { for (let i = 0; i < 8; i++) await new Promise((r) => setImmediate(r)); },
    cards: () => $("cards").querySelectorAll("li"),
    card: (id) => $("card-" + String(id).replace("/", "-")),
    button: (update, text) => t.card(update).querySelectorAll("button").find((b) => b.textContent.startsWith(text)),
    note: (update) => t.card(update).querySelector("textarea"),
    type: (update, text) => { const n = t.note(update); n.value = text; n.dispatchEvent(new Event("input", { bubbles: true })); },
    tap: async (update, text) => { t.button(update, text).click(); await t.flush(); },
    refresh: async () => { p.doc.fire("visibilitychange"); await t.flush(); },
  };
  await t.flush();
  await body(t);
}

const ok = () => ({ status: 200, body: { data: { update: 20 } } });

const scenarios = {
  async "the first tab lists questions then stuck work, each with what the phone needs"() {
    await page("", { inbox: inboxOf([QUESTION, PLAIN, STUCK]), answer: ok }, async (t) => {
      assert.equal(t.$("inbox").hidden, false);
      assert.equal(t.$("list").hidden, true);
      assert.equal(t.$("tab-inbox").getAttribute("aria-current"), "page");
      assert.deepEqual(t.cards().map((c) => c.id), ["card-5", "card-7", "card-t9-waiting"]);
      assert.equal(t.$("tab-inbox").textContent, "Inbox · 3");
      assert.equal(t.$("inbox-head").textContent, "Inbox · 2 questions · 1 stuck");
      const q = t.card(5);
      assert.ok(q.textContent.includes("API") && q.textContent.includes("t8 · dinoderek/engine") && q.textContent.includes("review") && q.textContent.includes("Merge it?"));
      assert.equal(q.querySelector(".card-title").getAttribute("href"), "#/inbox?panel=t8&tab=communications&update=5");
      assert.deepEqual(q.querySelectorAll(".choice").map((b) => b.textContent), ["Hold", "Merge ★ recommended", "Close"]);
      assert.equal(q.querySelectorAll(".recommended").length, 1);
      assert.deepEqual(q.children.map((n) => n.className), ["card-static", "choices", "note", "card-buttons", "card-result"],
        "a question's choices are one list of rows, above the note and the buttons");
      assert.equal(q.querySelector(".card-buttons").querySelectorAll(".choice").length, 0);
      assert.equal(t.button(5, "Answer").className, "act primary", "answering is the card's primary action");
      assert.equal(t.button(5, "Reply").className, "act");
      assert.equal(q.querySelector(".card-pr").getAttribute("href"), "https://example.test/o/r/change/8");
      assert.ok(q.querySelector(".card-latest").textContent.includes("Pushing the fix"));
      assert.ok(q.querySelector("textarea"), "a note box");
      assert.ok(t.card(7).textContent.includes("asked by t8"));
      const ids = (c) => c.querySelectorAll(".id").map((n) => n.localName + " " + n.textContent);
      assert.deepEqual(ids(t.card(7)), ["a t8", "span t8", "span p3"], "the asker and the item are mono");
      assert.deepEqual(ids(q), ["a t8", "span t8"]);
      const body = t.card(7).querySelector(".card-body");
      assert.equal(body.localName, "p");
      assert.equal(body.textContent, "<b>Open?</b>", "bodies are text");
      assert.equal(body.children.length, 0);
      assert.equal(t.card(7).querySelectorAll("b").length, 0);
      assert.equal(t.card(7).querySelector(".card-pr"), null);
      assert.deepEqual(t.fx.badge.slice(-1), [3], "the badge counts every card");
    });
  },

  async "a stuck card says why and since when, and offers its item, its command and Say"() {
    const copied = [];
    const fx = { inbox: inboxOf([STUCK]), answer: ok, clipboard: { writeText: async (text) => { copied.push(text); } } };
    await page("#/inbox", fx, async (t) => {
      const c = t.card("t9/waiting");
      assert.deepEqual(c.querySelectorAll(".badge").map((b) => b.className + " " + b.textContent), ["badge stuck Stuck", "badge class waiting"]);
      assert.match(c.querySelector(".muted").textContent, /^t9 · dinoderek\/engine · since /);
      assert.deepEqual(c.querySelector(".card-body").children.map((n) => n.textContent), ["Its session waits for input.", "engine attach t9"]);
      assert.equal(c.querySelector(".choices"), null);
      assert.deepEqual(c.querySelector(".card-buttons").children.filter((b) => !b.hidden).map((b) => b.textContent), ["Copy command", "Say"]);
      assert.equal(c.querySelector(".card-title").getAttribute("href"), "#/inbox?panel=t9&tab=communications");
      await t.tap("t9/waiting", "Copy");
      assert.deepEqual([copied, c.querySelector(".card-result").textContent], [["engine attach t9"], "Copied."]);
      t.type("t9/waiting", "Use the new flag");
      await t.tap("t9/waiting", "Say");
      assert.deepEqual([fx.posts[0].path, fx.posts[0].body.body], ["/api/items/t9/say", "Use the new flag"]);
      assert.equal(t.note("t9/waiting").value, "", "a sent note is cleared");
    });
  },

  async "a browser that blocks copying says so, and a card with no command offers no copy"() {
    const bare = Object.assign({}, STUCK, { id: "t9/failed", reason: "failed", next: undefined });
    await page("#/inbox", { inbox: inboxOf([STUCK, bare]), answer: ok }, async (t) => {
      await t.tap("t9/waiting", "Copy");
      assert.match(t.card("t9/waiting").querySelector(".card-result").textContent, /blocks copying/);
      assert.equal(t.button("t9/failed", "Copy").hidden, true);
    });
  },

  async "a stuck card keeps its note through a refresh and goes once it is not stuck"() {
    const fx = { inbox: inboxOf([QUESTION, STUCK]), answer: ok };
    await page("#/inbox", fx, async (t) => {
      t.type("t9/waiting", "typing");
      const area = t.note("t9/waiting");
      area.focus();
      fx.inbox = inboxOf([Object.assign({}, STUCK, { lead: "It still waits." })]);
      await t.refresh();
      assert.equal(t.note("t9/waiting"), area);
      assert.equal(t.p.doc.activeElement, area);
      assert.equal(area.value, "typing");
      assert.equal(fx.storage.getItem("engine.draft.t9/waiting"), "typing");
      assert.ok(t.card("t9/waiting").textContent.includes("It still waits."));
      fx.inbox = inboxOf([]);
      await t.refresh();
      assert.equal(t.cards().length, 0);
      assert.equal(fx.storage.getItem("engine.draft.t9/waiting"), null);
      assert.equal(t.$("tab-inbox").textContent, "Inbox");
      assert.deepEqual(fx.badge.slice(-1), [0]);
    });
  },

  async "a card shows message parts as text and folds the detail"() {
    const lead = "<b>Lead</b>";
    const recommend = "<img src=x onerror=alert(1)>";
    const detail = "</details><script>alert(1)</script>\nMore";
    const next = "<code>./dev test</code>";
    const structured = card(3, "question", { lead, recommend, detail, next, body: "Joined fallback body" });
    await page("#/inbox", { inbox: inboxOf([structured]), answer: ok }, async (t) => {
      const body = t.card(3).querySelector(".card-body");
      assert.deepEqual(body.children.map((n) => n.localName), ["div", "div", "details", "div"]);
      assert.equal(body.children[0].textContent, lead);
      assert.equal(body.querySelector(".recommended").textContent, "Recommend: " + recommend);
      const folded = body.querySelector("details");
      assert.equal(folded.getAttribute("open"), null);
      assert.equal(folded.children[0].localName, "summary");
      assert.equal(folded.children[0].textContent, "Details");
      assert.equal(folded.children[1].textContent, detail);
      assert.equal(body.children[3].querySelector("code").textContent, next);
      for (const tag of ["b", "img", "script"]) assert.equal(body.querySelector(tag), null);
      assert.equal(body.querySelectorAll("code").length, 1);
      assert.equal(body.textContent.includes(structured.body), false);
    });
  },

  async "a refresh keeps an opened disclosure and its focus"() {
    const parts = { lead: "Lead", detail: "More", next: "./dev test" };
    const fx = { inbox: inboxOf([card(3, "question", parts)]), answer: ok };
    await page("#/inbox", fx, async (t) => {
      const summary = t.card(3).querySelector("summary");
      t.card(3).querySelector("details").setAttribute("open", "");
      summary.focus();
      assert.equal(t.p.doc.activeElement, summary);
      fx.inbox = inboxOf([card(3, "question", Object.assign({ latest: { item: "t8", update: 11, author: "t8", summary: "Newer line", at: AT } }, parts))]);
      await t.refresh();
      assert.ok(t.card(3).querySelector(".card-latest"), "the card is brought up to date");
      assert.notEqual(t.card(3).querySelector("details").getAttribute("open"), null, "still open");
      assert.equal(t.p.doc.activeElement, t.card(3).querySelector("summary"), "focus stays on the summary");
    });
  },

  async "a refresh leaves a closed disclosure closed"() {
    const parts = { lead: "Lead", detail: "More" };
    const fx = { inbox: inboxOf([card(3, "question", parts)]), answer: ok };
    await page("#/inbox", fx, async (t) => {
      fx.inbox = inboxOf([card(3, "question", Object.assign({ author: "t9" }, parts))]);
      await t.refresh();
      assert.equal(t.card(3).querySelector("details").getAttribute("open"), null);
    });
  },

  async "an empty inbox says so and clears the badge"() {
    await page("#/inbox", { inbox: inboxOf([]), answer: ok }, async (t) => {
      assert.equal(t.$("inbox-empty").hidden, false);
      assert.equal(t.$("inbox-empty").textContent, "Nothing needs you.");
      assert.equal(t.$("tab-inbox").textContent, "Inbox");
      assert.deepEqual(t.fx.badge.slice(-1), [0]);
    });
  },

  async "a tap on a choice resolves with its index, the key and the note, and the card goes"() {
    const fx = { inbox: inboxOf([QUESTION, OTHER]), answer: ok };
    await page("#/inbox", fx, async (t) => {
      t.type(5, "  ship it  ");
      fx.inbox = inboxOf([OTHER]);
      await t.tap(5, "Merge");
      assert.equal(fx.posts.length, 1);
      assert.equal(fx.posts[0].path, "/api/updates/5/resolve");
      assert.deepEqual(Object.keys(fx.posts[0].body).sort(), ["choice", "key", "note"]);
      assert.equal(fx.posts[0].body.choice, 1);
      assert.equal(fx.posts[0].body.note, "ship it");
      assert.equal(t.card(5), null);
      assert.deepEqual(t.cards().map((c) => c.id), ["card-3"]);
      assert.equal(fx.storage.getItem("engine.draft.5"), null);
      assert.deepEqual(fx.badge.slice(-1), [1]);
    });
  },

  async "a question about a host has no item to open, and a choice resolves it"() {
    const HOST = card(11, "question", {
      item: "", title: "Host mac", host: "mac", repo: "", repo_slug: "", state: "", author: "coordinator", class: "environment",
      body: "mac has been unreachable since 2026-11-07 09:00 UTC.", choices: ["Wait, and resume when it returns", "Move its tasks to other hosts", "Stop its tasks"], recommended: 0,
    });
    const fx = { inbox: inboxOf([HOST]), answer: ok };
    await page("#/inbox", fx, async (t) => {
      const q = t.card(11);
      assert.equal(q.querySelector(".card-title").textContent, "Host mac");
      assert.equal(q.querySelector(".card-title").tagName.toLowerCase(), "span", "no panel to open");
      assert.ok(!q.textContent.includes(" · ·"), "no item in the meta line");
      assert.equal(q.querySelectorAll(".choice").length, 3);
      assert.equal(t.button(11, "Say"), undefined, "no item to say on");
      await t.tap(11, "Move");
      assert.deepEqual([fx.posts[0].path, fx.posts[0].body.choice], ["/api/updates/11/resolve", 1]);
    });
  },

  async "an answer without a choice needs a note, and sends only the note"() {
    const fx = { inbox: inboxOf([PLAIN]), answer: ok };
    await page("#/inbox", fx, async (t) => {
      assert.equal(t.button(7, "Answer").hasAttribute("disabled"), true);
      assert.equal(t.button(7, "Reply").hasAttribute("disabled"), true);
      t.type(7, "Yes");
      assert.equal(t.button(7, "Answer").hasAttribute("disabled"), false);
      await t.tap(7, "Answer");
      assert.deepEqual(fx.posts[0], { path: "/api/updates/7/resolve", body: { key: fx.posts[0].body.key, note: "Yes" } });
    });
  },

  async "reply and say use their routes"() {
    const fx = { inbox: inboxOf([QUESTION, OTHER]), answer: ok };
    await page("#/inbox", fx, async (t) => {
      t.type(3, "Thanks");
      await t.tap(3, "Reply");
      assert.deepEqual([fx.posts[0].path, fx.posts[0].body.body], ["/api/updates/3/reply", "Thanks"]);
      assert.equal(t.note(3).value, "", "a sent note is cleared");
      assert.equal(t.card(3).querySelector(".card-result").textContent, "Reply sent.");
      t.type(3, "Use the new flag");
      await t.tap(3, "Say");
      assert.deepEqual([fx.posts[1].path, fx.posts[1].body.body], ["/api/items/t9/say", "Use the new flag"]);
      assert.notEqual(fx.posts[0].body.key, fx.posts[1].body.key);
    });
  },

  async "a draft survives a reload and goes once it is sent"() {
    const fx = { inbox: inboxOf([QUESTION, OTHER]), answer: ok };
    await page("#/inbox", fx, async (t) => {
      t.type(5, "half a thought");
      t.type(3, "another");
      assert.equal(fx.storage.getItem("engine.draft.5"), "half a thought");
    });
    await page("#/inbox", fx, async (t) => {
      assert.equal(t.note(5).value, "half a thought");
      assert.equal(t.note(3).value, "another");
      t.type(3, "");
      assert.equal(fx.storage.getItem("engine.draft.3"), null, "an emptied note is no draft");
      await t.tap(5, "Hold");
      assert.equal(fx.storage.getItem("engine.draft.5"), null);
    });
    fx.storage.setItem("engine.draft.99", "of a card that is gone");
    fx.storage.setItem("unrelated", "kept");
    await page("#/inbox", fx, async () => {
      assert.equal(fx.storage.getItem("engine.draft.99"), null, "a draft of a card the server no longer lists is dropped");
      assert.equal(fx.storage.getItem("unrelated"), "kept");
    });
  },

  async "a 409 keeps the typed text, shows the server's message and refreshes the card"() {
    const fx = { inbox: inboxOf([QUESTION, OTHER]), answer: () => ({ status: 409, body: { error: "question already resolved by update 12", reason: "already-resolved" } }) };
    await page("#/inbox", fx, async (t) => {
      t.type(5, "my careful reasoning");
      fx.inbox = inboxOf([OTHER]); // it was settled elsewhere
      const loads = fx.loads;
      await t.tap(5, "Close");
      assert.ok(fx.loads > loads, "the card is refreshed");
      const c = t.card(5);
      assert.ok(c, "the card stays so the text can be read");
      assert.equal(t.note(5).value, "my careful reasoning");
      assert.equal(fx.storage.getItem("engine.draft.5"), "my careful reasoning");
      assert.equal(c.querySelector(".card-result").textContent, "question already resolved by update 12");
      assert.ok(c.querySelector(".notice").textContent.includes("no longer in the inbox"));
      assert.equal(c.querySelector(".banner"), null, "a settled card is not stale data, so it takes no attention banner");
      assert.equal(t.button(5, "Hold").hasAttribute("disabled"), true);
      assert.equal(t.button(5, "Dismiss").hidden, false);
      await t.tap(5, "Dismiss");
      assert.equal(t.card(5), null);
      assert.equal(fx.storage.getItem("engine.draft.5"), null);
    });
  },

  async "a 409 on a card the server still lists keeps it live"() {
    const fx = { inbox: inboxOf([QUESTION]), answer: () => ({ status: 409, body: { error: "stale" } }) };
    await page("#/inbox", fx, async (t) => {
      t.type(5, "text");
      await t.tap(5, "Hold");
      assert.equal(t.note(5).value, "text");
      assert.equal(t.button(5, "Hold").hasAttribute("disabled"), false);
      assert.equal(t.button(5, "Dismiss").hidden, true);
      assert.equal(t.card(5).querySelector(".card-result").textContent, "stale");
    });
  },

  async "a resend after no answer or a server error reuses the key; another body gets another"() {
    const replies = [new Error("offline"), { status: 502, body: { error: "control server unreachable" } }, { status: 200, body: { data: {} } }];
    const fx = { inbox: inboxOf([QUESTION]), answer: () => replies.shift() };
    await page("#/inbox", fx, async (t) => {
      await t.tap(5, "Hold");
      assert.ok(t.card(5).querySelector(".card-result").textContent.includes("Tap again"));
      await t.tap(5, "Hold");
      assert.deepEqual(fx.posts.map((p) => p.body.key), Array(2).fill(fx.posts[0].body.key));
      t.type(5, "changed my mind");
      await t.tap(5, "Hold");
      assert.notEqual(fx.posts[2].body.key, fx.posts[0].body.key);
      assert.equal(fx.posts[2].body.note, "changed my mind");
    });
  },

  async "a refresh keeps a note being typed and the focus"() {
    const fx = { inbox: inboxOf([QUESTION]), answer: ok };
    await page("#/inbox", fx, async (t) => {
      t.type(5, "typing");
      const area = t.note(5);
      area.focus();
      fx.inbox = inboxOf([Object.assign({}, QUESTION, { latest: { item: "t8", update: 11, author: "t8", summary: "Newer line", at: AT } }), OTHER]);
      await t.refresh();
      assert.equal(t.note(5), area, "the same node");
      assert.equal(t.p.doc.activeElement, area);
      assert.equal(area.value, "typing");
      assert.ok(t.card(5).querySelector(".card-latest").textContent.includes("Newer line"), "the card is brought up to date");
      assert.deepEqual(t.cards().map((c) => c.id), ["card-5", "card-3"]);
    });
  },

  async "a new card ahead of the one being typed in leaves the focus alone"() {
    const fx = { inbox: inboxOf([OTHER]), answer: ok };
    await page("#/inbox", fx, async (t) => {
      t.type(3, "typing in the note");
      const area = t.note(3);
      area.focus();
      fx.inbox = inboxOf([QUESTION, PLAIN, OTHER]); // questions lead, so both arrive ahead of it
      await t.refresh();
      assert.deepEqual(t.cards().map((c) => c.id), ["card-5", "card-7", "card-3"]);
      assert.equal(t.note(3), area);
      assert.equal(t.p.doc.activeElement, area, "focus stays");
      assert.equal(area.value, "typing in the note");
    });
  },

  async "a refused card that moves to the end keeps the focus in its note"() {
    const fx = { inbox: inboxOf([QUESTION, OTHER]), answer: () => ({ status: 409, body: { error: "already resolved" } }) };
    await page("#/inbox", fx, async (t) => {
      t.type(5, "my answer");
      fx.inbox = inboxOf([OTHER]);
      await t.tap(5, "Hold");
      assert.deepEqual(t.cards().map((c) => c.id), ["card-3", "card-5"], "the card moved behind the live ones");
      t.note(5).focus();
      fx.inbox = inboxOf([card(8, "question", { item: "t9" }), OTHER]);
      await t.refresh();
      assert.equal(t.p.doc.activeElement, t.note(5));
      assert.equal(t.note(5).value, "my answer");
    });
  },

  async "an answered card cannot be answered again while it waits to go"() {
    const fx = { inbox: inboxOf([QUESTION]), answer: ok };
    await page("#/inbox", fx, async (t) => {
      fx.inbox = inboxOf([QUESTION]); // the refresh has not dropped it yet
      await t.tap(5, "Hold");
      assert.equal(t.button(5, "Merge").hasAttribute("disabled"), true);
      await t.tap(5, "Merge");
      assert.equal(fx.posts.length, 1, "a second tap sends nothing");
    });
  },

  async "an outage keeps the last inbox, marked stale"() {
    const fx = { inbox: inboxOf([QUESTION]), answer: ok };
    await page("#/inbox", fx, async (t) => {
      fx.down = true;
      await t.refresh();
      assert.equal(t.$("inbox-banner").hidden, false);
      assert.equal(t.$("status").className, "status stale");
      assert.deepEqual(t.cards().map((c) => c.id), ["card-5"]);
      fx.down = false;
      await t.refresh();
      assert.equal(t.$("inbox-banner").hidden, true);
    });
  },

  async "a browser without storage or badges still works"() {
    const fx = { inbox: inboxOf([QUESTION]), answer: ok, storage: { getItem() { throw new Error("denied"); }, setItem() { throw new Error("denied"); }, removeItem() { throw new Error("denied"); }, length: 0, key: () => null } };
    await page("#/inbox", fx, async (t) => {
      t.type(5, "no storage");
      assert.equal(t.note(5).value, "no storage");
      await t.tap(5, "Hold");
      assert.equal(fx.posts.length, 1);
    });
  },

  async "a card opens its item's thread over the inbox"() {
    await page("#/inbox", { inbox: inboxOf([QUESTION]), answer: ok }, async (t) => {
      t.card(5).querySelector(".card-title").click();
      await t.flush();
      assert.equal(t.p.win.location.hash, "#/inbox?panel=t8&tab=communications&update=5");
      assert.equal(t.$("panel").hidden, false);
      assert.equal(t.$("inbox").hidden, false);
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
