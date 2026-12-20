"use strict";
window.engine = window.engine || {};
window.engine.gates = function ($, changed) {
  const { el, load, failed } = window.engine.dom;
  const field = name => $("gate-" + name);
  const results = field("results"), note = field("note");
  // Go rounds exact decimal ties to even. A binary float is a tie at d
  // places only if scaling by 2^(d+1) gives an odd integer. The remaining
  // factor 5^d is 1 mod 4, so remainder 1 means the lower digit is even.
  function fixed(value, digits) {
    const magnitude = Math.abs(value);
    const sign = value < 0 || Object.is(value, -0) ? "-" : "";
    if ((magnitude * 2 ** (digits + 1)) % 4 === 1) {
      return sign + (magnitude - 0.5 / 10 ** digits).toFixed(digits);
    }
    return sign + magnitude.toFixed(digits);
  }

  const sec = n => n == null ? "" : fixed(n, 1) + "s";
  const loadText = n => n == null ? "unknown" : fixed(n, 2);
  const loads = r => loadText(r.start_load) + "/" + loadText(r.peak_load);
  const p = (...children) => el("p", {}, ...children);
  let query = "", seq = 0, env, rendered;

  function table(title, columns, rows, empty) {
    const section = el("section", {}, el("h2", {}, title));
    if (!rows.length) {
      section.append(p(empty));
      return section;
    }
    const head = el("tr", {});
    for (const name of columns) head.append(el("th", { scope: "col" }, name));
    const body = el("tbody", {});
    for (const row of rows) {
      body.append(el("tr", {}, ...row.map(cell => el("td", {}, cell))));
    }
    section.append(el("div", { class: "gate-scroll", tabindex: 0, role: "region", "aria-label": title },
      el("table", { class: "metrics-table", "aria-label": title }, el("thead", {}, head), body)));
    return section;
  }

  function evidence(r, changes) {
    const flags = r.drift || [];
    const more = el("details", {}, el("summary", {}, "Evidence · " + flags.length + " drift flags"),
      p(r.sealed ? "sealed" : "provisional", " · baseline ", r.baseline_runs, r.warming_up ? " warming up" : ""));
    for (const l of r.lanes || []) {
      more.append(p([l.name, l.level, l.result, sec(l.seconds), l.detail].filter(Boolean).join(" ")));
    }
    for (const [i, d] of flags.entries()) {
      more.append(p([d.kind, d.lane, d.name].filter(Boolean).join(" "), " ", changes[i], " · ", sec(d.seconds),
        " vs ", sec(d.baseline), " (", d.runs, " runs)"));
    }
    return more;
  }

  function action(title, run) {
    const button = el("button", { type: "button" }, title);
    button.addEventListener("click", run);
    return button;
  }

  function trend(key) {
    return action(key, () => {
      field("view").value = "trend";
      field("key").value = key;
      const applied = new URLSearchParams(query);
      for (const k of ["host", "limit"]) field(k).value = applied.get(k);
      select();
      field("key").focus();
    });
  }

  function timing(r) {
    const context = ["Started (UTC)", "Run", "Host", "Task"];
    const base = x => [x.started, x.run, x.host, x.task || "–"];
    switch (r.view) {
      case "runs":
        return table("Recent runs", [...context, "Result", "Time", "Arrival", "Load/CPU start/peak", "Overlaps", "Lanes and drift"],
          r.runs.map(x => [...base(x), x.result, sec(x.seconds), x.arrival, loads(x), x.overlaps, evidence(x, r.drift_changes?.[x.run])]),
          "No runs are stored in this selection.");
      case "slow":
        return table("Slow measurements", ["Key · open trend", "Kind", "Median", "Samples", "Host", "Scope"],
          r.slow.map(x => [trend(x.key), x.kind, sec(x.median), x.samples, x.host, x.scope + (x.lane_only ? " lane-only" : "")]),
          "No passing measurements of passing runs in this selection.");
      case "trend":
        return table("Trend · " + r.key, [...context, "Run result", "Scope", "Time", "Result", "Note"],
          r.trend.map(x => [...base(x), x.run_result, x.scope, sec(x.seconds), x.result,
            [x.detail, x.scope_changed ? "scope changed" : ""].filter(Boolean).join(", ")]),
          "No run in this selection ran this measurement’s lane.");
      case "stragglers":
        return table("Stragglers", ["Key", ...context, "Time", "Reference", "Samples", "Load/CPU start/peak", "Overlaps"],
          r.stragglers.map(x => [x.key, ...base(x), sec(x.seconds), sec(x.reference), x.samples, loads(x), x.overlaps]),
          "No stragglers in this selection.");
    }
  }

  function adoption(a) {
    const counts = routes => ["submitted", "archived", "summary"].filter(k => k in routes)
      .map(k => k + " " + routes[k]).join(", ");
    return [p(a.repo, " ", a.slug, " · Plan ", a.plan || "–", " · ", counts(a.routes), " ", a.detail),
      table("Adoption", ["Lane", "Highest", "Level and arrival route"], a.lanes.map(l => [l.lane, l.highest,
        ["lane", "tests", "coverage"].filter(k => k in l.levels).map(k => k + " " + counts(l.levels[k])).join("; ")]),
      "No lanes recorded.")];
  }

  const percent = m => m.percent == null ? "–" : fixed(m.percent, 2) + "%";
  const scope = m => [m.lane, m.unit, m.evidence, m.packages + " packages", m.scope?.slice(0, 12)].filter(Boolean).join(" · ");
  function sample(m) {
    if (!m) return "–";
    return [percent(m), m.covered + "/" + m.total, m.run, m.started, m.commit?.slice(0, 12),
      m.dirty ? "dirty" : "", scope(m)].filter(Boolean).join(" ");
  }

  // Draw each observed membership independently, oldest at the left.
  function chart(points) {
    function svg(tag, attrs) {
      const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
      for (const [k, v] of Object.entries(attrs)) node.setAttribute(k, v);
      return node;
    }
    const plot = svg("svg", { viewBox: "0 0 510 110", "aria-hidden": "true" });
    const first = Date.parse(points.at(-1).started), last = Date.parse(points[0].started);
    const line = svg("polyline", { fill: "none", stroke: "currentColor" });
    plot.append(line);
    const coords = [];
    for (const m of points) {
      const x = first === last ? 255 : 5 + 500 * (Date.parse(m.started) - first) / (last - first);
      const y = 105 - m.percent;
      coords.push(x + "," + y);
      const dot = svg("circle", { cx: x, cy: y, r: 3, fill: "currentColor" });
      const title = svg("title", {});
      title.textContent = sample(m);
      dot.append(title);
      plot.append(dot);
    }
    line.setAttribute("points", coords.join(" "));
    return el("section", {}, el("h2", {}, scope(points[0])), p(points.length, " samples · 0–100%"),
      plot, p(points.at(-1).started, " → ", points[0].started));
  }

  function coverage(r) {
    const charts = new Map(), defaults = [], tasks = [];
    for (const e of r.coverage) {
      const m = e.measurement;
      if (e.task) {
        const change = e.points == null ? "–" : (e.points >= 0 && !Object.is(e.points, -0) ? "+" : "") + fixed(e.points, 2) + " pp";
        tasks.push([e.task, change, e.detail, sample(m), sample(e.baseline)]);
      } else {
        defaults.push([sample(m), e.detail]);
        if (!e.detail && m?.percent != null && m.scope) {
          const key = JSON.stringify([m.lane, m.unit, m.evidence, m.scope]);
          if (!charts.has(key)) charts.set(key, []);
          charts.get(key).push(m);
        }
      }
    }
    return [p("Default branch ", r.default_branch || "unknown", " ", r.default_branch_source, " ", r.default_branch_error),
      ...Array.from(charts.values(), chart),
      table("Default-branch measurements", ["Sample", "Note"], defaults, "None on this page."),
      table("Task comparisons", ["Task", "Observed change", "Note", "Task sample", "Baseline"], tasks, "None on this page.")];
  }

  function render(r) {
    if (r.view === "adoption") return adoption(r.entry);
    const nodes = [p(r.repo, " · ", r.window, r.view === "coverage" ? " default-branch runs" : " runs selected",
      " · limit ", r.limit, r.host ? " · host " + r.host : "", " ", r.detail)];
    if (r.view === "coverage") nodes.push(...coverage(r));
    else nodes.push(timing(r));
    for (const s of r.scopes || []) nodes.push(p("Scope ", s.id, " · ", s.lanes.split(",")
      .map(l => l + " packages " + (s.packages?.[l] ?? "unknown")).join(", ")));
    for (const l of r.limited || []) nodes.push(p("Limited detail · ", l.reason, " · ", l.runs, " runs"));
    if (r.omitted) nodes.push(p("Omitted · ", r.omitted, " entries too large for any page"));
    if (r.next) nodes.push(action("Next page", () => {
      const q = new URLSearchParams(query);
      q.set("cursor", r.next);
      if (r.default_branch) q.set("branch", r.default_branch);
      apply(q.toString());
      results.focus();
    }));
    return nodes;
  }

  async function read(n) {
    const q = new URLSearchParams(query);
    if (q.get("view") !== "adoption") return load("/api/gate-report?" + query);
    const page = new URLSearchParams({ limit: 100 });
    while (n === seq) {
      const reply = await load("/api/gate-adoption?" + page);
      const entry = reply.data.adoption.find(a => a.repo === q.get("repo"));
      if (entry) return { ...reply, data: { view: "adoption", entry } };
      if (!reply.data.next) throw new Error("No adoption entry for this repository.");
      page.set("cursor", reply.data.next);
    }
  }

  async function refresh(explicit = false) {
    if (!query || (!explicit && new URLSearchParams(query).get("view") === "adoption")) return;
    const n = ++seq;
    let next;
    try {
      next = await read(n);
    } catch (err) {
      next = failed(err.status === 400 ? undefined : env, err);
    }
    if (n !== seq) return;
    env = next;
    note.textContent = env.error ? (env.stale ? "Stale · " : "Report unavailable · ") + env.error : "";
    const key = JSON.stringify(env.data);
    if (key !== rendered) {
      results.replaceChildren(...(env.data ? render(env.data) : []));
      rendered = key;
    }
    changed();
  }

  function apply(value) {
    if (value !== query) {
      seq++;
      query = value;
      env = rendered = undefined;
      results.replaceChildren();
      note.textContent = query ? "Loading…" : "Choose a repository.";
      changed();
    }
    refresh(true);
  }

  function select() {
    const view = field("view").value;
    const q = new URLSearchParams({ repo: field("repo").value, view });
    const fields = { key: view === "trend", branch: view === "coverage",
      host: view !== "coverage" && view !== "adoption", limit: view !== "adoption" };
    for (const [name, visible] of Object.entries(fields)) {
      const input = field(name);
      input.parentElement.hidden = input.disabled = !visible;
      if (visible) q.set(name, input.value);
    }
    const invalid = field("form").querySelector(":invalid");
    apply(invalid ? "" : q.toString());
    if (invalid && invalid !== field("repo")) {
      note.textContent = invalid.labels[0].textContent.trim() + " · " + invalid.validationMessage;
    } else if (!q.get("repo")) {
      note.textContent = "Choose a repository.";
    }
  }

  field("repo").addEventListener("change", select);
  field("view").addEventListener("change", select);
  field("form").addEventListener("submit", e => { e.preventDefault(); select(); });
  return { refresh, env: () => env };
};
