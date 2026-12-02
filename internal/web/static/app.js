"use strict";

const COLUMNS = [
  ["backlog", "Backlog"],
  ["in_progress", "In progress"],
  ["waiting", "Waiting"],
  ["done", "Done"],
];

const state = { tasks: [], counts: {}, meta: { jira_enabled: false }, openId: null, csrf: "", mode: "local" };

const $ = (sel, el = document) => el.querySelector(sel);

function h(tag, attrs = {}, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs)) {
    if (v == null || v === false) continue;
    if (k.startsWith("on")) el.addEventListener(k.slice(2), v);
    else if (k === "class") el.className = v;
    else el.setAttribute(k, v === true ? "" : v);
  }
  for (const c of children.flat()) {
    if (c == null || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return el;
}

async function api(method, path, body) {
  const res = await fetch("/api/v1" + path, {
    method,
    headers: { "Content-Type": "application/json", "X-Actor": "web", "X-CSRF-Token": state.csrf },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const data = await res.json().catch(() => ({}));
  if (res.status === 401) {
    window.location.href = "/login";
    throw new Error("Signed out");
  }
  if (!res.ok) {
    const err = new Error((data.error && data.error.message) || res.statusText);
    err.code = data.error && data.error.code;
    throw err;
  }
  return data;
}

function toast(msg) {
  const t = $("#toast");
  t.textContent = msg;
  t.hidden = false;
  clearTimeout(toast.timer);
  toast.timer = setTimeout(() => (t.hidden = true), 3500);
}

function fmt(ts) {
  return ts ? new Date(ts).toLocaleString() : "";
}

async function load() {
  const params = new URLSearchParams();
  const q = $("#q").value.trim();
  const project = $("#project").value;
  if (q) params.set("q", q);
  if (project) params.set("project", project);
  const data = await api("GET", "/tasks?" + params);
  state.tasks = data.tasks;
  state.counts = data.session_counts || {};
  render();
  if (!q && !project) fillProjects();
}

function fillProjects() {
  const sel = $("#project");
  const current = sel.value;
  const projects = [...new Set(state.tasks.map((t) => t.project).filter(Boolean))].sort();
  sel.replaceChildren(h("option", { value: "" }, "All projects"), ...projects.map((p) => h("option", { value: p }, p)));
  sel.value = current;
}

function render() {
  const board = $("#board");
  board.replaceChildren(
    ...COLUMNS.map(([status, label]) => {
      const tasks = state.tasks.filter((t) => t.status === status);
      const col = h("section", { class: "column", "data-status": status, "aria-label": label },
        h("h2", {}, h("span", {}, label), h("span", {}, tasks.length)),
        ...tasks.map(card));
      wireDrop(col);
      return col;
    }),
  );
}

function card(t) {
  const el = $("#tpl-card").content.firstElementChild.cloneNode(true);
  el.dataset.id = t.id;
  $(".key", el).textContent = t.key;
  const n = state.counts[t.id] || 0;
  $(".sessions", el).textContent = n ? `${n} session${n > 1 ? "s" : ""}` : "";
  $(".title", el).textContent = t.title;
  const meta = $(".meta", el);
  for (const v of [t.project, t.branch, t.jira_key]) if (v) meta.append(h("span", { class: "chip", title: v }, v));
  el.addEventListener("click", () => openTask(t.id));
  el.addEventListener("keydown", (e) => { if (e.key === "Enter") openTask(t.id); });
  el.addEventListener("dragstart", (e) => {
    e.dataTransfer.setData("text/plain", String(t.id));
    e.dataTransfer.effectAllowed = "move";
    el.classList.add("dragging");
  });
  el.addEventListener("dragend", () => el.classList.remove("dragging"));
  return el;
}

function dropIndex(col, y) {
  const cards = [...col.querySelectorAll(".card:not(.dragging)")];
  const i = cards.findIndex((c) => {
    const r = c.getBoundingClientRect();
    return y < r.top + r.height / 2;
  });
  return { cards, index: i === -1 ? cards.length : i };
}

function wireDrop(col) {
  let marker = null;
  const clear = () => { col.classList.remove("drop"); marker && marker.remove(); marker = null; };
  col.addEventListener("dragover", (e) => {
    e.preventDefault();
    col.classList.add("drop");
    const { cards, index } = dropIndex(col, e.clientY);
    marker = marker || h("div", { class: "drop-marker" });
    if (index < cards.length) col.insertBefore(marker, cards[index]);
    else col.append(marker);
  });
  col.addEventListener("dragleave", (e) => { if (!col.contains(e.relatedTarget)) clear(); });
  col.addEventListener("drop", async (e) => {
    e.preventDefault();
    const id = Number(e.dataTransfer.getData("text/plain"));
    const { cards, index } = dropIndex(col, e.clientY);
    clear();
    const pos = (el) => state.tasks.find((t) => t.id === Number(el.dataset.id)).position;
    const prev = cards[index - 1] ? pos(cards[index - 1]) : null;
    const next = cards[index] ? pos(cards[index]) : null;
    let position;
    if (prev != null && next != null) position = (prev + next) / 2;
    else if (prev != null) position = prev + 1;
    else if (next != null) position = next - 1;
    else position = 1;
    try {
      await api("POST", `/tasks/${id}/move`, { status: col.dataset.status, position });
      await load();
      if (state.openId === id) openTask(id);
    } catch (err) {
      toast(err.message);
    }
  });
}

function field(label, name, value, attrs = {}) {
  return h("label", {}, label, h("input", { name, value: value || "", ...attrs }));
}

function taskForm(t, onSubmit) {
  const form = h("form", { class: "form" },
    field("Title", "title", t.title, { required: true, maxlength: 200 }),
    h("label", {}, "Description (markdown)", h("textarea", { name: "description" }, t.description || "")),
    h("div", { class: "row" }, field("Project", "project", t.project), field("Branch", "branch", t.branch)),
    h("div", { class: "row" },
      field("Repository path", "repo_path", t.repo_path),
      field("Jira key", "jira_key", t.jira_key, { pattern: "[A-Z][A-Z0-9]+-\\d+", placeholder: "ABC-123" })),
    h("p", { class: "error", hidden: true }),
    h("div", { class: "actions" }, h("button", { class: "btn primary", type: "submit" }, t.id ? "Save" : "Create")),
  );
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    const data = Object.fromEntries(new FormData(form));
    try {
      await onSubmit(data);
    } catch (err) {
      const p = $(".error", form);
      p.textContent = err.message;
      p.hidden = false;
    }
  });
  return form;
}

function showPanel(...content) {
  $("#panel-body").replaceChildren(...content);
  $("#panel").hidden = false;
}

function closePanel() {
  $("#panel").hidden = true;
  state.openId = null;
}

function newTask() {
  state.openId = null;
  showPanel(h("h3", {}, "New task"), taskForm({}, async (data) => {
    const t = await api("POST", "/tasks", data);
    await load();
    openTask(t.id);
  }));
  $("#panel input[name=title]").focus();
}

function describeEvent(e) {
  const p = e.payload || {};
  switch (e.kind) {
    case "created": return `created in ${p.status || "backlog"}`;
    case "moved": return `moved ${p.from} → ${p.to}`;
    case "updated": return "updated " + Object.keys(p).join(", ");
    case "note": return p.text;
    case "session_linked": return `session linked: ${p.harness} ${p.session_id}${p.title ? " — " + p.title : ""}`;
    case "jira_comment_sent": return `Jira comment posted to ${p.jira_key}`;
    case "jira_comment_failed": return `Jira comment failed: ${p.error}`;
    default: return e.kind;
  }
}

async function openTask(id) {
  state.openId = id;
  let d;
  try {
    d = await api("GET", `/tasks/${id}?events=-1`);
  } catch (err) {
    toast(err.message);
    return;
  }
  const statusSel = h("select", { "aria-label": "Status" },
    ...COLUMNS.map(([v, l]) => h("option", { value: v, selected: v === d.status }, l)));
  statusSel.addEventListener("change", async () => {
    try {
      await api("POST", `/tasks/${id}/move`, { status: statusSel.value });
      await load();
      openTask(id);
    } catch (err) { toast(err.message); }
  });

  const form = taskForm(d, async (data) => {
    await api("PATCH", `/tasks/${id}`, data);
    toast("Saved");
    await load();
    openTask(id);
  });

  const note = h("textarea", { placeholder: "Add a note", "aria-label": "Note" });
  const addNote = h("button", { class: "btn", type: "button" }, "Add note");
  addNote.addEventListener("click", async () => {
    if (!note.value.trim()) return;
    try {
      await api("POST", `/tasks/${id}/notes`, { text: note.value });
      openTask(id);
    } catch (err) { toast(err.message); }
  });

  const jiraBtn = h("button", {
    class: "btn", type: "button",
    disabled: !state.meta.jira_enabled || !d.jira_key,
    title: !state.meta.jira_enabled ? "Jira is not configured on the server" : !d.jira_key ? "Set a Jira key first" : "",
  }, "Report to Jira");
  jiraBtn.addEventListener("click", async () => {
    const summary = note.value.trim();
    if (!summary) { toast("Write what was done in the note field first"); note.focus(); return; }
    try {
      await api("POST", `/tasks/${id}/jira-report`, { summary });
      note.value = "";
      toast("Comment posted to " + d.jira_key);
    } catch (err) { toast(err.message); }
    openTask(id);
  });

  showPanel(
    h("h3", {}, `${d.key} · ${d.title}`),
    h("div", { class: "actions" }, statusSel, d.closed_at ? h("span", { class: "empty" }, "closed " + fmt(d.closed_at)) : null),
    h("h4", {}, "Details"), form,
    h("h4", {}, "Sessions"),
    d.sessions.length
      ? h("ul", { class: "list" }, ...d.sessions.map((s) => h("li", {},
          h("strong", {}, s.harness), " ", s.url ? h("a", { href: s.url, target: "_blank", rel: "noopener" }, s.session_id) : s.session_id,
          s.title ? " — " + s.title : "", h("div", { class: "when" }, fmt(s.linked_at)))))
      : h("p", { class: "empty" }, "No sessions linked yet."),
    h("h4", {}, "Note / report"), note, h("div", { class: "actions" }, addNote, jiraBtn),
    h("h4", {}, "History"),
    h("ul", { class: "list" }, ...d.events.map((e) => h("li", {},
      describeEvent(e), h("div", { class: "when" }, `${fmt(e.created_at)} · ${e.actor || "unknown"}`)))),
  );
}

let searchTimer;
$("#q").addEventListener("input", () => { clearTimeout(searchTimer); searchTimer = setTimeout(load, 200); });
$("#project").addEventListener("change", load);
$("#new-task").addEventListener("click", newTask);
$("#settings").addEventListener("click", openSettings);
$("#panel-close").addEventListener("click", closePanel);
document.addEventListener("keydown", (e) => { if (e.key === "Escape") closePanel(); });
document.addEventListener("visibilitychange", () => { if (!document.hidden) load().catch(() => {}); });

async function openSettings() {
  state.openId = null;
  const body = [h("h3", {}, "Settings")];
  if (state.mode === "local") {
    body.push(h("p", { class: "empty" },
      "Local mode: no password is set, the board is reachable only from this machine. Run `ai-task-board passwd` to enable sign-in and tokens."));
    showPanel(...body);
    return;
  }
  const { tokens } = await api("GET", "/auth/tokens");
  const name = h("input", { placeholder: "Token name, e.g. claude-code", "aria-label": "Token name" });
  const scope = h("select", { "aria-label": "Scope" }, h("option", { value: "write" }, "write"), h("option", { value: "read" }, "read"));
  const out = h("pre", { class: "secret", hidden: true });
  const create = h("button", { class: "btn primary", type: "button" }, "Create token");
  create.addEventListener("click", async () => {
    try {
      const r = await api("POST", "/auth/tokens", { name: name.value, scope: scope.value });
      out.textContent = `Copy it now, it is not shown again:\n${r.token}`;
      out.hidden = false;
      openSettingsList();
    } catch (err) { toast(err.message); }
  });
  const list = h("ul", { class: "list", id: "token-list" });
  const logout = h("button", { class: "btn", type: "button" }, "Sign out");
  logout.addEventListener("click", async () => {
    await api("POST", "/auth/logout").catch(() => {});
    window.location.href = "/login";
  });
  body.push(h("h4", {}, "API tokens"), h("div", { class: "row" }, name, scope), h("div", { class: "actions" }, create), out, list,
    h("h4", {}, "Session"), h("div", { class: "actions" }, logout));
  showPanel(...body);
  renderTokens(tokens);
}

async function openSettingsList() {
  const { tokens } = await api("GET", "/auth/tokens");
  renderTokens(tokens);
}

function renderTokens(tokens) {
  const list = $("#token-list");
  if (!list) return;
  list.replaceChildren(...(tokens.length ? tokens.map((t) => {
    const revoke = h("button", { class: "btn", type: "button", disabled: !!t.revoked_at }, t.revoked_at ? "Revoked" : "Revoke");
    revoke.addEventListener("click", async () => {
      try { await api("DELETE", `/auth/tokens/${t.id}`); openSettingsList(); } catch (err) { toast(err.message); }
    });
    return h("li", {}, h("strong", {}, t.name), ` · ${t.kind} · ${t.scope}${t.runner_name ? " · " + t.runner_name : ""}`,
      h("div", { class: "when" }, `created ${fmt(t.created_at)}${t.last_used_at ? ", used " + fmt(t.last_used_at) : ""}`),
      h("div", { class: "actions" }, revoke));
  }) : [h("li", { class: "empty" }, "No tokens yet.")]));
}

(async () => {
  try {
    const me = await api("GET", "/auth/me");
    state.mode = me.mode;
    state.csrf = me.csrf_token || "";
  } catch (err) { return; }
  api("GET", "/meta").then((m) => (state.meta = m)).catch(() => {});
  load().catch((err) => toast(err.message));
})();
