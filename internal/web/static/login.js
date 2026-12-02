"use strict";

document.getElementById("login").addEventListener("submit", async (e) => {
  e.preventDefault();
  const err = document.getElementById("error");
  err.hidden = true;
  const res = await fetch("/api/v1/auth/login", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ password: document.getElementById("password").value }),
  });
  if (res.ok) {
    window.location.href = "/";
    return;
  }
  const data = await res.json().catch(() => ({}));
  err.textContent = (data.error && data.error.message) || "Sign in failed";
  err.hidden = false;
});
