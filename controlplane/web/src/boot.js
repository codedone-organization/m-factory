// boot settles the interface's language, then loads the app, so every module
// (and the labels it builds when it loads) speaks that language. The personal
// choice from Settings → Interface wins; otherwise server.language, as the
// control plane reports it without signing in. Once that is known, later loads
// use it at once and only refresh it, so the app never waits for the network.
import { chosenLanguage, knownServerLanguage, personalLanguage, rememberServerLanguage, serverLanguage, setLanguage } from "./i18n.js";

// firstAnswerMillis bounds the wait on a browser's very first visit.
const firstAnswerMillis = 2000;

async function fetchServerLanguage() {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), firstAnswerMillis);
  try {
    const response = await fetch("/api/v1/auth/status", { credentials: "same-origin", headers: { Accept: "application/json" }, signal: controller.signal });
    if (response.ok) {
      const { language } = await response.json();
      rememberServerLanguage(language);
    }
  } catch {
    // Offline, slow or restarting: Russian, or the last known default, will do.
  } finally {
    clearTimeout(timer);
  }
  return serverLanguage();
}

async function boot() {
  const pending = fetchServerLanguage();
  const server = personalLanguage() || knownServerLanguage() ? serverLanguage() : await pending;
  setLanguage(chosenLanguage(server));
  await import("./main.jsx");
}

boot();
