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
    var storedLang = localStorage.getItem("infoflow-language");
    var rawLang = storedLang === "en" || storedLang === "zh-CN"
      ? storedLang
      : ((navigator.languages && navigator.languages[0]) || navigator.language || "en");
    document.documentElement.lang = String(rawLang).toLowerCase().indexOf("zh") === 0 ? "zh-CN" : "en";
  } catch (e) {
    document.documentElement.setAttribute("data-theme", "light");
  }
})();
