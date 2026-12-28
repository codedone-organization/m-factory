import assert from "node:assert/strict";
import test from "node:test";
import { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

async function eventually(check, attempts = 80) {
  for (let i = 0; i < attempts; i++) {
    try { check(); return; } catch (error) { if (i === attempts - 1) throw error; }
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
}

async function mountApp(context, { url, fetchImpl }) {
  const dom = new JSDOM('<div id="root"></div>', { url });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "KeyboardEvent", "HTMLElement", "getComputedStyle", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  globalThis.fetch = fetchImpl;
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom" });
  let root;
  context.after(async () => {
    globalThis.IS_REACT_ACT_ENVIRONMENT = true;
    await act(async () => root?.unmount());
    await server.close();
    dom.window.close();
    for (const [name, descriptor] of previous) {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else delete globalThis[name];
    }
  });
  globalThis.IS_REACT_ACT_ENVIRONMENT = false;
  root = (await server.ssrLoadModule("/src/main.jsx")).appRoot;
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
}

const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });

// stream answers a chat request with one JSON event per line.
function stream(events) {
  const encoder = new TextEncoder();
  return { ok: true, status: 200, body: new ReadableStream({ start(controller) { for (const event of events) controller.enqueue(encoder.encode(`${JSON.stringify(event)}\n`)); controller.close(); } }) };
}

function app(role, chat, calls) {
  return async (url, options = {}) => {
    if (url === "/api/v1/auth/status") return reply(200, { authenticated: true, methods: [], token_signin_enabled: true });
    if (url === "/api/v1/me") return reply(200, { auth_method: "token", role, version: "v1.0.0", token_name: "alice" });
    if (url === "/api/v1/runners") return reply(200, { runners: [], queue: { waiting: 0 } });
    if (url === "/api/v1/setup") return reply(200, { ready: true, checks: [], projects: [] });
    if (url === "/api/v1/ai") return reply(200, { harness: "codex", available: true, repositories: ["acme/app", "acme/lib"] });
    if (url === "/api/v1/ai/chat") { calls.push(JSON.parse(options.body)); return chat(calls.length); }
    if (url === "/api/v1/reload" && options.method === "POST") { calls.push({ reload: true }); return reply(200, { changed: ["server.default_pipeline: a -> b"] }); }
    if (url.startsWith("/api/v1/stats")) return reply(200, { days: 14, jobs: { total: 0 }, runs: { total: 0 }, prs: { opened: 0, merged: 0 }, daily: [], presets: [], repos: [], steps: [], cycle: {}, touches: {} });
    if (url.startsWith("/api/v1/tickets")) return reply(200, { tickets: [], total: 0, limit: 50, offset: 0, has_more: false, done_total: 0, done_limit: 20 });
    return reply(404, { error: `unexpected ${url}` });
  };
}

async function type(selector, value) {
  const element = document.querySelector(selector);
  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(element), "value").set;
  await act(async () => {
    setter.call(element, value);
    element.dispatchEvent(new window.Event("input", { bubbles: true }));
  });
}

const links = () => [...document.querySelectorAll("nav a")].map(link => link.textContent);

test("AI: an admin chats, the conversation goes along with each message, and the configuration can be applied", { timeout: 30000 }, async context => {
  const calls = [];
  await mountApp(context, {
    url: "http://localhost/#/ai",
    fetchImpl: app("admin", count => count === 1
      ? stream([{ type: "action", text: "Read config.yaml" }, { type: "text", text: "The default pipeline is coding." }, { type: "done" }])
      : stream([{ type: "error", text: "codex is not logged in" }, { type: "done" }]), calls),
  });

  await eventually(() => assert.equal(document.querySelector("h1")?.textContent, "AI"));
  assert.ok(links().includes("AI"), "an admin sees the AI item in the menu");
  assert.equal(document.querySelector("nav a[aria-current=page]").textContent, "AI");
  await eventually(() => assert.match(document.querySelector(".page-sub").textContent, /Codex.*репозитории только читает \(2\)/));
  assert.equal(document.querySelector('button[aria-label="Отправить"]').disabled, true, "nothing to send yet");

  await type("#ai-message", "Какой пайплайн по умолчанию?");
  await act(async () => document.querySelector('button[aria-label="Отправить"]').click());
  await eventually(() => assert.equal(document.querySelector(".ai-message-agent .ai-text")?.textContent, "The default pipeline is coding."));
  assert.deepEqual(calls[0], { messages: [{ role: "user", content: "Какой пайплайн по умолчанию?" }] });
  assert.deepEqual([...document.querySelectorAll(".ai-actions li")].map(item => item.textContent), ["Read config.yaml"]);
  assert.equal(document.querySelector("#ai-message").value, "", "the composer is cleared");

  // The second message carries the first answer; a failure shows on the answer.
  await type("#ai-message", "Почему?");
  await act(async () => document.querySelector("#ai-message").dispatchEvent(new window.KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true })));
  await eventually(() => assert.equal(document.querySelector(".ai-error")?.textContent, "codex is not logged in"));
  assert.deepEqual(calls[1].messages.map(message => [message.role, message.content]), [
    ["user", "Какой пайплайн по умолчанию?"], ["assistant", "The default pipeline is coding."], ["user", "Почему?"],
  ]);

  await act(async () => [...document.querySelectorAll("button")].find(button => button.textContent.includes("Применить конфигурацию")).click());
  await eventually(() => assert.match(document.querySelector(".ai-applied")?.textContent || "", /Применено: server\.default_pipeline: a -> b/));
  assert.ok(calls.some(call => call.reload));

  // Going to another page and back keeps the conversation and the draft.
  await type("#ai-message", "незаконченная мысль");
  await act(async () => document.querySelector('nav a[href="#/runners"]').click());
  await eventually(() => assert.equal(document.querySelector("h1")?.textContent, "Раннеры"));
  assert.equal(document.querySelector(".ai-page"), null);
  await act(async () => document.querySelector('nav a[href="#/ai"]').click());
  await eventually(() => assert.equal(document.querySelectorAll(".ai-message").length, 4));
  assert.equal(document.querySelector(".ai-message-agent .ai-text").textContent, "The default pipeline is coding.");
  assert.equal(document.querySelector("#ai-message").value, "незаконченная мысль");

  await act(async () => [...document.querySelectorAll("button")].find(button => button.textContent.includes("Новый чат")).click());
  assert.equal(document.querySelectorAll(".ai-message").length, 0, "a new chat starts empty");
});

test("AI: Shift+Enter does not send", { timeout: 30000 }, async context => {
  const calls = [];
  await mountApp(context, { url: "http://localhost/#/ai", fetchImpl: app("admin", () => stream([{ type: "text", text: "x" }]), calls) });
  await eventually(() => assert.ok(document.querySelector("#ai-message")));
  await type("#ai-message", "draft");
  await act(async () => document.querySelector("#ai-message").dispatchEvent(new window.KeyboardEvent("keydown", { key: "Enter", shiftKey: true, bubbles: true, cancelable: true })));
  assert.deepEqual(calls, []);
});

test("AI: members and viewers have no AI item and are sent away from #/ai", { timeout: 30000 }, async context => {
  const calls = [];
  await mountApp(context, { url: "http://localhost/#/ai", fetchImpl: app("member", () => stream([]), calls) });
  await eventually(() => assert.ok(links().length > 0));
  assert.deepEqual(links(), ["Обзор", "Задачи", "Архив", "Автоматизации", "Раннеры", "Настройки"]);
  await eventually(() => assert.equal(window.location.hash, "#/dashboard"));
  assert.equal(document.querySelector(".ai-page"), null);
  assert.deepEqual(calls, []);
});

test("Theme: the toggle switches between light and dark and remembers the choice", { timeout: 30000 }, async context => {
  await mountApp(context, { url: "http://localhost/#/dashboard", fetchImpl: app("admin", () => stream([]), []) });
  document.documentElement.dataset.theme = "dark";
  await eventually(() => assert.ok(document.querySelector(".theme-toggle")));
  const toggle = () => document.querySelector(".theme-toggle");
  assert.equal(toggle().getAttribute("aria-label"), "Включить светлую тему");
  await act(async () => toggle().click());
  assert.equal(document.documentElement.dataset.theme, "light");
  assert.equal(window.localStorage.getItem("m-factory-theme"), "light");
  assert.equal(toggle().getAttribute("aria-label"), "Включить тёмную тему");
  await act(async () => toggle().click());
  assert.equal(document.documentElement.dataset.theme, "dark");
  assert.equal(window.localStorage.getItem("m-factory-theme"), "dark");
});
