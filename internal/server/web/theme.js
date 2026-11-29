"use strict";

// Apply saved theme mode and color scheme before first paint to avoid flash.
(function () {
  var THEME_KEY = "unire_theme";
  var SCHEME_KEY = "unire_scheme";
  var SCHEMES = ["slate", "graphite", "rose", "lavender", "forest", "amber"];

  function normTheme(mode) {
    return mode === "light" || mode === "dark" ? mode : "system";
  }

  function normScheme(id) {
    return SCHEMES.indexOf(id) >= 0 ? id : "slate";
  }

  function applyTheme(mode) {
    var root = document.documentElement;
    if (mode === "light" || mode === "dark") {
      root.dataset.theme = mode;
    } else {
      delete root.dataset.theme;
    }
  }

  function applyScheme(id) {
    var root = document.documentElement;
    if (id && id !== "slate") {
      root.dataset.scheme = id;
    } else {
      delete root.dataset.scheme;
    }
  }

  function getTheme() {
    try {
      return normTheme(localStorage.getItem(THEME_KEY));
    } catch (_) {
      return "system";
    }
  }

  function getScheme() {
    try {
      return normScheme(localStorage.getItem(SCHEME_KEY));
    } catch (_) {
      return "slate";
    }
  }

  function setTheme(mode) {
    var norm = normTheme(mode);
    applyTheme(norm);
    try {
      if (norm === "system") localStorage.removeItem(THEME_KEY);
      else localStorage.setItem(THEME_KEY, norm);
    } catch (_) {}
    window.dispatchEvent(new CustomEvent("unire:theme", { detail: norm }));
  }

  function setScheme(id) {
    var norm = normScheme(id);
    applyScheme(norm);
    try {
      if (norm === "slate") localStorage.removeItem(SCHEME_KEY);
      else localStorage.setItem(SCHEME_KEY, norm);
    } catch (_) {}
    window.dispatchEvent(new CustomEvent("unire:scheme", { detail: norm }));
  }

  applyTheme(getTheme());
  applyScheme(getScheme());
  window.UNIRE_SCHEMES = SCHEMES.slice();
  window.getUnireTheme = getTheme;
  window.setUnireTheme = setTheme;
  window.getUnireScheme = getScheme;
  window.setUnireScheme = setScheme;
})();
