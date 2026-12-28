import assert from "node:assert/strict";
import test from "node:test";
import { readFile } from "node:fs/promises";
import vm from "node:vm";
import { JSDOM } from "jsdom";

// runInit runs /theme-init.js in a page whose system theme and saved choice are given.
async function runInit({ saved, systemLight }) {
  const dom = new JSDOM("<!doctype html><html></html>", { url: "http://localhost/", runScripts: "outside-only" });
  if (saved) dom.window.localStorage.setItem("m-factory-theme", saved);
  dom.window.matchMedia = query => ({ matches: query.includes("light") && systemLight });
  const script = await readFile(new URL("../public/theme-init.js", import.meta.url), "utf8");
  dom.window.eval(script);
  return dom.window.document.documentElement.dataset.theme;
}

test("the theme is dark by default, whatever the system prefers; only a saved choice of light changes it", async () => {
  assert.equal(await runInit({ systemLight: false }), "dark");
  assert.equal(await runInit({ systemLight: true }), "dark", "a light system does not make the app light");
  assert.equal(await runInit({ saved: "light", systemLight: false }), "light");
  assert.equal(await runInit({ saved: "dark", systemLight: true }), "dark");
  assert.equal(await runInit({ saved: "sepia", systemLight: true }), "dark", "an unknown saved value is ignored");
});

test("the page loads the theme script as a file, since the policy allows no inline script", async () => {
  const html = await readFile(new URL("../index.html", import.meta.url), "utf8");
  assert.match(html, /<script src="\/theme-init\.js"><\/script>/);
  assert.match(html, /name="color-scheme" content="dark light"/);
});

test("the light theme replaces every token the dark theme defines", async () => {
  const styles = await readFile(new URL("./styles.css", import.meta.url), "utf8");
  const tokens = block => new Set([...block.matchAll(/(--[\w-]+):/g)].map(match => match[1]));
  const dark = styles.match(/\n:root \{([^}]*)\}/)[1];
  const light = styles.match(/:root\[data-theme="light"\] \{([^}]*)\}/)[1];
  const missing = [...tokens(dark)].filter(token => !tokens(light).has(token));
  assert.deepEqual(missing, []);
  assert.match(light, /color-scheme: light/);
});

test("overlays follow the theme instead of being white or black in the rules", async () => {
  const styles = await readFile(new URL("./styles.css", import.meta.url), "utf8");
  const rules = styles.replace(/:root[^{]*\{[^}]*\}/g, "");
  assert.doesNotMatch(rules, /rgb\(255 255 255 \//, "a hard-coded white wash would vanish on the light theme");
  assert.doesNotMatch(rules, /background: rgb\(0 0 0/);
});
