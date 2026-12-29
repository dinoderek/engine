"use strict";
// A plan in plan delivery's facts on the plan pane: its branch, how far its
// tasks have landed, where it waits and the validation it ran, as the server
// derives them for the CLI too. Every value is inserted as text.
window.engine = window.engine || {};
window.engine.delivery = (function () {
  const { el } = window.engine.dom;
  const WAITS = {
    "uncreated-branch": "Branch not created yet",
    "missing-branch": "Branch missing from origin",
    "moved-branch": "Branch moved outside engine",
    "integration-queue": "In the integration queue",
    refresh: "Refreshing on a new tip",
    "final-turn": "Finalisation turn held by",
    "full-gate": "Awaiting acceptance validation",
    merge: "Awaiting merge",
    consumers: "Awaited by",
  };
  const LANDED = { integrated: "Integrated", delivered: "Delivered", "no-change": "No change" };

  // duration is seconds as hours and minutes, or minutes and seconds.
  function duration(s) {
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    const sec = s % 60;
    if (h) return h + "h " + m + "m";
    if (m) return m + "m" + (sec ? " " + sec + "s" : "");
    return sec + "s";
  }

  function gates(n, word) {
    return n.count + " " + word + (n.count === 1 ? " gate" : " gates") + " (" + duration(n.seconds) + ")";
  }

  // waitText names a wait, the item outside the plan it concerns, and the
  // plan's own task in brackets.
  function waitText(w) {
    if (w.reason === "final-turn" && !w.item) return "Waiting for the finalisation turn" + (w.task ? " (" + (w.task_name || w.task) + ")" : "");
    return (WAITS[w.reason] || w.reason) + (w.item ? " " + (w.item_name || w.item) : "") + (w.task ? " (" + (w.task_name || w.task) + ")" : "");
  }

  function sha(s) {
    return s ? el("code", { title: s }, s.slice(0, 12)) : "—";
  }

  function row(term, ...value) {
    return el("div", {}, el("dt", {}, term), el("dd", {}, ...value));
  }

  // block is the plan's delivery facts, or null in task delivery.
  function block(p) {
    if (!p) return null;
    const waits = p.waiting && p.waiting.length ? el("ul", { class: "waiting" }, ...p.waiting.map((w) => el("li", {}, waitText(w)))) : "Nothing";
    return el("dl", { class: "delivery", "aria-label": "Plan delivery" },
      row("Mode", "Plan delivery"),
      row("Branch", el("code", {}, p.branch)),
      row("Base", sha(p.base)),
      row("Tip", sha(p.tip)),
      row("Progress", p.integrated + " integrated · " + p.delivered + " delivered · " + (p.no_change ? p.no_change + " without a change · " : "") + p.tasks + " tasks"),
      ...(p.turn ? [row("Finalisation", p.turn)] : []),
      row("Waiting", waits),
      row("Validation", gates(p.validation.focused, "focused") + " · " + gates(p.validation.full, "full")));
  }

  // taskNote is how far a task of the plan has landed and where it waits.
  function taskNote(t) {
    const wait = t.delivery_wait === "final-turn" ? "Waiting for the finalisation turn" : WAITS[t.delivery_wait] || t.delivery_wait;
    return [LANDED[t.landed], wait].filter(Boolean).join(" · ");
  }

  return { block, taskNote, duration };
})();
