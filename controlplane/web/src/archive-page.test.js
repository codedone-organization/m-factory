import assert from "node:assert/strict";
import test from "node:test";
import React, { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

const now = new Date().toISOString();
const job = (id, title, state = "done") => ({ id, title, state, repo: "owner/repo", agent: "coding", source: "web", created_by: "alice", created_at: now, updated_at: "2026-10-01T00:00:00Z" });

async function mount(context, fetchImpl, props = {}) {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/archive" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "Event", "KeyboardEvent", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  globalThis.fetch = fetchImpl;
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    dom.window.close();
    for (const [name, descriptor] of previous) {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else delete globalThis[name];
    }
  });
  const { ArchivePage } = await server.ssrLoadModule("/src/archive-page.jsx");
  await act(async () => root.render(React.createElement(ArchivePage, props)));
  return dom;
}

async function eventually(check, attempts = 80) {
  for (let i = 0; i < attempts; i++) {
    try { check(); return; } catch (error) { if (i === attempts - 1) throw error; }
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
}

async function type(selector, value) {
  const element = document.querySelector(selector);
  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(element), "value").set;
  await act(async () => {
    setter.call(element, value);
    element.dispatchEvent(new window.Event("input", { bubbles: true }));
  });
}

const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });

test("the archive lists the finished jobs that left the board and pages through them", { timeout: 30000 }, async context => {
  const urls = [];
  await mount(context, async url => {
    urls.push(url);
    const offset = Number(new URL(url, "http://x").searchParams.get("offset"));
    const list = offset === 0 ? [job("t_1", "Old done job"), job("t_2", "Old cancelled job", "cancelled")] : [job("t_3", "Oldest job")];
    return reply(200, { tickets: list, total: 3, limit: 2, offset, has_more: offset === 0, archive_after_days: 7 });
  }, { pageSize: 2 });

  await eventually(() => assert.ok(document.querySelector("table.jobs tbody tr")));
  assert.equal(document.querySelector("h1").textContent, "Архив");
  assert.match(document.querySelector(".page-note").textContent, /через 7 дней/);
  assert.deepEqual([...document.querySelectorAll(".job-title")].map(cell => cell.textContent), ["Old done job", "Old cancelled job"]);
  assert.equal(urls[0], "/api/v1/tickets?archive=only&sort=updated&limit=2&offset=0");

  await act(async () => [...document.querySelectorAll("button")].find(button => button.textContent.includes("Вперёд")).click());
  await eventually(() => assert.deepEqual([...document.querySelectorAll(".job-title")].map(cell => cell.textContent), ["Oldest job"]));
  assert.equal(urls.at(-1), "/api/v1/tickets?archive=only&sort=updated&limit=2&offset=2");
});

test("an empty archive says so, and a failed load can be retried", { timeout: 30000 }, async context => {
  let fail = true;
  await mount(context, async () => {
    if (fail) return reply(500, { error: "database is locked" });
    return reply(200, { tickets: [], total: 0, limit: 50, offset: 0, has_more: false, archive_after_days: 7 });
  });
  await eventually(() => assert.match(document.querySelector('[role="alert"]').textContent, /database is locked/));
  assert.equal(document.querySelector("table.jobs"), null);
  fail = false;
  await act(async () => [...document.querySelectorAll("button")].find(button => /Повторить/.test(button.textContent)).click());
  await eventually(() => assert.match(document.querySelector(".empty-panel").textContent, /В архиве пока пусто/));
  assert.equal(document.querySelector('[role="alert"]'), null);
});

test("searching the archive asks for matches from the first page, and can be cleared", { timeout: 30000 }, async context => {
  const urls = [];
  await mount(context, async url => {
    urls.push(url);
    const params = new URL(url, "http://x").searchParams;
    const offset = Number(params.get("offset"));
    const q = params.get("q");
    if (q?.toLowerCase() === "кнопк") return reply(200, { tickets: [job("t_9", "Исправить кнопку входа")], total: 1, limit: 2, offset: 0, has_more: false, archive_after_days: 7 });
    if (q) return reply(200, { tickets: [], total: 0, limit: 2, offset: 0, has_more: false, archive_after_days: 7 });
    const list = offset === 0 ? [job("t_1", "Old done job"), job("t_2", "Old cancelled job", "cancelled")] : [job("t_3", "Oldest job")];
    return reply(200, { tickets: list, total: 3, limit: 2, offset, has_more: offset === 0, archive_after_days: 7 });
  }, { pageSize: 2, searchDelay: 5 });

  await eventually(() => assert.equal(document.querySelectorAll(".job-title").length, 2));
  assert.ok(document.querySelector('[role="search"] input[type="search"]'), "the archive has a search box");
  assert.equal(document.querySelector(".archive-search-clear"), null, "nothing to clear yet");

  // Searching from page two goes back to the first page of the matches.
  await act(async () => [...document.querySelectorAll("button")].find(button => button.textContent.includes("Вперёд")).click());
  await eventually(() => assert.deepEqual([...document.querySelectorAll(".job-title")].map(cell => cell.textContent), ["Oldest job"]));
  await type('input[type="search"]', "  Кнопк");
  await eventually(() => assert.deepEqual([...document.querySelectorAll(".job-title")].map(cell => cell.textContent), ["Исправить кнопку входа"]));
  assert.equal(urls.at(-1), "/api/v1/tickets?archive=only&sort=updated&limit=2&offset=0&q=%D0%9A%D0%BD%D0%BE%D0%BF%D0%BA");
  assert.match(document.querySelector(".archive-found").textContent, /Найдено: 1/);

  await type('input[type="search"]', "ничего");
  await eventually(() => assert.match(document.querySelector(".empty").textContent, /Ничего не найдено по запросу «ничего»/));
  assert.equal(document.querySelector("table.jobs"), null);
  assert.doesNotMatch(document.body.textContent, /В архиве пока пусто/, "a search with no matches is not an empty archive");

  await act(async () => [...document.querySelectorAll(".empty button")].find(button => /Сбросить поиск/.test(button.textContent)).click());
  await eventually(() => assert.deepEqual([...document.querySelectorAll(".job-title")].map(cell => cell.textContent), ["Old done job", "Old cancelled job"]));
  assert.equal(document.querySelector('input[type="search"]').value, "");
  assert.equal(document.querySelector(".archive-found"), null);
});
