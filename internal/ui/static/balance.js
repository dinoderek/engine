"use strict";
window.engine = window.engine || {};
window.engine.balance = function ($) {
  const { el, load } = window.engine.dom;
  const details = $("backend-balance");
  const form = $("balance-form");
  const fields = $("balance-fields");
  const mode = $("balance-mode");
  const hours = $("balance-hours");
  const retry = $("balance-retry");
  const status = $("balance-status");
  const path = "/api/balance";
  let data, shown, pending;
  let inputs = new Map();
  let dirty = false;
  let reading = null;
  let saving = false;

  function text(weights) {
    return Object.entries(weights).map(([name, weight]) => name + " " + weight).join(", ");
  }

  function fillWeights() {
    const timed = mode.value === "temporary";
    $("balance-duration").hidden = hours.disabled = !timed;
    const weights = timed ? data.temporary?.weights || data.effective : data.fixed;
    inputs = new Map(data.backends.map((name) => [name, el("input", {
      type: "text", inputmode: "numeric", pattern: "[0-9]+", required: true, value: weights[name] ?? "0",
    })]));
    $("balance-weights").replaceChildren(...Array.from(inputs, ([name, input]) => el("label", {}, name, input)));
  }

  function summarize(next) {
    shown = next;
    const { fixed, fixed_source: source, temporary, effective, effective_source: active } = next;
    const why = (unavailable) => unavailable ? " (" + unavailable + ")" : "";
    const end = temporary && new Date(temporary.expires_at).toLocaleString();
    const layer = temporary ? " | Temporary · " + text(temporary.weights) + " until " + end : " | No temporary override";
    const fallback = temporary ? active !== "temporary" : source === "server" && active !== "fixed";
    $("balance-summary").textContent = "Fixed (" + source + ") · " + text(fixed) + why(next.fixed_unavailable) +
      layer + why(next.temporary_unavailable) + (fallback ? " | In use (" + active + ") · " + text(effective) : "");
    $("balance-clear").disabled = !temporary;
    $("balance-reset").disabled = source !== "server";
  }

  function render(next) {
    data = next;
    summarize(next);
    fillWeights();
    form.hidden = false;
  }

  async function refresh() {
    if (!details.open || pending || reading) return;
    const read = Symbol();
    reading = read;
    if (!data) status.textContent = "Loading balance…";
    try {
      const env = await load(path);
      if (reading !== read) return;
      if (dirty) {
        summarize(env.data);
      } else {
        if (JSON.stringify(data) !== JSON.stringify(env.data)) render(env.data);
        status.textContent = "";
      }
    } catch (error) {
      if (reading === read) status.textContent = error.message;
    } finally {
      if (reading === read) reading = null;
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
    fields.disabled = false;
    if (result.ok) {
      dirty = false;
      render(result.data);
      status.textContent = "Balance saved.";
    } else if (result.status === 409) {
      dirty = false;
      await refresh();
      status.textContent = result.error;
    } else {
      status.textContent = result.error;
    }
  }

  function change(balance) {
    if (!data || pending) return;
    reading = null;
    const version = balance.mode === "clear" || balance.mode === "reset" ? shown.version : data.version;
    pending = { write: window.engine.writes.form(), body: { version, balance } };
    save();
  }

  details.addEventListener("toggle", () => refresh());
  mode.addEventListener("change", () => { dirty = true; fillWeights(); });
  form.addEventListener("input", () => { dirty = true; });
  form.addEventListener("submit", (event) => {
    event.preventDefault();
    const weights = Object.fromEntries(Array.from(inputs, ([name, input]) => [name, input.value.replace(/^0+(?=[0-9])/, "")]));
    change({ mode: mode.value, weights, hours: hours.disabled ? 0 : Number(hours.value) });
  });
  $("balance-clear").addEventListener("click", () => change({ mode: "clear" }));
  $("balance-reset").addEventListener("click", () => change({ mode: "reset" }));
  retry.addEventListener("click", save);
  return { refresh };
};
