"use strict";
window.engine = window.engine || {};
window.engine.metrics = function ($, changed) {
  const { el, load, failed, label } = window.engine.dom;
  const keys = ["repo", "plan", "model", "since", "until"];
  const format = new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 });
  let env, applied = "", rendered, seq = 0;

  function counts(values, names) {
    return Object.entries(names).map(([key, name]) => [name, values[key] || 0]);
  }

  function table(title, rows) {
    return el("section", {},
      el("h2", {}, title),
      el("table", { class: "metrics-table", "aria-label": title },
        el("tbody", {}, ...rows.map(([name, value]) => el("tr", {},
          el("th", { scope: "row" }, name), el("td", {}, format.format(value)))))));
  }

  function times(title, values) {
    return table(title, [["Tasks", values.n], ["Total (seconds)", values.total],
      ["Mean (seconds)", values.mean], ["Median (seconds)", values.median]]);
  }

  function render(m) {
    return [
      table("Review rounds", [
        ["Reviewed tasks", m.tasks], ["Rounds", m.rounds], ["Unparsed rounds", m.unparsed_rounds],
        ["Mean rounds per task", m.rounds_per_task.mean], ["Median rounds per task", m.rounds_per_task.median],
        ["First-round approvals", m.first_round_approved], ["Approved within two rounds", m.approved_within_two],
        ["Tasks with 3+ rounds", m.three_plus_rounds],
      ]),
      table("Findings", [
        ["Must-fix findings", m.must_fix], ["Must-fix per parsed round", m.must_fix_per_round],
        ["Optional findings", m.optional], ["Optional per parsed round", m.optional_per_round],
        ["First raised after round 1", m.later_findings], ["Declined or disputed without escalation", m.unescalated],
      ]),
      times("Review time", m.review_seconds),
      times("First approval to delivery", m.approval_to_delivery_seconds),
      table("Optional finding dispositions", counts(m.optional_dispositions, {
        implemented: "Implemented", deferred: "Deferred", declined: "Declined", disputed: "Disputed", none: "Awaiting disposition",
      })),
      table("Follow-up and escalation", [
        ["Reviews after approval", m.reviews_after_approval], ["Review hard stops", m.escalations],
        ...Object.entries(m.after_approval_reasons).sort().map(([reason, n]) => [label(reason), n]),
      ]),
      table("Delivery audits", counts(m.audits, {
        covered: "Covered", uncovered: "Uncovered", no_review: "No review", no_approval: "No approval", unsettled: "Unsettled",
      })),
    ];
  }

  async function refresh() {
    const n = ++seq;
    let next;
    try {
      next = await load("/api/review-metrics" + applied);
    } catch (err) {
      next = failed(env, err);
    }
    if (n !== seq) return;
    env = next;
    $("metrics-note").textContent = env.error || "";
    const key = JSON.stringify(env.data);
    if (key !== rendered) {
      rendered = key;
      $("metrics-results").replaceChildren(...(env.data ? render(env.data) : []));
    }
    changed();
  }

  $("metrics-filters").addEventListener("submit", (e) => {
    e.preventDefault();
    const q = new URLSearchParams();
    for (const k of keys) {
      const value = $("metrics-" + k).value.trim();
      if (value) q.set(k, value);
    }
    const query = q.size ? "?" + q : "";
    if (query !== applied) {
      applied = query;
      env = undefined;
      rendered = undefined;
      $("metrics-results").replaceChildren();
      $("metrics-note").textContent = "Loading review metrics…";
      changed();
    }
    refresh();
  });

  return { refresh, env: () => env };
};
