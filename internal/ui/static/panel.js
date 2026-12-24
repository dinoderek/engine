"use strict";
// The item side panel: descriptions, communications and task history.
// The server renders descriptions to inert HTML and projects the thread; this
// file inserts the one and builds the other as text, and owns keyboard focus.
window.engine = window.engine || {};
window.engine.panel = function (ctx) {
  const { el, label, load, keep, failed, messageParts, markdown } = window.engine.dom;
  const $ = ctx.$;
  const view = ctx.view;
  const history = window.engine.history.taskTabs($, () => { renderHead(); ctx.status(); });
  const TABS = ["description", "communications", ...window.engine.history.tabs];
  const availableTabs = () => st.shown.startsWith("t") ? TABS : TABS.slice(0, 2);
  // The operator's messages stand out by weight; the thread read names them so.
  const OPERATOR = "operator";
  const KINDS = { say: "Message", ask: "Question", reply: "Reply", acknowledged: "Acknowledged", decision: "Delegated decision", overturned: "Overturned", resolved: "Decision", ruling: "Plan ruling", "pane-answer": "Pane answer", "pane-message": "Pane message", "pane-refused": "Pane answer not accepted", "merge-approved": "Merge approved" };

  // shown is the open item's ID. item and threadEnv are envelopes in the page's
  // usual shape; thread holds the messages read so far and the cursor.
  const st = {
    shown: "", item: null, thread: null, threadEnv: null, opener: "", rendered: "",
    nodes: new Map(), badges: new Map(), update: 0, want: 0, itemSeq: 0, threadSeq: 0, statusSeq: 0,
  };

  function renderDescription() {
    const env = st.item;
    const key = JSON.stringify(env && (env.data ? env.data.description_html : env.error));
    if (key === st.rendered) return;
    st.rendered = key;
    const box = $("view-description");
    if (!env) {
      box.replaceChildren(el("p", { class: "empty" }, "Loading…"));
    } else if (!env.data) {
      box.replaceChildren(el("p", { class: "empty" }, env.error));
    } else if (!env.data.description_html) {
      box.replaceChildren(el("p", { class: "empty" }, "No description."));
    } else {
      // The server's RenderMarkdown output: only plain elements, live links
      // only to http, https and mailto, and the page's CSP forbids inline script.
      markdown(box, env.data.description_html);
    }
  }

  function renderHead() {
    const d = st.item && st.item.data;
    $("panel-ref").replaceChildren(el("span", { class: "id" }, (d && d.name) || st.shown), d ? " · " + ctx.repoName(d.repo) : "");
    $("panel-title").textContent = d ? d.title : st.item ? "Unavailable" : "Loading…";
    $("panel-state").textContent = d ? label(d.state) + (d.held ? " (held)" : "") : "";
    // An item the plan pane lists has its buttons there, not here too.
    const acts = d && !ctx.onPlan(d.id) ? ctx.control.bar(ctx.control.fromItem(d), "panel") : "";
    keep(() => $("panel-actions").replaceChildren(acts));
    const down = [st.item, st.threadEnv, history.env(view.tab)].some((e) => e && e.stale);
    const gone = st.item && !st.item.data ? st.item.error : "";
    $("panel-banner").hidden = !down && !gone;
    $("panel-banner").textContent = gone || "Control server unavailable; showing the last successful view.";
  }

  function questionText(q) {
    if (q.state === "resolved") return q.withdrawn ? "Withdrawn" : "Resolved";
    const parts = ["Open"];
    if (q.acknowledged) parts.push("acknowledged");
    if (q.replies) parts.push(q.replies + (q.replies === 1 ? " reply" : " replies"));
    return parts.join(" · ");
  }

  function messageNode(m) {
    const head = el("div", { class: "message-head" },
      el("span", { class: m.author === OPERATOR ? "author operator" : "author" }, m.author), " ",
      el("span", { class: "muted" }, (m.withdrawn ? "Withdrawn" : KINDS[m.kind] || m.kind) + (m.recipient ? " to " + m.recipient : "")), " ",
      el("time", { datetime: m.at }, new Date(m.at).toLocaleString()));
    if (m.requires_reply) {
      const badge = el("span", { class: "question" });
      st.badges.set(m.id, badge);
      head.append(" ", badge);
    }
    // A ruling cites a task's question, which is not in the plan's thread.
    if (m.reply_to && m.kind !== "ruling") {
      head.append(" ", el("a", { class: "muted", href: ctx.href(view.panel, "communications", m.reply_to) }, "in reply to update " + m.reply_to));
    }
    return el("li", { id: "update-" + m.id, class: "message kind-" + m.kind, tabindex: "-1", "data-key": "update-" + m.id },
      head, messageParts(m, "message-body", "details-" + m.id) || (m.body ? el("div", { class: "message-body" }, m.body) : null));
  }

  // renderThread adds the messages that have no node yet and refreshes the
  // question badges, leaving existing nodes, and so focus and scroll, alone.
  function renderThread() {
    const t = st.thread;
    const added = [];
    if (t) {
      for (const m of t.messages) {
        if (!st.nodes.has(m.id)) {
          const node = messageNode(m);
          st.nodes.set(m.id, node);
          $("messages").append(node);
          added.push(node);
        }
      }
      for (const [id, badge] of st.badges) {
        const q = t.questions.get(id);
        badge.textContent = q ? questionText(q) : "";
        badge.className = "question " + (q && q.state === "resolved" ? "resolved" : "open");
      }
    }
    $("thread-empty").hidden = !t || st.nodes.size > 0;
    $("more").hidden = !t || !t.more;
    const failedLoad = st.threadEnv && st.threadEnv.failed && !st.threadEnv.data;
    $("thread-note").textContent = failedLoad ? st.threadEnv.error : t ? "" : "Loading messages…";
    return added;
  }

  function applyWant() {
    const n = st.want;
    if (!n) return;
    const node = st.nodes.get(n);
    if (!node && st.thread && st.thread.more) return;
    st.want = 0;
    for (const other of st.nodes.values()) other.classList.remove("anchored");
    if (!node) {
      $("thread-note").textContent = "Update " + n + " is not a message in this thread.";
      return;
    }
    node.classList.add("anchored");
    node.scrollIntoView({ block: "nearest" });
    node.focus();
  }

  function renderTabs() {
    const available = availableTabs();
    for (const tab of TABS) {
      const on = tab === view.tab;
      const button = $("tab-" + tab);
      button.hidden = !available.includes(tab);
      button.setAttribute("aria-selected", on ? "true" : "false");
      button.setAttribute("tabindex", on ? "0" : "-1");
      $("view-" + tab).hidden = !on;
    }
  }

  function absorb(t, d) {
    for (const m of d.messages) {
      if (!t.seen.has(m.id)) {
        t.seen.add(m.id);
        t.messages.push(m);
      }
    }
    t.next = d.next;
    t.more = d.more;
  }

  // fetchThread reads the window after the cursor, or after opts.after. With
  // statusOnly it keeps the messages read so far and takes only the question
  // statuses, which is how a refresh behaves while pages remain to load.
  async function fetchThread(opts) {
    const id = st.shown;
    // A status-only refresh must not cancel a page the user asked for.
    const n = opts.statusOnly ? ++st.statusSeq : ++st.threadSeq;
    const t = st.thread;
    const after = opts.after !== undefined ? opts.after : t ? t.next : 0;
    const anchor = opts.anchor ? "&anchor=" + opts.anchor : "";
    let env;
    try {
      env = await load("/api/items/" + id + "/thread?after=" + after + anchor);
    } catch (err) {
      env = failed(st.threadEnv, err);
    }
    if (n !== (opts.statusOnly ? st.statusSeq : st.threadSeq) || id !== st.shown) return;
    st.threadEnv = env;
    if (env.data && !env.failed) {
      st.thread = st.thread || { messages: [], seen: new Set(), questions: new Map(), next: 0, more: false };
      for (const q of env.data.questions) st.thread.questions.set(q.id, q);
      if (!opts.statusOnly) absorb(st.thread, env.data);
      env.data = st.thread;
    } else if (env.failed && !env.data) {
      st.thread = null;
      st.nodes.clear();
      st.badges.clear();
      $("messages").replaceChildren();
    }
    const added = renderThread();
    renderHead();
    if (opts.more && added.length && document.activeElement === $("more")) added[0].focus();
    applyWant();
    ctx.status();
  }

  function ensureThread() {
    if (!st.shown || view.tab !== "communications") return;
    if (!st.thread) {
      fetchThread({ after: 0, anchor: st.want });
    } else if (st.want && !st.nodes.has(st.want) && st.thread.more) {
      fetchThread({ anchor: st.want });
    } else {
      applyWant();
    }
  }

  async function fetchItem() {
    const id = st.shown;
    const n = ++st.itemSeq;
    let env;
    try {
      env = await load("/api/items/" + id);
    } catch (err) {
      env = failed(st.item && st.item.data && st.item.data.id === id ? st.item : null, err);
    }
    if (n !== st.itemSeq || id !== st.shown) return;
    st.item = env;
    renderHead();
    renderDescription();
    ctx.status();
  }

  function reset() {
    st.item = st.thread = st.threadEnv = null;
    st.rendered = "";
    st.update = st.want = 0;
    st.nodes.clear();
    st.badges.clear();
    st.itemSeq++;
    st.threadSeq++;
    st.statusSeq++;
    $("messages").replaceChildren();
    $("thread-note").textContent = "";
    history.reset();
  }

  function mobileOverlay() {
    return !!(st.shown && window.matchMedia && window.matchMedia("(max-width: 800px)").matches);
  }

  function applyInert() {
    for (const id of ["bar", "inbox", "list", "pane", "sessions", "metrics"]) $(id).inert = mobileOverlay();
  }

  function restoreFocus() {
    const target = st.opener && document.querySelector('[data-key="' + CSS.escape(st.opener) + '"]');
    (target || $(view.page === "plans" ? "pane" : view.page)).focus();
  }

  // sync brings the panel in line with the page's view state: it opens,
  // closes or switches item, tab or selected update, and moves focus only when
  // the panel opens or closes or a message is selected.
  function sync() {
    const id = view.panel;
    if (id !== st.shown) {
      const was = st.shown;
      st.shown = id;
      reset();
      $("panel").hidden = !id;
      $("workspace").classList.toggle("with-panel", !!id);
      applyInert();
      if (!id) {
        restoreFocus();
        return;
      }
      renderHead();
      renderDescription();
      renderThread();
      fetchItem();
      if (!was) $("panel-title").focus();
    }
    if (!id) return;
    if (view.update !== st.update) {
      st.update = view.update;
      st.want = view.update;
    }
    renderTabs();
    ensureThread();
    history.refresh(view.tab, st.shown);
  }

  function select(tab, focus) {
    view.tab = tab;
    ctx.writeHash();
    renderTabs();
    if (focus) $("tab-" + tab).focus();
    ensureThread();
    history.refresh(view.tab, st.shown);
    renderHead();
    ctx.status();
  }

  function close() {
    view.panel = "";
    view.update = 0;
    ctx.writeHash();
    ctx.render();
    sync();
  }

  // adopt takes the open item's state, version and actions from the plan on
  // show, which holds them for the plan and for each of its tasks.
  function adopt(planEnv) {
    const d = planEnv && planEnv.data;
    const cur = st.item && st.item.data;
    if (!d || !cur || cur.id !== st.shown) return;
    let now = null;
    if (d.plan.id === st.shown) {
      now = { priority: d.priority, state: d.plan.state, version: d.version, actions: d.actions };
    } else {
      const t = d.tasks.find((x) => x.id === st.shown);
      if (t) now = { priority: t.priority, state: t.state, held: !!t.held, version: t.version, actions: t.actions };
    }
    if (!now) return;
    const { fetched, stale, error, failed: down } = planEnv;
    st.item = { data: Object.assign({}, cur, now), fetched, stale, error, failed: down };
    renderHead();
  }

  // refresh reads the open item again, except on Communications over the
  // plan on show, which adopt keeps current without a read of its own.
  function refresh() {
    if (!st.shown) return;
    if (view.tab !== "communications" || !ctx.onPlan(st.shown)) fetchItem();
    history.refresh(view.tab, st.shown, true);
    if (view.tab !== "communications") return;
    if (st.thread) fetchThread({ statusOnly: st.thread.more });
    else ensureThread();
  }

  function tabKey(e) {
    const tabs = availableTabs();
    const i = tabs.indexOf(view.tab);
    const next = { ArrowRight: (i + 1) % tabs.length, ArrowLeft: (i + tabs.length - 1) % tabs.length, Home: 0, End: tabs.length - 1 }[e.key];
    if (next === undefined) return;
    e.preventDefault();
    select(tabs[next], true);
  }

  function init() {
    $("panel-close").addEventListener("click", close);
    $("panel").addEventListener("keydown", (e) => {
      if (e.key === "Escape") {
        e.preventDefault();
        close();
      }
    });
    $("tabs").addEventListener("keydown", tabKey);
    for (const tab of TABS) $("tab-" + tab).addEventListener("click", () => select(tab, false));
    $("more").addEventListener("click", () => fetchThread({ more: true }));
    if (window.matchMedia) window.matchMedia("(max-width: 800px)").addEventListener("change", applyInert);
  }

  init();
  return {
    sync,
    refresh,
    adopt,
    head: () => { if (st.shown) renderHead(); },
    reload: () => (st.shown ? fetchItem() : Promise.resolve()),
    envs: () => [st.item, st.threadEnv, history.env(view.tab)].filter(Boolean),
    noteOpener: (key) => {
      st.opener = key;
    },
  };
};
