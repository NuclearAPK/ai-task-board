// Applies the saved theme before first paint (no flash). Storage may be blocked.
(function () {
  try {
    var t = localStorage.getItem("tb-theme");
    if (t === "light" || t === "dark") document.documentElement.dataset.theme = t;
  } catch (e) { /* private mode */ }
})();
