"use strict";
// The reply to a drop, delete, reopen or restore, at the foot of the page: the
// item itself may be gone from every list. It says what the server did to each
// item, offers to undo a drop or delete, and stays until it is dismissed or
// the next change replaces it. Values from the server are inserted as text.
window.engine = window.engine || {};
window.engine.changes = function (ctx) {
  const { el } = window.engine.dom;
  const $ = ctx.$;
  // Where a change left an item, in words: one that waits says so.
  const STANDS = { dropping: "is to be dropped", deleting: "is to be deleted" };
  let undoing = null; // the item and the action that undoes its change
  let busy = false;

  function line(c) {
    const where = STANDS[c.state] || "is " + c.state;
    return el("p", {}, el("span", { class: "id" }, c.name || c.item), " " + [where + ".", ...(c.notes || [])].join(" "));
  }

  // show puts up what the server did, data being the write's reply to f.
  function show(f, data) {
    undoing = data.undo ? { f, op: data.undo } : null;
    $("change-text").replaceChildren(...(data.changes || []).map(line));
    $("change-undo").hidden = !undoing;
    $("change").hidden = false;
  }

  function fail(text) {
    const old = $("change-text").querySelector(".bad");
    if (old) old.remove();
    $("change-text").append(el("p", { class: "bad" }, text));
  }

  async function undo() {
    if (!undoing || busy) return;
    busy = true;
    $("change-undo").setAttribute("disabled", "");
    const { f, op } = undoing;
    const why = await ctx.undo(f, op);
    busy = false;
    $("change-undo").removeAttribute("disabled");
    if (why) fail(why);
    // Undo is gone once it worked; the reply it brought keeps the focus.
    if (document.activeElement === document.body || !undoing) focus();
  }

  // focus goes to what the operator can do about the last change, if it shows.
  function focus() {
    if (!$("change").hidden) $(undoing ? "change-undo" : "change-dismiss").focus();
  }

  $("change-undo").addEventListener("click", undo);
  $("change-dismiss").addEventListener("click", () => {
    if (busy) return;
    undoing = null;
    $("change").hidden = true;
    $("change-text").replaceChildren();
  });

  return { show, focus };
};
