// Task panel: header, Conversation / Details / History tabs, reply box,
// live updates over SSE.

import { api, stream, sessionMode } from "./api.js";
import { markdown } from "./md.js";
import { $, h, icon, toast, announce, fmtTime, elapsed, STATUSES, statusLabel, HARNESSES, harnessChip } from "./ui.js";
import { loadBoard } from "./board.js";

const cur = { id: null, tab: "conversation", task: null, runs: [], events: {}, closeStream: null, lastFocus: null, timer: null };

const panel = () => $("#panel");
const isPhone = () => window.matchMedia("(max-width: 767px)").matches;

export function closePanel() {
  if (cur.closeStream) cur.closeStream();
  clearInterval(cur.timer);
  Object.assign(cur, { id: null, task: null, runs: [], events: {}, closeStream: null });
  panel().hidden = true;
  $("#overlay").hidden = true;
  if (cur.lastFocus) cur.lastFocus.focus();
}

export async function openTask(id, tab) {
  if (cur.id !== id) {
    if (cur.closeStream) cur.closeStream();
    cur.lastFocus = document.activeElement;
    Object.assign(cur, { id, tab: tab || "conversation", task: null, runs: [], events: {} });
  } else if (tab) cur.tab = tab;
  showPanel();
  panel().replaceChildren(h("div", { class: "empty-state" }, "Загрузка…"));
  try {
    const d = await api("GET", `/tasks/${id}?events=-1`);
    const { runs } = await api("GET", `/tasks/${id}/runs`);
    cur.task = d;
    cur.runs = runs;
    cur.detail = d;
    await Promise.all(runs.map(async (r) => {
      const { events } = await api("GET", `/runs/${r.id}/events`);
      cur.events[r.id] = events;
    }));
  } catch (err) {
    panel().replaceChildren(h("div", { class: "empty-state" }, "Не удалось открыть задачу: " + err.message));
    return;
  }
  renderPanel();
  startStream();
}

function showPanel() {
  panel().hidden = false;
  $("#overlay").hidden = false;
}

function startStream() {
  if (cur.closeStream) cur.closeStream();
  const id = cur.id;
  cur.closeStream = stream(id, {
    task: ({ task, runs }) => {
      if (cur.id !== id) return;
      const changed = JSON.stringify(runs.map((r) => [r.id, r.state])) !== JSON.stringify(cur.runs.map((r) => [r.id, r.state]));
      cur.task = { ...cur.task, ...task };
      cur.runs = runs;
      renderHeader();
      if (changed && cur.tab === "conversation") renderBody();
      loadBoard();
    },
    event: (ev) => {
      if (cur.id !== id) return;
      const list = cur.events[ev.run_id] || (cur.events[ev.run_id] = []);
      if (list.some((x) => x.seq === ev.seq)) return;
      list.push(ev);
      if (ev.kind === "agent_text") announce("Агент: " + String(ev.payload && ev.payload.text || "").slice(0, 140));
      if (cur.tab === "conversation") appendToFeed(ev);
    },
  });
  clearInterval(cur.timer);
  cur.timer = setInterval(() => { const t = $("#run-timer"); if (t) t.textContent = elapsed(t.dataset.since); }, 1000);
}

const activeRun = () => cur.runs.find((r) => ["queued", "claimed", "running"].includes(r.state));

function renderPanel() {
  panel().replaceChildren(h("div", { class: "panel-head", id: "panel-head" }), h("div", { id: "panel-main", class: "contents" }));
  panel().setAttribute("aria-label", `Задача ${cur.task.key}`);
  renderHeader();
  renderBody();
  const close = $("#panel-close");
  if (close) close.focus();
}

function statusPill() {
  const run = activeRun();
  const t = cur.task;
  if (run && (run.state === "running" || run.state === "claimed")) {
    const since = run.started_at || run.created_at;
    return h("span", { class: "pill run" }, h("span", { class: "dot pulse" }), "В работе · ", run.runner_name || "runner", " · ",
      h("span", { id: "run-timer", "data-since": since }, elapsed(since)));
  }
  if (run) return h("span", { class: "pill" }, icon("clock", 12), "В очереди · ждёт runner");
  const cls = t.status === "waiting" ? "pill wait" : t.status === "done" ? "pill ok" : "pill";
  return h("span", { class: cls }, statusLabel(t.status));
}

function renderHeader() {
  const head = $("#panel-head");
  if (!head || !cur.task) return;
  const t = cur.task;
  const run = activeRun();
  const tabs = [["conversation", "Переписка"], ["details", "Детали"], ["history", "История"]];
  head.replaceChildren(
    h("div", { class: "bar" },
      h("button", { class: "btn icon back-btn", id: "panel-close", "aria-label": isPhone() ? "Назад к доске" : "Закрыть", onclick: closePanel }, icon(isPhone() ? "back" : "close", 18)),
      h("span", { class: "mono when" }, t.key),
      statusPill(),
      h("div", { class: "spacer" }),
      run ? h("button", { class: "btn danger", onclick: stopRun }, icon("stop", 14), "Остановить") : null),
    h("h1", {}, t.title),
    h("div", { class: "chips" },
      harnessChip(t.harness),
      t.branch ? h("span", { class: "chip mono" }, t.branch) : null,
      t.base_branch ? h("span", { class: "chip mono" }, "← " + t.base_branch) : null,
      t.project ? h("span", { class: "chip project" }, t.project) : null,
      t.jira_key ? h("span", { class: "chip mono" }, t.jira_key) : null,
      t.harness ? h("span", { class: "chip" }, `лимит ${t.max_minutes || 30} мин`) : null),
    h("div", { class: "tabs", role: "tablist" }, ...tabs.map(([k, label]) =>
      h("button", { role: "tab", "aria-selected": String(cur.tab === k), onclick: () => { cur.tab = k; renderHeader(); renderBody(); } }, label))));
}

function renderBody() {
  const main = $("#panel-main");
  if (!main) return;
  if (cur.tab === "details") main.replaceChildren(detailsView());
  else if (cur.tab === "history") main.replaceChildren(historyView());
  else main.replaceChildren(...conversationView());
}

async function stopRun() {
  try { await api("POST", `/tasks/${cur.id}/stop`); toast("Остановка запрошена"); } catch (err) { toast(err.message); }
}

// ---- Conversation ----

function conversationView() {
  const feed = h("div", { class: "feed", id: "feed" });
  const body = h("div", { class: "panel-body", id: "feed-body" }, feed);
  if (!cur.runs.length) {
    feed.append(h("div", { class: "empty-state" },
      cur.task.harness
        ? "Агент ещё не запускался. Напишите задание ниже и отправьте."
        : "У задачи нет harness. Выберите его во вкладке «Детали», чтобы поручить задачу агенту."));
  }
  for (const run of cur.runs) feed.append(...runBlocks(run));
  feed.append(h("div", { id: "feed-tail" }, tail()));
  const out = [body];
  if (cur.task.harness) out.push(replyForm());
  requestAnimationFrame(() => { body.scrollTop = body.scrollHeight; });
  return out;
}

function tail() {
  const run = activeRun();
  if (!run) return null;
  if (run.state === "queued") return h("div", { class: "typing" }, icon("clock", 12), "ждём свободный runner…");
  return h("div", { class: "typing" }, h("span", { class: "dot pulse" }), `${run.harness} работает…`);
}

function runBlocks(run) {
  const out = [];
  if (run.kind === "switch") {
    out.push(h("div", { class: "divider" }, icon("swap", 14), ` переход на ${run.harness} · передача дел ${run.prompt ? run.prompt.length.toLocaleString() : 0} симв. `,
      h("button", { class: "linklike", onclick: () => showHandoff(run) }, "показать")));
  }
  if (run.kind === "handoff_note") {
    out.push(h("div", { class: "divider" }, `${run.harness} пишет записку для передачи дел`));
  } else if (run.message) {
    out.push(h("div", { class: "msg user" }, run.message));
  }
  out.push(h("div", { class: "who" }, harnessChip(run.harness), `запуск ${run.id}`));
  const box = h("div", { class: "contents", "data-run": run.id });
  const tools = {};
  for (const ev of cur.events[run.id] || []) renderEvent(box, ev, tools);
  out.push(box);
  if (run.state === "done" || run.state === "waiting" || run.state === "failed" || run.state === "stopped") out.push(resultBlock(run));
  return out;
}

const toolMaps = new WeakMap();

function renderEvent(box, ev, tools) {
  const p = ev.payload || {};
  if (!toolMaps.has(box)) toolMaps.set(box, tools || {});
  const map = toolMaps.get(box);
  switch (ev.kind) {
    case "agent_text":
      box.append(h("div", { class: "msg agent md", html: markdown(p.text) }));
      break;
    case "tool_call": {
      const st = h("span", {}, "…");
      const out = h("pre", {}, p.input || "");
      const d = h("details", { class: "tool" },
        h("summary", {}, icon("chevron", 14), h("span", { class: "name" }, p.tool || "tool"), h("span", { class: "arg" }, oneLine(p.input)), st),
        out);
      if (p.id) map[p.id] = { st, out, input: p.input };
      box.append(d);
      break;
    }
    case "tool_result": {
      const t = p.id && map[p.id];
      const err = p.is_error === true;
      if (t) {
        t.st.className = err ? "st-err" : "st-ok";
        t.st.textContent = err ? "ошибка" : "ok";
        t.out.textContent = (t.input ? t.input + "\n\n" : "") + (p.output || "");
      }
      break;
    }
    case "file_change":
      box.append(h("div", { class: "file" }, "изменён ", p.path || ""));
      break;
    case "error":
      box.append(h("div", { class: "err-line" }, p.message || "ошибка"));
      break;
    default:
      break;
  }
}

function appendToFeed(ev) {
  const box = document.querySelector(`[data-run="${ev.run_id}"]`);
  if (!box) { renderBody(); return; }
  const body = $("#feed-body");
  const atBottom = body && body.scrollHeight - body.scrollTop - body.clientHeight < 80;
  renderEvent(box, ev);
  if (body && atBottom) body.scrollTop = body.scrollHeight;
}

function oneLine(s) {
  return String(s || "").replace(/\s+/g, " ").slice(0, 120);
}

function resultBlock(run) {
  const label = { done: "ИТОГ · ГОТОВО", waiting: "ВОПРОС АГЕНТА", failed: "ЗАПУСК НЕ УДАЛСЯ", stopped: "ОСТАНОВЛЕНО" }[run.state];
  const cls = { done: "result", waiting: "result wait", failed: "result fail", stopped: "result fail" }[run.state];
  const text = run.summary || run.reason || "";
  const extra = run.cost_usd != null ? ` · ≈ $${run.cost_usd.toFixed(2)}` : "";
  return h("div", { class: cls }, h("div", { class: "label" }, label + extra), h("div", { class: "md", html: markdown(text) }));
}

function showHandoff(run) {
  const body = $("#feed-body");
  body.prepend(h("div", { class: "handoff", tabindex: "0", "aria-label": "Текст передачи дел" }, run.prompt || ""));
  body.scrollTop = 0;
}

function replyForm() {
  const t = cur.task;
  const text = h("textarea", { "aria-label": "Сообщение агенту", placeholder: cur.runs.length ? "Ответить агенту или дать новое задание…" : "Задание для агента…" });
  const harness = h("select", { "aria-label": "Harness" }, ...HARNESSES.map((x) => h("option", { value: x, selected: x === t.harness }, x === t.harness ? `${x} (текущий)` : x)));
  const fresh = h("input", { type: "checkbox" });
  const graceful = h("input", { type: "checkbox", checked: true });
  const previous = h("input", { type: "checkbox" });
  const switchOpts = h("span", { class: "contents" },
    h("label", { class: "check" }, graceful, "Мягкое переключение"),
    h("label", { class: "check" }, previous, "Вернуться к прежней сессии"));
  const updateOpts = () => { switchOpts.hidden = harness.value === t.harness; };
  harness.addEventListener("change", updateOpts);
  updateOpts();
  const send = h("button", { class: "btn primary", type: "submit" }, icon("send", 14), cur.runs.length ? "Отправить" : "Запустить");
  const form = h("form", { class: "reply" },
    text,
    h("div", { class: "opts" },
      h("label", { class: "check" }, "Harness ", harness),
      h("label", { class: "check" }, fresh, "Новая сессия"),
      switchOpts,
      h("div", { class: "spacer" }),
      send));
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    send.disabled = true;
    try {
      if (harness.value !== t.harness) {
        await api("POST", `/tasks/${cur.id}/switch`, { harness: harness.value, message: text.value, graceful: graceful.checked, resume_previous: previous.checked });
      } else {
        await api("POST", `/tasks/${cur.id}/run`, { message: text.value, new_session: fresh.checked });
      }
      text.value = "";
      await openTask(cur.id, "conversation");
      loadBoard();
    } catch (err) {
      toast(err.message);
    } finally {
      send.disabled = false;
    }
  });
  text.addEventListener("keydown", (e) => { if (e.key === "Enter" && (e.ctrlKey || e.metaKey)) form.requestSubmit(); });
  return form;
}

// ---- Details ----

function field(label, input) {
  return h("label", { class: "field" }, label, input);
}

function detailsView() {
  const t = cur.task;
  const inp = (name, value, attrs = {}) => h("input", { name, value: value ?? "", class: "input", ...attrs });
  const form = h("form", { class: "panel-body form-body" },
    field("Название", inp("title", t.title, { required: true, maxlength: 200 })),
    field("Описание (markdown)", h("textarea", { name: "description", class: "input" }, t.description || "")),
    h("div", { class: "row" }, field("Проект", inp("project", t.project)), field("Ключ Jira", inp("jira_key", t.jira_key, { placeholder: "ABC-123", pattern: "[A-Z][A-Z0-9]+-\\d+" }))),
    field("Путь репозитория", inp("repo_path", t.repo_path, { placeholder: "C:/Sources/my-repo" })),
    h("h3", {}, "Запуск агентом"),
    h("div", { class: "row" },
      field("Harness", h("select", { name: "harness", class: "input" }, h("option", { value: "" }, "— вручную —"),
        ...HARNESSES.map((x) => h("option", { value: x, selected: x === t.harness }, x)))),
      field("Runner (необязательно)", inp("runner", t.runner))),
    h("div", { class: "row" }, field("Базовая ветка", inp("base_branch", t.base_branch, { placeholder: "по умолчанию" })), field("Модель", inp("model", t.model))),
    h("div", { class: "row" },
      field("Лимит, минут", inp("max_minutes", t.max_minutes || 30, { type: "number", min: 1, max: 1440 })),
      field("Лимит, $ (только claude-code)", inp("max_budget_usd", t.max_budget_usd ?? "", { type: "number", min: 0, step: "0.5" }))),
    h("p", { class: "error", hidden: true }),
    h("div", {}, h("button", { class: "btn primary", type: "submit" }, "Сохранить")));
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    const d = Object.fromEntries(new FormData(form));
    try {
      await api("PATCH", `/tasks/${cur.id}`, { title: d.title, description: d.description, project: d.project, jira_key: d.jira_key, repo_path: d.repo_path });
      const rs = { runner: d.runner, base_branch: d.base_branch, model: d.model, max_minutes: Number(d.max_minutes) || 30, max_budget_usd: Number(d.max_budget_usd) || 0 };
      if (d.harness) rs.harness = d.harness;
      await api("PATCH", `/tasks/${cur.id}/run-settings`, rs);
      toast("Сохранено");
      await openTask(cur.id, "details");
      loadBoard();
    } catch (err) {
      const p = form.querySelector(".error");
      p.textContent = err.message;
      p.hidden = false;
    }
  });
  return form;
}

// ---- History ----

const describe = (e) => {
  const p = e.payload || {};
  switch (e.kind) {
    case "created": return `создана в «${statusLabel(p.status || "backlog")}»`;
    case "moved": return `«${statusLabel(p.from)}» → «${statusLabel(p.to)}»` + (p.summary ? `: ${p.summary}` : "");
    case "updated": return "изменено: " + Object.keys(p).join(", ");
    case "note": return p.text;
    case "session_linked": return `сессия ${p.harness} ${p.session_id}${p.title ? " — " + p.title : ""}`;
    case "run_queued": return `запуск ${p.run_id} в очереди (${p.harness})`;
    case "run_claimed": return `runner ${p.runner} взял запуск ${p.run_id}`;
    case "run_finished": return `запуск ${p.run_id}: ${p.state}${p.reason ? " (" + p.reason + ")" : ""}`;
    case "harness_switched": return `переключение ${p.from} → ${p.to}`;
    case "worktree_removed": return "worktree удалён после слияния";
    case "worktree_stale": return "worktree давно не слит: " + (p.reason || "");
    case "jira_comment_sent": return `комментарий в ${p.jira_key}`;
    case "jira_comment_failed": return `Jira: ${p.error}`;
    default: return e.kind;
  }
};

function historyView() {
  const events = (cur.task.events || []);
  return h("div", { class: "panel-body" },
    events.length
      ? h("ul", { class: "history" }, ...events.map((e) => h("li", {}, describe(e), h("div", { class: "when" }, `${fmtTime(e.created_at)} · ${e.actor || "—"}`))))
      : h("div", { class: "empty-state" }, "История пуста."));
}

// ---- New task and settings ----

export function newTask() {
  cur.lastFocus = document.activeElement;
  if (cur.closeStream) cur.closeStream();
  Object.assign(cur, { id: null, task: null });
  showPanel();
  const form = h("form", { class: "panel-body form-body" },
    field("Название", h("input", { name: "title", class: "input", required: true, maxlength: 200 })),
    field("Описание (markdown)", h("textarea", { name: "description", class: "input" })),
    h("div", { class: "row" }, field("Проект", h("input", { name: "project", class: "input" })), field("Путь репозитория", h("input", { name: "repo_path", class: "input" }))),
    h("p", { class: "error", hidden: true }),
    h("div", {}, h("button", { class: "btn primary", type: "submit" }, "Создать")));
  form.addEventListener("submit", async (e) => {
    e.preventDefault();
    try {
      const t = await api("POST", "/tasks", Object.fromEntries(new FormData(form)));
      await loadBoard();
      openTask(t.id, "details");
    } catch (err) {
      const p = form.querySelector(".error");
      p.textContent = err.message;
      p.hidden = false;
    }
  });
  panel().setAttribute("aria-label", "Новая задача");
  panel().replaceChildren(
    h("div", { class: "panel-head" }, h("div", { class: "bar" },
      h("button", { class: "btn icon", id: "panel-close", "aria-label": "Закрыть", onclick: closePanel }, icon("close", 18)),
      h("h1", {}, "Новая задача"))),
    form);
  form.querySelector("input").focus();
}

export async function openSettings() {
  cur.lastFocus = document.activeElement;
  if (cur.closeStream) cur.closeStream();
  Object.assign(cur, { id: null, task: null });
  showPanel();
  const head = h("div", { class: "panel-head" }, h("div", { class: "bar" },
    h("button", { class: "btn icon", id: "panel-close", "aria-label": "Закрыть", onclick: closePanel }, icon("close", 18)),
    h("h1", {}, "Настройки")));
  const body = h("div", { class: "panel-body form-body" });
  panel().setAttribute("aria-label", "Настройки");
  panel().replaceChildren(head, body);
  const theme = h("button", { class: "btn", onclick: () => document.getElementById("theme").click() }, "Переключить тему");
  body.append(h("h3", {}, "Оформление"), h("div", {}, theme));
  if (sessionMode() === "local") {
    body.append(h("p", { class: "when" }, "Локальный режим: пароль не задан, доска доступна только с этой машины. Выполните `ai-task-board passwd`, чтобы включить вход, токены и runner."));
    return;
  }
  const name = h("input", { class: "input", placeholder: "Имя токена, например claude-code", "aria-label": "Имя токена" });
  const scope = h("select", { class: "input", "aria-label": "Тип токена" },
    h("option", { value: "write" }, "write — агенты и скрипты"),
    h("option", { value: "read" }, "read — только чтение"),
    h("option", { value: "runner" }, "runner — для ai-task-board runner"));
  const hint = h("p", { class: "when", hidden: true },
    "Имя токена станет именем runner'а. Runner может только брать и выполнять задачи, создавать и менять их не может.");
  scope.addEventListener("change", () => {
    hint.hidden = scope.value !== "runner";
    name.placeholder = scope.value === "runner" ? "Имя runner'а, например workstation" : "Имя токена, например claude-code";
  });
  const secret = h("pre", { class: "secret", hidden: true });
  const list = h("ul", { class: "history" });
  const refresh = async () => {
    const { tokens } = await api("GET", "/auth/tokens");
    list.replaceChildren(...(tokens.length ? tokens.map((t) => h("li", {},
      h("strong", {}, t.name), ` · ${t.kind} · ${t.scope}${t.runner_name ? " · " + t.runner_name : ""}`,
      h("div", { class: "when" }, `создан ${fmtTime(t.created_at)}${t.last_used_at ? ", использован " + fmtTime(t.last_used_at) : ""}`),
      h("button", { class: "btn", disabled: !!t.revoked_at, onclick: async () => { await api("DELETE", `/auth/tokens/${t.id}`); refresh(); } }, t.revoked_at ? "Отозван" : "Отозвать")))
      : [h("li", { class: "when" }, "Токенов пока нет.")]));
  };
  const create = h("button", { class: "btn primary", onclick: async () => {
    try {
      const payload = scope.value === "runner"
        ? { name: name.value, kind: "runner", runner_name: name.value }
        : { name: name.value, scope: scope.value };
      const r = await api("POST", "/auth/tokens", payload);
      secret.textContent = scope.value === "runner"
        ? `Скопируйте сейчас, больше он не будет показан. Запишите его в AI_TASK_BOARD_RUNNER_TOKEN на машине с runner:\n${r.token}`
        : `Скопируйте сейчас, больше он не будет показан:\n${r.token}`;
      secret.hidden = false;
      refresh();
    } catch (err) { toast(err.message); }
  } }, "Создать токен");
  body.append(h("h3", {}, "API-токены"), h("div", { class: "row" }, name, scope), hint, h("div", {}, create), secret, list,
    h("h3", {}, "Сессия"), h("div", {}, h("button", { class: "btn", onclick: async () => { await api("POST", "/auth/logout").catch(() => {}); window.location.href = "/login"; } }, "Выйти")));
  refresh();
}

export const panelOpen = () => !panel().hidden;
