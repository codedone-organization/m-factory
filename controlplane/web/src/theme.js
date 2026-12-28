// The app's theme is dark unless the person chose light with the toggle; the choice is
// kept in the browser, and the system's colour scheme is not consulted. /theme-init.js
// sets the same attribute before first paint.

const storageKey = "m-factory-theme";

export function currentTheme() {
  return document.documentElement.dataset.theme === "light" ? "light" : "dark";
}

// setTheme shows a theme and remembers it.
export function setTheme(theme) {
  document.documentElement.dataset.theme = theme;
  try { localStorage.setItem(storageKey, theme); } catch { /* private mode: the choice lasts until the page closes */ }
}

export function otherTheme(theme) {
  return theme === "light" ? "dark" : "light";
}
