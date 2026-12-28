// The setup checklist's words, kept apart from the page so they can be tested.
import { t } from "./i18n.js";

// missingSteps lists the required checks that fail.
export function missingSteps(setup) {
  return (setup?.checks || []).filter(check => check.required && !check.ok);
}

// setupLine says how far setup has got, in one short sentence.
export function setupLine(setup) {
  const required = (setup?.checks || []).filter(check => check.required);
  const done = required.filter(check => check.ok).length;
  if (done === required.length) return t("M-Factory готов принимать задачи.");
  return t("Выполнено обязательных шагов: {done} из {total}.", { done, total: required.length });
}

// repoName turns what a person typed or pasted into owner/name: the name
// itself, or the repository's web or clone address on its code host, whose last two
// path segments are the owner and the name. It returns "" when the text is not
// a repository.
export function repoName(text) {
  let value = text.trim();
  if (/^https?:\/\//i.test(value)) {
    try {
      value = new URL(value).pathname.split("/").filter(Boolean).slice(-2).join("/");
    } catch {
      return "";
    }
  }
  value = value.replace(/\.git$/i, "").replace(/\/+$/, "");
  return /^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}\/[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$/.test(value) && !value.includes("..") ? value : "";
}

// shouldOpenSetup is true when someone opens the app at its start page and a
// required step is missing, so a new install starts on the Settings overview.
export function shouldOpenSetup(setup, hash) {
  return missingSteps(setup).length > 0 && ["", "#", "#/", "#/dashboard"].includes(hash);
}

// settingsNeedAttention is true when a required setup step is missing.
export function settingsNeedAttention(setup) {
  return missingSteps(setup).length > 0;
}
