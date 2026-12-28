import assert from "node:assert/strict";
import test from "node:test";
import React, { act } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

const now = new Date().toISOString();
const ticket = { id: "t_1", title: "Fix the toasts", repo: "owner/repo", agent: "default", source: "web", state: "done", created_at: now, updated_at: now };
const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });

async function eventually(check, attempts = 80) {
  for (let i = 0; i < attempts; i++) {
    try { check(); return; } catch (error) { if (i === attempts - 1) throw error; }
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
}

async function mount(context, fetchImpl, render) {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "Event", "localStorage", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  globalThis.fetch = fetchImpl;
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  dom.window.localStorage.setItem("m-factory-jobs-view", "board");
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
  await act(async () => root.render(await render(server)));
}

test("canArchive is true only for a finished job that is not archived yet", { timeout: 30000 }, async context => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  context.after(() => server.close());
  const { canArchive } = await server.ssrLoadModule("/src/archive-job.jsx");
  assert.equal(canArchive({ state: "done" }), true);
  assert.equal(canArchive({ state: "cancelled" }), true);
  assert.equal(canArchive({ state: "done" }, true), false, "already in the archive");
  for (const state of ["new", "working", "waiting", "pr_ready", "failed"]) assert.equal(canArchive({ state }), false, state);
  assert.equal(canArchive(undefined), false);
});

test("a finished job's page offers Поместить в архив, and an archived job says so instead", { timeout: 30000 }, async context => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  context.after(() => server.close());
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  const page = (detail, role) => renderToStaticMarkup(React.createElement(JobView, { detail, role }));

  assert.match(page({ ticket }), /Поместить в архив/);
  assert.match(page({ ticket: { ...ticket, state: "cancelled" } }), /Поместить в архив/);
  const archived = page({ ticket, archived: true });
  assert.doesNotMatch(archived, /Поместить в архив/);
  assert.match(archived, /В архиве/);
  for (const state of ["failed", "working", "new"]) assert.doesNotMatch(page({ ticket: { ...ticket, state } }), /Поместить в архив/, state);
  assert.doesNotMatch(page({ ticket }, "viewer"), /Поместить в архив/, "a viewer cannot change jobs");
  assert.doesNotMatch(page({ ticket }), /В архиве/);
});

test("clicking Поместить в архив posts to /archive and refreshes the page", { timeout: 30000 }, async context => {
  const calls = [];
  let refreshed = 0;
  await mount(context, async (url, init = {}) => {
    calls.push({ url, method: init.method || "GET" });
    return reply(200, { ...ticket });
  }, async server => {
    const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
    return React.createElement(JobView, { detail: { ticket }, onChange: () => { refreshed++; } });
  });
  const button = [...document.querySelectorAll(".job-actions button")].find(item => item.textContent.includes("Поместить в архив"));
  assert.ok(button, "expected the archive button");
  await act(async () => button.dispatchEvent(new window.MouseEvent("click", { bubbles: true })));
  assert.deepEqual(calls.filter(call => call.url !== "/api/v1/tags"), [{ url: "/api/v1/tickets/t_1/archive", method: "POST" }]);
  assert.equal(refreshed, 1);
});

test("a failed archive request is shown next to the button", { timeout: 30000 }, async context => {
  await mount(context, async () => reply(409, { error: "only a finished job can be archived" }), async server => {
    const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
    return React.createElement(JobView, { detail: { ticket } });
  });
  await act(async () => [...document.querySelectorAll(".job-actions button")].find(item => item.textContent.includes("Поместить в архив")).dispatchEvent(new window.MouseEvent("click", { bubbles: true })));
  await eventually(() => assert.match(document.querySelector('.job-actions [role="alert"]').textContent, /only a finished job/));
});

test("only cards in the board's Готово column have an archive button, and it takes the job off the board", { timeout: 30000 }, async context => {
  const finished = { ...ticket, id: "t_done", title: "Finished job" };
  const reviewing = { ...ticket, id: "t_review", title: "In review", state: "pr_ready", pr_number: 7 };
  const failed = { ...ticket, id: "t_failed", title: "Failed job", state: "failed" };
  let archived = false;
  const calls = [];
  await mount(context, async (url, init = {}) => {
    calls.push(`${init.method || "GET"} ${url}`);
    if (url === "/api/v1/tickets/t_done/archive") { archived = true; return reply(200, finished); }
    if (url.startsWith("/api/v1/tickets?")) {
      const list = [reviewing, failed, ...(archived ? [] : [finished])];
      return reply(200, { tickets: list, total: list.length, limit: 20, offset: 0, has_more: false, done_total: archived ? 0 : 1, done_limit: 20 });
    }
    return reply(200, { repositories: [], tags: [] });
  }, async server => {
    const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
    return React.createElement(JobsPage, { runners: [], role: "admin" });
  });
  await eventually(() => assert.ok(document.querySelector(".board-card")));
  const cards = [...document.querySelectorAll(".board-card")];
  const withButton = cards.filter(card => card.querySelector(".board-card-archive")).map(card => card.querySelector(".board-card-title").textContent);
  assert.deepEqual(withButton, ["Finished job"]);

  await act(async () => document.querySelector(".board-card-archive").dispatchEvent(new window.MouseEvent("click", { bubbles: true })));
  assert.ok(calls.includes("POST /api/v1/tickets/t_done/archive"), calls.join("\n"));
  await eventually(() => assert.deepEqual([...document.querySelectorAll(".board-card-title")].map(link => link.textContent).sort(), ["Failed job", "In review"]));
});

test("a viewer sees no archive button on the board", { timeout: 30000 }, async context => {
  await mount(context, async url => {
    if (url.startsWith("/api/v1/tickets?")) return reply(200, { tickets: [ticket], total: 1, limit: 20, offset: 0, has_more: false, done_total: 1, done_limit: 20 });
    return reply(200, { repositories: [], tags: [] });
  }, async server => {
    const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
    return React.createElement(JobsPage, { runners: [], role: "viewer" });
  });
  await eventually(() => assert.ok(document.querySelector(".board-card")));
  assert.equal(document.querySelector(".board-card-archive"), null);
});
