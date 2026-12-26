// The page's theme. This script blocks the first paint, so a page in another
// theme never shows the default one first. The choice is a cookie because the
// server takes a free port at each start, and storage belongs to one port.
(() => {
  var root = document.documentElement;
  var sheet = null;

  function apply(theme) {
    var on = theme === "win2k";
    if (on && !sheet) {
      sheet = document.createElement("link");
      sheet.rel = "stylesheet";
      sheet.href = "win2k.css";
      // Forced colors replace what the theme draws; app.css has rules for them.
      sheet.media = "(forced-colors: none)";
      sheet.setAttribute("blocking", "render");
      document.head.append(sheet);
    } else if (sheet) {
      sheet.disabled = !on;
    }
    if (on) {
      root.setAttribute("data-theme", theme);
    } else {
      root.removeAttribute("data-theme");
    }
    // win2kcss's own switch for 4.5:1 text and 24px targets.
    root.classList.toggle("win2k-accessible", on);
  }

  var saved = document.cookie.split("; ").includes("gauntlet-theme=win2k") ? "win2k" : "";
  apply(saved);

  document.addEventListener("DOMContentLoaded", () => {
    var themeEl = document.getElementById("theme");
    themeEl.value = saved;
    themeEl.addEventListener("change", () => {
      // biome-ignore lint/suspicious/noDocumentCookie: the Cookie Store API answers after the first paint.
      document.cookie = `gauntlet-theme=${themeEl.value}; path=/; max-age=31536000; samesite=strict`;
      apply(themeEl.value);
    });
  });
})();
