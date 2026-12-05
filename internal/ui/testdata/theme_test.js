"use strict";
// Drives the real dashboard scripts through dom_shim.js and checks the theme
// control: the cycle, the stored choice, the root attribute, the browser's
// theme colour, and the fall back to the device's theme without storage.
const assert = require("node:assert/strict");
const path = require("node:path");
const { boot } = require("./dom_shim.js");

const STATIC = path.join(__dirname, "..", "static");
const KEY = "engine.theme";
const LIGHT = "#ffffff";
const DARK = "#111318ff";

// memory is a local storage that keeps what the page writes; broken throws
// on every call, as a browser does when storage is blocked.
function memory(start) {
  const m = new Map(Object.entries(start || {}));
  return { m, getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, String(v)), removeItem: (k) => m.delete(k) };
}
const broken = () => {
  const fail = () => { throw new Error("SecurityError: storage is blocked"); };
  return { getItem: fail, setItem: fail, removeItem: fail };
};

function page(localStorage) {
  const down = async () => ({ ok: false, status: 502, statusText: "x", json: async () => ({ error: "down" }) });
  const p = boot(STATIC, "#/inbox", down, { localStorage });
  const root = p.doc.documentElement;
  const metas = root.querySelectorAll("meta").filter((m) => m.getAttribute("name") === "theme-color");
  return {
    p, root,
    button: p.doc.getElementById("theme"),
    theme: () => root.getAttribute("data-theme"),
    colours: () => metas.map((m) => m.getAttribute("media") + " " + m.getAttribute("content")),
  };
}

const own = ["(prefers-color-scheme: light) " + LIGHT, "(prefers-color-scheme: dark) " + DARK];
const both = (c) => ["(prefers-color-scheme: light) " + c, "(prefers-color-scheme: dark) " + c];

const scenarios = {
  async "the control cycles system, light, dark and back, keeping each choice"() {
    const store = memory();
    const t = page(store);
    assert.equal(t.p.scripts[0], "/theme.js", "the theme applies before the other scripts");
    const seen = [];
    const look = () => seen.push([t.button.textContent, t.button.getAttribute("aria-label"), t.theme(), store.m.get(KEY) || null, t.colours()]);
    look();
    for (let i = 0; i < 3; i++) {
      t.button.click();
      look();
    }
    assert.deepEqual(seen, [
      ["System", "Theme: System", null, null, own],
      ["Light", "Theme: Light", "light", "light", both(LIGHT)],
      ["Dark", "Theme: Dark", "dark", "dark", both(DARK)],
      ["System", "Theme: System", null, null, own],
    ]);
    assert.equal(store.m.has(KEY), false, "system removes the stored choice");
  },

  async "a stored choice applies at load, and its title names the next one"() {
    const t = page(memory({ [KEY]: "dark" }));
    assert.equal(t.theme(), "dark");
    assert.equal(t.button.textContent, "Dark");
    assert.equal(t.button.getAttribute("title"), "Theme: Dark. Switch to system.");
    assert.deepEqual(t.colours(), both(DARK));
    const light = page(memory({ [KEY]: "light" }));
    assert.equal(light.theme(), "light");
    assert.equal(light.button.getAttribute("title"), "Theme: Light. Switch to dark.");
  },

  async "an unknown stored value follows the system"() {
    const t = page(memory({ [KEY]: "sepia" }));
    assert.equal(t.theme(), null);
    assert.equal(t.button.textContent, "System");
    assert.deepEqual(t.colours(), own);
  },

  async "storage that throws, or none at all, follows the system and still cycles"() {
    for (const storage of [broken(), undefined]) {
      const t = page(storage);
      assert.equal(t.theme(), null);
      assert.equal(t.button.textContent, "System");
      t.button.click();
      assert.equal(t.theme(), "light", "the choice holds for the page without storage");
      t.button.click();
      t.button.click();
      assert.equal(t.theme(), null);
    }
  },
};

(async () => {
  let failed = 0;
  for (const [name, fn] of Object.entries(scenarios)) {
    try {
      await fn();
      console.log("ok   " + name);
    } catch (err) {
      failed++;
      console.log("FAIL " + name + "\n" + (err && err.stack || err));
    }
  }
  process.exit(failed ? 1 : 0);
})();
