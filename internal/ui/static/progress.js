"use strict";
// The Progress page: what was finished in a period, what else happened, and
// how each host's slots were used. The server sends the data; the words and
// the drawing are here. o.link(id, tab, update) links to an item's panel over
// the page, o.noteOpener keeps where focus returns, o.moved follows a change
// of the page's link and o.changed a read.
window.engine = window.engine || {};
window.engine.progress = function (o) {
  const { el, mark, load, failed, keep, grouped } = window.engine.dom;
  const { chart, table, reasons, lasted, moment, DAY } = window.engine.slots;
  const field = (name) => o.$("progress-" + name);
  const PERIODS = ["6h", "12h", "24h", "7d"], DEFAULT = "24h";
  // Past this many delivered tasks, a finished plan's fold away.
  const LONG = 40;
  let shown = { period: DEFAULT, since: "", until: "", steps: false };
  let env, asked, rendered, seq = 0, open = false;

  const plural = (n, one, many) => n + " " + (n === 1 ? one : many || one + "s");

  // read takes the period and the steps' switch from the page's link, and
  // write puts them in one.
  function read(p) {
    const at = (k) => (Number.isNaN(Date.parse(p.get(k) || "")) ? "" : new Date(p.get(k)).toISOString());
    const since = at("since"), until = at("until");
    const period = PERIODS.includes(p.get("period")) ? p.get("period") : since || until ? "custom" : DEFAULT;
    shown = { period, since: period === "custom" ? since : "", until: period === "custom" ? until : "", steps: p.get("steps") === "1" };
    fields();
  }

  function write(p) {
    if (shown.period === "custom") {
      for (const k of ["since", "until"]) if (shown[k]) p.set(k, shown[k]);
    } else if (shown.period !== DEFAULT) p.set("period", shown.period);
    if (shown.steps) p.set("steps", "1");
  }

  // local is an ISO time as a datetime-local field holds it.
  function local(iso) {
    const t = new Date(iso);
    return new Date(t.getTime() - t.getTimezoneOffset() * 60000).toISOString().slice(0, 16);
  }

  function fields() {
    field("period").value = shown.period;
    field("steps").checked = shown.steps;
    for (const k of ["since", "until"]) if (shown[k]) field(k).value = local(shown[k]);
    custom(shown.period === "custom");
  }

  function custom(on) {
    for (const k of ["since", "until"]) field(k).parentNode.hidden = !on;
    field("apply").hidden = !on;
  }

  function query() {
    if (shown.period !== "custom") return "?since=" + shown.period;
    const q = new URLSearchParams();
    for (const k of ["since", "until"]) if (shown[k]) q.set(k, shown[k]);
    return "?" + q;
  }

  function item(id, name, title, key, tab, update) {
    const a = el("a", { href: o.link(id, tab, update), "data-key": key }, title);
    a.addEventListener("click", () => o.noteOpener(key));
    return title === name ? a : el("span", {}, el("span", { class: "id" }, name), " ", a);
  }

  function totals(r) {
    const t = r.totals;
    const done = [[t.plans, "plan"], [t.one_shots, "one-shot"]].filter(([n]) => n).map(([n, what]) => plural(n, what)).join(" and ");
    return [
      el("p", { class: "progress-total" }, t.finished ? plural(t.finished, "task") + " finished: " + t.on_main + " on main" +
        (t.on_plan_branch ? ", " + t.on_plan_branch + " waiting in plan branches" : "") +
        (t.no_change ? ", " + t.no_change + " without a change" : "") : "No tasks finished"),
      done ? el("p", { class: "progress-total" }, done + " completed") : null,
      el("p", { class: "muted" }, moment(r.from) + " to " + moment(r.to)),
    ];
  }

  function taskLine(t) {
    return el("li", {}, mark("done"), item(t.id, t.name, t.result || t.title, "progress-" + t.id), t.earlier ? el("span", { class: "muted" }, " finished earlier") : null);
  }

  function workLine(w, long) {
    if (w.one_shot && w.tasks.length === 1) return taskLine(w.tasks[0]);
    const name = item(w.id, w.name, w.title, "progress-" + w.id);
    const tasks = el("ul", { class: "progress-list" }, ...w.tasks.map(taskLine));
    if (!w.completed) return el("li", {}, mark("in-progress"), name, ": " + w.done + " of " + w.total + " done" + (w.on_main ? "" : ", not on main yet"), tasks);
    return el("li", {}, mark("done"), name, long ? el("details", {}, el("summary", { "data-key": "progress-more-" + w.id }, plural(w.tasks.length, "task")), tasks) : tasks);
  }

  function delivered(r) {
    const tasks = r.delivered.reduce((n, repo) => n + repo.work.reduce((m, w) => m + w.tasks.length, 0), 0);
    return section("Delivered", r.delivered.flatMap((repo) => [el("h3", {}, repo.title || repo.slug || repo.id),
      el("ul", { class: "progress-list" }, ...grouped(repo.work, (w) => workLine(w, tasks > LONG), (i, work) =>
        el("li", {}, "Initiative ", el("a", { href: o.initiative(i.id), "data-key": "progress-" + repo.id + i.id }, i.title || i.name), el("ul", { class: "progress-list" }, ...work))))]));
  }

  // WORDS say what each kind of event is, as nodes or text.
  const about = (e) => (e.item ? item(e.item, e.name, e.title, "progress-event-" + e.kind + e.at + e.item) : "");
  const on = (e) => (e.item ? [" on ", item(e.item, e.name, e.name, "progress-event-" + e.update, "communications", e.update)] : e.host ? [" on ", e.host] : []);
  const how = (e, r) => " for " + lasted(Date.parse(e.open ? r.to : e.end) - Date.parse(e.at)) + (e.open ? " and still" : "");
  const WORDS = {
    upgrade: (e) => {
      const u = e.upgrade || { changes: 0 }, titles = u.titles || [], more = u.changes - titles.length;
      return [e.end ? "Engine upgraded" : e.open ? "Engine upgrade still running at the end" : "Engine upgrade started, its end not recorded", u.changes ? ", " + plural(u.changes, "change") : "",
        e.down ? ", server down " + lasted(e.down * 1000) : "",
        titles.length ? el("ul", {}, ...titles.map((t) => el("li", {}, t)), more > 0 ? el("li", {}, "and " + more + " more") : null) : null];
    },
    "server-down": (e, r) => ["Server down" + how(e, r)],
    "plan-started": (e) => ["Started ", about(e)],
    "task-failed": (e) => ["Failed ", about(e), e.text ? ": " + e.text : ""],
    question: (e) => ["Asked", ...on(e), ": " + e.question + (e.open ? " Not answered" : (e.unanswered ? " Closed unanswered after " : " Answered after ") + lasted(Date.parse(e.end) - Date.parse(e.at)))],
    decision: (e) => ["Decided for you", ...on(e), ": " + e.question + " " + e.text],
    "host-unreachable": (e, r) => [e.host + " unreachable" + how(e, r)],
    "host-paused": (e, r) => [e.host + " paused" + how(e, r)],
    "usage-limit": (e, r) => [e.harness + " at its usage limit on " + e.host + how(e, r)],
    "session-died": (e) => ["Session died on " + e.host + (e.text ? ", " + e.text : "") + ": ", about(e)],
    "session-moved": (e) => ["Session moved off " + e.host + ": ", about(e)],
  };

  function events(r) {
    return section("Events", r.events.length ? [el("ul", { class: "progress-list progress-events" }, ...r.events.map((e) =>
      el("li", { class: e.headline ? "headline" : null }, el("time", { class: "muted", datetime: e.at }, moment(e.at)),
        el("div", {}, ...(WORDS[e.kind] || (() => [e.kind + " ", about(e)]))(e, r), e.earlier ? ", since before this period" : ""))))] : []);
  }

  function counts(r) {
    const c = r.counts;
    const said = [[c.reviews, "review round"], [c.gates, "gate run"], [c.recoveries, "automatic recovery", "automatic recoveries"], [c.retries, "merge queue retry", "merge queue retries"]]
      .filter(([n]) => n).map((v) => plural(...v));
    return said.length ? el("p", {}, "Also " + said.join(", ") + ".") : null;
  }

  const section = (title, nodes) => (nodes.length ? el("section", {}, el("h2", {}, title), ...nodes) : null);

  function slots(r) {
    if (!r.hosts.length) return null;
    const view = { steps: shown.steps, link: (id) => o.link(id), opened: o.noteOpener };
    const rows = el("details", {}, el("summary", { "data-key": "progress-table" }, "Sessions and empty stretches as a table"));
    const fillRows = () => { if (rows.childNodes.length === 1) rows.append(table(r, view)); };
    if (open) {
      rows.setAttribute("open", "");
      fillRows();
    }
    rows.addEventListener("toggle", () => {
      open = rows.hasAttribute("open");
      if (open) fillRows();
    });
    return section("Slots", [...chart(r, view), ...reasons(r),
      r.coarse ? el("p", { class: "muted" }, "Stretches shorter than " + lasted(r.coarse * 1000) + " are drawn with their neighbours.") : null, rows]);
  }

  function render() {
    const key = JSON.stringify([env.data, shown.steps, asked]);
    if (key === rendered) return;
    rendered = key;
    const scroll = o.$("slot-scroll"), left = scroll ? scroll.scrollLeft : 0;
    const r = env.data;
    keep(() => field("results").replaceChildren(...(r ? [...totals(r), delivered(r), slots(r), events(r), counts(r)].filter(Boolean) : [])));
    if (left && o.$("slot-scroll")) o.$("slot-scroll").scrollLeft = left;
  }

  // refresh reads the period on show. One read to the end it asks for never
  // changes, so it is read once; the server cuts a later end to its own now.
  async function refresh() {
    const url = "/api/progress" + query();
    if (url !== asked) {
      asked = url;
      env = undefined;
      field("note").textContent = "Loading progress…";
    } else if (env && env.data && !env.failed && shown.until && Date.parse(shown.until) <= Date.parse(env.data.to)) {
      render();
      return;
    }
    const n = ++seq;
    let next;
    try {
      next = await load(url);
    } catch (err) {
      next = failed(err.status === 400 ? undefined : env, err);
    }
    if (n !== seq) return;
    env = next;
    field("note").textContent = env.error ? (env.stale ? "Stale: " : "Report unavailable: ") + env.error : "";
    render();
    o.changed();
  }

  function move() {
    fields();
    o.moved();
    refresh();
  }

  field("period").addEventListener("change", () => {
    const period = field("period").value;
    if (period !== "custom") {
      shown = { period, since: "", until: "", steps: shown.steps };
      move();
      return;
    }
    const to = env && env.data ? env.data.to : new Date().toISOString();
    field("since").value = local(env && env.data ? env.data.from : new Date(Date.parse(to) - DAY).toISOString());
    field("until").value = local(to);
    custom(true);
  });
  field("form").addEventListener("submit", (e) => {
    e.preventDefault();
    const at = (k) => (field(k).value ? new Date(field(k).value).toISOString() : "");
    if (field("period").value !== "custom") return;
    if (!at("since") && !at("until")) {
      field("note").textContent = "Choose when the period starts or ends.";
      return;
    }
    shown = { period: "custom", since: at("since"), until: at("until"), steps: shown.steps };
    move();
  });
  field("steps").addEventListener("change", () => {
    shown.steps = field("steps").checked;
    move();
  });

  return { refresh, read, write, env: () => env };
};
