(function () {
  try {
    var key = "infoflow-theme";
    var stored = localStorage.getItem(key);
    var systemDark = window.matchMedia && window.matchMedia("(prefers-color-scheme: dark)").matches;
    var resolved = stored === "dark" || stored === "light" ? stored : (systemDark ? "dark" : "light");
    document.documentElement.setAttribute("data-theme", resolved);
    var meta = document.querySelector('meta[name="color-scheme"]');
    if (meta) {
      meta.setAttribute("content", stored === "dark" || stored === "light" ? stored : "light dark");
    }
  } catch (e) {
    document.documentElement.setAttribute("data-theme", "light");
  }
})();
