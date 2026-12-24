"use strict";
window.engine.decisions = function ($, status) {
  const { load, el } = window.engine.dom;
  const list = $("decision-list");
  let env, generation = 0;
  function card(d) {
    const q = d.question;
    const title = q ? q.lead || q.body : "Review ruling";
    const row = el("article", { class: "card" },
      el("div", { class: "card-head" }, "#" + d.id + " · " + (d.task || d.item) + " · " + d.author + " · " + new Date(d.at).toLocaleString()),
      el("h2", { class: "card-title" }, title),
      el("p", { class: "decision-text" }, d.body));
    const other = (q?.choices || []).filter(c => c !== d.body);
    if (d.reason) row.append(el("p", {}, d.reason));
    if (other.length) row.append(el("p", {}, "Alternatives · " + other.join(" / ")));
    if (d.undo) row.append(el("p", {}, "Undo cost · " + d.undo));
    if (d.overturn) {
      row.append(el("strong", {}, "Overturned · " + d.overturn.body));
      return row;
    }
    const form = window.engine.writes.form();
    const input = el("textarea", { class: "note", "aria-label": "New decision for " + d.id, placeholder: "New decision" });
    const button = el("button", { type: "button" }, "Overturn");
    const result = el("span", { role: "status" });
    button.onclick = async () => {
      if (!input.value.trim()) { input.focus(); return; }
      button.disabled = input.readOnly = true;
      const reply = await form.send("/api/updates/" + d.id + "/overturn", { body: input.value });
      if (reply.ok) {
        input.remove();
        button.remove();
        result.textContent = "Overturned · " + input.value;
        refresh();
      } else {
        result.textContent = reply.error;
        button.disabled = false;
        input.readOnly = !reply.status || reply.status >= 500;
      }
    };
    row.append(input, button, result);
    return row;
  }
  async function refresh() {
    const n = ++generation;
    try {
      const next = await load("/api/decisions");
      if (n !== generation) return;
      env = next;
      const data = env.data || [];
      $("decision-status").textContent = data.length ? "" : "No decisions yet.";
      if (!Array.from(list.querySelectorAll("textarea")).some(i => i.value || i === document.activeElement)) {
        list.replaceChildren(...data.map(card));
      }
    } catch (e) {
      env = { failed: true, error: e.message };
      $("decision-status").textContent = e.message;
    }
    status();
  }
  return { refresh, env: () => env };
};
