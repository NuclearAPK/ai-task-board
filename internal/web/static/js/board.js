// Board: columns, cards, drag-and-drop (mouse), long-press move sheet (touch),
// status tabs and swipe on phones.

import { api } from "./api.js";
import { $, h, icon, toast, elapsed, STATUSES, statusLabel, harnessChip, sheet, savedPref } from "./ui.js";

export const state = {
  tasks: [],
  counts: {},
  active: {},
  phoneStatus: savedPref("tb-phone-status") || "in_progress",
  onOpen: () => {},
};

const isPhone = () => window.matchMedia("(max-width: 767px)").matches;
const isTouch = () => window.matchMedia("(pointer: coarse)").matches;

export async function loadBoard() {
  const params = new URLSearchParams();
  const q = $("#q").value.trim();
  const project = $("#project").value;
  if (q) params.set("q", q);
  if (project) params.set("project", project);
  const board = $("#board");
  if (!state.tasks.length) board.replaceChildren(h("div", { class: "board-state" }, "Загрузка…"));
  try {
    const data = await api("GET", "/tasks?" + params);
    state.tasks = data.tasks;
    state.counts = data.session_counts || {};
    state.active = data.active_runs || {};
    render();
    if (!q && !project) fillProjects();
  } catch (err) {
    board.replaceChildren(h("div", { class: "board-state" }, "Не удалось загрузить доску: " + err.message));
  }
}

function fillProjects() {
  const sel = $("#project");
  const current = sel.value;
  const projects = [...new Set(state.tasks.map((t) => t.project).filter(Boolean))].sort();
  sel.replaceChildren(h("option", { value: "" }, "Все проекты"), ...projects.map((p) => h("option", { value: p }, p)));
  sel.value = current;
}

function visibleStatuses() {
  // The queued column appears only when it has tasks (spec §6.1).
  return STATUSES.filter(([s]) => s !== "queued" || state.tasks.some((t) => t.status === "queued"));
}

export function render() {
  const statuses = visibleStatuses();
  if (!statuses.some(([s]) => s === state.phoneStatus)) state.phoneStatus = "in_progress";
  renderTabs(statuses);
  const board = $("#board");
  if (!state.tasks.length && !$("#q").value && !$("#project").value) {
    board.replaceChildren(h("div", { class: "board-state" },
      h("p", {}, "Задач пока нет."),
      h("button", { class: "btn primary", onclick: () => state.onNew() }, "Создать первую задачу")));
    return;
  }
  board.replaceChildren(...statuses.map(([status, label]) => {
    const tasks = state.tasks.filter((t) => t.status === status);
    const col = h("section", { class: "column" + (status === state.phoneStatus ? " current" : ""), "data-status": status, "aria-label": label },
      h("h2", {}, h("span", {}, label), h("span", {}, tasks.length)),
      ...(tasks.length ? tasks.map(card) : [h("div", { class: "empty" }, "Пусто")]));
    wireDrop(col);
    return col;
  }));
}

function renderTabs(statuses) {
  const nav = $("#status-tabs");
  nav.replaceChildren(...statuses.map(([status, label]) => {
    const n = state.tasks.filter((t) => t.status === status).length;
    return h("button", {
      role: "tab", "aria-selected": String(status === state.phoneStatus),
      onclick: () => selectPhoneStatus(status),
    }, label, h("span", {}, n));
  }));
}

export function selectPhoneStatus(status) {
  state.phoneStatus = status;
  savedPref("tb-phone-status", status);
  render();
}

function card(t) {
  const run = state.active[t.id];
  const running = run && (run.state === "running" || run.state === "claimed");
  let badge = null;
  if (running) badge = h("span", { class: "pill run" }, h("span", { class: "dot pulse" }), "идёт " + elapsed(run.started_at));
  else if (run && run.state === "queued") badge = h("span", { class: "pill" }, icon("clock", 12), "ждёт runner");
  else if (t.status === "waiting") badge = h("span", { class: "pill wait" }, "ждёт ответа");
  else if (t.status === "done") badge = h("span", { class: "pill ok" }, icon("check", 12), "готово");

  const n = state.counts[t.id] || 0;
  const el = h("button", {
    class: "card" + (running ? " running" : ""), "data-id": t.id, draggable: isTouch() ? "false" : "true",
    "aria-label": `${t.key} ${t.title}, ${statusLabel(t.status)}`,
  },
  h("span", { class: "top" }, h("span", { class: "mono" }, t.key), badge),
  h("span", { class: "title" }, t.title),
  t.status === "waiting" && t.summary ? h("span", { class: "question" }, t.summary) : null,
  t.status === "done" && t.summary ? h("span", { class: "summary" }, t.summary) : null,
  h("span", { class: "meta" },
    harnessChip(run ? run.harness : t.harness),
    t.project ? h("span", { class: "chip project" }, t.project) : null,
    t.branch ? h("span", { class: "chip mono" }, t.branch) : null,
    t.jira_key ? h("span", { class: "chip mono" }, t.jira_key) : null,
    n ? h("span", { class: "chip" }, `${n} сесс.`) : null));

  el.addEventListener("click", () => { if (!el.dataset.longpress) state.onOpen(t.id); delete el.dataset.longpress; });
  el.addEventListener("keydown", (e) => arrowNav(e, el));
  el.addEventListener("dragstart", (e) => {
    e.dataTransfer.setData("text/plain", String(t.id));
    e.dataTransfer.effectAllowed = "move";
    el.classList.add("dragging");
  });
  el.addEventListener("dragend", () => el.classList.remove("dragging"));
  wireLongPress(el, t);
  return el;
}

function arrowNav(e, el) {
  const cards = [...document.querySelectorAll(".column:not([hidden]) .card")].filter((c) => c.offsetParent);
  const i = cards.indexOf(el);
  let next = null;
  if (e.key === "ArrowDown") next = cards[i + 1];
  if (e.key === "ArrowUp") next = cards[i - 1];
  if (e.key === "ArrowRight" || e.key === "ArrowLeft") {
    const col = el.closest(".column");
    const sib = e.key === "ArrowRight" ? col.nextElementSibling : col.previousElementSibling;
    next = sib && sib.querySelector(".card");
  }
  if (next) { e.preventDefault(); next.focus(); }
}

function wireLongPress(el, t) {
  let timer = null;
  const start = () => {
    timer = setTimeout(() => {
      el.dataset.longpress = "1";
      if (navigator.vibrate) navigator.vibrate(15);
      moveSheet(t);
    }, 500);
  };
  const cancel = () => clearTimeout(timer);
  el.addEventListener("touchstart", start, { passive: true });
  el.addEventListener("touchend", cancel);
  el.addEventListener("touchmove", cancel, { passive: true });
  el.addEventListener("contextmenu", (e) => { if (isTouch()) e.preventDefault(); });
}

/** moveSheet: "Move to…" for touch devices (AC-C7). */
export function moveSheet(t) {
  const summary = h("textarea", { class: "input", placeholder: "Что сделано или чего ждём…", "aria-label": "Итог" });
  let close;
  const pick = async (status) => {
    try {
      await moveTask(t.id, status, undefined, summary.value);
      close();
    } catch (err) { toast(err.message); }
  };
  close = sheet([
    h("div", { class: "when" }, h("span", { class: "mono" }, t.key), " · ", t.title),
    h("h2", {}, "Переместить в…"),
    ...STATUSES.filter(([s]) => s !== "queued").map(([s, label]) =>
      h("button", { class: "opt", "aria-current": String(s === t.status), onclick: () => pick(s) },
        label, s === t.status ? h("span", { class: "now" }, "сейчас") : null)),
    h("label", { class: "field" }, "Итог (для «Ждёт» и «Готово»)", summary),
    h("button", { class: "btn", onclick: () => close() }, "Отмена"),
  ]);
}

export async function moveTask(id, status, position, summary) {
  const body = { status };
  if (position !== undefined) body.position = position;
  if (summary && summary.trim()) body.summary = summary.trim();
  await api("POST", `/tasks/${id}/move`, body);
  await loadBoard();
}

function dropIndex(col, y) {
  const cards = [...col.querySelectorAll(".card:not(.dragging)")];
  const i = cards.findIndex((c) => { const r = c.getBoundingClientRect(); return y < r.top + r.height / 2; });
  return { cards, index: i === -1 ? cards.length : i };
}

function wireDrop(col) {
  let marker = null;
  const clear = () => { col.classList.remove("drop"); if (marker) marker.remove(); marker = null; };
  col.addEventListener("dragover", (e) => {
    e.preventDefault();
    col.classList.add("drop");
    const { cards, index } = dropIndex(col, e.clientY);
    marker = marker || h("div", { class: "drop-marker" });
    if (index < cards.length) col.insertBefore(marker, cards[index]); else col.append(marker);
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
    let position = 1;
    if (prev != null && next != null) position = (prev + next) / 2;
    else if (prev != null) position = prev + 1;
    else if (next != null) position = next - 1;
    try {
      await moveTask(id, col.dataset.status, position);
    } catch (err) { toast(err.message); }
  });
}

/** wireSwipe switches status columns with a horizontal swipe on phones. */
export function wireSwipe() {
  let x0 = null, y0 = null;
  const board = $("#board");
  board.addEventListener("touchstart", (e) => { x0 = e.touches[0].clientX; y0 = e.touches[0].clientY; }, { passive: true });
  board.addEventListener("touchend", (e) => {
    if (x0 == null || !isPhone()) return;
    const dx = e.changedTouches[0].clientX - x0;
    const dy = e.changedTouches[0].clientY - y0;
    x0 = null;
    if (Math.abs(dx) < 60 || Math.abs(dy) > Math.abs(dx)) return;
    const list = visibleStatuses().map(([s]) => s);
    const i = list.indexOf(state.phoneStatus) + (dx < 0 ? 1 : -1);
    if (i >= 0 && i < list.length) selectPhoneStatus(list[i]);
  });
}
