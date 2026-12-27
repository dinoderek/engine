"use strict";
// Shared helpers. Every value from the server is inserted as text, except a
// description or review report, which the server renders to inert HTML.
window.engine = window.engine || {};
window.engine.dom = (function () {
  function el(tag, attrs, ...children) {
    const node = document.createElement(tag);
    for (const [k, v] of Object.entries(attrs || {})) {
      if (v !== undefined && v !== null && v !== false) node.setAttribute(k, v);
    }
    for (const c of children) {
      if (c !== undefined && c !== null) node.append(c);
    }
    return node;
  }

  // key names the Details summary, so a re-render can give it its focus back.
  function messageParts({ lead, recommend, detail, next }, cls, key) {
    if (!lead && !recommend && !detail && !next) return null;
    return el("div", { class: cls + " message-parts" },
      lead ? el("div", {}, lead) : null,
      recommend ? el("div", { class: "recommended" }, "Recommend: ", recommend) : null,
      detail ? el("details", {}, el("summary", { "data-key": key }, "Details"), el("div", {}, detail)) : null,
      next ? el("div", {}, el("code", {}, next)) : null);
  }

  // word is a stored state in the words people use: a cancelled item's is
  // dropped.
  function word(state) {
    return state === "cancelled" ? "dropped" : state;
  }

  // label is word with a capital, its dashes as spaces; a longer status, such as a
  // refused dispatch's line, keeps its text after its first letter.
  function label(state) {
    if (!state) return "";
    state = word(state);
    const rest = /^[a-z-]+$/.test(state) ? state.slice(1).replace(/-/g, " ") : state.slice(1);
    return state.charAt(0).toUpperCase() + rest;
  }

  // mark is the shape that shows a state beside its label: the stylesheet
  // draws one per name (mark-done, mark-working, ...). It is never read out.
  function mark(name) {
    return el("span", { class: "mark mark-" + name, "aria-hidden": "true" });
  }

  async function load(url) {
    const res = await fetch(url, { headers: { Accept: "application/json" }, cache: "no-store" });
    let body = {};
    try {
      body = await res.json();
    } catch (_) {
      body = { error: "unreadable response" };
    }
    if (!res.ok) throw Object.assign(new Error(body.error || res.statusText), { status: res.status });
    return body;
  }

  // keep remembers which element had focus so a re-render can restore it.
  function keep(render) {
    const key = document.activeElement && document.activeElement.dataset.key;
    render();
    if (key) {
      const again = document.querySelector('[data-key="' + CSS.escape(key) + '"]');
      if (again) again.focus();
    }
  }

  // failed turns a load error into the envelope the page keeps: the last data
  // stays, marked stale. An unknown item keeps nothing.
  function failed(env, err) {
    if (err.status === 404) return { error: err.message, failed: true };
    return Object.assign({}, env, { error: err.message, failed: true, stale: !!(env && env.data) });
  }

  function markdown(node, html) {
    node.innerHTML = html;
    for (const pre of node.querySelectorAll("pre")) pre.setAttribute("tabindex", "0");
  }

  return { el, messageParts, word, label, mark, load, keep, failed, markdown };
})();
