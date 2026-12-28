"use strict";
// The Initiatives page: their list, or everything one holds. It is read only
// but for the comment. o.id() is the one on show, "" for the list, o.href(id)
// links to one, o.plan(id) to a plan's page, and o.changed follows a read.
// The comment being typed is a draft in localStorage, one per initiative.
window.engine = window.engine || {};
window.engine.initiatives = function (o) {
  const { el, label, mark, load, keep, failed, markdown, messageParts, messageHead, approval } = window.engine.dom;
  const { ago, observed } = window.engine.fmt;
  const { $ } = o;
  const DRAFT = "engine.comment.";
  const muted = (...parts) => el("div", { class: "muted" }, ...parts);
  const time = (at) => el("time", { datetime: at }, new Date(at).toLocaleString());
  const list = (rows) => el("ul", { class: "progress-list" }, ...rows);
  const outside = (href, key, text) => el("a", { href, "data-key": key, target: "_blank", rel: "noopener noreferrer" }, text);
  const forms = new Map(); // a comment's initiative and text -> the form with its request key
  const busy = new Set(); // the initiatives with a comment on its way
  let all = null, one = null, thread = null, shown = null, drawn = "", seq = 0, talk = 0;

  // ROUND says where a round stands, with the mark beside it.
  const what = (r) => (r.kind === "review" ? "A re-evaluation" : "The next step");
  const ROUND = {
    ready: ["waiting", (r) => what(r) + " is ready, waiting for you"],
    late: ["waiting", (r) => "Round " + r.number + " is late, waiting for you to look"],
    preparing: ["in-progress", (r) => "Round " + r.number + " is being prepared"],
    due: ["ready", (r) => "Round " + r.number + " is due"],
    over: ["done", (r) => "Round " + r.number + " is over" + (r.why ? ": " + r.why : "")],
    quiet: ["done", (r) => "Round " + r.number + " is done, with nothing for you"],
    "called-off": ["done", (r) => "Round " + r.number + " was called off"],
  };
  const roundState = (r) => {
    const [shape, text] = ROUND[r.state] || ["ready", () => "Round " + r.number];
    return [mark(shape), text(r)];
  };

  function row(i) {
    const now = Date.now();
    const moved = ago(i.moved, now);
    return el("li", {}, el("a", { href: o.href(i.id), "data-key": "initiative-" + i.id },
      el("div", {}, el("span", { class: "id" }, i.name), " ", i.title, i.state === "open" ? "" : " · " + label(i.state)),
      el("div", { class: "meta" }, i.running.length ? "Running " + i.running.join(", ") : "Nothing running", " · " + i.done + " of " + i.plans + " plans done",
        i.ideas ? " · " + i.ideas + (i.ideas === 1 ? " idea" : " ideas") : "", moved ? " · moved " + moved : ""),
      el("div", { class: "meta" }, ...(i.round ? roundState(i.round) : ["No round yet"])),
      i.round && i.round.prompt ? el("div", { class: "meta" }, mark("waiting"), "Its session waits for you: " + i.round.prompt) : null));
  }

  const section = (title, nodes, none) => [el("h2", {}, title), ...(nodes.length ? nodes : [el("p", { class: "empty" }, none)])];

  function round(d) {
    const r = d.round, s = d.session;
    if (!r) return section("Round", [], "None yet. One starts when a plan ends.");
    const links = [];
    // The round keeps the address its invitation had, which a session opened
    // since has left behind.
    const session = s && !s.closed ? s.address || (r.state === "ready" ? r.session : "") : "";
    if (session) links.push(outside(session, "round-session", "Open the session"));
    if (r.document) links.push(outside(r.document, "round-document", "Open the document"));
    if (r.file) links.push(download(d, r.file, 0, "round-file", "Download the document"));
    return section("Round " + r.number, [
      el("p", {}, ...roundState(r), " ", el("span", { class: "muted" }, "since ", time(r.since))),
      r.prompt ? el("p", {}, "Its session waits for " + r.prompt) : "",
      r.summary ? el("p", { class: "message-body" }, r.summary) : "",
      links.length ? el("div", { class: "card-buttons" }, ...links) : "",
    ]);
  }

  function brief(d) {
    const box = el("div", { class: "markdown" });
    // The server's RenderMarkdown output, as a description's.
    markdown(box, d.brief_html);
    return section("Brief", d.brief_html ? [d.briefed ? muted("Since ", time(d.briefed)) : "", box] : [], "None.");
  }

  function measures(d) {
    const cell = (name, text) => el("td", { "data-label": name }, text || "—");
    return section("Measures", d.measures.length ? [el("table", {}, el("thead", {}, el("tr", {}, ...["Measure", "Start", "Now", "Target"].map((h) => el("th", { scope: "col" }, h)))),
      el("tbody", {}, ...d.measures.map((m) => el("tr", {}, cell("Measure", m.name + (m.unit ? " (" + m.unit + ")" : "")), cell("Start", m.start), cell("Now", m.now), cell("Target", m.target)))))] : [], "None.");
  }

  function plan(p) {
    const state = p.idea ? "Idea" : label(p.status || p.state) + (p.running ? " · running" : "");
    const shape = p.state === "done" || p.state === "cancelled" ? "done" : p.running ? "in-progress" : "ready";
    const line = (name, text) => (text ? el("div", {}, el("span", { class: "muted" }, name + " "), text) : null);
    return el("li", {}, el("div", {}, el("span", { class: "id" }, p.name), " ", el("a", { href: o.plan(p.id), "data-key": "initiative-plan-" + p.id }, p.title)),
      el("div", {}, mark(shape), state),
      p.waiting ? muted(p.waiting.join(" · ")) : null, line("Result", p.result), line("Lesson", p.lesson), line("Dropped", p.dropped),
      p.approval ? approval(p.approval) : null, p.pr ? outside(p.pr, "initiative-pr-" + p.id, "Pull request") : null);
  }

  // download links to a file, which the server only ever sends as a download.
  function download(d, name, version, key, text) {
    const q = new URLSearchParams({ name });
    if (version) q.set("version", version);
    return el("a", { href: "/api/initiatives/" + d.id + "/file?" + q, download: "", "data-key": key }, text);
  }

  function size(n) {
    const units = ["B", "KiB", "MiB"];
    let i = 0;
    for (; n >= 1024 && i < units.length - 1; i++) n /= 1024;
    return (i ? n.toFixed(1) : n) + " " + units[i];
  }

  function file(d, f) {
    const key = "file-" + f.name + "-";
    return el("li", {}, download(d, f.name, f.version, key + f.version, f.name), muted("Version " + f.version + " · " + size(f.size) + " · " + f.by + " · ", time(f.at)),
      f.earlier ? el("details", {}, el("summary", { "data-key": key + "earlier" }, "Earlier versions"), el("div", { class: "card-buttons" }, ...f.earlier.map((v) => download(d, f.name, v, key + v, "Version " + v)))) : null);
  }

  const finding = (f) => el("li", {}, el("div", { class: "message-body" }, f.text), muted((f.item || f.by) + " · ", time(f.at)));

  function session(d) {
    return [...sessionSection(d.session, "Session", "initiative-session"),
      ...(d.planning || []).flatMap(s => sessionSection(s, "Planning " + s.name, "planning-" + s.name))];
  }

  function sessionSection(s, title, key) {
    if (!s) return section(title, [], "None yet.");
    const lines = s.open ? [
      el("p", {}, mark(s.state || "unknown"), observed(s.state || "unknown") + " on ", el("span", { class: "host" }, s.host), " since ", time(s.since)),
      s.waiting_for ? el("p", {}, "It waits for " + s.waiting_for) : "",
      s.address ? outside(s.address, key, "Open the session") : el("p", {}, "Open it in the harness's apps, where it is called " + s.name),
    ] : [s.closed ? el("p", { class: "obs-exited" }, mark("exited"), "Closed") : el("p", {}, mark("unknown"), "Not open: " + s.why)];
    return section(title, lines);
  }

  // draw replaces the page only when it changed, so what is open and the
  // focus stay; the comment box is never redrawn.
  function draw() {
    const id = o.id(), env = id ? one : all;
    const d = env && env.data;
    $("initiatives-back").hidden = !id;
    $("initiatives-title").textContent = !id ? "Initiatives" : d ? d.title : id;
    $("initiatives-note").replaceChildren(...(env && env.error ? [(env.stale ? "Stale: " : "") + env.error] : !d ? ["Loading…"]
      : id ? [el("span", { class: "id" }, d.name), " · " + label(d.state)] : d.length ? [] : ["No initiatives yet."]));
    $("initiative-comments").hidden = !id || !d || d.state === "deleted";
    const json = JSON.stringify([id, d]);
    if (json === drawn && id) return;
    drawn = json;
    keep(() => {
      $("initiative-list").hidden = !!id;
      $("initiative-list").replaceChildren(...(!id && d ? d.map(row) : []));
      $("initiative-body").replaceChildren(...(id && d ? [...round(d), ...brief(d), ...measures(d),
        ...section("Plans and ideas", d.plans.length ? [el("ol", { class: "progress-list" }, ...d.plans.map(plan))] : [], "None yet."),
        ...section("Open findings", d.findings.length ? [list(d.findings.map(finding))] : [], "None."),
        ...section("Files", d.files.length ? [list(d.files.map((f) => file(d, f)))] : [], "None.")] : []));
      $("initiative-session").replaceChildren(...(id && d ? session(d) : []));
    });
  }

  const store = (use) => {
    try {
      return use(window.localStorage) || "";
    } catch (_) {
      return ""; // without storage a draft lasts as long as the page
    }
  };
  const keepDraft = (id, text) => store((s) => (text ? s.setItem(DRAFT + id, text) : s.removeItem(DRAFT + id)));

  function buttons() {
    const off = busy.has(o.id()) || !$("initiative-comment").value.trim();
    if (off) $("initiative-send").setAttribute("disabled", "");
    else $("initiative-send").removeAttribute("disabled");
  }

  function say(id, text, bad) {
    if (id !== o.id()) return;
    $("initiative-result").textContent = text;
    $("initiative-result").className = bad ? "card-result bad" : "card-result";
  }

  // send posts the comment. A resend after no answer keeps its request key.
  async function send() {
    const id = o.id(), body = $("initiative-comment").value.trim();
    if (!id || !body || busy.has(id)) return;
    const key = JSON.stringify([id, body]);
    if (!forms.has(key)) forms.set(key, window.engine.writes.form());
    busy.add(id);
    buttons();
    const r = await forms.get(key).send("/api/initiatives/" + id + "/say", { body });
    busy.delete(id);
    if (r.status === 0 || r.status >= 500) {
      say(id, (r.error || "No answer") + " Tap again to retry.", true);
    } else {
      forms.delete(key);
      say(id, r.ok ? "Sent." : r.error || "The dashboard refused the write.", !r.ok);
      if (r.ok) sent(id, body);
    }
    buttons();
  }

  // sent forgets the comment, unless another is being typed in its place.
  function sent(id, body) {
    if (store((s) => s.getItem(DRAFT + id)).trim() === body) keepDraft(id, "");
    if (id !== o.id()) return;
    if ($("initiative-comment").value.trim() === body) $("initiative-comment").value = "";
    converse(false);
  }

  function message(m) {
    return el("li", { class: "message kind-" + m.kind }, messageHead(m),
      messageParts(m, "message-body", "comment-" + m.id) || (m.body ? el("div", { class: "message-body" }, m.body) : null));
  }

  // converse reads what is new in the thread, or, with whole set, all of it.
  async function converse(whole) {
    const id = o.id(), n = ++talk, held = thread;
    let got;
    try {
      got = (await load("/api/initiatives/" + id + "/thread?after=" + (whole || !held ? 0 : held.next) + (whole ? "&all=1" : ""))).data;
    } catch (err) {
      if (n === talk) $("initiative-thread-note").textContent = err.message;
      return;
    }
    if (n !== talk) return;
    const fresh = whole || !held || got.earlier;
    thread = { next: got.next, earlier: fresh ? got.earlier : held.earlier, any: got.messages.length > 0 || !fresh && held.any };
    const nodes = got.messages.map(message);
    if (fresh) $("initiative-messages").replaceChildren(...nodes);
    else $("initiative-messages").append(...nodes);
    $("initiative-earlier").hidden = !thread.earlier;
    $("initiative-thread-note").textContent = thread.any ? "" : "No messages yet.";
  }

  // enter shows another initiative, or the list.
  function enter(id) {
    shown = id;
    one = thread = null;
    talk++;
    $("initiative-messages").replaceChildren();
    $("initiative-earlier").hidden = true;
    $("initiative-thread-note").textContent = "Loading messages…";
    $("initiative-comment").value = id ? store((s) => s.getItem(DRAFT + id)) : "";
    say(id, "", false);
    buttons();
  }

  async function refresh() {
    const id = o.id(), n = ++seq;
    if (id !== shown) enter(id);
    draw();
    if (id) converse(false);
    let env;
    try {
      env = await load("/api/initiatives" + (id ? "/" + id : ""));
    } catch (err) {
      env = failed(id ? one : all, err);
    }
    if (n !== seq) return;
    if (id) one = env;
    else all = env;
    draw();
    o.changed();
  }

  $("initiative-comment").addEventListener("input", () => {
    keepDraft(o.id(), $("initiative-comment").value);
    buttons();
  });
  $("initiative-send").addEventListener("click", send);
  $("initiative-earlier").addEventListener("click", () => converse(true));
  return { refresh, envs: () => [o.id() ? one : all] };
};
