"use strict";
// The Progress page's timeline: a row for each slot of each host, a bar for
// each session, split by the phase of its task and told apart by a pattern as
// well as a colour, and the same as a table.
window.engine = window.engine || {};
window.engine.slots = (function () {
  const { el } = window.engine.dom;
  const MINUTE = 60000, HOUR = 60 * MINUTE, DAY = 24 * HOUR;

  // Each phase's name, in the key's order. app.css colours fill-<phase>, and
  // PATTERNS draws over every one but the solid working and the hollow wait.
  const PHASES = {
    working: "Working", reviewing: "Reviewing", gating: "Gates", ci: "CI", operator: "Waiting for you", limited: "Usage limit",
    waiting: "Waiting to merge, no slot", queued: "Waiting for a turn", idle: "Idle", cleanup: "Cleaning up", gap: "Nothing recorded",
  };
  const PATTERNS = {
    reviewing: "M-2,2 l4,-4 M0,8 l8,-8 M6,10 l4,-4", gating: "M4,0 v8", ci: "M1,2 h3 M5,6 h3", operator: "M0,4 h8",
    limited: "M0,0 l8,8 M8,0 l-8,8", queued: "M-2,6 l4,4 M0,0 l8,8 M6,-2 l4,4", idle: "M1,2 h2 M5,6 h2",
    cleanup: "M0,6 l4,-4 l4,4", gap: "M3,4 h2",
  };
  const WHY = {
    "nothing-ready": "Nothing ready", "no-heavy-slot": "No heavy slot", "usage-limit": "Usage limit", paused: "Paused", unreachable: "Unreachable",
    other: "Other", "in-use": "Its slot in use on another row", "no-slot": "Not a slot then", unrecorded: "Not recorded",
  };

  function svg(tag, attrs, ...children) {
    const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
    for (const [k, v] of Object.entries(attrs)) node.setAttribute(k, v);
    node.append(...children);
    return node;
  }

  // lasted is a time in milliseconds, in hours and minutes.
  function lasted(ms) {
    const all = Math.round(ms / MINUTE), h = Math.floor(all / 60), m = all % 60;
    if (!all) return "under 1 min";
    return [h ? h + " h" : "", m ? m + " min" : ""].filter(Boolean).join(" ");
  }

  const time = (v, options) => new Date(v).toLocaleString(undefined, options);
  const moment = (v) => time(v, { weekday: "short", day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
  const phaseOf = (p) => (p.waiting ? "waiting" : p.phase);

  // spent is how long each phase of a session lasted, the key's order.
  function spent(session) {
    const total = {};
    for (const p of session.phases) total[phaseOf(p)] = (total[phaseOf(p)] || 0) + (Date.parse(p.to) - Date.parse(p.from));
    return Object.keys(PHASES).filter((k) => total[k]).map((k) => PHASES[k] + " " + lasted(total[k])).join(", ");
  }

  const why = (e) => (WHY[e.code] || e.code) + (e.detail ? ": " + e.detail : "");
  const span = (s) => moment(s.from) + " to " + (s.open ? "now" : moment(s.to));

  function pattern(phase) {
    return svg("pattern", { id: "phase-" + phase, width: 8, height: 8, patternUnits: "userSpaceOnUse" },
      svg("path", { d: PATTERNS[phase], class: "hatch hatch-" + phase }));
  }

  // fill draws a phase: its colour, then its pattern.
  function fill(phase, box) {
    const out = [svg("rect", { ...box, class: "fill-" + phase })];
    if (PATTERNS[phase]) out.push(svg("rect", { ...box, fill: "url(#phase-" + phase + ")" }));
    return out;
  }

  // ticks are the local times the axis marks: whole hours or days, at most
  // eight, each a real time, whatever the clocks do between them.
  function ticks(from, to) {
    const step = [1, 2, 3, 6, 12, 24, 48, 96, 168].find((h) => (to - from) / (h * HOUR) <= 8);
    const at = new Date(from), out = [];
    at.setHours(0, 0, 0, 0);
    while (at < to) {
      if (at >= from) out.push(at.getTime());
      if (step < 24) at.setHours(at.getHours() + step);
      else at.setDate(at.getDate() + step / 24);
    }
    return out.map((t) => [t, step >= 24 || new Date(t).getHours() === 0 ? time(t, { weekday: "short", day: "numeric" }) : time(t, { hour: "2-digit", minute: "2-digit" })]);
  }

  // chart draws report's rows. o.steps shows the sessions' steps; o.link and
  // o.opened open a session's task.
  function chart(report, o) {
    const from = Date.parse(report.from), to = Date.parse(report.to);
    const x = (v) => (Math.min(Math.max(Date.parse(v) - from, 0), to - from) / (to - from)) * 100;
    const box = (s) => ({ x: x(s.from).toFixed(3) + "%", width: (x(s.to) - x(s.from)).toFixed(3) + "%", y: 0, height: "100%" });
    const marks = ticks(from, to).map(([t, text]) => [((t - from) / (to - from)) * 100, text]);
    const used = new Set();

    function bar(s) {
      const name = s.name + " " + s.title;
      const about = name + "\n" + s.harness + ", " + span(s) + "\n" + spent(s);
      const key = "slot-" + s.attempt;
      const a = svg("a", { href: o.link(s.item), class: "slot-bar", "data-key": key, "aria-label": about.replace(/\n/g, ". ") }, svg("title", {}, about));
      for (const p of s.phases) {
        used.add(phaseOf(p));
        a.append(...fill(phaseOf(p), box(p)));
      }
      a.append(svg("rect", { ...box(s), class: "slot-frame" }));
      // On a phone a bar is as wide to a finger as any other control.
      a.append(svg("rect", { x: ((x(s.from) + x(s.to)) / 2).toFixed(3) + "%", y: 0, height: "100%", class: "slot-hit slot-reach" }));
      for (const step of (o.steps && s.steps) || []) {
        const at = x(step.at).toFixed(3) + "%", line = { x1: at, x2: at, y1: 0, y2: "100%" };
        a.append(svg("g", { class: "slot-step" }, svg("title", {}, moment(step.at) + " " + step.text), svg("line", { ...line, class: "step-hit" }), svg("line", { ...line, class: "step-halo" }), svg("line", line)));
      }
      a.addEventListener("click", () => o.opened(key));
      return a;
    }

    function empty(e) {
      return svg("g", {}, svg("title", {}, why(e) + "\n" + span(e) + ", " + lasted(Date.parse(e.to) - Date.parse(e.from))),
        svg("rect", { ...box(e), class: "slot-hit" }),
        svg("line", { x1: box(e).x, x2: x(e.to).toFixed(3) + "%", y1: "50%", y2: "50%", class: "slot-empty empty-" + e.code }));
    }

    const axis = svg("svg", { class: "slot-axis", "aria-hidden": "true" }, ...marks.map(([at, text]) =>
      svg("text", { x: at.toFixed(3) + "%", y: 12, "text-anchor": at < 4 ? "start" : at > 96 ? "end" : "middle" }, text)));
    const rows = [el("div", { class: "slot-row" }, el("span", {}), axis)];
    for (const h of report.hosts) {
      h.rows.forEach((row, i) => {
        const label = h.host + " " + (row.extra ? "+" : i + 1);
        rows.push(el("div", { class: "slot-row", role: "group", "aria-label": label }, el("span", { class: "host" }, label),
          svg("svg", { class: "slot-lane" }, ...marks.map(([at]) => svg("line", { x1: at.toFixed(3) + "%", x2: at.toFixed(3) + "%", y1: 0, y2: "100%", class: "slot-grid" })),
            ...(row.empty || []).map(empty), ...row.sessions.map(bar))));
      });
    }
    const key = el("ul", { class: "slot-key", "aria-label": "Phases" }, ...Object.keys(PHASES).filter((k) => used.has(k)).map((k) =>
      el("li", {}, svg("svg", { class: "slot-swatch", "aria-hidden": "true" }, ...fill(k, { x: 0, y: 0, width: "100%", height: "100%" }), svg("rect", { x: 0, y: 0, width: "100%", height: "100%", class: "slot-frame" })), PHASES[k])));
    return [
      svg("svg", { class: "visually-hidden", "aria-hidden": "true" }, svg("defs", {}, ...Object.keys(PATTERNS).map(pattern))),
      key,
      el("div", { class: "slot-scroll", id: "slot-scroll", tabindex: 0, role: "region", "aria-label": "Slot timelines" }, el("div", { class: "slot-rows" }, ...rows)),
    ];
  }

  // table lists what chart draws: every session and empty stretch by row, and
  // the steps, when shown.
  function table(report, o) {
    const cell = (name, ...value) => el("td", { "data-label": name }, ...value);
    const rows = [];
    for (const h of report.hosts) {
      h.rows.forEach((row, i) => {
        const all = [...row.sessions.map((s) => ({ s, from: s.from })), ...(row.empty || []).map((e) => ({ e, from: e.from }))];
        all.sort((a, b) => Date.parse(a.from) - Date.parse(b.from));
        for (const { s, e } of all) {
          const steps = s && o.steps && s.steps ? el("ul", {}, ...s.steps.map((p) => el("li", {}, moment(p.at), " ", p.text))) : null;
          rows.push(el("tr", {}, cell("Row", el("span", { class: "host" }, h.host + " " + (row.extra ? "+" : i + 1))),
            cell("What", s ? el("a", { href: o.link(s.item) }, s.name + " " + s.title) : "Empty"),
            cell("When", span(s || e)), cell("Detail", s ? spent(s) : why(e), steps)));
        }
      });
    }
    return el("table", {}, el("thead", {}, el("tr", {}, ...["Row", "What", "When", "Detail"].map((h) => el("th", { scope: "col" }, h)))), el("tbody", {}, ...rows));
  }

  // reasons is, for each host, how long its slots were empty for each reason,
  // and until when nothing recorded one.
  function reasons(report) {
    const lines = [];
    let unrecorded = 0;
    for (const h of report.hosts) {
      const total = {};
      for (const row of h.rows) {
        for (const e of row.empty || []) {
          total[e.code] = (total[e.code] || 0) + (Date.parse(e.to) - Date.parse(e.from));
          if (e.code === "unrecorded") unrecorded = Math.max(unrecorded, Date.parse(e.to));
        }
      }
      const said = Object.keys(WHY).filter((k) => k !== "no-slot" && total[k] >= MINUTE).map((k) => WHY[k].toLowerCase() + " " + lasted(total[k]));
      if (said.length) lines.push(el("li", {}, el("span", { class: "host" }, h.host), " ", said.join(", ")));
    }
    const until = unrecorded >= Date.parse(report.to) ? "" : " before " + moment(unrecorded);
    return [
      lines.length ? el("h3", {}, "Why slots were empty") : null,
      lines.length ? el("ul", { class: "progress-list" }, ...lines) : null,
      unrecorded ? el("p", { class: "muted" }, "How some slots were used, and so why they were empty, is not recorded" + until + ".") : null,
    ].filter(Boolean);
  }

  return { chart, table, reasons, lasted, moment, DAY };
})();
