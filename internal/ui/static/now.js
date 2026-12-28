"use strict";
window.engine = window.engine || {};
window.engine.now = function (o) {
  const { el, word, mark, keep, load, failed, grouped } = window.engine.dom;
  const { moment, lasted } = window.engine.slots;
  const list = (rows) => el("ul", { class: "progress-list" }, ...rows);
  const muted = (text) => el("span", { class: "muted" }, text);
  const expanded = new Set();
  let env, seq = 0;

  function link(id, title, key) {
    const a = el("a", { class: "id", href: o.link(id), "data-key": key }, title || id);
    a.addEventListener("click", () => o.noteOpener(key));
    return a;
  }

  function quota(q) {
    const m = q.minutes;
    const length = !m ? "" : m === 10080 ? " weekly" : m % 1440 === 0 ? " " + m / 1440 + "-day" :
      m % 60 === 0 ? " " + m / 60 + "-hour" : " " + m + "-minute";
    return q.harness + length + " " + Math.round(q.used) + "%";
  }

  function capacity(h) {
    const parts = [];
    if (h.paused) parts.push(h.pause_subscriptions_only ? "Subscriptions paused" : "Paused");
    if (h.upgrade_hold) parts.push("Upgrade hold");
    if (h.quiet_hold) parts.push("Held quiet for " + h.quiet_hold.by + " until " + moment(h.quiet_hold.until));
    if (h.unreachable) return [...parts, "Unreachable — " + h.unreachable];
    parts.push((h.slots - h.free_slots) + " of " + h.slots + " busy, " + h.free_slots + " free",
      "Heavy " + h.heavy_busy + " of " + h.heavy_slots + " busy, " + h.free_heavy_slots + " free");
    for (const [name, why] of Object.entries(h.unlaunchable || {})) parts.push("Cannot launch " + name + " — " + why);
    if (h.free_slots && !h.broken && !h.paused && !h.upgrade_hold && !h.quiet_hold && !h.unready) parts.push(h.free_heavy_slots ? "Light or heavy work" : "Light work only");
    if (h.unready) parts.push("Unready — " + h.unready);
    if (h.runs_error) parts.push("Runs unavailable — " + h.runs_error);
    if (h.signed_out) parts.push("Signed out — " + h.signed_out.join(", "));
    if (h.limited) parts.push("Limited — " + h.limited.join(", "));
    for (const r of h.readiness || []) if (r.state !== "ready") parts.push(r.repo + " " + r.state + " " + (r.detail || ""));
    if (h.idle && h.idle.detail) parts.push(h.idle.detail);
    for (const [name, count] of Object.entries(h.sessions || {})) parts.push(name + " × " + count);
    return parts;
  }

  function host(h) {
    const log = el("details", {}, el("summary", { "data-key": "log-" + h.name }, "Host log"),
      h.log ? list(h.log.map((u) => el("li", {}, muted(moment(u.at)), " ", u.summary))) : muted("No entries"));
    log.open = expanded.has(h.name);
    log.addEventListener("toggle", () => log.open ? expanded.add(h.name) : expanded.delete(h.name));
    return el("li", {}, el("h3", {}, h.name), capacity(h).join(" · "),
      h.quota ? el("div", {}, "Quota · " + h.quota.map(quota).join(" · ")) : null, log);
  }

  const initiative = (i, key) => el("a", { href: o.initiative(i.id), "data-key": key }, i.title || i.name);

  function render(r) {
    const ago = (at) => lasted(Math.max(0, Date.parse(r.at) - Date.parse(at)));
    const task = (s) => el("li", {}, mark(s.observed), link(s.id, s.id, "now-" + s.id), " " + s.title,
      el("div", {}, [s.host, s.harness, ago(s.started), word(s.state), s.observed].join(" · ")),
      s.step ? el("div", {}, s.step.summary, muted(" (" + ago(s.step.at) + " ago)")) : muted("No step"));
    const plan = (p) => el("li", {}, el("h3", {}, link(p.id, p.name, "running-" + p.id), " · " + p.done + " of " + p.total + (p.integrated ? " (" + p.integrated + " on plan branch only)" : "") + " · " + p.title),
      list(p.sessions.map(task)));
    const stuck = r.stuck || [], waiting = r.waiting || [];
    const usable = r.next.length ? r.next[0].usable : null;
    const capacity = usable === null ? "" : " · " + usable + (usable === 1 ? " slot" : " slots") + " the next task can use";
    keep(() => o.$("now-results").replaceChildren(
      el("p", { class: "progress-total" }, r.sessions + (r.sessions === 1 ? " session" : " sessions") + " running" + capacity + " · " + stuck.length + " stuck" + (waiting.length ? " · " + waiting.length + " waiting for you" : "")),
      list(stuck.map((s) => el("li", {}, mark("blocked"), link(s.item, s.name, "stuck-" + s.id),
        " " + s.title + " — " + s.text, muted(" (" + ago(s.since) + ")"), s.next ? el("div", {}, el("code", {}, s.next)) : null))),
      ...(waiting.length ? [el("h2", {}, "Waiting for you"), list(waiting.map((w) => el("li", {}, mark("waiting"), initiative(w.initiative, "waiting-" + w.initiative.id + w.kind),
        " — " + w.text, muted(" (" + ago(w.since) + ")"), el("div", {}, el("code", {}, w.next)))))] : []),
      el("h2", {}, "Slots"), muted(r.hosts_at ? "Hosts read " + moment(r.hosts_at) : "Hosts not read yet"), list(r.hosts.map(host)),
      el("h2", {}, "Running"), r.running.length ? list(grouped(r.running, plan, (i, plans) => el("li", {}, el("h3", {}, "Initiative ", initiative(i, "now-" + i.id)), list(plans)))) : muted("None"),
      el("h2", {}, "Next"), r.next.length ? el("ol", {}, ...r.next.map((n) => el("li", {}, mark("ready"), link(n.id, n.id, "next-" + n.id),
        " " + n.title, el("div", {}, n.reason)))) : muted("None"), muted(r.more ? "and " + r.more + " more" : "")));
  }

  async function refresh() {
    const n = ++seq;
    let next;
    try {
      next = await load("/api/status");
    } catch (err) {
      next = failed(env, new Error(err.message));
    }
    if (n !== seq) return;
    env = next;
    o.$("now-note").textContent = env.error ? (env.stale ? "Stale: " : "Report unavailable: ") + env.error : "";
    if (env.data && !env.stale) render(env.data);
    o.changed();
  }
  return { refresh, env: () => env };
};
