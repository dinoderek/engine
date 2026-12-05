"use strict";
// The theme the operator picks: system, light or dark. This file runs in
// <head>, not deferred, so a stored choice is on the root before the first
// paint. The choice lives in the browser's local storage; without storage
// the page follows the device.
window.engine = window.engine || {};
window.engine.theme = (function () {
  const KEY = "engine.theme";
  const ORDER = ["system", "light", "dark"];
  const LABELS = { system: "System", light: "Light", dark: "Dark" };
  const root = document.documentElement;
  // Each theme-color meta carries its theme's ground under its colour scheme.
  const metas = Array.from(root.querySelectorAll("meta")).filter((m) => m.getAttribute("name") === "theme-color");
  const grounds = {};
  for (const m of metas) {
    const scheme = /dark/.test(m.getAttribute("media") || "") ? "dark" : "light";
    grounds[scheme] = m.getAttribute("content");
  }
  let choice = "system";

  function stored() {
    try {
      const v = window.localStorage.getItem(KEY);
      return v === "light" || v === "dark" ? v : "system";
    } catch (_) {
      return "system";
    }
  }

  function save(v) {
    try {
      if (v === "system") window.localStorage.removeItem(KEY);
      else window.localStorage.setItem(KEY, v);
    } catch (_) {
      // Without storage the choice lasts until the page reloads.
    }
  }

  // apply sets the choice on the root and the browser's theme colour to the
  // theme in effect: the chosen one, or each scheme's own under system.
  function apply(v) {
    choice = v;
    if (v === "system") root.removeAttribute("data-theme");
    else root.setAttribute("data-theme", v);
    for (const m of metas) {
      const scheme = /dark/.test(m.getAttribute("media") || "") ? "dark" : "light";
      m.setAttribute("content", grounds[v === "system" ? scheme : v]);
    }
    label();
  }

  function label() {
    const button = document.getElementById("theme");
    if (!button) return;
    button.textContent = LABELS[choice];
    button.setAttribute("aria-label", "Theme: " + LABELS[choice]);
    button.setAttribute("title", "Theme: " + LABELS[choice] + ". Switch to " + LABELS[next()].toLowerCase() + ".");
  }

  const next = () => ORDER[(ORDER.indexOf(choice) + 1) % ORDER.length];

  // cycle moves to the next choice, keeps it and applies it.
  function cycle() {
    const v = next();
    save(v);
    apply(v);
    return v;
  }

  apply(stored());
  document.addEventListener("DOMContentLoaded", () => {
    const button = document.getElementById("theme");
    if (!button) return;
    label();
    button.addEventListener("click", cycle);
  });
  return { KEY, cycle, current: () => choice };
})();
