import assert from "node:assert/strict";
import test from "node:test";
import { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

// With English chosen, every page of the app, its empty and error states
// included, shows no Russian. The fixtures are English, so any Cyrillic on
// screen is an interface text that missed t().
test("the whole interface speaks English when English is chosen", { timeout: 60000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "KeyboardEvent", "HTMLElement", "getComputedStyle", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const now = new Date().toISOString();
  const ticket = { id: "t_new", state: "done", repo: "owner/repo", agent: "coding", pr_number: 44, title: "Center the toasts", created_by: "alice", created_at: now, updated_at: now };
  const failed = { ...ticket, id: "t_failed", state: "failed", title: "Broken build", pr_number: undefined };
  const run = { id: "run_1", ticket_id: "t_new", kind: "agent", runner: "runner-1", status: "failed", started_at: now, ended_at: now, stages: [{ name: "checkout", state: "succeeded", duration_millis: 5088 }, { name: "test", state: "failed", duration_millis: 900, error: "command exited with status 1" }] };
  const pipeline = { name: "coding", description: "Implement the prompt.", usage: ["job"], source: "factory/factory.yaml", steps: [{ name: "checkout", agents: [] }, { name: "implement", agents: [{ name: "implement", harness: "claude" }] }] };
  const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });
  globalThis.fetch = async (url, options = {}) => {
    if (url === "/api/v1/auth/status") return reply(200, { authenticated: true, methods: [], token_signin_enabled: true, language: "en" });
    if (url === "/api/v1/me") return reply(200, { auth_method: "token", role: "admin", version: "v1.0.0", token_name: "alice" });
    if (url === "/api/v1/setup") return reply(200, { ready: false, checks: [{ name: "Gitea", ok: true, required: true, detail: "Connected" }, { name: "Runner", ok: false, required: true, detail: "No runner yet", fix: "Start a runner" }], projects: [] });
    if (url === "/api/v1/repositories") return reply(200, { repositories: ["owner/repo"] });
    if (url === "/api/v1/tickets" || url.startsWith("/api/v1/tickets?")) return reply(200, { tickets: [ticket, failed], total: 2, limit: 50, offset: 0, has_more: false, done_total: 1, done_limit: 20 });
    if (url === "/api/v1/tickets/t_new") return reply(200, { ticket, entries: [{ id: 1, kind: "request", author: "alice", body: "Center the toasts", created_at: now }], runs: [run], steps: [{ name: "checkout", agents: [] }, { name: "test", agents: [] }] });
    if (url.startsWith("/api/v1/runs/run_1/events")) return reply(200, { cursor: 0, events: [] });
    if (url === "/api/v1/pipelines") return reply(200, { default: "coding", pipelines: [pipeline] });
    if (url === "/api/v1/runners") return reply(200, { runners: [], queue: { waiting: 0 } });
    if (url === "/api/v1/agents") return reply(200, { agents: [] });
    if (url === "/api/v1/automations") return reply(200, { automations: [] });
    if (url === "/api/v1/factory") return reply(200, { layout: "consolidated", language: "en", default_pipeline: "coding", edit_locations: { pipelines: "factory/factory.yaml", agents: "factory/agents/", scripts: "factory/scripts/", automations: "factory/automations/", default_pipeline: "config.yaml" }, pipelines: [pipeline], agents: [], automations: [] });
    // Everything else fails, so the pages' error states are checked too.
    return reply(500, { error: "unavailable" });
  };
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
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
  (await server.ssrLoadModule("/src/i18n.js")).setLanguage("en");
  globalThis.IS_REACT_ACT_ENVIRONMENT = false;
  root = (await server.ssrLoadModule("/src/main.jsx")).appRoot;
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;

  const russianOnScreen = () => {
    // A language is named in itself (Settings → Interface offers "Русский").
    const text = document.body.textContent.replaceAll("Русский", "");
    const labels = [...document.querySelectorAll("[aria-label],[title],[placeholder]")].map(element => [element.getAttribute("aria-label"), element.getAttribute("title"), element.getAttribute("placeholder")].join(" "));
    return [text, ...labels].join("\n").split("\n").filter(line => /[А-Яа-яЁё]/.test(line)).map(line => line.trim().slice(0, 160));
  };
  const visit = async (hash, ready) => {
    await act(async () => { window.location.hash = hash; window.dispatchEvent(new window.HashChangeEvent("hashchange")); });
    await eventually(() => assert.ok(ready(), `${hash} did not render: ${document.querySelector("main")?.innerHTML.slice(0, 600)}`));
    await act(() => new Promise(resolve => setTimeout(resolve, 100)));
    assert.deepEqual(russianOnScreen(), [], `${hash} shows Russian`);
  };

  await eventually(() => assert.ok(document.querySelector("nav a")));
  assert.equal(document.documentElement.lang, "en");
  await visit("#/jobs", () => document.querySelector("h1")?.textContent === "Jobs");
  await visit("#/jobs/t_new", () => document.querySelector("h1")?.textContent === "Center the toasts");
  await visit("#/archive", () => document.querySelector("h1"));
  await visit("#/dashboard", () => document.querySelector("h1"));
  await visit("#/automations", () => document.querySelector("h1"));
  await visit("#/runners", () => document.querySelector("h1"));
  await visit("#/new", () => document.querySelector("h1"));
  for (const page of ["overview", "projects", "forges", "tokens", "team", "factory", "account", "interface"]) {
    await visit(`#/settings/${page}`, () => document.querySelector(".settings-nav-item-active") && document.querySelector(".settings-body h1, .settings-body h2"));
  }
});

async function eventually(check, attempts = 100) {
  for (let i = 0; i < attempts; i++) {
    try { check(); return; } catch (error) { if (i === attempts - 1) throw error; }
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
}
