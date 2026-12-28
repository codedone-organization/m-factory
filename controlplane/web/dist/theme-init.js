// Sets the theme before the first paint, so a light page never flashes dark.
// The theme is dark unless the person chose light with the toggle.
// It is a file of its own because the Content-Security-Policy allows no inline script.
(function () {
  var theme;
  try { theme = localStorage.getItem("m-factory-theme"); } catch (error) { theme = null; }
  document.documentElement.dataset.theme = theme === "light" ? "light" : "dark";
})();
