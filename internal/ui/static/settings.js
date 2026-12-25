"use strict";
// The report settings form on the Now page. It sends only the settings the
// operator changed, so it never puts back one that changed elsewhere, and the
// server alone judges a value.
window.engine = window.engine || {};
window.engine.settings = function ($) {
  const { load } = window.engine.dom;
  const details = $("report-settings");
  const form = $("settings-form");
  const fields = $("settings-fields");
  const retry = $("settings-retry");
  const status = $("settings-status");
  const path = "/api/report-settings";
  const inputs = [...form.querySelectorAll("select"), ...form.querySelectorAll("input")];
  let data = null, pending = null, reading = 0, saving = false, unread = false;

  const changed = () => Object.fromEntries(inputs.filter((n) => n.value.trim() !== data[n.name]).map((n) => [n.name, n.value.trim()]));

  // fill shows next, leaving each setting the operator is editing as typed.
  function fill(next, all) {
    for (const n of inputs) if (all || !data || n.value.trim() === data[n.name]) n.value = next[n.name];
    data = next;
    form.hidden = false;
  }

  async function refresh() {
    if (!details.open || pending) return;
    const read = ++reading;
    if (!data) {
      status.textContent = "Loading settings…";
      unread = true;
    }
    try {
      const env = await load(path);
      if (read !== reading) return;
      if (unread) status.textContent = "";
      unread = false;
      fill(env.data, false);
    } catch (error) {
      if (read !== reading) return;
      status.textContent = error.message;
      unread = true; // the line is a read's until one succeeds
    }
  }

  async function save() {
    if (!pending || saving) return;
    saving = true;
    fields.disabled = true;
    retry.hidden = true;
    status.textContent = "Saving…";
    const result = await pending.write.send(path, pending.body);
    saving = false;
    if (result.status === 0 || result.status >= 500) {
      status.textContent = result.error;
      retry.hidden = false;
      retry.focus();
      return;
    }
    pending = null;
    unread = false;
    fields.disabled = false;
    if (result.ok) fill(result.data, true);
    status.textContent = result.ok ? "Settings saved." : result.error;
  }

  details.addEventListener("toggle", refresh);
  form.addEventListener("submit", (event) => {
    event.preventDefault();
    if (!data || pending) return;
    const settings = changed();
    if (!Object.keys(settings).length) {
      status.textContent = "Nothing changed.";
      return;
    }
    reading++;
    pending = { write: window.engine.writes.form(), body: { settings } };
    save();
  });
  retry.addEventListener("click", save);
  return { refresh };
};
