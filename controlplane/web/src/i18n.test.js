import assert from "node:assert/strict";
import test from "node:test";
import { readdirSync, readFileSync } from "node:fs";
import { dirname, join, relative } from "node:path";
import { fileURLToPath } from "node:url";
import { parseAst } from "rolldown/parseAst";
import { chosenLanguage, language, locale, personalLanguage, rememberServerLanguage, savePersonalLanguage, serverLanguage, setLanguage, t, tx } from "./i18n.js";
import { parts } from "./i18n/en/index.js";
import { countOf } from "./lib/plural.js";

const here = dirname(fileURLToPath(import.meta.url));
const cyrillic = /[А-Яа-яЁё]/;
const translators = new Set(["t", "tx"]);
const pluralizers = new Set(["countOf", "plural", "pluralWord"]);

function sources(dir = here) {
  return readdirSync(dir, { withFileTypes: true }).flatMap(entry => {
    const path = join(dir, entry.name);
    if (entry.isDirectory()) return entry.name === "i18n" ? [] : sources(path);
    // i18n.js names the languages in themselves, boot.js shows no text, and
    // lib/plural.js passes the forms it is given through to pluralWord.
    if (["i18n.js", "boot.js", "plural.js"].includes(entry.name)) return [];
    return /\.(js|jsx)$/.test(entry.name) && !entry.name.endsWith(".test.js") ? [path] : [];
  });
}

function calleeName(node) {
  if (node.callee?.type === "Identifier") return node.callee.name;
  if (node.callee?.type === "MemberExpression" && !node.callee.computed) return node.callee.property.name;
  return "";
}

function literalText(node) {
  if (node?.type === "Literal" && typeof node.value === "string") return node.value;
  if (node?.type === "TemplateLiteral" && node.expressions.length === 0) return node.quasis[0].value.cooked;
  return null;
}

// scan returns the texts a file passes to t()/tx(), the Russian plural forms it
// passes to countOf()/plural(), and any Russian text it shows without them.
function scan(path) {
  const code = readFileSync(path, "utf8");
  const ast = parseAst(code, { lang: path.endsWith(".jsx") ? "jsx" : "js" });
  const keys = new Set();
  const plurals = new Set();
  const loose = [];
  const line = node => code.slice(0, node.start).split("\n").length;
  const visit = (node, skip) => {
    if (!node || typeof node !== "object") return;
    if (Array.isArray(node)) { node.forEach(child => visit(child, skip)); return; }
    if (skip.has(node)) return;
    if (node.type === "CallExpression") {
      const name = calleeName(node);
      if (translators.has(name)) {
        const text = literalText(node.arguments[0]);
        if (text === null) loose.push(`${line(node)}: ${name}() needs a literal text, not an expression`);
        else keys.add(text);
        visit(node.arguments.slice(1), skip);
        return;
      }
      if (pluralizers.has(name) && node.arguments.length === 4) {
        const forms = node.arguments.slice(1).map(literalText);
        if (forms.every(form => form !== null) && forms.some(form => cyrillic.test(form))) plurals.add(forms.join("|"));
        else if (forms.some(form => form === null)) loose.push(`${line(node)}: ${name}() needs literal word forms`);
        visit(node.arguments[0], skip);
        return;
      }
      if (name === "untranslated") return;
    }
    if (node.type === "Literal" && typeof node.value === "string" && cyrillic.test(node.value)) loose.push(`${line(node)}: "${node.value}"`);
    if (node.type === "JSXText" && cyrillic.test(node.value)) loose.push(`${line(node)}: ${node.value.trim()}`);
    if (node.type === "TemplateElement" && cyrillic.test(node.value.cooked ?? node.value.raw)) loose.push(`${line(node)}: \`${node.value.raw}\``);
    for (const [key, value] of Object.entries(node)) {
      if (key !== "type" && key !== "start" && key !== "end" && value && typeof value === "object") visit(value, skip);
    }
  };
  visit(ast, new Set());
  return { keys, plurals, loose };
}

const placeholders = text => [...text.matchAll(/\{(\w+)\}/g)].map(match => match[1]).sort();

test("every Russian interface text is wrapped in t() and has an English translation", () => {
  const used = new Set();
  const usedPlurals = new Set();
  const problems = [];
  const dictionary = new Map();
  for (const [part, entries] of Object.entries(parts)) {
    for (const [key, value] of Object.entries(entries)) {
      const known = dictionary.get(key);
      if (known !== undefined && JSON.stringify(known) !== JSON.stringify(value)) problems.push(`i18n/en/${part}.js: "${key}" is translated differently in another file`);
      dictionary.set(key, value);
    }
  }
  for (const path of sources()) {
    const name = relative(here, path);
    const { keys, plurals, loose } = scan(path);
    for (const item of loose) problems.push(`${name}:${item} is not wrapped in t()`);
    for (const key of keys) {
      used.add(key);
      if (!cyrillic.test(key)) continue;
      const english = dictionary.get(key);
      if (typeof english !== "string") problems.push(`${name}: no English for t("${key}")`);
      else if (placeholders(english).join() !== placeholders(key).join()) problems.push(`${name}: placeholders of "${key}" and "${english}" differ`);
    }
    for (const forms of plurals) {
      usedPlurals.add(forms);
      const english = dictionary.get(forms);
      if (!Array.isArray(english) || english.length !== 2) problems.push(`${name}: no English [singular, plural] for "${forms}"`);
    }
  }
  for (const key of dictionary.keys()) {
    if (!used.has(key) && !usedPlurals.has(key)) problems.push(`i18n/en: "${key}" is not used by any t() or countOf()`);
  }
  assert.deepEqual(problems, []);
});

test("t, tx and countOf speak the chosen language", () => {
  try {
    setLanguage("ru");
    assert.equal(language(), "ru");
    assert.equal(locale(), "ru-RU");
    assert.equal(t("Задача {id}", { id: 7 }), "Задача 7");
    assert.equal(t("Отмена@progress"), "Отмена", "Russian drops the context suffix");
    assert.equal(countOf(3, "задача", "задачи", "задач"), "3 задачи");

    setLanguage("en");
    assert.equal(locale(), "en-US");
    assert.equal(t("Нет такого текста {x}", { x: 1 }), "Нет такого текста 1", "a missing translation falls back to Russian");
    assert.equal(t("Текст {missing}"), "Текст {missing}");
    assert.equal(t("Нет такого@context"), "Нет такого", "a missing translation drops the context too");
    const fragment = tx("Откройте {link}", { link: { type: "a" } });
    assert.ok(fragment, "tx returns a fragment");

    setLanguage("de");
    assert.equal(language(), "ru", "an unknown language falls back to Russian");
  } finally {
    setLanguage("ru");
  }
});

test("the personal choice wins over the server's language and can be cleared", () => {
  const values = new Map();
  const previous = Object.getOwnPropertyDescriptor(globalThis, "localStorage");
  Object.defineProperty(globalThis, "localStorage", {
    configurable: true,
    value: { getItem: key => values.get(key) ?? null, setItem: (key, value) => values.set(key, value), removeItem: key => values.delete(key) },
  });
  try {
    assert.equal(serverLanguage(), "ru");
    assert.equal(chosenLanguage("en"), "en");
    rememberServerLanguage("en");
    assert.equal(serverLanguage(), "en");
    rememberServerLanguage("de");
    assert.equal(serverLanguage(), "en", "an unknown server language is not remembered");
    savePersonalLanguage("ru");
    assert.equal(personalLanguage(), "ru");
    assert.equal(chosenLanguage("en"), "ru");
    savePersonalLanguage("");
    assert.equal(personalLanguage(), "");
    assert.equal(chosenLanguage("en"), "en");
    assert.equal(chosenLanguage("xx"), "ru");
  } finally {
    if (previous) Object.defineProperty(globalThis, "localStorage", previous);
    else delete globalThis.localStorage;
  }
});
