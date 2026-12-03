// Small DOM helpers shared by the board modules.

export const $ = (sel, el = document) => el.querySelector(sel);

/** h builds an element: h("div", {class: "x", onclick: fn}, child, ...). */
export function h(tag, attrs = {}, ...children) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null || v === false) continue;
    if (k.startsWith("on") && typeof v === "function") el.addEventListener(k.slice(2), v);
    else if (k === "class") el.className = v;
    else if (k === "html") el.innerHTML = v; // only for sanitized markdown output
    else el.setAttribute(k, v === true ? "" : v);
  }
  for (const c of children.flat()) {
    if (c == null || c === false) continue;
    el.append(c instanceof Node ? c : document.createTextNode(String(c)));
  }
  return el;
}

const SVG_NS = "http://www.w3.org/2000/svg";

/** icon returns a small stroke icon by name. */
export function icon(name, size = 16) {
  const paths = {
    close: "M18 6 6 18M6 6l12 12",
    back: "m15 18-6-6 6-6",
    stop: "",
    chevron: "m9 18 6-6-6-6",
    check: "M20 6 9 17l-5-5",
    clock: "M12 7v5l3 2",
    swap: "M7 7h11l-3-3M17 17H6l3 3",
    send: "M5 12h14M13 6l6 6-6 6",
    play: "M7 5v14l11-7z",
  };
  const svg = document.createElementNS(SVG_NS, "svg");
  svg.setAttribute("width", size);
  svg.setAttribute("height", size);
  svg.setAttribute("viewBox", "0 0 24 24");
  svg.setAttribute("aria-hidden", "true");
  if (name === "stop") {
    svg.setAttribute("fill", "currentColor");
    const r = document.createElementNS(SVG_NS, "rect");
    for (const [k, v] of Object.entries({ x: 6, y: 6, width: 12, height: 12, rx: 2 })) r.setAttribute(k, v);
    svg.append(r);
    return svg;
  }
  svg.setAttribute("fill", name === "play" ? "currentColor" : "none");
  svg.setAttribute("stroke", "currentColor");
  svg.setAttribute("stroke-width", "2");
  if (name === "clock") {
    const c = document.createElementNS(SVG_NS, "circle");
    c.setAttribute("cx", 12); c.setAttribute("cy", 12); c.setAttribute("r", 9);
    svg.append(c);
  }
  const p = document.createElementNS(SVG_NS, "path");
  p.setAttribute("d", paths[name] || "");
  svg.append(p);
  return svg;
}

let toastTimer;
export function toast(msg) {
  const t = $("#toast");
  t.textContent = msg;
  t.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => (t.hidden = true), 3500);
}

export function announce(msg) {
  const live = $("#live");
  live.textContent = "";
  setTimeout(() => (live.textContent = msg), 30);
}

export function fmtTime(ts) {
  return ts ? new Date(ts).toLocaleString() : "";
}

export function elapsed(ts) {
  if (!ts) return "";
  const s = Math.max(0, Math.floor((Date.now() - new Date(ts).getTime()) / 1000));
  const m = Math.floor(s / 60);
  const hh = Math.floor(m / 60);
  const pad = (n) => String(n).padStart(2, "0");
  return hh ? `${hh}:${pad(m % 60)}:${pad(s % 60)}` : `${pad(m)}:${pad(s % 60)}`;
}

export const STATUSES = [
  ["backlog", "Бэклог"],
  ["queued", "В очереди"],
  ["in_progress", "В работе"],
  ["waiting", "Ждёт"],
  ["done", "Готово"],
];

export const statusLabel = (s) => (STATUSES.find(([k]) => k === s) || [s, s])[1];

export const HARNESSES = ["claude-code", "codex", "deepseek"];

export function harnessChip(name) {
  return name ? h("span", { class: `chip h-${name}` }, name) : null;
}

/** sheet shows a bottom sheet; returns a close function. */
export function sheet(content, onClose) {
  const root = $("#sheet-root");
  const overlay = h("div", { class: "overlay" });
  const box = h("section", { class: "sheet", role: "dialog", "aria-modal": "true" }, h("div", { class: "grip", "aria-hidden": "true" }), ...content);
  const close = () => {
    root.replaceChildren();
    document.removeEventListener("keydown", onKey);
    if (onClose) onClose();
  };
  const onKey = (e) => { if (e.key === "Escape") close(); };
  overlay.addEventListener("click", close);
  document.addEventListener("keydown", onKey);
  root.replaceChildren(overlay, box);
  const first = box.querySelector("button, textarea, input, select");
  if (first) first.focus();
  return close;
}

/** savedPref reads/writes a per-browser preference; storage may be blocked. */
export function savedPref(key, value) {
  try {
    if (value === undefined) return localStorage.getItem(key);
    if (value === null) localStorage.removeItem(key);
    else localStorage.setItem(key, value);
  } catch (e) { /* private mode */ }
  return null;
}
