import assert from "node:assert/strict";
import test from "node:test";
import React, { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

function setupDOM() {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/settings/interface" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "Event", "localStorage", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  return {
    dom,
    cleanup() {
      dom.window.close();
      for (const [name, descriptor] of previous) {
        if (descriptor) Object.defineProperty(globalThis, name, descriptor);
        else delete globalThis[name];
      }
    },
  };
}

async function eventually(check, attempts = 60) {
  for (let i = 0; i < attempts; i++) {
    try { check(); return; } catch (error) { if (i === attempts - 1) throw error; }
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
}

async function render(context, { serverLanguage = "ru", interfaceLanguage = "ru", factoryLanguage = "en" } = {}) {
  const { dom, cleanup } = setupDOM();
  if (serverLanguage) localStorage.setItem("m-factory-server-language", serverLanguage);
  globalThis.fetch = async url => {
    if (url === "/api/v1/factory") return { ok: true, status: 200, json: async () => ({ language: factoryLanguage, pipelines: [] }) };
    throw new Error(`unexpected ${url}`);
  };
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });
  const i18n = await server.ssrLoadModule("/src/i18n.js");
  i18n.setLanguage(interfaceLanguage);
  const { InterfacePage } = await server.ssrLoadModule("/src/interface-settings.jsx");
  const reloads = [];
  await act(async () => root.render(React.createElement(InterfacePage, { onReload: () => reloads.push(localStorage.getItem("m-factory-language")) })));
  return { dom, reloads };
}

async function choose(dom, value) {
  const select = document.querySelector("#interface-language");
  await act(async () => {
    select.value = value;
    select.dispatchEvent(new dom.window.Event("change", { bubbles: true }));
  });
}

test("Settings → Interface follows the server until this browser picks a language", { timeout: 30000 }, async context => {
  const { dom, reloads } = await render(context);
  const select = document.querySelector("#interface-language");
  assert.equal(select.value, "", "no personal choice yet");
  assert.deepEqual([...select.options].map(option => option.textContent), ["Как на сервере (Русский)", "Русский", "English"]);
  await eventually(() => assert.equal(document.querySelector(".settings-language-value").textContent, "English"));
  assert.match(document.body.textContent, /Язык текстов фабрики/);

  await choose(dom, "en");
  assert.equal(localStorage.getItem("m-factory-language"), "en");
  assert.deepEqual(reloads, ["en"], "the page reloads to speak English");

  await choose(dom, "ru");
  assert.deepEqual(reloads, ["en"], "Russian is already showing, so nothing reloads");
  assert.equal(localStorage.getItem("m-factory-language"), "ru");
  assert.equal(document.querySelector("#interface-language").value, "ru", "the choice stays selected without a reload");

  await choose(dom, "");
  assert.equal(localStorage.getItem("m-factory-language"), null, "following the server clears the choice");
});

test("Settings → Interface speaks English when English is chosen", { timeout: 30000 }, async context => {
  const { dom, reloads } = await render(context, { serverLanguage: "ru", interfaceLanguage: "en", factoryLanguage: "ru" });
  await eventually(() => assert.equal(document.querySelector(".settings-language-value").textContent, "Русский"));
  const select = document.querySelector("#interface-language");
  assert.equal(select.options[0].textContent, "Same as the server (Русский)");
  assert.doesNotMatch(document.querySelector("h1, h2").textContent, /[А-Яа-яЁё]/);

  await choose(dom, "");
  assert.deepEqual(reloads, [null], "going back to the server's Russian reloads the page");
});

test("Settings → Interface says so when the browser will not keep the choice", { timeout: 30000 }, async context => {
  const { dom, reloads } = await render(context);
  const refuse = () => { throw new Error("QuotaExceededError"); };
  Object.defineProperty(globalThis, "localStorage", { configurable: true, writable: true, value: { getItem: () => null, setItem: refuse, removeItem: refuse } });
  await choose(dom, "en");
  assert.deepEqual(reloads, [], "no reload that would lose the choice");
  assert.match(document.querySelector('[role="alert"]').textContent, /не сохраняет настройки/);
  assert.equal(document.querySelector("#interface-language").value, "");
});
