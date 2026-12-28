"use strict";
// Drives the real dashboard scripts through dom_shim.js and checks the
// Initiatives page: its list, everything one holds and in what order, its
// comment, and the plans grouped under their initiative on the other pages.
const assert = require("node:assert/strict");
const path = require("node:path");
const { boot, Event, withOverview } = require("./dom_shim.js");

const STATIC = path.join(__dirname, "..", "static");
const AT = "2026-11-07T09:00:00Z";
const REF = { id: "n5", name: "eng-goal-n5", title: "Reach <b>the</b> goal" };
const ROUND = (extra) => Object.assign({ number: 2, kind: "next", state: "ready", since: AT, summary: "Pick one", session: "https://apps.example/a6", file: "round/2.html" }, extra);
const LIST = [
  { ...REF, repo: "owner/demo", state: "open", running: ["eng-api-p2"], plans: 3, done: 1, ideas: 1, round: ROUND(), moved: AT },
  { id: "n6", name: "eng-other-n6", title: "Other", repo: "owner/demo", state: "closed", running: [], plans: 0, done: 0, ideas: 0 },
];
const APPROVAL = { plan: "p2", shown: "…go ahead…", at: AT };
const PAGE = (extra) => Object.assign({
  ...REF, state: "open", round: ROUND(), brief_html: "<p>Be <strong>fast</strong></p>", briefed: AT,
  measures: [{ name: "latency", unit: "ms", start: "20", now: "12", target: "10" }],
  plans: [
    { id: "p1", name: "eng-p1", title: "First", state: "done", status: "done", order: 1, result: "Half the time", lesson: "Cache", pr: "https://example.test/1" },
    { id: "p2", name: "eng-p2", title: "Second", state: "planned", status: "executing", order: 2, running: true, approval: APPROVAL },
    { id: "p3", name: "eng-p3", title: "Third", state: "prepare", status: "prepare", order: 3, idea: true },
  ],
  findings: [{ id: 7, text: "It is <i>slow</i>", by: "a6", item: "t9", at: AT }],
  files: [{ name: "round/2.html", version: 3, size: 2048, by: "a6", at: AT, earlier: [2, 1] }],
  session: { name: "eng-goal-n5", open: true, host: "mac", state: "waiting", since: AT, waiting_for: "a dialog", address: "https://apps.example/a6" },
}, extra);
const msg = (id, author, body) => ({ id, author, at: AT, kind: "say", body });

async function page(hash, fx, body) {
  fx.sent = [];
  fx.reads = [];
  fx.messages = fx.messages || [msg(11, "operator", "Look at <b>cost</b>"), msg(12, "a6", "I will")];
  const saved = fx.saved || new Map();
  const localStorage = { get length() { return saved.size; }, key: (i) => [...saved.keys()][i], getItem: (k) => (saved.has(k) ? saved.get(k) : null), setItem: (k, v) => saved.set(k, v), removeItem: (k) => saved.delete(k) };
  const reply = (status, data) => ({ ok: status < 300, status, statusText: "x", json: async () => data });
  const fetchImpl = async (url, init) => {
    const u = new URL(url, "http://127.0.0.1");
    if (init && init.method === "POST") {
      fx.sent.push([u.pathname, JSON.parse(init.body)]);
      if (fx.refuse) return fx.refuse(reply);
      fx.messages.push(msg(20 + fx.sent.length, "operator", JSON.parse(init.body).body));
      return reply(200, { data: { update: 21 } });
    }
    fx.reads.push(u.pathname + u.search);
    if (fx.down) return reply(502, { error: "control server unreachable" });
    if (u.pathname === "/api/initiatives") return reply(200, { data: fx.list || LIST, fetched: AT });
    if (/^\/api\/initiatives\/n\d+$/.test(u.pathname)) return reply(200, { data: Object.assign(fx.page || PAGE(), { id: u.pathname.split("/").pop() }), fetched: AT });
    if (u.pathname.endsWith("/thread")) {
      const after = Number(u.searchParams.get("after"));
      const found = fx.messages.filter((m) => m.id > after);
      const cut = !u.searchParams.get("all") && after === 0 && fx.earlier;
      return reply(200, { data: { messages: cut ? found.slice(1) : found, earlier: !!cut, next: Math.max(after, ...fx.messages.map((m) => m.id)) } });
    }
    if (u.pathname === "/api/status") return reply(200, { data: fx.status, fetched: AT });
    if (u.pathname === "/api/progress") return reply(200, { data: fx.progress, fetched: AT });
    if (u.pathname === "/api/plans") return reply(200, { data: { repos: [], states: ["done"], total: 3, plans: fx.plans || [] }, fetched: AT });
    if (u.pathname.startsWith("/api/plans/")) return reply(200, { data: fx.plan, fetched: AT });
    if (u.pathname === "/api/inbox") return reply(200, { cards: [], questions: 0, stuck: 0 });
    if (u.pathname === "/api/sessions") return reply(200, { data: { sessions: [], feedback: 0 }, fetched: AT });
    return reply(404, { error: "not found" });
  };
  const p = boot(STATIC, hash, withOverview(fetchImpl), { localStorage });
  const $ = (id) => p.doc.getElementById(id);
  const flush = async () => { for (let i = 0; i < 20; i++) await new Promise((r) => setImmediate(r)); };
  const t = {
    p, $, flush, saved, key: (k) => p.doc.documentElement.querySelectorAll("a").find((a) => a.getAttribute("data-key") === k),
    go: async (to) => { p.win.navigate(to); await flush(); },
    refresh: async () => { p.doc.fire("visibilitychange"); await flush(); },
    type: (text) => { $("initiative-comment").value = text; $("initiative-comment").dispatchEvent(new Event("input", { bubbles: true })); },
    messages: () => $("initiative-messages").querySelectorAll("li").map((li) => li.querySelector(".message-body").textContent),
  };
  await flush();
  await body(t);
}

const heads = (node) => node.querySelectorAll("h2").map((h) => h.textContent);

const scenarios = {
  async "the list says what runs, where the round stands and when it last moved"() {
    await page("#/initiatives", {}, async (t) => {
      assert.equal(t.$("tab-initiatives").getAttribute("aria-current"), "page");
      const rows = t.$("initiative-list").children;
      assert.equal(rows.length, 2);
      assert.match(rows[0].textContent, /^eng-goal-n5 Reach <b>the<\/b> goalRunning eng-api-p2 · 1 of 3 plans done · 1 idea · moved .+The next step is ready, waiting for you$/);
      assert.match(rows[1].textContent, /Other · ClosedNothing running · 0 of 0 plans doneNo round yet$/);
      assert.equal(rows[0].querySelector("a").getAttribute("href"), "#/initiatives/n5");
      assert.equal(t.$("initiative-comments").hidden, true);
    });
  },

  async "the page shows everything in order, and server text as text"() {
    await page("#/initiatives/n5", {}, async (t) => {
      assert.equal(t.$("initiatives-title").textContent, REF.title);
      assert.deepEqual(heads(t.$("initiatives")), ["Round 2", "Brief", "Measures", "Plans and ideas", "Open findings", "Files", "Comments", "Session"]);
      const body = t.$("initiative-body");
      assert.equal(body.querySelectorAll("b").length + body.querySelectorAll("i").length, 0);
      assert.equal(body.querySelector("strong").textContent, "fast");
      assert.match(body.textContent, /The next step is ready, waiting for you/);
      for (const key of ["round-session", "initiative-pr-p1", "initiative-session"]) {
        assert.equal(t.key(key).getAttribute("rel"), "noopener noreferrer", key);
        assert.equal(t.key(key).getAttribute("target"), "_blank", key);
      }
      assert.deepEqual(body.querySelectorAll("td").map((td) => td.textContent), ["latency (ms)", "20", "12", "10"]);
      const plans = body.querySelector("ol").children.map((li) => li.textContent);
      assert.match(plans[0], /First\s*DoneResult Half the timeLesson CachePull request/);
      assert.match(plans[1], /Second\s*Executing · runningApproved in its initiative's session on your words: “…go ahead…”/);
      assert.match(plans[2], /Third\s*Idea$/);
      assert.match(t.$("initiative-session").textContent, /Waiting on mac since .+It waits for a dialogOpen the session$/);
      assert.deepEqual(t.messages(), ["Look at <b>cost</b>", "I will"]);
    });
  },

  async "a file is only ever a download link"() {
    await page("#/initiatives/n5", {}, async (t) => {
      const link = (key) => [t.key(key).getAttribute("href"), t.key(key).getAttribute("download")];
      assert.deepEqual(link("file-round/2.html-3"), ["/api/initiatives/n5/file?name=round%2F2.html&version=3", ""]);
      assert.deepEqual(link("file-round/2.html-1"), ["/api/initiatives/n5/file?name=round%2F2.html&version=1", ""]);
      assert.deepEqual(link("round-file"), ["/api/initiatives/n5/file?name=round%2F2.html", ""]);
    });
  },

  async "an empty initiative says so in every part"() {
    const bare = { id: "n5", name: "eng-n5", title: "New", state: "open", brief_html: "", measures: [], plans: [], findings: [], files: [] };
    await page("#/initiatives/n5", { page: bare, messages: [] }, async (t) => {
      assert.match(t.$("initiative-body").textContent, /RoundNone yet.+BriefNone.+MeasuresNone.+Plans and ideasNone yet.+Open findingsNone.+FilesNone/);
      assert.equal(t.$("initiative-session").textContent, "SessionNone yet.");
      assert.equal(t.$("initiative-thread-note").textContent, "No messages yet.");
    });
  },

  async "every state of a round reads as itself"() {
    const want = { late: "Round 2 is late, waiting for you to look", preparing: "Round 2 is being prepared", due: "Round 2 is due", over: "Round 2 is over: you came", quiet: "Round 2 is done, with nothing for you", "called-off": "Round 2 was called off" };
    for (const [state, text] of Object.entries(want)) {
      await page("#/initiatives/n5", { page: PAGE({ round: ROUND({ state, why: state === "over" ? "you came" : "" }) }) }, async (t) => assert.ok(t.$("initiative-body").textContent.includes(text), state));
    }
  },

  async "planning links stay separate from the initiative window"() {
    const planning = [{ ...PAGE().session, name: "eng-p3", address: "https://apps.example/a7" }];
    await page("#/initiatives/n5", { page: PAGE({ planning }) }, async (t) => {
      assert.equal(t.key("planning-eng-p3").getAttribute("href"), planning[0].address);
      assert.equal(t.key("initiative-session").getAttribute("href"), PAGE().session.address);
    });
  },

  async "the round links the session that is open now, and its own address only while it waits"() {
    const now = "https://apps.example/new", then = "https://apps.example/old";
    const session = (extra) => Object.assign({ name: "x", open: true, host: "mac", state: "waiting", since: AT }, extra);
    for (const [what, state, s, want] of [
      ["another conversation since", "over", session({ address: now }), now],
      ["another while it waits", "ready", session({ address: now }), now],
      ["no address seen yet", "ready", session(), then],
      ["over, and none seen", "over", session(), null],
      ["closed", "ready", { name: "x", open: false, closed: true }, null],
      ["no session", "ready", undefined, null],
    ]) {
      await page("#/initiatives/n5", { page: PAGE({ round: ROUND({ state, session: then }), session: s }) }, async (t) => {
        const link = t.key("round-session");
        assert.equal(link ? link.getAttribute("href") : null, want, what);
      });
    }
  },

  async "the list says that a round's session waits for you"() {
    await page("#/initiatives", { list: [{ ...LIST[0], round: ROUND({ state: "preparing", prompt: "a dialog" }) }] }, async (t) =>
      assert.match(t.$("initiative-list").textContent, /Round 2 is being preparedIts session waits for you: a dialog$/));
  },

  async "a malformed initiative in the address opens the list and asks for nothing else"() {
    for (const id of ["..\\items\\p7", "p7", "n5%2F..", "n5x", "n"]) {
      const fx = {};
      await page("#/initiatives/" + id, fx, async (t) => {
        assert.equal(t.$("initiatives-title").textContent, "Initiatives", id);
        assert.deepEqual(fx.reads.filter((r) => r.startsWith("/api/init")), ["/api/initiatives"], id);
      });
    }
  },

  async "a session that is not open says why"() {
    await page("#/initiatives/n5", { page: PAGE({ session: { name: "x", open: false, why: "no host is set" } }) }, async (t) => assert.match(t.$("initiative-session").textContent, /Not open: no host is set/));
    await page("#/initiatives/n5", { page: PAGE({ session: { name: "x", open: false, closed: true } }) }, async (t) => assert.match(t.$("initiative-session").textContent, /Closed$/));
  },

  async "a comment is sent once and joins the thread"() {
    const fx = {};
    await page("#/initiatives/n5", fx, async (t) => {
      assert.ok(t.$("initiative-send").hasAttribute("disabled"), "nothing to send");
      t.type("  Mind the cost ");
      t.$("initiative-send").click();
      t.$("initiative-send").click();
      await t.flush();
      assert.equal(fx.sent.length, 1);
      const [route, sent] = fx.sent[0];
      assert.equal(route, "/api/initiatives/n5/say");
      assert.deepEqual(Object.keys(sent).sort(), ["body", "key"]);
      assert.equal(sent.body, "Mind the cost");
      assert.equal(t.$("initiative-comment").value, "");
      assert.equal(t.$("initiative-result").textContent, "Sent.");
      assert.deepEqual(t.messages(), ["Look at <b>cost</b>", "I will", "Mind the cost"]);
      assert.equal(t.saved.size, 0);
    });
  },

  async "a comment with no answer keeps its text and its key, and a refused one its text"() {
    const fx = { refuse: (reply) => reply(502, { error: "control server unreachable" }) };
    await page("#/initiatives/n5", fx, async (t) => {
      t.type("Mind the cost");
      t.$("initiative-send").click();
      await t.flush();
      assert.match(t.$("initiative-result").textContent, /unreachable Tap again to retry/);
      fx.refuse = (reply) => reply(409, { error: "n5 is deleted" });
      t.$("initiative-send").click();
      await t.flush();
      assert.equal(t.$("initiative-result").textContent, "n5 is deleted");
      assert.equal(t.$("initiative-comment").value, "Mind the cost");
      fx.refuse = null;
      t.$("initiative-send").click();
      await t.flush();
      const keys = fx.sent.map(([, b]) => b.key);
      assert.equal(keys[0], keys[1], "a resend keeps the key");
      assert.notEqual(keys[1], keys[2], "an answer ends the attempt");
    });
  },

  async "a refresh leaves the text being typed, and each initiative has its own draft"() {
    await page("#/initiatives/n5", {}, async (t) => {
      t.$("initiative-comment").focus();
      t.type("Half a thou");
      await t.refresh();
      assert.equal(t.$("initiative-comment").value, "Half a thou");
      assert.equal(t.p.doc.activeElement, t.$("initiative-comment"));
      await t.go("#/initiatives/n6");
      assert.equal(t.$("initiative-comment").value, "");
      await t.go("#/inbox");
      await t.go("#/initiatives/n5");
      assert.equal(t.$("initiative-comment").value, "Half a thou");
      assert.deepEqual(t.messages(), ["Look at <b>cost</b>", "I will"]);
    });
  },

  async "a comment on its way when the page changes does not touch the other's box"() {
    let answer;
    const fx = { refuse: () => new Promise((done) => { answer = () => done({ ok: true, status: 200, json: async () => ({ data: {} }) }); }) };
    await page("#/initiatives/n5", fx, async (t) => {
      t.type("Same words");
      t.$("initiative-send").click();
      await t.go("#/initiatives/n6");
      t.type("Same words");
      answer();
      await t.flush();
      assert.equal(t.$("initiative-comment").value, "Same words");
      assert.equal(t.$("initiative-result").textContent, "");
      assert.deepEqual([...t.saved.keys()], ["engine.comment.n6"]);
    });
  },

  async "a long thread shows its end, and the rest when asked"() {
    const fx = { earlier: true };
    await page("#/initiatives/n5", fx, async (t) => {
      assert.deepEqual(t.messages(), ["I will"]);
      t.$("initiative-earlier").click();
      await t.flush();
      assert.deepEqual(t.messages(), ["Look at <b>cost</b>", "I will"]);
      assert.equal(t.$("initiative-earlier").hidden, true);
      fx.messages.push(msg(30, "a6", "Done"));
      await t.refresh();
      assert.deepEqual(t.messages(), ["Look at <b>cost</b>", "I will", "Done"]);
      assert.ok(fx.reads.includes("/api/initiatives/n5/thread?after=12"), "a refresh reads only what is new");
    });
  },

  async "an outage keeps the page and marks it stale"() {
    const fx = {};
    await page("#/initiatives/n5", fx, async (t) => {
      fx.down = true;
      await t.refresh();
      assert.match(t.$("initiatives-note").textContent, /^Stale: control server unreachable/);
      assert.match(t.$("initiative-body").textContent, /Half the time/);
      assert.match(t.$("status").textContent, /Stale since/);
    });
    await page("#/initiatives", { list: [] }, async (t) => assert.equal(t.$("initiatives-note").textContent, "No initiatives yet."));
  },

  async "the plan list groups an initiative's plans, and a plan links to it and quotes its approval"() {
    const plan = (id, initiative) => ({ id, name: "eng-" + id, repo: "r1", slug: "owner/demo", title: "Plan " + id, state: "done", initiative });
    const detail = { plan: plan("p1", REF), approval: APPROVAL, version: 2, actions: [], counts: { done: 0, in_progress: 0, ready: 0, blocked: 0 }, tasks: [] };
    await page("#/plans/p1?state=all", { plans: [plan("p1", REF), plan("p4"), plan("p2", REF)], plan: detail }, async (t) => {
      const rows = t.$("plans").children;
      assert.deepEqual(rows.map((li) => li.querySelectorAll(".id").map((n) => n.textContent)), [["eng-p1", "eng-p2"], ["eng-p4"]]);
      assert.equal(rows[0].querySelector("h2").textContent, "Initiative " + REF.title);
      assert.equal(t.key("group-n5").getAttribute("href"), "#/initiatives/n5");
      assert.equal(t.key("plan-initiative").getAttribute("href"), "#/initiatives/n5");
      assert.match(t.$("pane").textContent, /on your words: “…go ahead…”/);
    });
    await page("#/plans?state=all", { plans: [plan("p1"), plan("p2")] }, async (t) => {
      assert.deepEqual(heads(t.$("plans")), []);
      assert.equal(t.$("plans").children.length, 2);
    });
  },

  async "Now lists a round that waits under its own heading, and groups what runs"() {
    const run = (id, initiative) => ({ id, name: "eng-" + id, title: "Plan " + id, done: 0, total: 1, sessions: [], initiative });
    const status = { at: AT, sessions: 0, hosts: [], next: [], more: 0, stuck: [], running: [run("p1", REF), run("p4"), run("p2", REF)],
      waiting: [{ initiative: REF, number: 2, kind: "invite", since: "2026-11-07T06:00:00Z", text: "The next step is ready: Pick one", next: "engine attach n5" }] };
    await page("#/now", { status }, async (t) => {
      const now = t.$("now-results");
      assert.match(now.querySelector(".progress-total").textContent, /0 stuck · 1 waiting for you$/);
      assert.deepEqual(heads(now), ["Waiting for you", "Slots", "Running", "Next"]);
      assert.match(now.textContent, /Reach <b>the<\/b> goal — The next step is ready: Pick one \(3 h\)engine attach n5/);
      assert.equal(t.key("waiting-n5invite").getAttribute("href"), "#/initiatives/n5");
      assert.deepEqual(now.querySelectorAll("h3").map((h) => h.textContent.split(" · ")[0]), ["Initiative " + REF.title, "eng-p1", "eng-p2", "eng-p4"]);
    });
    await page("#/now", { status: { ...status, waiting: [], running: [run("p4")] } }, async (t) => {
      assert.deepEqual(heads(t.$("now-results")), ["Slots", "Running", "Next"]);
      assert.match(t.$("now-results").querySelector(".progress-total").textContent, /0 stuck$/);
    });
  },

  async "Progress groups an initiative's plans"() {
    const work = (id, initiative) => ({ id, name: "eng-" + id, title: "Plan " + id, completed: AT, done: 0, total: 0, on_main: true, tasks: [], initiative });
    const progress = { from: AT, to: AT, totals: {}, counts: {}, events: [], hosts: [], delivered: [{ id: "r1", title: "Demo", work: [work("p1", REF), work("p4"), work("p2", REF)] }] };
    await page("#/progress", { progress }, async (t) => {
      const results = t.$("progress-results");
      assert.equal(t.key("progress-r1n5").getAttribute("href"), "#/initiatives/n5");
      assert.deepEqual(results.querySelectorAll(".id").map((n) => n.textContent), ["eng-p1", "eng-p2", "eng-p4"]);
    });
  },
};

(async () => {
  let failures = 0;
  for (const [name, run] of Object.entries(scenarios)) {
    try {
      await run();
      console.log("ok   " + name);
    } catch (err) {
      failures++;
      console.log("FAIL " + name + "\n" + (err && err.stack));
    }
  }
  process.exit(failures ? 1 : 0);
})();
