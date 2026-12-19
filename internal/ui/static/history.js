"use strict";
// Read-only task history. The report is the server's safe Markdown HTML.
window.engine = window.engine || {};
window.engine.history = (function () {
  const { el, label, load, failed, markdown } = window.engine.dom;
  const tabs = ["reviews", "timeline"];
  const labels = { reviews: "reviews", timeline: "timeline events" };
  const time = (at) => el("time", { datetime: at }, new Date(at).toLocaleString());
  const span = (from, to, open) => el("span", {}, time(from), open ? " – Ongoing" : to ? el("span", {}, " – ", time(to)) : null);
  const text = (value) => el("p", {}, value);
  const list = (items, node) => el("ol", { class: "history-list" }, ...(items || []).map((item) => el("li", {}, node(item))));

  function finding(f) {
    const d = f.disposition;
    const file = f.file && f.file + (f.line ? ":" + f.line : "");
    return el("div", {},
      el("strong", {}, label(f.classification)), " · ", [file, f.location].filter(Boolean).join(" · "),
      text(f.explanation), text("Recommended fix: " + f.fix),
      text(d ? [label(d.disposition), d.reason, d.earlier && "Earlier finding " + d.earlier].filter(Boolean).join(" · ") : "Awaiting disposition"));
  }

  function attestation(a) {
    if (!a) return text("No attestation recorded.");
    if (!a.commits || !a.commits.length) return text("No later commits in attestation.");
    return list(a.commits, (c) => el("span", {},
      c.sha, " · ", label(c.covers), c.finding ? " " + c.finding : "", c.round ? " " + c.round : ""));
  }

  function round(r) {
    const report = el("div", { class: "markdown" });
    markdown(report, r.report_html);
    const reviewer = [r.harness, r.model, r.effort, label(r.reason)].filter(Boolean).join(" · ");
    const findings = r.findings_problem ? text("Unparsed findings: " + r.findings_problem)
      : r.findings?.length ? list(r.findings, finding) : text("No findings.");
    return el("article", {},
      el("h3", {}, "Round " + r.round + " · " + label(r.verdict.toLowerCase().replaceAll("_", "-"))),
      text(reviewer), el("p", { class: "muted" }, span(r.started, r.finished)),
      report, el("h4", {}, "Findings"), findings,
      r.verdict === "APPROVED" ? el("div", {}, el("h4", {}, "Attestation"), attestation(r.disposition?.attestation)) : null,
      r.next ? text("Followed by round " + r.next.round + " · " + label(r.next.reason)) : null);
  }

  function audit(a) {
    return el("div", {},
      el("strong", {}, label(a.outcome) + " · " + label(a.status)), " · ", time(a.at),
      a.delivered_head ? text("Delivered head: " + a.delivered_head) : null,
      a.failure ? text(a.failure) : null,
      a.commits?.length ? list(a.commits, (c) => c.sha + " · " + (c.covers ? label(c.covers) : "Uncovered")) : null);
  }

  function reviews(d) {
    return [
      d.rounds.length ? list(d.rounds, round) : el("p", { class: "empty" }, "No reviews recorded."),
      d.audits?.length ? el("section", {}, el("h3", {}, "Delivery audit"), list(d.audits, audit)) : null,
    ].filter(Boolean);
  }

  function timeline(d) {
    if (!d.events?.length && !d.phases?.length) return [el("p", { class: "empty" }, "No timeline events recorded.")];
    const phase = (p) => el("div", {}, el("strong", {}, label(p.phase)), " · ", span(p.from, p.to, p.open));
    const event = (e) => el("div", {},
      el("strong", {}, label(e.kind)), " · ", span(e.at, e.end, e.open),
      e.phase ? el("div", { class: "muted" }, label(e.phase)) : null, e.detail ? el("div", {}, e.detail) : null);
    return [
      el("h3", {}, "Phases"), d.phases?.length ? list(d.phases, phase) : el("p", { class: "empty" }, "No phases recorded."),
      el("h3", {}, "Events"), list(d.events, event),
    ];
  }

  function taskTabs($, changed) {
    const state = {};
    function reset() {
      for (const tab of tabs) {
        state[tab] = {};
        $("view-" + tab).replaceChildren(el("p", { class: "empty" }, "Loading " + labels[tab] + "…"));
      }
    }
    async function refresh(tab, id, poll = false) {
      const entry = state[tab];
      if (!entry || entry.pending || (entry.env && !poll)) return;
      entry.pending = true;
      let env;
      try {
        env = await load("/api/tasks/" + id + "/" + tab);
      } catch (err) {
        env = failed(entry.env, err);
      }
      if (entry !== state[tab]) return;
      entry.pending = false;
      const key = JSON.stringify(env.data || env.error);
      entry.env = env;
      if (key !== entry.key) {
        entry.key = key;
        const nodes = env.data ? (tab === "reviews" ? reviews(env.data) : timeline(env.data)) : [el("p", { class: "empty" }, env.error)];
        $("view-" + tab).replaceChildren(...nodes);
      }
      changed();
    }
    return { reset, refresh, env: (tab) => state[tab]?.env };
  }

  return { tabs, taskTabs };
})();
