/* System / Light / Dark switch. Classic script, loaded in <head> so the saved choice is applied
   before the page paints. "system" leaves data-theme unset and follows the device. */
(function () {
  var KEY = "folio.theme";
  var root = document.documentElement;
  function read() {
    try {
      var v = localStorage.getItem(KEY);
      return v === "light" || v === "dark" ? v : "system";
    } catch (e) {
      return "system";
    }
  }
  function apply(v) {
    if (v === "light" || v === "dark") root.dataset.theme = v;
    else delete root.dataset.theme;
  }
  apply(read());
  document.addEventListener("DOMContentLoaded", function () {
    var groups = document.querySelectorAll("[data-theme-switch]");
    function mark() {
      var cur = read();
      groups.forEach(function (g) {
        g.querySelectorAll("button[data-theme-choice]").forEach(function (b) {
          b.setAttribute("aria-pressed", String(b.dataset.themeChoice === cur));
        });
      });
    }
    groups.forEach(function (g) {
      g.hidden = false;
      g.addEventListener("click", function (e) {
        var b = e.target.closest("button[data-theme-choice]");
        if (!b) return;
        var v = b.dataset.themeChoice;
        try {
          if (v === "system") localStorage.removeItem(KEY);
          else localStorage.setItem(KEY, v);
        } catch (err) {}
        apply(v);
        mark();
      });
    });
    mark();
  });
})();
