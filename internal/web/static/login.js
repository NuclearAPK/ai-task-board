"use strict";

try {
  var t = localStorage.getItem("tb-theme");
  if (t === "light" || t === "dark") document.documentElement.dataset.theme = t;
} catch (e) { /* private mode */ }

document.getElementById("login").addEventListener("submit", async function (e) {
  e.preventDefault();
  var err = document.getElementById("error");
  err.hidden = true;
  var res = await fetch("/api/v1/auth/login", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ password: document.getElementById("password").value }),
  });
  if (res.ok) {
    window.location.href = "/";
    return;
  }
  var data = await res.json().catch(function () { return {}; });
  err.textContent = (data.error && data.error.message) || "Не удалось войти";
  err.hidden = false;
});
