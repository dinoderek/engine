"use strict";
// The Inbox filters: which cards show, by their plan's state, their task's
// state, their plan, their kind and their task. They live in the hash, so a
// link can name them; the Inbox shows running plans' cards, and what is stuck
// whether its plan runs or not, until told otherwise. A card about no plan,
// such as a host's, passes the plan-state filter. Values from the server are
// inserted as text.
window.engine = window.engine || {};
window.engine.inboxFilter = (function () {
  const { el, label } = window.engine.dom;
  const KEYS = ["pstate", "tstate", "plan", "type", "task"];
  const DEFAULT = { pstate: "running" };
  const TASK_STATES = ["todo", "running", "in-review", "needs-human", "failed", "done", "cancelled"];

  // read is the filter a hash's search part names, defaults filled in.
  function read(params) {
    const f = {};
    for (const k of KEYS) f[k] = params.get(k) || DEFAULT[k] || "";
    return f;
  }

  // taskOf is the task a card is about: its item, or the session that asked.
  const taskOf = (c) => c.task || (/^t[0-9]+$/.test(c.item || "") ? c.item : "");

  function passes(c, f) {
    if ((f.type && c.kind !== f.type) || (f.plan && c.plan !== f.plan) || (f.task && taskOf(c) !== f.task)) return false;
    if (f.tstate && c.task_state !== f.tstate) return false;
    if (!c.plan || !f.pstate || f.pstate === "all") return true;
    return f.pstate === "running" ? !!c.running || c.kind === "stuck" : c.plan_state === f.pstate;
  }

  // fill replaces a select's options, keeping one for a chosen value the
  // cards no longer name.
  function fill(select, values, chosen) {
    select.replaceChildren(...values.map(([v, text]) => el("option", { value: v }, text)));
    if (chosen && !values.some(([v]) => v === chosen)) select.append(el("option", { value: chosen }, chosen));
    select.value = chosen;
  }

  // create builds the filter bar in #inbox-filters. ctx.filter() is the
  // filter on show, ctx.onFilter(f) changes it, ctx.states() lists every
  // plan state.
  function create(ctx) {
    const selects = {};
    const make = (key, text) => {
      const s = el("select", { id: "inbox-" + key, "data-key": "inbox-" + key });
      s.addEventListener("change", () => ctx.onFilter(Object.assign({}, ctx.filter(), { [key]: s.value })));
      selects[key] = s;
      return el("label", {}, text + " ", s);
    };
    ctx.$("inbox-filters").replaceChildren(make("pstate", "Plan state"), make("tstate", "Task state"), make("plan", "Plan"), make("type", "Type"), make("task", "Task"));

    // render offers the plans and tasks the cards are about.
    function render(cards) {
      const f = ctx.filter();
      fill(selects.pstate, [["running", "Running"], ["all", "All"], ...ctx.states().map((s) => [s, label(s)])], f.pstate);
      fill(selects.tstate, [["", "All"], ...TASK_STATES.map((s) => [s, label(s)])], f.tstate);
      fill(selects.type, [["", "All"], ["question", "Questions"], ["stuck", "Stuck"]], f.type);
      const plans = new Map();
      const tasks = new Map();
      for (const c of cards) {
        if (c.plan && !c.one_shot && !plans.has(c.plan)) plans.set(c.plan, c.plan_title || "");
        const t = taskOf(c);
        if (t && !tasks.has(t)) tasks.set(t, c.item === t ? c.title || "" : "");
      }
      const named = (m) => [...m].map(([id, title]) => [id, id + (title ? " " + title : "")]);
      fill(selects.plan, [["", "All"], ...named(plans)], f.plan);
      fill(selects.task, [["", "All"], ...named(tasks)], f.task);
    }
    render([]);
    return { render };
  }

  return { read, passes, taskOf, create, defaults: DEFAULT };
})();
