"use strict";
// Plan and task control: the buttons for the writes an item's state allows
// (the server lists them in `actions`), the confirmation sheet that names the
// item, its state and the effect before a destructive one is sent, and what
// the page says when the server refuses. The server still decides every
// write; this file only offers and sends them. Values from the server are
// inserted as text.
window.engine = window.engine || {};
window.engine.control = function (ctx) {
  const { el, label, load } = window.engine.dom;
  const $ = ctx.$;

  // Every action: its button text, its route, whether it sends the version the
  // page read, whether it asks first, and what it does, in a sentence.
  const OPS = {
    priority: { text: "Set priority", path: (id) => "/api/items/" + id + "/priority", versioned: true, confirm: true, done: "Priority saved.",
      effect: "P0 starts first, then P1 and P2. Prerequisites temporarily share the priority they unblock. Waiting does not raise priority. Running sessions keep their slots." },
    approve: { text: "Approve", path: (id) => "/api/plans/" + id + "/approve", versioned: true, confirm: true, done: "Approved.",
      effect: "Marks this version of the plan approved. Nothing starts until you run it. Later edits keep the approval; stop the plan to pause it." },
    run: { text: "Run", path: (id) => "/api/plans/" + id + "/run", done: "Coordination started." },
    stop: { text: "Stop", path: (id) => "/api/plans/" + id + "/stop", confirm: true, danger: true, done: "Coordination stopped.",
      effect: "Stops dispatching this plan's tasks. Sessions already running carry on, and no task fails." },
    "task-stop": { text: "Stop", path: (id) => "/api/tasks/" + id + "/stop", confirm: true, danger: true, done: "Stopped; the task is held.",
      effect: "Ends the running session without failing the task. Its window closes, its branch and worktree stay, and the task is held until you resume it. Its open questions are withdrawn." },
    move: { text: "Move", path: (id) => "/api/tasks/" + id + "/move", confirm: true, done: "Moved; its refused dispatch ends on the next pass.",
      fields: [
        { name: "host", label: "Host", placeholder: "any host but this one" },
        { name: "harness", label: "Harness", placeholder: "the task's own" },
      ],
      effect: "Ends the dispatch its host keeps refusing, without launching it again, and dispatches the task again on the host and harness below." },
    resume: { text: "Resume", path: (id) => "/api/tasks/" + id + "/resume", done: "Resumed; the task is dispatched again." },
    retry: { text: "Retry", path: (id) => "/api/tasks/" + id + "/retry", versioned: true, confirm: true, done: "Moved back to todo.",
      effect: "Moves the failed task back to todo, so the coordinator dispatches it again." },
    "complete-external": { text: "Mark done", heading: "Complete externally", hint: "Complete externally: mark done with a pull request merged outside engine", path: (id) => "/api/tasks/" + id + "/complete-external", versioned: true, confirm: true, done: "Marked done.",
      fields: [{ name: "pr", label: "Pull request URL", type: "url", placeholder: "https://github.com/owner/repo/pull/…", required: "Enter the pull request URL." }],
      effect: "Marks the task done with the pull request below, for work finished outside engine. Nothing checks that it merged, and tasks waiting on it may start." },
    drop: { text: "Drop", path: (id) => "/api/items/" + id + "/drop", versioned: true, confirm: true, danger: true, preview: true, reports: true,
      fields: [{ name: "why", label: "Reason", placeholder: "optional" }],
      effect: "Ends this work without finishing it. You can reopen it later, and it carries on from its branch." },
    delete: { text: "Delete", path: (id) => "/api/items/" + id + "/delete", versioned: true, confirm: true, danger: true, preview: true, reports: true,
      effect: "Drops this work if it is open, and hides it from every list. The Deleted state on Plans shows it, to restore." },
    reopen: { text: "Reopen", path: (id) => "/api/items/" + id + "/reopen", reports: true },
    restore: { text: "Restore", path: (id) => "/api/items/" + id + "/restore", reports: true },
  };

  const BACK = ["restore", "reopen"]; // the actions that undo a drop or delete
  const forms = new Map(); // item and action -> the form holding its request key
  const notes = new Map(); // item -> the last result, kept across redraws
  let sheet = null; // the open confirmation: what it is for and its nodes

  // A form is kept per item, action and version the page read: a lost reply
  // is resent with its key, but once the item has changed, a retained key
  // would only replay an old result, so the next try makes a new one.
  const slot = (f, op) => f.id + " " + op + " " + f.version;
  const formFor = (f, op) => {
    const k = slot(f, op);
    if (!forms.has(k)) forms.set(k, window.engine.writes.form());
    return forms.get(k);
  };

  // The facts every offer is made from, as each view holds them.
  function fromPlan(d) {
    return { id: d.plan.id, kind: "plan", title: d.plan.title, state: label(d.plan.state), priority: d.priority, version: d.version, actions: d.actions || [] };
  }

  function fromTask(row) {
    return { id: row.id, kind: "task", title: row.title, state: label(row.state) + (row.held ? " (held)" : ""), priority: row.priority, version: row.version, actions: row.actions || [] };
  }

  function fromItem(d) {
    return { id: d.id, kind: d.kind, title: d.title, state: label(d.state) + (d.held ? " (held)" : ""), priority: d.priority, version: d.version, actions: d.actions || [] };
  }

  // changed says what moved under a refused write, from the facts the page
  // acted on and the ones it has now.
  function changed(before, now) {
    if (!now) return "";
    if (now.state !== before.state) return before.id + " is now " + now.state + "; the page showed " + before.state + ".";
    if (now.version !== before.version) return before.id + " was changed by someone else (version " + before.version + " to " + now.version + ").";
    return "";
  }

  // sentence ends a message with a full stop, so two can be joined.
  const sentence = (text) => (/[.!?]$/.test(text) ? text : text + ".");

  // note keeps an item's last result. A refusal also keeps the facts the
  // write was made on, so the bar can say what has changed since.
  function note(id, text, bad, before) {
    notes.set(id, { text, bad, before });
  }

  // bar is an item's buttons and its last result. scope keeps the keys of
  // the same item's bars in two places apart, so focus returns to the right one.
  function bar(f, scope) {
    const n = notes.get(f.id);
    if (!f.actions.length && !n) return "";
    const row = el("div", { class: "actions", role: "group", tabindex: "-1", "data-key": "acts-" + scope + "-" + f.id, "aria-label": "Actions for " + f.id });
    for (const op of f.actions) {
      const spec = OPS[op];
      if (!spec) continue;
      const key = "act-" + scope + "-" + f.id + "-" + op;
      const b = el("button", { type: "button", class: "act" + (spec.danger ? " danger" : ""), "data-key": key, title: spec.hint }, op === "priority" ? "Priority · " + (f.priority || (f.kind === "plan" ? "P2" : "Inherit")) : spec.text);
      b.addEventListener("click", () => (spec.confirm ? open(f, op, key, scope) : direct(f, op, b, scope)));
      row.append(b);
    }
    if (n) {
      const what = n.before ? changed(n.before, f) : "";
      row.append(el("p", { class: "action-note" + (n.bad ? " bad" : ""), role: "status" }, (sentence(n.text) + " " + what).trim()));
    }
    return row;
  }

  // settle records a write's outcome. A definite answer ends the key; a 409
  // refreshes the view and says what changed. It reports whether it applied.
  async function settle(f, op, r) {
    const spec = OPS[op];
    if (r.status === 0 || r.status >= 500) return { done: false, retry: true, text: sentence(r.error || "No answer") + " Try again; the same request is resent." };
    forms.delete(slot(f, op));
    if (r.ok) {
      if (spec.reports) {
        // An undo still unanswered was of an earlier change: resent, its key
        // would replay that one's reply.
        for (const o of BACK) forms.delete(slot(f, o));
        // The item may leave the page, so the reply shows apart from it.
        notes.delete(f.id);
        changes.show(f, r.data || {});
        await ctx.refreshAll();
        return { done: true };
      }
      note(f.id, spec.done, false);
      await ctx.refresh();
      return { done: true };
    }
    if (r.status === 409) {
      note(f.id, "Not applied: " + (r.error || "the server refused it."), true, f);
      await ctx.refresh();
      ctx.render();
      return { done: true, conflict: true };
    }
    return { done: false, text: r.error || "The dashboard refused the write." };
  }

  const changes = window.engine.changes({ $, undo });

  // undo sends the action that takes f back from the change just made: the one
  // the item offers now, or the one already sent that got no answer. It
  // returns why it could not, or "" once the reply shows.
  async function undo(f) {
    let op = BACK.find((o) => forms.has(slot(f, o)));
    if (!op) {
      try {
        const { data } = await load("/api/items/" + f.id);
        op = BACK.find((o) => data.actions.includes(o));
      } catch (err) {
        return sentence("Cannot undo it now: " + err.message);
      }
      if (!op) return "It cannot be undone from where it now stands.";
    }
    const out = await settle(f, op, await formFor(f, op).send(OPS[op].path(f.id), {}));
    if (out.conflict) return notes.get(f.id).text;
    return out.done ? "" : out.text;
  }

  async function direct(f, op, button, scope) {
    const was = button.dataset.key;
    button.setAttribute("disabled", "");
    const r = await formFor(f, op).send(OPS[op].path(f.id), {});
    const out = await settle(f, op, r);
    if (!out.done) {
      note(f.id, out.text, true);
      ctx.render();
    }
    button.removeAttribute("disabled");
    if (document.activeElement === document.body && !refocus([was], scope, f.id)) changes.focus();
  }

  // fieldsFor is the body of a write: the version the page read, when the
  // action sends it, and each of its fields, an empty optional one left out.
  function fieldsFor(f, op, inputs) {
    const fields = {};
    if (OPS[op].versioned) fields.version = f.version;
    for (const input of inputs) {
      const value = input.value.trim();
      if (value) fields[input.dataset.field] = value;
    }
    return fields;
  }

  function say(s, text, bad) {
    s.result.textContent = text;
    s.result.className = bad ? "sheet-result bad" : "sheet-result";
  }

  async function confirm() {
    const s = sheet;
    if (!s || s.busy) return;
    const missing = s.inputs.find((input) => input.dataset.required && !input.value.trim());
    if (missing) {
      say(s, missing.dataset.required, true);
      missing.focus();
      return;
    }
    s.busy = true;
    // Disabling the focused button would drop focus to the page behind.
    $("sheet").focus();
    s.ok.setAttribute("disabled", "");
    s.cancel.setAttribute("disabled", "");
    // The text is fixed while the write is out: a resend must match it.
    for (const input of s.inputs) input.setAttribute(s.op === "priority" ? "disabled" : "readonly", "");
    const r = await formFor(s.f, s.op).send(OPS[s.op].path(s.f.id), fieldsFor(s.f, s.op, s.inputs));
    const out = await settle(s.f, s.op, r);
    s.busy = false;
    s.ok.removeAttribute("disabled");
    s.cancel.removeAttribute("disabled");
    if (out.done) {
      close(true);
      return;
    }
    // A lost reply keeps the text fixed for the resend; a refusal frees it.
    if (!out.retry) for (const input of s.inputs) input.removeAttribute(s.op === "priority" ? "disabled" : "readonly");
    say(s, out.text, true);
    // Disabling the button dropped focus; put it back inside the sheet.
    (s.inputs.length && !out.retry ? s.inputs[0] : s.ok).focus();
  }

  // refocus puts focus on the first of the keys that exists, else on the
  // item's buttons, else on its link: an action's button is often gone once
  // it is done, because the item no longer offers it. It reports whether any
  // was there.
  function refocus(keys, scope, id) {
    for (const key of [...keys, "acts-" + scope + "-" + id, "open-" + id]) {
      const back = document.querySelector('[data-key="' + CSS.escape(key) + '"]');
      if (back) {
        back.focus();
        if (document.activeElement === back) return true;
      }
    }
    return false;
  }

  // close ends the sheet; while a confirm is in flight it stays, so the
  // answer, or the lack of one, is shown where it was asked.
  function close(applied) {
    const s = sheet;
    if (!s || (s.busy && !applied)) return;
    sheet = null;
    if (!applied) forms.delete(slot(s.f, s.op));
    $("sheet-back").hidden = true;
    $("sheet").replaceChildren();
    // The button may be gone: a stopped task offers Resume instead. Focus
    // then goes to the item's buttons, or to its link.
    // A deleted item leaves nothing to go back to but the reply.
    if (!refocus([s.opener], s.scope, s.f.id) && applied) changes.focus();
  }

  // preview fills a sheet with what the change would do to the item as it is
  // now, as the server says it. Until it does, nothing can be confirmed; a
  // change the server would refuse never can.
  async function preview(s, list) {
    try {
      const env = await load("/api/items/" + s.f.id + "/preview?change=" + s.op);
      if (sheet !== s) return;
      list.replaceChildren(...env.data.effects.map((text) => el("li", {}, text)));
      s.ok.removeAttribute("disabled");
    } catch (err) {
      if (sheet !== s) return;
      list.replaceChildren();
      say(s, sentence("Cannot " + s.op + " it now: " + err.message), true);
    }
  }

  // open asks before sending: it names the item, its state and the effect.
  function open(f, op, opener, scope) {
    if (sheet) return;
    const spec = OPS[op];
    const what = (spec.heading || spec.text) + " " + f.id;
    const inputs = (spec.fields || []).map((field) =>
      el("input", { type: field.type || "text", id: "sheet-" + field.name, class: "sheet-input", placeholder: field.placeholder, autocomplete: "off", "aria-label": field.label,
        "data-field": field.name, "data-required": field.required || null }));
    if (op === "priority") {
      const levels = ["P0", "P1", "P2"];
      if (f.kind === "task") levels.unshift("inherit");
      const select = el("select", { class: "sheet-input", id: "sheet-priority", "aria-label": "Dispatch priority", "data-field": "priority" });
      for (const level of levels) select.append(el("option", { value: level }, level === "inherit" ? "Inherit from plan" : level));
      select.value = f.priority || (f.kind === "plan" ? "P2" : "inherit");
      inputs.push(select);
    }
    const cancel = el("button", { type: "button", class: "act", id: "sheet-cancel" }, "Cancel");
    const ok = el("button", { type: "button", class: "act primary" + (spec.danger ? " danger" : ""), id: "sheet-ok" }, spec.text);
    const result = el("p", { class: "sheet-result", role: "status" });
    const effects = spec.preview ? el("ul", { class: "sheet-effects", "aria-live": "polite" }, el("li", {}, "Reading what this will do…")) : null;
    if (effects) ok.setAttribute("disabled", "");
    cancel.addEventListener("click", () => close(false));
    ok.addEventListener("click", confirm);
    sheet = { f, op, opener, scope, inputs, ok, cancel, result, busy: false };
    $("sheet").replaceChildren(
      el("h2", { id: "sheet-title" }, what + "?"),
      el("p", { class: "sheet-item" }, el("span", { class: "id" }, f.id), " · " + f.title),
      el("p", { class: "sheet-state" }, "State: " + f.state),
      el("p", { id: "sheet-effect", class: "sheet-effect" }, spec.effect),
      effects || "",
      ...inputs.map((input) => el("label", { class: "sheet-field", for: input.id }, input.getAttribute("aria-label"), input)),
      result,
      el("div", { class: "sheet-buttons" }, cancel, ok));
    $("sheet-back").hidden = false;
    // An optional reason takes no focus: a phone's keyboard would cover the effects.
    (spec.preview ? cancel : inputs[0] || cancel).focus();
    if (effects) preview(sheet, effects);
  }

  // trap keeps Tab inside the sheet and lets Escape or a tap outside cancel.
  function trap(e) {
    if (!sheet) return;
    if (e.key === "Escape") {
      e.preventDefault();
      close(false);
      return;
    }
    if (e.key !== "Tab") return;
    const stops = [...sheet.inputs, $("sheet-cancel"), sheet.ok].filter((n) => n && !n.hasAttribute("disabled"));
    e.preventDefault();
    if (!stops.length) {
      $("sheet").focus();
      return;
    }
    const at = stops.indexOf(document.activeElement);
    const next = e.shiftKey ? (at <= 0 ? stops.length - 1 : at - 1) : (at < 0 || at === stops.length - 1 ? 0 : at + 1);
    stops[next].focus();
  }

  // Clicking text in the sheet leaves focus on the sheet, not the page.
  $("sheet").setAttribute("tabindex", "-1");
  $("sheet-back").addEventListener("keydown", trap);
  $("sheet-back").addEventListener("click", (e) => {
    if (e.target === $("sheet-back")) close(false);
  });

  return { bar, fromPlan, fromTask, fromItem };
};
