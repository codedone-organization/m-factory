// The interface speaks Russian or English. Source text stays Russian and is
// wrapped in t("…"); the English dictionary maps each Russian text to its
// translation. The language is settled once, before the app's modules load
// (see boot.js), so module-level labels can call t() too.
import React from "react";
import { en } from "./i18n/en/index.js";

export const languages = [
  { code: "ru", name: "Русский", locale: "ru-RU" },
  { code: "en", name: "English", locale: "en-US" },
];

const personalKey = "m-factory-language";
const serverKey = "m-factory-server-language";
const dictionaries = { en };

let current = "ru";

export function isLanguage(code) {
  return languages.some(item => item.code === code);
}

// language is the interface's language: ru or en.
export function language() {
  return current;
}

// locale is the BCP 47 locale for Intl formats in the current language.
export function locale() {
  return languages.find(item => item.code === current).locale;
}

// setLanguage switches the language for modules loaded from now on; the page
// reloads to apply a change, so already-rendered text never mixes languages.
export function setLanguage(code) {
  current = isLanguage(code) ? code : "ru";
  if (globalThis.document?.documentElement) globalThis.document.documentElement.lang = current;
}

function read(key) {
  try { return globalThis.localStorage?.getItem(key) || ""; } catch { return ""; }
}

// write stores a value, or removes it when value is empty, and reports whether
// the browser kept it (private mode may refuse).
function write(key, value) {
  try {
    if (value) globalThis.localStorage?.setItem(key, value);
    else globalThis.localStorage?.removeItem(key);
    return Boolean(globalThis.localStorage);
  } catch {
    return false;
  }
}

// personalLanguage is the language this browser chose, or "" to follow the server.
export function personalLanguage() {
  const code = read(personalKey);
  return isLanguage(code) ? code : "";
}

// savePersonalLanguage remembers this browser's choice; "" follows the server.
// It returns false when the browser would not keep the choice.
export function savePersonalLanguage(code) {
  return write(personalKey, isLanguage(code) ? code : "");
}

// serverLanguage is server.language as last seen, so the first paint after a
// reload does not wait for the network.
export function serverLanguage() {
  return knownServerLanguage() || "ru";
}

// knownServerLanguage is server.language as last seen, or "" before the first
// answer from the control plane.
export function knownServerLanguage() {
  const code = read(serverKey);
  return isLanguage(code) ? code : "";
}

export function rememberServerLanguage(code) {
  if (isLanguage(code)) write(serverKey, code);
}

// chosenLanguage is the personal choice, else the server's default.
export function chosenLanguage(server = serverLanguage()) {
  return personalLanguage() || (isLanguage(server) ? server : "ru");
}

export function languageName(code) {
  return languages.find(item => item.code === code)?.name || code;
}

// A key may end in @context when one Russian text means different things,
// such as t("Отмена@progress") beside t("Отмена"); Russian drops the suffix.
const contextSuffix = /@[a-z][\w-]*$/;

function translate(text) {
  const russian = text.replace(contextSuffix, "");
  if (current === "ru") return russian;
  const found = dictionaries[current]?.[text];
  return typeof found === "string" ? found : russian;
}

// t translates a Russian interface text and fills {name} placeholders.
export function t(text, params) {
  const translated = translate(text);
  if (!params) return translated;
  return translated.replace(/\{(\w+)\}/g, (match, name) => (name in params ? String(params[name]) : match));
}

// tx is t for text with React elements in its placeholders, such as
// tx("Откройте {link}", { link: <a …/> }). It returns a fragment.
export function tx(text, params = {}) {
  const parts = translate(text).split(/(\{\w+\})/);
  return React.createElement(React.Fragment, null, ...parts.map((part, index) => {
    const name = /^\{(\w+)\}$/.exec(part)?.[1];
    const value = name && name in params ? params[name] : part;
    return React.isValidElement(value) ? React.cloneElement(value, { key: index }) : value;
  }));
}

// pluralWord picks the word form for a count. Russian has one, few and many;
// English takes its singular and plural from the dictionary, keyed one|few|many.
export function pluralWord(count, one, few, many) {
  if (current === "ru") {
    const n = Math.abs(Math.trunc(Number(count) || 0));
    const lastTwo = n % 100;
    const last = n % 10;
    if (lastTwo >= 11 && lastTwo <= 14) return many;
    if (last === 1) return one;
    if (last >= 2 && last <= 4) return few;
    return many;
  }
  const forms = dictionaries[current]?.[`${one}|${few}|${many}`];
  const [singular, pluralForm] = Array.isArray(forms) ? forms : [one, many];
  return Math.abs(Number(count)) === 1 ? singular : pluralForm;
}

// untranslated marks Russian text that is data rather than interface text,
// such as a fixed value another system sends, so i18n.test.js lets it pass.
export function untranslated(text) {
  return text;
}
