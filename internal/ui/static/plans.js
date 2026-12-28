"use strict";
// The Plans page: the plan list, grouped by initiative, and the tasks of the
// plan on show. o.view is the page's state, o.plans and o.plan the envelopes
// last read, o.link(plan, task, open) links on the Plans page, o.initiative(id)
// to an initiative's page, and o.noteOpener keeps where focus returns.
window.engine = window.engine || {};
window.engine.plans = function (o) {
  const { el, word, label, mark, keep, grouped, approval } = window.engine.dom;
  const { $, view, link, control } = o;
  const GROUPS = [
    ["done", "Done"],
    ["in-progress", "In progress"],
    ["ready", "Ready to run"],
    ["blocked", "Blocked"],
  ];
  const IMPLIED = { done: "done", "in-progress": "running", ready: "todo" };

  // opener is a link that opens the item panel; it remembers itself so
  // closing the panel can return focus to it.
  function opener(id, text) {
    const key = "open-" + id;
    const a = el("a", { href: link(view.plan, view.task, { id, tab: "description" }), "data-key": key }, text);
    a.addEventListener("click", () => o.noteOpener(key));
    return a;
  }

  // options fills a select after its fixed options (data-fixed="1").
  function options(select, values, chosen) {
    select.replaceChildren(...select.querySelectorAll('[data-fixed="1"]'));
    for (const [value, text] of values) select.append(el("option", { value }, text));
    const offered = [...select.querySelectorAll("option")].some((c) => c.getAttribute("value") === chosen);
    if (chosen && !offered) select.append(el("option", { value: chosen }, chosen));
    select.value = chosen;
  }

  const initiativeLink = (i, key) => el("a", { href: o.initiative(i.id), "data-key": key }, i.title || i.name || i.id);

  function planRow(p, deleted, now) {
    const when = window.engine.fmt.ago(p.updated, now);
    // A one-shot, and a task deleted by itself, open in the item panel.
    const task = p.task || (p.kind === "task" ? p.id : "");
    const kind = p.task ? " · one-shot · " : task ? " · task · " : " ";
    return el("li", {},
      el("a", { href: task ? link("", "", { id: task, tab: "description" }) : link(p.id), "data-key": "plan-" + p.id, "aria-current": p.id === view.plan ? "true" : null },
        el("div", {}, el("span", { class: "id" }, p.name || p.id), kind, p.title, deleted ? "" : " · " + (p.priority || "P2")),
        el("div", { class: "meta" }, [p.slug || p.repo, label(p.state) + (p.after ? " on " + (p.after_names || p.after).join(", ") : "") + (p.running ? " · running" : ""), when ? (deleted ? "" : "updated ") + when : ""].filter(Boolean).join(" · "))));
  }

  function renderList() {
    const env = o.plans();
    if (!env || !env.data) {
      $("plans").replaceChildren(el("li", { class: "empty" }, env ? env.error : "Loading…"));
      return;
    }
    const data = env.data;
    options($("repo"), data.repos.map((r) => [r.id, r.slug || r.id]), view.repo);
    options($("gate-repo"), data.repos.map((r) => [r.id, r.slug || r.id]), $("gate-repo").value);
    options($("state"), data.states.map((s) => [s, label(s)]), view.state);
    $("sort").value = view.sort;
    const now = Date.now();
    keep(() => {
      const deleted = view.state === "deleted";
      const rows = grouped(data.plans, (p) => planRow(p, deleted, now), (i, plans) =>
        el("li", { class: "plan-group" }, el("h2", {}, "Initiative ", initiativeLink(i, "group-" + i.id)), el("ul", { class: "plan-list" }, ...plans)));
      if (!rows.length) {
        const what = data.total ? "No plans match these filters." : deleted ? "Nothing is deleted." : "No plans yet.";
        rows.push(el("li", { class: "empty" }, what));
      }
      $("plans").replaceChildren(...rows);
    });
  }

  // feedbackLink opens the unresolved question that applies to a task: its
  // own, or its plan's, where the thread lives.
  function feedbackLink(t) {
    const fb = t.feedback;
    const key = "fb-" + t.id;
    const a = el("a", { href: link(view.plan, view.task, { id: fb.item, tab: "communications", update: fb.update }), "data-key": key }, window.engine.fmt.feedbackLabel(fb, t.id));
    a.addEventListener("click", () => o.noteOpener(key));
    return el("div", { class: "feedback" }, a);
  }

  function stateCell(t) {
    const text = GROUPS.find(([g]) => g === t.group)[1];
    const note = window.engine.delivery.taskNote(t);
    const extra = (IMPLIED[t.group] === t.state ? "" : " · " + word(t.state)) + (t.held ? " (held)" : "") + (note ? " · " + note : "");
    return el("td", { "data-label": "State" }, el("span", { class: "group-" + t.group }, mark(t.group), text), extra, t.feedback ? feedbackLink(t) : null);
  }

  // waitingCell names each prerequisite by its ID; its title and state are
  // the link's tooltip.
  function waitingCell(t) {
    const items = t.waiting.map((w) => {
      const name = (w.title ? w.title + " " : "") + "(" + word(w.state) + ")";
      return el("li", {}, el("a", { href: w.one_shot ? link(view.plan, view.task, { id: w.id, tab: "description" }) : link(w.plan, w.id), "data-key": "dep-" + t.id + "-" + w.id, title: name, "aria-label": (w.name || w.id) + " " + name }, w.name || w.id));
    });
    return el("td", { "data-label": "Waiting for" }, items.length ? el("ul", { class: "waiting" }, ...items) : "—");
  }

  function actionsCell(t) {
    const bar = control.bar(control.fromTask(t), "pane");
    return el("td", { "data-label": "Actions" }, bar || "—");
  }

  // membership says which initiative the plan belongs to, and quotes the
  // operator's words when its session approved the plan on them.
  function membership(d) {
    const i = d.plan.initiative, a = d.approval;
    if (!i && !a) return null;
    return el("div", { class: "membership" },
      i ? el("p", {}, "Initiative ", initiativeLink(i, "plan-initiative")) : null,
      a ? approval(a) : null);
  }

  function renderPane() {
    const pane = $("pane");
    const env = o.plan();
    if (!view.plan) {
      pane.replaceChildren(el("p", { class: "empty" }, "Select a plan to see its tasks."));
      return;
    }
    if (!env || !env.data) {
      pane.replaceChildren(el("p", { class: "empty" }, env ? env.error : "Loading " + view.plan + "…"));
      return;
    }
    const d = env.data;
    keep(() => {
      const banner = env.stale ? el("p", { class: "banner" }, "Control server unavailable; showing the last successful view.") : null;
      const counts = el("div", { class: "counts", "aria-label": "Task summary" },
        ...GROUPS.map(([g, text]) => el("span", { class: "count group-" + g }, mark(g), el("b", {}, String(d.counts[g.replace("-", "_")])), " " + text)));
      const head = el("tr", {}, ...["Task", "State", "Host", "Waiting for", "Actions"].map((h) => el("th", { scope: "col" }, h)));
      const rows = d.tasks.map((t) =>
        el("tr", { id: "task-" + t.id, class: t.id === view.task ? "selected" : null },
          el("td", { "data-label": "Task" }, el("span", { class: "id" }, t.name || t.id), " ", opener(t.id, t.title)),
          stateCell(t),
          el("td", { "data-label": "Host" }, t.host ? el("span", { class: "host" }, t.host) : "—"),
          waitingCell(t),
          actionsCell(t)));
      const body = rows.length ? el("table", {}, el("thead", {}, head), el("tbody", {}, ...rows)) : el("p", { class: "empty" }, "This plan has no tasks yet.");
      // The plan's buttons sit at the end of its line, as each task's do.
      pane.replaceChildren(banner || "",
        el("div", { class: "plan-head" },
          el("h2", {}, el("span", { class: "id" }, d.plan.name || d.plan.id), " ", d.plan.title),
          control.bar(control.fromPlan(d), "pane") || ""),
        el("div", { class: "muted" }, (d.plan.slug || d.plan.repo) + " · " + label(d.plan.state) + (d.plan.after ? " on " + (d.plan.after_names || d.plan.after).join(", ") : "") + " · ", opener(d.plan.id, "Plan details")),
        membership(d) || "",
        window.engine.delivery.block(d.delivery) || "", counts, body);
    });
  }

  return { renderList, renderPane };
};
