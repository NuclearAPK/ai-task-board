// Entry point: session, theme, keyboard shortcuts, wiring.

import { api, setSession } from "./api.js";
import { $, savedPref, toast } from "./ui.js";
import { state, loadBoard, render, wireSwipe } from "./board.js";
import { openTask, closePanel, newTask, openSettings, panelOpen } from "./task.js";

function currentTheme() {
  const set = document.documentElement.dataset.theme;
  if (set) return set;
  return window.matchMedia("(prefers-color-scheme: dark)").matches ? "dark" : "light";
}

function toggleTheme() {
  const next = currentTheme() === "dark" ? "light" : "dark";
  document.documentElement.dataset.theme = next;
  savedPref("tb-theme", next);
}

async function runnerStatus() {
  try {
    const { runners } = await api("GET", "/runners");
    const el = $("#runner-status");
    const fresh = runners.filter((r) => Date.now() - new Date(r.last_seen).getTime() < 90_000);
    el.hidden = !runners.length;
    el.className = "pill runner-status " + (fresh.length ? "ok" : "");
    el.textContent = fresh.length ? `runner ${fresh.map((r) => r.name).join(", ")} · онлайн` : "runner не в сети";
  } catch { /* runner list is optional */ }
}

function wire() {
  state.onOpen = (id) => openTask(id);
  state.onNew = newTask;
  let t;
  $("#q").addEventListener("input", () => { clearTimeout(t); t = setTimeout(loadBoard, 200); });
  $("#project").addEventListener("change", loadBoard);
  $("#new-task").addEventListener("click", newTask);
  $("#fab").addEventListener("click", newTask);
  $("#settings").addEventListener("click", openSettings);
  $("#theme").addEventListener("click", toggleTheme);
  $("#overlay").addEventListener("click", closePanel);
  $("#search-toggle").addEventListener("click", () => {
    const bar = $("#topbar");
    const on = bar.classList.toggle("searching");
    $("#search-toggle").setAttribute("aria-expanded", String(on));
    if (on) $("#q").focus();
  });
  document.addEventListener("keydown", (e) => {
    const typing = /^(INPUT|TEXTAREA|SELECT)$/.test(e.target.tagName);
    if (e.key === "Escape") {
      if ($("#sheet-root").firstChild) return;
      if (panelOpen()) closePanel();
      else $("#topbar").classList.remove("searching");
      return;
    }
    if (typing || e.ctrlKey || e.metaKey || e.altKey) return;
    if (e.key === "/") { e.preventDefault(); $("#q").focus(); }
    if (e.key === "n" || e.key === "N" || e.key === "т" || e.key === "Т") { e.preventDefault(); newTask(); }
  });
  document.addEventListener("visibilitychange", () => { if (!document.hidden) loadBoard(); });
  window.addEventListener("resize", () => render());
  wireSwipe();
  setInterval(() => { if (!document.hidden) loadBoard(); }, 15000);
}

(async () => {
  try {
    setSession(await api("GET", "/auth/me"));
  } catch (err) {
    toast(err.message);
    return;
  }
  wire();
  await loadBoard();
  runnerStatus();
  setInterval(runnerStatus, 30000);
})();
