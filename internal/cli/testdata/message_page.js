"use strict";
// Boots the dashboard's real scripts in the DOM shim against a running
// `engine ui`, its every fetch reaching that server, and prints as JSON what
// the Inbox card and the thread panel render of each update named; the
// updates with a card can be named apart.
//
//   node message_page.js <dashboard base URL> <item> <update>,... [<update>,...]
const path = require("node:path");
const ui = path.join(__dirname, "..", "..", "ui");
const { boot } = require(path.join(ui, "testdata", "dom_shim.js"));

const [base, item, list, carded = list] = process.argv.slice(2);
const fetchImpl = (url, init) => fetch(new URL(url, base), init);
const storage = () => {
  const m = new Map();
  return {
    getItem: (k) => (m.has(k) ? m.get(k) : null), setItem: (k, v) => m.set(k, String(v)), removeItem: (k) => m.delete(k),
    key: (i) => [...m.keys()][i] ?? null, get length() { return m.size; },
  };
};
const navigator = { setAppBadge: async () => {}, clearAppBadge: async () => {} };

// tree is a rendered node: its tag, class, whether it is open, its text and
// its element children.
function tree(node) {
  if (!node) return null;
  return {
    tag: node.localName, class: node.className, open: node.hasAttribute("open"),
    text: node.textContent, children: node.children.map(tree),
  };
}

// until waits for cond, against a deadline: the page loads over the network.
async function until(what, cond) {
  const deadline = Date.now() + 30000;
  while (!cond()) {
    if (Date.now() > deadline) throw new Error("waiting for " + what);
    await new Promise((r) => setTimeout(r, 20));
  }
}

// rendered boots the page at hash and returns each update's node, found by
// id prefix + update, once all of them are there.
async function rendered(hash, updates, prefix, selector) {
  const p = boot(path.join(ui, "static"), hash, fetchImpl, { localStorage: storage(), navigator });
  const find = (u) => p.doc.getElementById(prefix + u);
  await until(hash, () => updates.every(find));
  return Object.fromEntries(updates.map((u) => [u, tree(find(u).querySelector(selector))]));
}

(async () => {
  const cards = await rendered("#/inbox", carded.split(","), "card-", ".card-body");
  const thread = await rendered("#/inbox?panel=" + item + "&tab=communications", list.split(","), "update-", ".message-body");
  process.stdout.write(JSON.stringify({ cards, thread }));
})().catch((err) => {
  process.stderr.write(String(err && err.stack || err) + "\n");
  process.exit(1);
});
