import assert from "node:assert/strict";
import test from "node:test";
import React, { act } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { JSDOM } from "jsdom";
import { createServer } from "vite";
import { setGiteaURL } from "./jobs.js";

setGiteaURL("https://gitea.test");

const now = new Date().toISOString();
const ticket = { id: "t_1", title: "Fix the toasts", repo: "owner/repo", agent: "default", created_at: now, updated_at: now };

test("a failed job says why at the top, and a result's links can be clicked", { timeout: 30000 }, async context => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  context.after(() => server.close());
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  const page = detail => renderToStaticMarkup(React.createElement(JobView, { detail }));

  const failed = page({
    ticket: { ...ticket, state: "failed" },
    entries: [{ id: 1, kind: "request", author: "alice", body: "Fix it", created_at: now }, { id: 2, kind: "message", author: "m-factory", body: "M-Factory could not look up the account runs commit as: Gitea replied 401.", created_at: now }],
    runs: [{ id: "run_1", status: "failed", started_at: now, ended_at: now }],
  });
  const panel = /<section class="panel job-failure"[^>]*>(.*?)<\/section>/.exec(failed);
  assert.ok(panel, failed);
  assert.match(panel[1], /could not look up the account runs commit as: Gitea replied 401\.</);
  assert.ok(failed.indexOf("job-failure") < failed.indexOf("Попытка 1"), "the reason comes before the attempts");
  assert.doesNotMatch(failed, /class="pipeline"/, "a run with no steps draws no empty pipeline");

  const withSpec = page({
    ticket: { ...ticket, state: "failed" },
    specification: { "requirements.md": "# Requirements\n<script>unsafe</script>", "acceptance-criteria.md": "# Criteria" },
  });
  assert.match(withSpec, /<summary class="label">Открыть спецификацию<\/summary>/);
  assert.match(withSpec, /requirements\.md/);
  assert.match(withSpec, /&lt;script&gt;unsafe&lt;\/script&gt;/);
  assert.doesNotMatch(failed, /Открыть спецификацию/);

  const reported = page({
    ticket: { ...ticket, state: "failed" },
    entries: [{ id: 1, kind: "message", author: "m-factory", body: "The tests would not pass.", created_at: now }],
    runs: [
      { id: "run_1", status: "succeeded", started_at: now, ended_at: now, report: { summary: "An older result." } },
      { id: "run_2", status: "failed", started_at: now, ended_at: now, report: { summary: "The tests would not pass." } },
    ],
  });
  assert.match(reported, /class="panel job-failure"/, reported);
  assert.equal(reported.split("The tests would not pass.").length - 1, 2, "the reason shows once in the panel and once in History");
  assert.doesNotMatch(reported, /id="job-result"/, "a failed job shows no Result beside its reason");
  assert.doesNotMatch(reported, /An older result\./, "an earlier attempt's result does not show under the reason");

  const done = page({
    ticket: { ...ticket, state: "done" },
    runs: [{ id: "run_1", status: "succeeded", started_at: now, ended_at: now, report: { summary: "Merged: https://gitea.test/owner/repo/pulls/642" } }],
  });
  assert.match(done, /Merged: <a href="https:\/\/gitea.test\/owner\/repo\/pulls\/642" target="_blank" rel="noreferrer">https:\/\/gitea.test\/owner\/repo\/pulls\/642<\/a>/);
  assert.doesNotMatch(done, /job-failure/, "a job that passed shows no failure");
});

test("a run that failed before any step started says no steps ran", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs/t_1" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const asked = [];
  globalThis.fetch = async url => {
    asked.push(url);
    return { ok: true, status: 200, json: async () => ({ events: [], cursor: 0 }) };
  };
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
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  const detail = { ticket: { ...ticket, state: "failed" }, runs: [{ id: "run_1", status: "failed", started_at: now, ended_at: now }] };
  await act(async () => root.render(React.createElement(JobView, { detail })));
  for (let i = 0; i < 50 && !document.body.textContent.includes("Ни один шаг не выполнялся."); i++) {
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
  assert.deepEqual(asked.filter(url => url !== "/api/v1/tags"), ["/api/v1/runs/run_1/events?after=0"]);
  assert.match(document.querySelector(".run").textContent, /Ни один шаг не выполнялся\./);
  assert.doesNotMatch(document.body.textContent, /Загрузка шагов/);
});

test("pr_ready stands out as Needs you, shows Run again and Cancel, and active jobs offer Cancel only", { timeout: 30000 }, async context => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  context.after(() => server.close());
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  const page = (detail, role = "admin") => renderToStaticMarkup(React.createElement(JobView, { detail, role }));

  const queued = page({ ticket: { ...ticket, state: "working" }, runs: [{ id: "run_1", status: "queued" }] });
  assert.match(queued, />Отменить<\/button>/);
  assert.doesNotMatch(queued, />Запустить снова<\/button>/);
  assert.doesNotMatch(queued, />Удалить<\/button>/);

  const running = page({ ticket: { ...ticket, state: "working" }, runs: [{ id: "run_1", status: "running", started_at: now }] });
  assert.match(running, />Отменить<\/button>/);
  assert.doesNotMatch(running, />Запустить снова<\/button>/);
  assert.doesNotMatch(running, />Удалить<\/button>/);

  const needsReviewDetail = {
    ticket: { ...ticket, state: "pr_ready", pr_number: 12, pr_state: "open", pr_state_at: now },
    steps: [{ name: "merge-gate", agents: [] }, { name: "merge", agents: [] }],
    runs: [{
      id: "run_1",
      status: "succeeded",
      started_at: now,
      ended_at: now,
      report: { summary: "Left open: merge gate requires human review." },
      stages: [
        { name: "merge-gate", state: "succeeded", duration_millis: 12000 },
        { name: "merge", state: "succeeded", duration_millis: 1000 },
      ],
    }],
  };
  const needsReview = page(needsReviewDetail, "admin");
  assert.match(needsReview, /class="pill pill-warning"[^>]*>.*<span>Нужны вы<\/span><\/span>/);
  assert.match(needsReview, /data-state="held"[^>]*>.*merge.*Удержан/);
  assert.match(needsReview, /class="job-pr-value">.*#12<\/a> · Открыт <time/);
  assert.match(needsReview, />Запустить снова<\/button>/);
  assert.match(needsReview, />Отменить<\/button>/);
  assert.match(needsReview, />Удалить<\/button>/);

  const needsReviewMember = page(needsReviewDetail, "member");
  assert.match(needsReviewMember, />Запустить снова<\/button>/);
  assert.match(needsReviewMember, />Отменить<\/button>/);
  assert.doesNotMatch(needsReviewMember, />Удалить<\/button>/);

  const needsReviewViewer = page(needsReviewDetail, "viewer");
  assert.doesNotMatch(needsReviewViewer, />Запустить снова<\/button>/);
  assert.doesNotMatch(needsReviewViewer, />Отменить<\/button>/);
  assert.doesNotMatch(needsReviewViewer, />Удалить<\/button>/);

  const heldShipping = page({
    ticket: { ...ticket, state: "pr_ready", pr_number: 13, pr_state: "open", pr_state_at: now, shipping: '{"hold":"merge gate requires human review"}' },
    steps: [{ name: "merge-gate", agents: [] }, { name: "merge", agents: [] }],
    runs: [{
      id: "run_1",
      status: "succeeded",
      started_at: now,
      ended_at: now,
      stages: [
        { name: "merge-gate", state: "succeeded", duration_millis: 12000 },
        { name: "merge", state: "succeeded", duration_millis: 1000 },
      ],
    }],
  });
  assert.match(heldShipping, /class="pill pill-warning"[^>]*>.*<span>Нужны вы<\/span><\/span>/);
  assert.match(heldShipping, /data-state="held"[^>]*>.*merge.*Удержан/);
  assert.match(heldShipping, />Запустить снова<\/button>/);
  assert.match(heldShipping, />Отменить<\/button>/);
  assert.match(heldShipping, />Удалить<\/button>/);

  const waitingForCI = page({
    ticket: { ...ticket, state: "pr_ready", pr_number: 14, pr_state: "open", pr_state_at: now, shipping: '{"since":"2026-11-27T15:00:00Z","head":"abc"}' },
    steps: [{ name: "merge-gate", agents: [] }, { name: "merge", agents: [] }],
    runs: [{
      id: "run_1",
      status: "succeeded",
      started_at: now,
      ended_at: now,
      stages: [
        { name: "merge-gate", state: "succeeded", duration_millis: 12000 },
        { name: "merge", state: "succeeded", duration_millis: 1000 },
      ],
    }],
  });
  assert.match(waitingForCI, /class="pill pill-info"[^>]*>.*state-working.*<span>Ожидает CI<\/span><\/span>/);
  assert.doesNotMatch(waitingForCI, /data-state="held"/, "auto-merging PR waiting on CI must not mark merge Held");
  assert.doesNotMatch(waitingForCI, /Нужны вы/);
  assert.match(waitingForCI, />Отменить<\/button>/);
  assert.doesNotMatch(waitingForCI, />Запустить снова<\/button>/);
  assert.doesNotMatch(waitingForCI, />Удалить<\/button>/);

  for (const endedState of ["done", "failed", "cancelled"]) {
    const endedDetail = {
      ticket: { ...ticket, state: endedState },
      steps: [{ name: "merge", agents: [] }],
      runs: [{ id: "run_1", status: endedState === "done" ? "succeeded" : endedState, started_at: now, ended_at: now, stages: [{ name: "merge", state: "succeeded", duration_millis: 1000 }] }],
    };
    const asAdmin = page(endedDetail, "admin");
    assert.match(asAdmin, />Запустить снова<\/button>/, `${endedState} admin shows Run again`);
    assert.doesNotMatch(asAdmin, />Отменить<\/button>/, `${endedState} admin hides Cancel`);
    assert.match(asAdmin, />Удалить<\/button>/, `${endedState} admin shows Delete`);

    const asMember = page(endedDetail, "member");
    assert.match(asMember, />Запустить снова<\/button>/, `${endedState} member shows Run again`);
    assert.doesNotMatch(asMember, />Отменить<\/button>/, `${endedState} member hides Cancel`);
    assert.doesNotMatch(asMember, />Удалить<\/button>/, `${endedState} member hides Delete`);

    const asViewer = page(endedDetail, "viewer");
    assert.doesNotMatch(asViewer, />Запустить снова<\/button>/, `${endedState} viewer hides Run again`);
    assert.doesNotMatch(asViewer, />Отменить<\/button>/, `${endedState} viewer hides Cancel`);
    assert.doesNotMatch(asViewer, />Удалить<\/button>/, `${endedState} viewer hides Delete`);
  }

  const done = page({
    ticket: { ...ticket, state: "done" },
    steps: [{ name: "merge", agents: [] }],
    runs: [{ id: "run_1", status: "succeeded", started_at: now, ended_at: now, stages: [{ name: "merge", state: "succeeded", duration_millis: 1000 }] }],
  });
  assert.match(done, /class="pill pill-success"[^>]*>.*<span>Готово<\/span><\/span>/);
  assert.doesNotMatch(done, /data-state="held"/);
});

test("clicking Cancel on an active job posts to cancel and refreshes, or shows an error", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs/t_1" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const calls = [];
  let failCancel = false;
  globalThis.fetch = async (url, init = {}) => {
    calls.push({ url, method: init.method || "GET" });
    if (url.endsWith("/cancel")) {
      if (failCancel) return { ok: false, status: 409, json: async () => ({ error: "ticket has already ended" }) };
      return { ok: true, status: 200, json: async () => ({ ...ticket, state: "cancelled" }) };
    }
    return { ok: true, status: 200, json: async () => ({ events: [], cursor: 0 }) };
  };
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
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  let refreshed = 0;
  const detail = { ticket: { ...ticket, state: "working" }, runs: [{ id: "run_1", status: "running", started_at: now }] };
  await act(async () => root.render(React.createElement(JobView, { detail, onChange: () => { refreshed++; } })));

  const cancelButton = () => [...document.querySelectorAll(".job-actions button")].find(button => button.textContent.includes("Отменить"));
  assert.ok(cancelButton(), "expected a Cancel button");
  await act(async () => cancelButton().dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.ok(calls.some(call => call.url === "/api/v1/tickets/t_1/cancel" && call.method === "POST"), `calls = ${JSON.stringify(calls)}`);
  assert.equal(refreshed, 1);

  failCancel = true;
  await act(async () => cancelButton().dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.match(document.querySelector('.job-actions [role="alert"]').textContent, /ticket has already ended/);
});

test("JobPage stops polling on terminal jobs and restarts polling on Run again", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs/t_1" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const scheduled = new Map();
  let nextTimerID = 1;
  dom.window.setTimeout = (fn, delay) => {
    const id = nextTimerID++;
    scheduled.set(id, { fn, delay });
    return id;
  };
  dom.window.clearTimeout = id => { scheduled.delete(id); };

  const ticketRequests = [];
  const responses = [
    { ticket: { ...ticket, state: "working" }, entries: [], runs: [{ id: "run_1", status: "running", started_at: now }] },
    { ticket: { ...ticket, state: "done", pr_number: 12, pr_state: "merged" }, entries: [], runs: [{ id: "run_1", status: "succeeded", started_at: now, ended_at: now }] },
    { ticket: { ...ticket, state: "working" }, entries: [], runs: [{ id: "run_1", status: "succeeded", started_at: now, ended_at: now }, { id: "run_2", status: "queued" }] },
  ];
  let responseIndex = 0;
  let rerunCalls = 0;
  globalThis.fetch = async (url, init = {}) => {
    if (url === "/api/v1/tickets/t_1" && (!init.method || init.method === "GET")) {
      const payload = responses[Math.min(responseIndex++, responses.length - 1)];
      ticketRequests.push(payload.ticket.state);
      return { ok: true, status: 200, json: async () => payload };
    }
    if (url === "/api/v1/tickets/t_1/rerun" && init.method === "POST") {
      rerunCalls++;
      return { ok: true, status: 200, json: async () => ({ ...ticket, state: "working" }) };
    }
    return { ok: true, status: 200, json: async () => ({ events: [], cursor: 0 }) };
  };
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
  const { JobPage } = await server.ssrLoadModule("/src/job-page.jsx");
  await act(async () => root.render(React.createElement(JobPage, { jobID: "t_1" })));

  assert.deepEqual(ticketRequests, ["working"]);
  const pollTimers = () => [...scheduled.entries()].filter(([, entry]) => entry.delay === 2000);
  assert.ok(pollTimers().length >= 1, "active job should schedule a 2s poll timer");

  // Fire scheduled 2s timers; ticket transitions to terminal done+merged state.
  for (const [id, entry] of pollTimers()) {
    scheduled.delete(id);
    await act(async () => { await entry.fn(); });
  }
  assert.deepEqual(ticketRequests, ["working", "done"]);
  assert.equal(pollTimers().length, 0, "terminal job must stop scheduling 2s poll timers");

  // Clicking Run again restarts polling.
  const rerunButton = [...document.querySelectorAll(".job-actions button")].find(button => button.textContent.includes("Запустить снова"));
  assert.ok(rerunButton, "expected Run again button on terminal job");
  await act(async () => rerunButton.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.equal(rerunCalls, 1);
  assert.deepEqual(ticketRequests, ["working", "done", "working"]);
  assert.ok(pollTimers().length >= 1, "clicking Run again must restart 2s polling");
});

test("pollJob stops only on terminal states with no active run and no open or shipping PR", { timeout: 30000 }, async context => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  context.after(() => server.close());
  const { pollJob } = await server.ssrLoadModule("/src/job-page.jsx");

  assert.equal(pollJob(null), true);
  assert.equal(pollJob({ ticket: { ...ticket, state: "working" }, runs: [] }), true);
  assert.equal(pollJob({ ticket: { ...ticket, state: "waiting", gate: { step: "approve-spec", message: "Build this spec?" } }, runs: [{ id: "run_1", status: "waiting", ended_at: now }] }), true);
  assert.equal(pollJob({ ticket: { ...ticket, state: "pr_ready", pr_number: 1, pr_state: "open" }, runs: [] }), true);
  assert.equal(pollJob({ ticket: { ...ticket, state: "pr_ready", pr_number: 1, pr_state: "open", shipping: '{"since":"2026-11-27T15:00:00Z","head":"abc"}' }, runs: [] }), true);
  assert.equal(pollJob({ ticket: { ...ticket, state: "done" }, runs: [{ id: "run_1", status: "succeeded", ended_at: now }] }), false);
  assert.equal(pollJob({ ticket: { ...ticket, state: "done", pr_number: 1, pr_state: "merged" }, runs: [{ id: "run_1", status: "succeeded", ended_at: now }] }), false);
  assert.equal(pollJob({ ticket: { ...ticket, state: "failed" }, runs: [{ id: "run_1", status: "failed", ended_at: now }] }), false);
  assert.equal(pollJob({ ticket: { ...ticket, state: "cancelled" }, runs: [{ id: "run_1", status: "cancelled", ended_at: now }] }), false);
  assert.equal(pollJob({ ticket: { ...ticket, state: "cancelled" }, runs: [{ id: "run_1", status: "cancelled" }] }), true);
  assert.equal(pollJob({ ticket: { ...ticket, state: "cancelled" }, runs: [{ id: "run_1", status: "running" }] }), true);
  assert.equal(pollJob({ ticket: { ...ticket, state: "failed", pr_number: 1, pr_state: "open" }, runs: [{ id: "run_1", status: "failed", ended_at: now }] }), true);
  assert.equal(pollJob({ ticket: { ...ticket, state: "done", shipping: '{"hold":""}' }, runs: [{ id: "run_1", status: "succeeded", ended_at: now }] }), true);
});

test("JobView shows the Merge gate panel for low, medium, and high verdicts and omits it when absent", { timeout: 30000 }, async context => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  context.after(() => server.close());
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  const page = overrides => renderToStaticMarkup(React.createElement(JobView, {
    detail: {
      ticket: { ...ticket, state: "pr_ready", pr_number: 42, pr_state: "open", ...overrides },
      runs: [{ id: "run_1", status: "succeeded", started_at: now, ended_at: now }],
    },
  }));

  const approvedLow = page({
    state: "done",
    pr_state: "merged",
    merge_gate_decision: "approve",
    merge_gate_risk: "low",
    merge_gate_reason: "Low-risk UI copy fix covered by unit tests.",
  });
  assert.match(approvedLow, /<section class="panel merge-gate" data-decision="approve" data-risk="low" aria-labelledby="job-merge-gate">/);
  assert.match(approvedLow, /<h2 id="job-merge-gate" class="label">Merge gate<\/h2>/);
  assert.match(approvedLow, /class="merge-gate-decision merge-gate-decision-approved"[^>]*>.*<span>Утверждён<\/span><\/span>/);
  assert.match(approvedLow, /class="risk-badge" data-risk="low"[^>]*>.*<span>Низкий<\/span><\/span>/);
  assert.match(approvedLow, /Low-risk UI copy fix covered by unit tests\./);
  assert.ok(approvedLow.indexOf("job-merge-gate") < approvedLow.indexOf("Попытка 1"), "merge gate panel sits before attempts");

  const mediumRisk = page({
    merge_gate_decision: "approve",
    merge_gate_risk: "medium",
    merge_gate_reason: "Changes API response schema.",
  });
  assert.match(mediumRisk, /<section class="panel merge-gate" data-decision="approve" data-risk="medium"/);
  assert.match(mediumRisk, /<span>Утверждён<\/span>/);
  assert.match(mediumRisk, /class="risk-badge" data-risk="medium"[^>]*>.*<span>Средний<\/span><\/span>/);
  assert.match(mediumRisk, /Changes API response schema\./);

  const highRisk = page({
    merge_gate_decision: "human_review",
    merge_gate_risk: "high",
    merge_gate_reason: "Alters authentication token handling and session cookies.",
  });
  assert.match(highRisk, /<section class="panel merge-gate" data-decision="human_review" data-risk="high"/);
  assert.match(highRisk, /class="merge-gate-decision merge-gate-decision-review"[^>]*>.*<span>Ревью человеком<\/span><\/span>/);
  assert.match(highRisk, /class="risk-badge" data-risk="high"[^>]*>.*<span>Высокий<\/span><\/span>/);
  assert.match(highRisk, /Alters authentication token handling and session cookies\./);

  const reasonOnly = page({ merge_gate_reason: "Held for manual verification." });
  assert.match(reasonOnly, /<section class="panel merge-gate"/);
  assert.match(reasonOnly, /Held for manual verification\./);
  assert.doesNotMatch(reasonOnly, /class="risk-badge"/);
  assert.doesNotMatch(reasonOnly, /class="merge-gate-decision/);

  const absent = page({});
  assert.doesNotMatch(absent, /job-merge-gate/, "panel is omitted when no merge-gate fields exist");
  assert.doesNotMatch(absent, /class="risk-badge"/);
});

test("failed jobs past checkout with a checkpoint show Retry from <step> alongside Run again", { timeout: 30000 }, async context => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  context.after(() => server.close());
  const { JobView, resumableStep } = await server.ssrLoadModule("/src/job-page.jsx");
  const page = detail => renderToStaticMarkup(React.createElement(JobView, { detail }));
  const presetSteps = [{ name: "checkout", agents: [] }, { name: "implement", agents: [] }, { name: "review", agents: [] }, { name: "publish", agents: [] }];

  const failedAtReview = page({
    ticket: { ...ticket, state: "failed" },
    steps: presetSteps,
    runs: [{
      id: "run_1",
      status: "failed",
      failed_step: "review",
      checkpoint: true,
      started_at: now,
      ended_at: now,
      stages: [
        { name: "checkout", state: "succeeded" },
        { name: "implement", state: "succeeded" },
        { name: "review", state: "failed", error: "exit 1" },
        { name: "publish", state: "skipped" },
      ],
    }],
  });
  assert.match(failedAtReview, />Повторить с review<\/button>/);
  assert.match(failedAtReview, />Запустить снова<\/button>/);

  // Checkout failure or missing checkpoint must not show Retry from <step>.
  const failedAtCheckout = page({
    ticket: { ...ticket, state: "failed" },
    steps: presetSteps,
    runs: [{ id: "run_1", status: "failed", failed_step: "checkout", checkpoint: true, started_at: now, ended_at: now }],
  });
  assert.doesNotMatch(failedAtCheckout, /Повторить с/);
  assert.match(failedAtCheckout, />Запустить снова<\/button>/);

  const noCheckpoint = page({
    ticket: { ...ticket, state: "failed" },
    steps: presetSteps,
    runs: [{ id: "run_1", status: "failed", failed_step: "review", checkpoint: false, started_at: now, ended_at: now }],
  });
  assert.doesNotMatch(noCheckpoint, /Повторить с/);
  assert.match(noCheckpoint, />Запустить снова<\/button>/);

  // Non-failed jobs never offer Retry from <step>.
  assert.equal(resumableStep("done", { failed_step: "review", checkpoint: true }, presetSteps), "");
  assert.equal(resumableStep("failed", { failed_step: "publish", checkpoint: true }, presetSteps), "publish");
});

test("clicking Retry from <step> posts from_step to /rerun and refreshes", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs/t_1" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const calls = [];
  globalThis.fetch = async (url, init = {}) => {
    calls.push({ url, method: init.method || "GET", body: init.body });
    if (url.endsWith("/rerun")) {
      return { ok: true, status: 200, json: async () => ({ ...ticket, state: "working" }) };
    }
    return { ok: true, status: 200, json: async () => ({ events: [], cursor: 0 }) };
  };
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
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  let refreshed = 0;
  const detail = {
    ticket: { ...ticket, state: "failed" },
    steps: [{ name: "checkout", agents: [] }, { name: "implement", agents: [] }, { name: "review", agents: [] }],
    runs: [{ id: "run_1", status: "failed", failed_step: "review", checkpoint: true, started_at: now, ended_at: now }],
  };
  await act(async () => root.render(React.createElement(JobView, { detail, onChange: () => { refreshed++; } })));

  const retryButton = [...document.querySelectorAll(".job-actions button")].find(button => button.textContent.includes("Повторить с review"));
  assert.ok(retryButton, "expected Retry from review button");
  await act(async () => retryButton.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  const rerunCall = calls.find(call => call.url === "/api/v1/tickets/t_1/rerun" && call.method === "POST");
  assert.ok(rerunCall, `calls = ${JSON.stringify(calls)}`);
  assert.deepEqual(JSON.parse(rerunCall.body), { from_step: "review" });
  assert.equal(refreshed, 1);

  const fullButton = [...document.querySelectorAll(".job-actions button")].find(button => button.textContent.includes("Запустить снова"));
  assert.ok(fullButton, "expected Run again button");
  await act(async () => fullButton.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  const fullCall = calls.filter(call => call.url === "/api/v1/tickets/t_1/rerun" && call.method === "POST")[1];
  assert.equal(fullCall.body, undefined, "Run again must send no body");
});

test("failed jobs that ran spec before the failed step offer regenerating requirements and BDD", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs/t_1" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const calls = [];
  globalThis.fetch = async (url, init = {}) => {
    calls.push({ url, method: init.method || "GET", body: init.body });
    if (url.endsWith("/rerun")) {
      return { ok: true, status: 200, json: async () => ({ ...ticket, state: "working" }) };
    }
    return { ok: true, status: 200, json: async () => ({ events: [], cursor: 0 }) };
  };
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
  const { JobView, specificationStep } = await server.ssrLoadModule("/src/job-page.jsx");
  const steps = ["checkout", "spec", "approve-bdd", "plan", "develop"].map(name => ({ name, agents: [] }));
  const failedAt = failed_step => ({ id: "run_1", status: "failed", failed_step, checkpoint: true, started_at: now, ended_at: now });

  assert.equal(specificationStep("failed", failedAt("plan"), steps), "spec");
  assert.equal(specificationStep("failed", failedAt("spec"), steps), "", "failed spec is covered by Retry from spec");
  assert.equal(specificationStep("failed", failedAt("checkout"), steps), "");
  assert.equal(specificationStep("failed", { ...failedAt("plan"), checkpoint: false }, steps), "");
  assert.equal(specificationStep("done", failedAt("plan"), steps), "");
  assert.equal(specificationStep("failed", failedAt("review"), [{ name: "checkout" }, { name: "implement" }, { name: "review" }]), "", "pipelines without spec have no button");

  const detail = { ticket: { ...ticket, state: "failed" }, steps, runs: [failedAt("plan")] };
  let refreshed = 0;
  await act(async () => root.render(React.createElement(JobView, { detail, onChange: () => { refreshed++; } })));
  const button = [...document.querySelectorAll(".job-actions button")].find(item => item.textContent.includes("Сформировать требования и BDD заново"));
  assert.ok(button, "expected regenerate button");
  await act(async () => button.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  const call = calls.find(item => item.url === "/api/v1/tickets/t_1/rerun" && item.method === "POST");
  assert.ok(call, `calls = ${JSON.stringify(calls)}`);
  assert.deepEqual(JSON.parse(call.body), { from_step: "spec" });
  assert.equal(refreshed, 1);
});

test("JobView displays non-empty job inputs under job facts and omits empty ones", { timeout: 30000 }, async context => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  context.after(() => server.close());
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  const page = vars => renderToStaticMarkup(React.createElement(JobView, {
    detail: {
      ticket: { ...ticket, state: "done", vars },
      runs: [{ id: "run_1", status: "succeeded", started_at: now, ended_at: now }],
    },
  }));

  const withInputs = page({ region: "us-east-1", environment: "staging", notes: "", repo: "owner/repo" });
  assert.match(withInputs, /<dt>Входные параметры<\/dt>/);
  assert.match(withInputs, /<code>environment<\/code><span>staging<\/span>/);
  assert.match(withInputs, /<code>region<\/code><span>us-east-1<\/span>/);
  assert.doesNotMatch(withInputs, /<code>notes<\/code>/, "empty input value is omitted");
  assert.doesNotMatch(withInputs, /<code>repo<\/code>/, "built-in repo is omitted from Inputs");

  const onlyEmpty = page({ notes: "" });
  assert.doesNotMatch(onlyEmpty, /<dt>Входные параметры<\/dt>/);

  const absent = page(undefined);
  assert.doesNotMatch(absent, /<dt>Входные параметры<\/dt>/);
});

test("admin two-step Delete calls DELETE /api/v1/tickets/{id} and navigates to #/jobs, or shows an error", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs/t_1" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const calls = [];
  let failDelete = false;
  globalThis.fetch = async (url, init = {}) => {
    calls.push({ url, method: init.method || "GET" });
    if (url === "/api/v1/tickets/t_1" && init.method === "DELETE") {
      if (failDelete) return { ok: false, status: 409, json: async () => ({ error: "the job is still running" }) };
      return { ok: true, status: 204, json: async () => null };
    }
    return { ok: true, status: 200, json: async () => ({ events: [], cursor: 0 }) };
  };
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
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  const detail = {
    ticket: { ...ticket, state: "pr_ready", pr_number: 12, pr_state: "open", pr_state_at: now },
    runs: [{ id: "run_1", status: "succeeded", started_at: now, ended_at: now }],
  };
  await act(async () => root.render(React.createElement(JobView, { detail, role: "admin" })));

  const deleteButton = () => [...document.querySelectorAll(".delete-job button")].find(button => button.textContent.trim() === "Удалить");
  const confirmButton = () => [...document.querySelectorAll(".delete-job button")].find(button => button.textContent.trim() === "Подтвердить удаление");
  const cancelConfirmButton = () => [...document.querySelectorAll(".delete-job button")].find(button => button.textContent.trim() === "Отмена");

  assert.ok(deleteButton(), "expected Delete button for admin on needs_review job");
  assert.equal(confirmButton(), undefined, "confirmation is hidden until Delete is clicked");

  // Step 1: clicking Delete opens inline confirmation without sending DELETE yet.
  await act(async () => deleteButton().dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.ok(confirmButton(), "expected Confirm delete button");
  assert.ok(cancelConfirmButton(), "expected Cancel confirmation button");
  assert.equal(calls.filter(call => call.method === "DELETE").length, 0);

  // Dismissing confirmation hides Confirm delete without sending DELETE.
  await act(async () => cancelConfirmButton().dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.ok(deleteButton(), "expected Delete button back after Cancel");
  assert.equal(confirmButton(), undefined);
  assert.equal(calls.filter(call => call.method === "DELETE").length, 0);

  // Failed DELETE shows alert and keeps the user on the job page.
  failDelete = true;
  await act(async () => deleteButton().dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  await act(async () => confirmButton().dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.match(document.querySelector('.delete-job [role="alert"]').textContent, /the job is still running/);
  assert.equal(window.location.hash, "#/jobs/t_1");

  // Confirmed DELETE succeeds and navigates back to #/jobs.
  failDelete = false;
  await act(async () => deleteButton().dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  await act(async () => confirmButton().dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.equal(calls.filter(call => call.url === "/api/v1/tickets/t_1" && call.method === "DELETE").length, 2);
  assert.equal(window.location.hash, "#/jobs");
});

test("waiting job renders Gate panel with escaped <pre> details, timing, waiting pipeline step, totals, and viewer hiding", { timeout: 30000 }, async context => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  context.after(() => server.close());
  const { JobView, formatCountdown } = await server.ssrLoadModule("/src/job-page.jsx");
  const page = (detail, role = "admin") => renderToStaticMarkup(React.createElement(JobView, { detail, role }));

  const baseNow = Date.parse("2026-11-28T12:00:00Z");
  assert.equal(formatCountdown("2026-11-28T12:00:45Z", baseNow), "45 с");
  assert.equal(formatCountdown("2026-11-28T12:05:30Z", baseNow), "5 мин 30 с");
  assert.equal(formatCountdown("2026-11-28T14:15:00Z", baseNow), "2 ч 15 мин");
  assert.equal(formatCountdown("2026-11-30T15:00:00Z", baseNow), "2 д 3 ч");
  assert.equal(formatCountdown("2026-11-28T11:59:59Z", baseNow), "Истекло время");
  assert.equal(formatCountdown("", baseNow), "");

  const future = new Date(Date.now() + 2 * 60 * 60 * 1000).toISOString();
  const detail = {
    ticket: {
      ...ticket,
      state: "waiting",
      gate: {
        step: "approve-spec",
        message: "Build this spec?",
        details: "# Spec\n<script>alert('xss')</script><img src=x onerror=alert(1)>",
        waiting_since: now,
        timeout_at: future,
      },
    },
    figures: {
      ticket_id: "t_1",
      elapsed: 125_000_000_000, // 2m 5s in nanoseconds (excluding wait time)
      tokens: 42_000,
      cost: 0.35,
    },
    steps: [
      { name: "checkout", agents: [] },
      { name: "spec", agents: [] },
      { name: "approve-spec", agents: [] },
      { name: "implement", agents: [] },
    ],
    runs: [{
      id: "run_1",
      status: "waiting",
      runner: "runner-1",
      started_at: now,
      ended_at: now,
      stages: [
        { name: "checkout", kind: "script", state: "succeeded", duration_millis: 5000 },
        { name: "spec", kind: "agent", state: "succeeded", duration_millis: 120000, tokens: 42000, cost: 0.35 },
        { name: "approve-spec", kind: "gate", state: "waiting", duration_millis: 0 },
        { name: "implement", kind: "agent", state: "skipped" },
      ],
    }],
  };

  const asAdmin = page(detail, "admin");
  assert.match(asAdmin, /class="pill pill-warning"[^>]*>.*<span>Ожидает<\/span><\/span>/);
  assert.match(asAdmin, /<section class="panel gate-panel" aria-labelledby="job-gate">/);
  assert.match(asAdmin, /<code class="gate-panel-step">approve-spec<\/code>/);
  assert.match(asAdmin, /Build this spec\?/);
  assert.match(asAdmin, /<pre class="gate-details"># Spec\n&lt;script&gt;alert\(&#x27;xss&#x27;\)&lt;\/script&gt;&lt;img src=x onerror=alert\(1\)&gt;<\/pre>/);
  assert.doesNotMatch(asAdmin, /<script>/, "gate details must never render raw HTML");
  assert.match(asAdmin, /На паузе с <time dateTime=/);
  assert.match(asAdmin, /Истечёт через <time dateTime=/);
  assert.match(asAdmin, />Утвердить<\/button>/);
  assert.match(asAdmin, />Отклонить<\/button>/);
  assert.doesNotMatch(asAdmin, /Причина|gate-reason/, "the gate asks no reason");
  assert.match(asAdmin, /<label class="field-label" for="gate-comment">Комментарий<\/label><textarea id="gate-comment"/, "the gate takes a comment");
  assert.match(asAdmin, /disabled="" title="Сначала напишите комментарий">.*Отклонить<\/button>/s, "no comment, no deny");
  assert.doesNotMatch(asAdmin, /class="gate-questions"|>Ответить</, "a gate without questions has no answers");
  assert.match(asAdmin, />Отменить<\/button>/);
  assert.doesNotMatch(asAdmin, />Запустить снова<\/button>/);
  assert.doesNotMatch(asAdmin, />Удалить<\/button>/);
  assert.ok(asAdmin.indexOf("gate-panel") < asAdmin.indexOf("Попытка 1"), "Gate panel appears before attempts");

  // Waiting step shows cleanly in both Pipeline and Step list with "Waiting" (not "0s").
  assert.match(asAdmin, /<li data-state="waiting">.*<span class="pipeline-name">approve-spec<\/span><span class="pipeline-meta">Ожидает<\/span>/);
  assert.match(asAdmin, /<li class="step" data-state="waiting">.*<span class="step-name">approve-spec<\/span>.*<span class="step-time">Ожидает<\/span>/);

  // Combined elapsed time and spend from detail.figures appear in job facts.
  assert.match(asAdmin, /<dt>Время работы<\/dt><dd[^>]*>2 мин 5 с<\/dd>/);
  assert.match(asAdmin, /<dt>Расходы<\/dt><dd[^>]*>42 тыс\. токенов · \$0\.35<\/dd>/);

  // Member sees Approve/Deny controls; viewer hides Approve/Deny controls and reason input.
  const asMember = page(detail, "member");
  assert.match(asMember, />Утвердить<\/button>/);
  assert.match(asMember, />Отклонить<\/button>/);

  const asViewer = page(detail, "viewer");
  assert.match(asViewer, /<section class="panel gate-panel"/, "viewer still sees gate message and details");
  assert.match(asViewer, /Build this spec\?/);
  assert.doesNotMatch(asViewer, />Утвердить<\/button>/, "viewer must not see Approve");
  assert.doesNotMatch(asViewer, />Отклонить<\/button>/, "viewer must not see Deny");
  assert.doesNotMatch(asViewer, />Отменить<\/button>/, "viewer must not see Cancel");
});

// mountGatePanel renders a waiting job's Gate panel in a DOM, with fetch
// answering every gate action with reply(url).
async function mountGatePanel(context, gate, reply) {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs/t_1" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "Event", "FocusEvent", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const calls = [];
  globalThis.fetch = async (url, init = {}) => {
    calls.push({ url, method: init.method || "GET", body: init.body });
    if (/\/(approve|deny|answer)$/.test(url)) return reply(url);
    return { ok: true, status: 200, json: async () => ({ events: [], cursor: 0 }) };
  };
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
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  const state = { refreshed: 0 };
  const detail = {
    ticket: { ...ticket, state: "waiting", gate: { waiting_since: now, ...gate } },
    runs: [{ id: "run_1", status: "waiting", started_at: now, ended_at: now, stages: [{ name: gate.step, kind: "gate", state: "waiting" }] }],
  };
  await act(async () => root.render(React.createElement(JobView, { detail, role: "member", onChange: () => { state.refreshed++; } })));
  const button = label => [...document.querySelectorAll(".gate-panel button")].find(b => b.textContent.trim() === label);
  const click = async element => act(async () => element.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  const type = async (field, value) => {
    const setter = Object.getOwnPropertyDescriptor(dom.window.HTMLTextAreaElement.prototype, "value").set;
    await act(async () => {
      setter.call(field, value);
      field.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
    });
  };
  const blur = async field => act(async () => field.dispatchEvent(new dom.window.FocusEvent("focusout", { bubbles: true })));
  return { calls, state, button, click, type, blur };
}

const ok = url => ({ ok: true, status: 200, json: async () => ({ ...ticket, state: url.endsWith("/deny") ? "cancelled" : "working" }) });

test("GatePanel keeps a comment with every decision and needs one to deny, or shows an error", { timeout: 30000 }, async context => {
  let failNext = false;
  const { calls, state, button, click, type } = await mountGatePanel(context, { step: "approve-prod", message: "Promote to production?", details: "All smoke tests passed." }, url => {
    if (failNext) return { ok: false, status: 409, json: async () => ({ error: "ticket is not waiting at a gate" }) };
    return ok(url);
  });

  const comment = document.querySelector("#gate-comment");
  assert.ok(comment, "the gate takes a comment");
  assert.equal(button("Ответить"), undefined, "no Answer without questions");
  assert.equal(button("Вернуть на доработку"), undefined, "no rework without an answer step");
  assert.match(button("Утвердить").className, /bg-primary/, "Approve is the primary action without questions");
  assert.equal(button("Отклонить").disabled, true, "no comment, no deny");

  await click(button("Утвердить"));
  const approveCall = calls.find(call => call.url === "/api/v1/tickets/t_1/approve" && call.method === "POST");
  assert.ok(approveCall, `calls = ${JSON.stringify(calls)}`);
  assert.equal(approveCall.body, undefined, "approve without a comment sends no reason");
  assert.equal(state.refreshed, 1);

  await type(comment, "Сценарии не покрывают ошибки.");
  assert.equal(button("Отклонить").disabled, false);
  await click(button("Утвердить"));
  assert.deepEqual(JSON.parse(calls.filter(call => call.url.endsWith("/approve")).at(-1).body), { reason: "Сценарии не покрывают ошибки." }, "approve keeps the comment");

  await click(button("Отклонить"));
  const denyCall = calls.find(call => call.url === "/api/v1/tickets/t_1/deny" && call.method === "POST");
  assert.ok(denyCall, `calls = ${JSON.stringify(calls)}`);
  assert.deepEqual(JSON.parse(denyCall.body), { reason: "Сценарии не покрывают ошибки." }, "deny sends the comment");
  assert.equal(state.refreshed, 3);

  failNext = true;
  await click(button("Отклонить"));
  assert.match(document.querySelector('.gate-panel [role="alert"]').textContent, /ticket is not waiting at a gate/);
});

test("GatePanel asks each question, requires every answer, and sends them with Answer", { timeout: 30000 }, async context => {
  let release;
  const { calls, state, button, click, type, blur } = await mountGatePanel(context, {
    step: "approve-bdd",
    message: "Утвердить сценарии?",
    details: "Feature: login",
    questions: [
      { id: "Q-1", question: "Какие способы входа нужны?", options: ["Пароль", "SSO"] },
      { id: "Q-2", question: "<b>Блокировать</b> после неудачных попыток?" },
    ],
  }, url => new Promise(resolve => { release = () => resolve(ok(url)); }));

  const panel = document.querySelector(".gate-panel");
  const form = panel.querySelector("form.gate-questions");
  assert.ok(form, panel.innerHTML);
  assert.equal(form.getAttribute("aria-labelledby"), "gate-questions-title");
  assert.match(panel.querySelector("#gate-questions-title").textContent, /Вопросы\s*2/);
  assert.match(panel.textContent, /промптом задачи и прежними ответами/);
  assert.match(panel.textContent, /«Утвердить» продолжит задачу без ответов, с допущениями, которые сделал агент\./);
  const items = [...panel.querySelectorAll(".gate-question")];
  assert.equal(items.length, 2);
  assert.equal(items[0].querySelector(".gate-question-id").textContent, "Q-1");
  assert.match(items[1].innerHTML, /&lt;b&gt;Блокировать&lt;\/b&gt;/, "question text is never HTML");
  const fields = [...panel.querySelectorAll("textarea.gate-answer-input:not(#gate-comment)")];
  assert.equal(fields.length, 2);
  for (const [index, field] of fields.entries()) {
    const label = panel.querySelector(`label[for="${field.id}"]`);
    assert.ok(label, `field ${index} has a label`);
    assert.equal(label.textContent, `Ответ на Q-${index + 1}`);
    assert.equal(field.required, true);
    assert.equal(field.getAttribute("aria-required"), "true");
    assert.equal(field.getAttribute("aria-describedby"), `${field.id}-question`);
  }
  assert.equal(panel.querySelector(".gate-panel-buttons button").textContent.trim(), "Ответить", "Answer comes first");
  assert.equal(button("Ответить").disabled, true, "Answer waits for every answer");
  assert.doesNotMatch(button("Утвердить").className, /bg-primary/, "Answer is the primary action");
  assert.match(panel.querySelector("#gate-answers-status").textContent, /Осталось ответить: 2 из 2/);

  // An option fills the answer; a blank answer says it is needed.
  const options = [...items[0].querySelectorAll(".gate-option")];
  assert.deepEqual(options.map(option => option.textContent), ["Пароль", "SSO"]);
  assert.equal(items[0].querySelector(".gate-question-options").getAttribute("aria-label"), "Варианты ответа на Q-1");
  await click(options[1]);
  assert.equal(fields[0].value, "SSO");
  assert.equal(options[1].getAttribute("aria-pressed"), "true");
  assert.equal(options[0].getAttribute("aria-pressed"), "false");
  await type(fields[1], "   ");
  await blur(fields[1]);
  assert.equal(fields[1].getAttribute("aria-invalid"), "true");
  assert.equal(fields[1].getAttribute("aria-describedby"), `${fields[1].id}-question ${fields[1].id}-error`);
  assert.equal(panel.querySelector(`#${fields[1].id}-error`).textContent, "Напишите ответ на Q-2.");
  assert.equal(button("Ответить").disabled, true);
  assert.match(panel.querySelector("#gate-answers-status").textContent, /Осталось ответить: 1 из 2/);
  await click(button("Ответить"));
  assert.equal(calls.filter(call => call.url.endsWith("/answer")).length, 0, "nothing is sent with an answer missing");

  await type(fields[1], "  Да, после 5 попыток \n");
  assert.equal(fields[1].hasAttribute("aria-invalid"), false);
  assert.equal(button("Ответить").disabled, false);
  assert.doesNotMatch(panel.querySelector("#gate-answers-status").textContent, /Осталось/);

  await click(button("Ответить"));
  assert.equal(button("Отправка").getAttribute("aria-busy"), "true");
  assert.equal(button("Отправка").disabled, true);
  assert.equal(button("Утвердить").disabled, true);
  assert.equal(fields[0].disabled, true);
  await act(async () => release());
  const answerCall = calls.find(call => call.url === "/api/v1/tickets/t_1/answer");
  assert.equal(answerCall.method, "POST");
  assert.deepEqual(JSON.parse(answerCall.body), { answers: [{ id: "Q-1", answer: "SSO" }, { id: "Q-2", answer: "Да, после 5 попыток" }] });
  assert.equal(state.refreshed, 1);
});

test("a viewer sees a gate's questions but cannot answer them", { timeout: 30000 }, async context => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  context.after(() => server.close());
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  const detail = {
    ticket: { ...ticket, state: "waiting", gate: { step: "approve-bdd", message: "Approve?", questions: [{ id: "Q-1", question: "Which login?", options: ["SSO"] }] } },
    runs: [{ id: "run_1", status: "waiting", started_at: now, ended_at: now, stages: [{ name: "approve-bdd", kind: "gate", state: "waiting" }] }],
  };
  const asViewer = renderToStaticMarkup(React.createElement(JobView, { detail, role: "viewer" }));
  assert.match(asViewer, /<code class="gate-question-id">Q-1<\/code><span>Which login\?<\/span>/);
  assert.match(asViewer, /<button type="button" class="gate-option" aria-pressed="false" disabled="">SSO<\/button>/);
  assert.doesNotMatch(asViewer, /<textarea|>Ответить<|>Утвердить<|промптом задачи/);
});

test("JobView renders parent job link and inline chained pipeline cards below the parent pipeline with child-aware polling", { timeout: 30000 }, async context => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  context.after(() => server.close());
  const { JobView, pollJob } = await server.ssrLoadModule("/src/job-page.jsx");
  const stamp = new Date().toISOString();

  const parentDetail = {
    ticket: {
      id: "t_parent",
      title: "Ship billing v2",
      repo: "owner/repo",
      agent: "feature",
      state: "done",
      source: "jira",
      created_by: "alice",
      created_at: stamp,
      updated_at: stamp,
    },
    steps: [{ name: "checkout", agents: [] }, { name: "build", agents: [] }],
    runs: [{
      id: "run_parent",
      status: "succeeded",
      runner: "vm-main",
      started_at: stamp,
      ended_at: stamp,
      stages: [
        { name: "checkout", state: "succeeded", duration_millis: 2000 },
        { name: "build", state: "succeeded", duration_millis: 10000 },
      ],
    }],
    children: [
      {
        id: "t_child_1",
        pipeline: "gpu-tests",
        state: "running",
        title: "Ship billing v2",
        runner: "vm-gpu-1",
        trigger_origin: "run-gpu",
        steps: [
          { name: "checkout", state: "succeeded", duration_millis: 3000 },
          { name: "benchmark", state: "running" },
        ],
      },
      {
        id: "t_child_2",
        preset: "deploy",
        state: "waiting",
        title: "Ship billing v2",
        runner: "vm-deploy",
        trigger_origin: "on_merge",
        gate_step: "approve-prod",
        gate_message: "Promote to production?",
        steps: [
          { name: "stage", state: "succeeded", duration_millis: 5000 },
          { name: "approve-prod", state: "waiting" },
          { name: "prod", state: "pending" },
        ],
      },
      {
        id: "t_child_3",
        preset: "smoke",
        state: "done",
        title: "Ship billing v2",
        runner: "vm-smoke",
        trigger_origin: "start-smoke",
        summary: "All 42 smoke checks passed.",
        steps: [{ name: "smoke", state: "succeeded", duration_millis: 8000 }],
      },
      {
        id: "t_child_4",
        preset: "review",
        state: "needs_review",
        title: "Ship billing v2",
        trigger_origin: "start-review",
        steps: [{ name: "review", state: "succeeded", duration_millis: 4000 }],
      },
    ],
  };
  const parentHTML = renderToStaticMarkup(React.createElement(JobView, { detail: parentDetail }));
  assert.match(parentHTML, /<dt>Пайплайн<\/dt><dd>feature<\/dd>/);
  assert.doesNotMatch(parentHTML, /Родительская задача/);
  assert.match(parentHTML, /<section class="chained-pipelines" aria-labelledby="job-chained">/);
  assert.ok(parentHTML.indexOf("Попытка 1") < parentHTML.indexOf("chained-pipelines"), "chained pipelines appear connected below the parent pipeline");
  assert.match(parentHTML, /href="#\/jobs\/t_child_1"/);
  assert.match(parentHTML, /<span class="preset-badge">gpu-tests<\/span>/);
  assert.match(parentHTML, /<span class="pill pill-info">.*?<span>Выполняется<\/span><\/span>/);
  assert.match(parentHTML, /из <code>run-gpu<\/code>/);
  assert.match(parentHTML, /на vm-gpu-1/);
  assert.match(parentHTML, /aria-label="Пайплайн gpu-tests"/);
  assert.match(parentHTML, /<span class="pipeline-name">benchmark<\/span><span class="pipeline-meta">Выполняется<\/span>/);

  assert.match(parentHTML, /href="#\/jobs\/t_child_2"/);
  assert.match(parentHTML, /<span class="preset-badge">deploy<\/span>/);
  assert.match(parentHTML, /после merge/);
  assert.match(parentHTML, /Ожидает на <code>approve-prod<\/code> — Promote to production\?/);
  assert.match(parentHTML, />Перейти к gate<\/a>/);

  assert.match(parentHTML, /href="#\/jobs\/t_child_3"/);
  assert.match(parentHTML, /All 42 smoke checks passed\./);

  // The REST detail names a child waiting for review needs_review: it shows as
  // Needs you, never as failed.
  const reviewChild = parentHTML.slice(parentHTML.indexOf('data-state="needs_review"'));
  assert.ok(parentHTML.includes('<li class="chained-card" data-state="needs_review">'), "child waiting for review keeps its state");
  assert.match(reviewChild, /^[^]*?<span class="pill pill-warning">.*?<span>Нужны вы<\/span><\/span>/);
  assert.doesNotMatch(parentHTML, /data-state="failed"/);
  assert.doesNotMatch(parentHTML, /<span>Ошибка<\/span>/);

  // pollJob keeps polling while any direct child is active (queued, running, waiting, waiting_for_ci)
  // and stops once all direct children finish (done, failed, cancelled, needs_review).
  for (const activeState of ["queued", "running", "waiting", "waiting_for_ci"]) {
    assert.equal(pollJob({
      ...parentDetail,
      children: [{ id: "t_c", preset: "deploy", state: activeState, title: "Child" }],
    }), true, `pollJob must keep polling while child is ${activeState}`);
  }
  for (const endedState of ["done", "failed", "cancelled", "needs_review"]) {
    assert.equal(pollJob({
      ...parentDetail,
      children: [{ id: "t_c", preset: "deploy", state: endedState, title: "Child" }],
    }), false, `pollJob must stop when parent and child are finished (${endedState})`);
  }

  // Child job shows Parent job link and Trigger source, and omits chained pipelines when it has no children.
  const childDetail = {
    ticket: {
      id: "t_child_1",
      title: "Ship billing v2",
      repo: "owner/repo",
      agent: "deploy",
      state: "working",
      source: "trigger",
      parent_ticket_id: "t_parent",
      created_by: "trigger",
      created_at: stamp,
      updated_at: stamp,
    },
    parent_id: "t_parent",
    runs: [],
  };
  const childHTML = renderToStaticMarkup(React.createElement(JobView, { detail: childDetail }));
  assert.match(childHTML, /<dt>Родительская задача<\/dt><dd><a class="job-parent-link" href="#\/jobs\/t_parent">t_parent<\/a><\/dd>/);
  assert.match(childHTML, /data-source="trigger".*?<span>Триггер<\/span>/);
  assert.doesNotMatch(childHTML, /chained-pipelines/);
});

test("gate-resumed runs render as one unified pipeline with pre-gate logs, resolved gate, and collapsed restore", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs/t_1" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const b64 = text => Buffer.from(text).toString("base64");
  const runEvents = {
    run_1: [
      { type: "step.started", message: "name=checkout", time: "2026-11-29T10:00:00Z" },
      { type: "process.output", stream: "stdout", encoding: "base64", data: b64("Cloned origin/main\n") },
      { type: "step.started", message: "name=spec", time: "2026-11-29T10:00:04Z" },
      { type: "process.output", stream: "stdout", encoding: "base64", data: b64("Wrote design spec\n") },
    ],
    run_2: [
      { type: "step.started", message: "name=checkout", time: "2026-11-29T10:20:00Z" },
      { type: "process.output", stream: "stderr", encoding: "base64", data: b64("Switched to a new branch 'm-factory/t_1'\n") },
      { type: "step.started", message: "name=implement", time: "2026-11-29T10:20:02Z" },
      { type: "process.output", stream: "stdout", encoding: "base64", data: b64("Implemented feature\n") },
    ],
  };
  globalThis.fetch = async url => {
    const match = /\/api\/v1\/runs\/([^/]+)\/events/.exec(url);
    const events = match ? runEvents[match[1]] || [] : [];
    return { ok: true, status: 200, json: async () => ({ events, cursor: events.length }) };
  };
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
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");

  const detail = {
    ticket: {
      ...ticket,
      state: "done",
      gate: { decision: "approved", decided_by: "alice", reason: "Looks solid" },
    },
    entries: [
      { id: 1, kind: "comment", author: "alice", body: 'Approved gate "approve-spec": Looks solid', created_at: "2026-11-29T10:19:55Z" },
    ],
    steps: [
      { name: "checkout", agents: [] },
      { name: "spec", agents: [] },
      { name: "approve-spec", agents: [] },
      { name: "implement", agents: [] },
    ],
    runs: [
      {
        id: "run_1",
        status: "waiting",
        runner: "vm-1",
        started_at: "2026-11-29T10:00:00Z",
        ended_at: "2026-11-29T10:00:34Z",
        stages: [
          { name: "checkout", kind: "step", state: "succeeded", duration_millis: 4000 },
          { name: "spec", kind: "step", state: "succeeded", duration_millis: 30000 },
          { name: "approve-spec", kind: "gate", state: "waiting", duration_millis: 0 },
          { name: "implement", kind: "step", state: "skipped" },
        ],
      },
      {
        id: "run_2",
        status: "succeeded",
        runner: "vm-2",
        resume_from_step: "implement",
        started_at: "2026-11-29T10:20:00Z",
        ended_at: "2026-11-29T10:20:42Z",
        stages: [
          { name: "checkout", kind: "step", state: "succeeded", duration_millis: 2000 },
          { name: "spec", kind: "step", state: "skipped", outcome: "resumed" },
          { name: "approve-spec", kind: "gate", state: "skipped", outcome: "resumed" },
          { name: "implement", kind: "step", state: "succeeded", duration_millis: 40000 },
        ],
      },
    ],
  };

  await act(async () => root.render(React.createElement(JobView, { detail })));
  for (let i = 0; i < 40 && !document.querySelector(".step-restore-summary"); i++) {
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }

  // Only one Attempt 1 section exists; no Attempt 2 and no stale Waiting status.
  const runSections = [...document.querySelectorAll("section.run")];
  assert.equal(runSections.length, 1, "gate-resumed runs must stitch into one logical execution");
  assert.equal(runSections[0].querySelector(".run-head h2").textContent, "Попытка 1");
  assert.match(runSections[0].querySelector(".run-head").textContent, /успешно на vm-2/);
  assert.doesNotMatch(runSections[0].textContent, /Попытка 2|ожидает на vm-1|Возобновлён/);

  // Pipeline and step rows show green pre-gate steps, Approved gate with approver/reason, and post-gate step.
  const stepRows = [...document.querySelectorAll("ol.steps > li.step")];
  assert.deepEqual(
    stepRows.map(li => [li.querySelector(".step-name").textContent, li.getAttribute("data-state"), li.querySelector(".step-time").textContent]),
    [
      ["checkout", "succeeded", "4 с"],
      ["spec", "succeeded", "30 с"],
      ["approve-spec", "approved", "Утверждён"],
      ["implement", "succeeded", "40 с"],
    ],
  );
  assert.equal(stepRows[2].querySelector(".step-note").textContent, "alice · Looks solid");

  // Pre-gate checkout and spec are collapsed initially and expand to show pre-gate logs (never resumed checkout).
  const checkoutBtn = stepRows[0].querySelector("button.step-row");
  assert.equal(checkoutBtn.getAttribute("aria-expanded"), "false");
  await act(async () => checkoutBtn.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.match(stepRows[0].querySelector(".step-output").textContent, /Cloned origin\/main/);

  const specBtn = stepRows[1].querySelector("button.step-row");
  await act(async () => specBtn.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.match(stepRows[1].querySelector(".step-output").textContent, /Wrote design spec/);

  // Behind-the-scenes workspace restore is tucked into a collapsed <details> under the approved gate.
  const restore = stepRows[2].querySelector("details.step-restore");
  assert.ok(restore, "expected collapsed workspace-restore detail under approved gate");
  assert.equal(restore.open, false, "successful workspace restore must stay collapsed by default");
  assert.match(restore.querySelector(".step-restore-summary").textContent, /Рабочая копия восстановлена на vm-2/);
  await act(async () => restore.querySelector(".step-restore-summary").dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.equal(restore.open, true);
  assert.match(restore.querySelector(".step-output").textContent, /Switched to a new branch/);
});

test("failed workspace restore auto-expands, denied/timed-out gates resolve cleanly, and genuine retries stay separate", { timeout: 30000 }, async context => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  context.after(() => server.close());
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  const page = detail => renderToStaticMarkup(React.createElement(JobView, { detail }));
  const presetSteps = [
    { name: "checkout", agents: [] },
    { name: "spec", agents: [] },
    { name: "approve-spec", agents: [] },
    { name: "implement", agents: [] },
  ];

  // 1. Failed workspace restore auto-expands <details class="step-restore" open>.
  const restoreFailed = page({
    ticket: { ...ticket, state: "failed", gate: { decision: "approved", decided_by: "alice" } },
    steps: presetSteps,
    runs: [
      {
        id: "run_1",
        status: "waiting",
        runner: "vm-1",
        started_at: now,
        ended_at: now,
        stages: [
          { name: "checkout", kind: "step", state: "succeeded", duration_millis: 4000 },
          { name: "spec", kind: "step", state: "succeeded", duration_millis: 15000 },
          { name: "approve-spec", kind: "gate", state: "waiting" },
          { name: "implement", kind: "step", state: "skipped" },
        ],
      },
      {
        id: "run_2",
        status: "failed",
        runner: "vm-2",
        resume_from_step: "implement",
        started_at: now,
        ended_at: now,
        stages: [
          { name: "checkout", kind: "step", state: "failed", duration_millis: 1000, error: "git fetch exited 128" },
          { name: "spec", kind: "step", state: "skipped", outcome: "resumed" },
          { name: "approve-spec", kind: "gate", state: "skipped", outcome: "resumed" },
          { name: "implement", kind: "step", state: "skipped" },
        ],
      },
    ],
  });
  assert.doesNotMatch(restoreFailed, /Попытка 2/);
  assert.match(restoreFailed, /<details class="step-restore" data-state="failed" open="">/);
  assert.match(restoreFailed, /Не удалось восстановить рабочую копию на vm-2/);
  assert.match(restoreFailed, /git fetch exited 128/);

  // 2. Denied gate renders Denied (not stale Waiting).
  const denied = page({
    ticket: { ...ticket, state: "cancelled", gate: { decision: "denied", decided_by: "carol", reason: "Hold off" } },
    steps: presetSteps,
    runs: [{
      id: "run_1",
      status: "waiting",
      runner: "vm-1",
      started_at: now,
      ended_at: now,
      stages: [
        { name: "checkout", kind: "step", state: "succeeded", duration_millis: 3000 },
        { name: "spec", kind: "step", state: "succeeded", duration_millis: 12000 },
        { name: "approve-spec", kind: "gate", state: "waiting" },
        { name: "implement", kind: "step", state: "skipped" },
      ],
    }],
  });
  assert.match(denied, /<li class="step" data-state="denied">.*approve-spec.*carol · Hold off.*Отклонён/);
  assert.doesNotMatch(denied, /ожидает на vm-1/);

  // 3. Timed-out gate renders Timed out (not stale Waiting).
  const timedOut = page({
    ticket: { ...ticket, state: "cancelled", gate: { decision: "timed_out" } },
    steps: presetSteps,
    runs: [{
      id: "run_1",
      status: "waiting",
      runner: "vm-1",
      started_at: now,
      ended_at: now,
      stages: [
        { name: "checkout", kind: "step", state: "succeeded", duration_millis: 3000 },
        { name: "approve-spec", kind: "gate", state: "waiting" },
      ],
    }],
  });
  assert.match(timedOut, /<li class="step" data-state="timed_out">.*approve-spec.*Истекло время/);
  assert.doesNotMatch(timedOut, /ожидает на vm-1/);

  // 4. Genuine retry after failure (checkpoint retry) keeps Attempt 2 and Attempt 1 separate.
  const retryAfterFail = page({
    ticket: { ...ticket, state: "done" },
    steps: presetSteps,
    runs: [
      { id: "run_1", status: "failed", runner: "vm-1", failed_step: "implement", started_at: now, ended_at: now },
      { id: "run_2", status: "succeeded", runner: "vm-2", resume_from_step: "implement", started_at: now, ended_at: now },
    ],
  });
  assert.match(retryAfterFail, /<h2>Попытка 2<\/h2>/);
  assert.match(retryAfterFail, /возобновлена с implement/);
  assert.match(retryAfterFail, /<h2>Попытка 1<\/h2>/);

  // 5. Manual rerun / PR Steward requeue keeps Attempt 2 and Attempt 1 separate.
  const manualRerun = page({
    ticket: { ...ticket, state: "working" },
    steps: presetSteps,
    runs: [
      { id: "run_1", status: "succeeded", runner: "vm-1", started_at: now, ended_at: now },
      { id: "run_2", status: "running", runner: "vm-2", started_at: now },
    ],
  });
  assert.match(manualRerun, /<h2>Попытка 2<\/h2>/);
  assert.match(manualRerun, /<h2>Попытка 1<\/h2>/);
});

test("JobPage handles SignedOutError in useRunsEvents, RunAgain, and CancelJob and drops unused useRunEvents", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs/t_1" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const unauthorized = () => ({ ok: false, status: 401, json: async () => ({ error: "unauthorized" }) });
  const ok = body => ({ ok: true, status: 200, json: async () => body });

  let mode = "events-401";
  let eventFetches = 0;
  globalThis.fetch = async (url, options = {}) => {
    if (/\/api\/v1\/runs\/[^/]+\/events/.test(url)) {
      eventFetches += 1;
      if (mode === "events-401") return unauthorized();
      return ok({ events: [], cursor: 0 });
    }
    if (url === "/api/v1/tickets/t_1/rerun" && options.method === "POST") return unauthorized();
    if (url === "/api/v1/tickets/t_1/cancel" && options.method === "POST") return unauthorized();
    throw new Error(`unexpected ${url}`);
  };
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

  const mod = await server.ssrLoadModule("/src/job-page.jsx");
  assert.equal("useRunEvents" in mod, false, "unused useRunEvents helper should be removed");
  const { JobView } = mod;

  // 1. 401 while polling run events calls onSignedOut and does not render a stale error banner.
  let signedOutCalls = 0;
  const onSignedOut = () => { signedOutCalls += 1; };
  const activeDetail = {
    ticket: { ...ticket, state: "working" },
    entries: [],
    runs: [{ id: "run_live", status: "running", runner: "vm-1", started_at: now }],
  };
  await act(async () => root.render(React.createElement(JobView, { detail: activeDetail, onSignedOut })));
  for (let i = 0; i < 40 && signedOutCalls < 1; i++) {
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
  assert.equal(signedOutCalls, 1, "useRunsEvents must invoke onSignedOut on 401");
  assert.equal(document.querySelector(".run .page-error"), null, "401 should sign out cleanly instead of showing a run error banner");
  assert.equal(eventFetches, 1);

  // 2. 401 on CancelJob calls onSignedOut.
  mode = "ok-events";
  await act(async () => root.render(React.createElement(JobView, { key: "cancel-401", detail: activeDetail, onSignedOut })));
  const cancelBtn = [...document.querySelectorAll("button")].find(btn => btn.textContent.trim() === "Отменить");
  assert.ok(cancelBtn);
  await act(async () => cancelBtn.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  for (let i = 0; i < 40 && signedOutCalls < 2; i++) {
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
  assert.equal(signedOutCalls, 2, "CancelJob must invoke onSignedOut on 401");

  // 3. 401 on RunAgain calls onSignedOut.
  const finishedDetail = {
    ticket: { ...ticket, state: "failed" },
    entries: [],
    runs: [{ id: "run_done", status: "failed", runner: "vm-1", started_at: now, ended_at: now }],
  };
  await act(async () => root.render(React.createElement(JobView, { key: "rerun-401", detail: finishedDetail, onSignedOut })));
  const rerunBtn = [...document.querySelectorAll("button")].find(btn => btn.textContent.trim() === "Запустить снова");
  assert.ok(rerunBtn);
  await act(async () => rerunBtn.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  for (let i = 0; i < 40 && signedOutCalls < 3; i++) {
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
  assert.equal(signedOutCalls, 3, "RunAgain must invoke onSignedOut on 401");
});

test("JobView displays copyable job ID with Copied feedback, execCommand fallback, and unavailable clipboard handling", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs/t_copy123" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  globalThis.fetch = async () => ({ ok: true, status: 200, json: async () => ({ events: [], cursor: 0 }) });
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;

  const copied = [];
  Object.defineProperty(dom.window.navigator, "clipboard", {
    configurable: true,
    value: { writeText: async text => { copied.push(text); } },
  });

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

  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  const detail = {
    ticket: { ...ticket, id: "t_copy123", title: "Ship copy button", state: "done" },
    entries: [],
    runs: [],
  };

  // Render as viewer too to verify read-only users still get the copy control.
  await act(async () => root.render(React.createElement(JobView, { detail, role: "viewer" })));

  const idValue = document.querySelector(".job-head .job-id-value");
  assert.equal(idValue?.textContent, "t_copy123");
  const copyBtn = document.querySelector('.job-head button[aria-label="Скопировать ID задачи t_copy123"]');
  assert.ok(copyBtn, "expected accessible copy job ID button in job header");
  assert.match(copyBtn.textContent, /Копировать/);

  const origSetTimeout = dom.window.setTimeout;
  const scheduled = [];
  dom.window.setTimeout = (fn, delay) => {
    if (delay === 2000) { scheduled.push(fn); return 999; }
    return origSetTimeout(fn, delay);
  };
  try {
    // 1. Primary Clipboard API path copies raw ID, shows Copied feedback, and resets after timeout.
    await act(async () => copyBtn.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
    assert.deepEqual(copied, ["t_copy123"]);
    assert.equal(copyBtn.getAttribute("aria-label"), "ID задачи t_copy123 скопирован");
    assert.match(copyBtn.textContent, /Скопировано/);
    assert.equal(scheduled.length, 1, "copied state must schedule a reset timer");
    await act(async () => scheduled[0]());
    assert.equal(copyBtn.getAttribute("aria-label"), "Скопировать ID задачи t_copy123");
    assert.match(copyBtn.textContent, /^Копировать$/);

    // 2. Fallback to document.execCommand("copy") when navigator.clipboard is unavailable.
    Object.defineProperty(dom.window.navigator, "clipboard", { configurable: true, value: undefined });
    let execCount = 0;
    let execCopiedText = "";
    dom.window.document.execCommand = cmd => {
      if (cmd === "copy") {
        execCount += 1;
        execCopiedText = dom.window.document.querySelector("textarea[readonly]")?.value || "";
        return true;
      }
      return false;
    };
    await act(async () => root.render(React.createElement(JobView, { detail: { ...detail, ticket: { ...detail.ticket, id: "t_fallback9" } }, role: "admin" })));
    const fallbackBtn = document.querySelector('.job-head button[aria-label="Скопировать ID задачи t_fallback9"]');
    assert.ok(fallbackBtn, "switching job ID resets copy button state");
    await act(async () => fallbackBtn.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
    assert.equal(execCount, 1, "should fall back to document.execCommand('copy')");
    assert.equal(execCopiedText, "t_fallback9");
    assert.match(fallbackBtn.textContent, /Скопировано/);

    // 3. When clipboard is completely unavailable, fails gracefully with an alert and no crash.
    dom.window.document.execCommand = () => false;
    await act(async () => root.render(React.createElement(JobView, { detail: { ...detail, ticket: { ...detail.ticket, id: "t_nocopy" } }, role: "admin" })));
    const failBtn = document.querySelector('.job-head button[aria-label="Скопировать ID задачи t_nocopy"]');
    assert.ok(failBtn);
    await act(async () => failBtn.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
    assert.doesNotMatch(failBtn.textContent, /Скопировано/);
    assert.match(document.querySelector('.job-head [role="alert"]')?.textContent || "", /Не удалось скопировать ID задачи/);
  } finally {
    dom.window.setTimeout = origSetTimeout;
  }
});

test("JobView displays Base branch only when base_branch is set", { timeout: 30000 }, async context => {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  context.after(() => server.close());
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  const page = detail => renderToStaticMarkup(React.createElement(JobView, { detail }));

  const withoutBase = page({ ticket: { ...ticket, state: "done" }, runs: [] });
  assert.doesNotMatch(withoutBase, /<dt>Базовая ветка<\/dt>/);

  const withBase = page({ ticket: { ...ticket, state: "done", base_branch: "release/1.2" }, runs: [] });
  assert.match(withBase, /<dt>Базовая ветка<\/dt><dd><code>release\/1\.2<\/code><\/dd>/);
});

test("a new job shows Start and an editable prompt, and saves and starts it", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs/t_1" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const calls = [];
  globalThis.fetch = async (url, init = {}) => {
    calls.push({ url, method: init.method || "GET", body: init.body ? JSON.parse(init.body) : undefined });
    return { ok: true, status: 200, json: async () => ({ ...ticket, state: url.endsWith("/start") ? "working" : "new" }) };
  };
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
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  let refreshed = 0;
  const detail = { ticket: { ...ticket, state: "new" }, entries: [{ id: 1, kind: "request", author: "alice", body: "Fix the toasts", created_at: now }], runs: [] };
  await act(async () => root.render(React.createElement(JobView, { detail, onChange: () => { refreshed++; } })));

  assert.match(document.querySelector(".job-actions .pill").textContent, /Новая/);
  assert.ok(![...document.querySelectorAll(".job-actions button")].some(button => /Перезапустить/.test(button.textContent)), "a new job offers no Run again");
  const textarea = document.querySelector("#job-prompt-text");
  assert.equal(textarea.value, "Fix the toasts");
  const save = () => [...document.querySelectorAll(".prompt-editor button")].find(button => button.textContent.includes("Сохранить"));
  assert.equal(save().disabled, true, "nothing to save before an edit");

  const setValue = Object.getOwnPropertyDescriptor(dom.window.HTMLTextAreaElement.prototype, "value").set;
  await act(async () => {
    setValue.call(textarea, "Fix the toasts\n\nThey overlap the header.");
    textarea.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
  });
  await act(async () => save().dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.deepEqual(calls.find(call => call.method === "PATCH"), { url: "/api/v1/tickets/t_1", method: "PATCH", body: { prompt: "Fix the toasts\n\nThey overlap the header." } });
  assert.equal(refreshed, 1);

  const start = [...document.querySelectorAll(".job-actions button")].find(button => button.textContent.includes("Запустить"));
  assert.ok(start, "expected a Start button");
  await act(async () => start.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.ok(calls.some(call => call.url === "/api/v1/tickets/t_1/start" && call.method === "POST"), `calls = ${JSON.stringify(calls)}`);
  assert.equal(refreshed, 2);
});

test("a gate with an answer step can be sent back for rework with notes", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs/t_1" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const calls = [];
  globalThis.fetch = async (url, init = {}) => {
    calls.push({ url, method: init.method || "GET", body: init.body ? JSON.parse(init.body) : undefined });
    if (url.includes("/events")) return { ok: true, status: 200, json: async () => ({ events: [], cursor: 0 }) };
    return { ok: true, status: 200, json: async () => ({ ...ticket, state: "working" }) };
  };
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
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  let refreshed = 0;
  const gate = { step: "approve-bdd", message: "Утвердить BDD-сценарии?", details: "Функционал: вход", waiting_since: now };
  const detail = { ticket: { ...ticket, state: "waiting", gate }, runs: [{ id: "run_1", status: "waiting", started_at: now, ended_at: now }], gate_answer_step: "spec" };
  await act(async () => root.render(React.createElement(JobView, { detail, onChange: () => { refreshed++; } })));

  const notes = document.querySelector("#gate-comment");
  assert.ok(notes, "expected the comment field");
  const deny = () => [...document.querySelectorAll(".gate-panel-buttons button")].find(item => item.textContent.includes("Отклонить"));
  assert.equal(deny().disabled, true, "no comment, no deny");
  const button = () => [...document.querySelectorAll(".gate-panel-buttons button")].find(item => item.textContent.includes("Вернуть на доработку"));
  assert.equal(button().disabled, true, "no comment, nothing to send back");
  const setValue = Object.getOwnPropertyDescriptor(dom.window.HTMLTextAreaElement.prototype, "value").set;
  await act(async () => {
    setValue.call(notes, "Добавьте сценарий для пустого запроса.");
    notes.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
  });
  assert.equal(deny().disabled, false, "a comment allows deny");
  await act(async () => button().dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.deepEqual(calls.find(call => call.method === "POST"), { url: "/api/v1/tickets/t_1/revise", method: "POST", body: { notes: "Добавьте сценарий для пустого запроса." } });
  assert.equal(refreshed, 1);

  await act(async () => root.render(React.createElement(JobView, { detail: { ...detail, gate_answer_step: undefined } })));
  assert.ok(document.querySelector("#gate-comment"), "every gate takes a comment");
  assert.ok(![...document.querySelectorAll(".gate-panel-buttons button")].some(item => item.textContent.includes("Вернуть на доработку")), "a gate with no answer step cannot be sent back");
});

test("a job's tags show in their colours and can be added and removed", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs/t_1" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "Event", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  const calls = [];
  globalThis.fetch = async (url, init = {}) => {
    calls.push({ url, method: init.method || "GET", body: init.body ? JSON.parse(init.body) : undefined });
    if (url === "/api/v1/tags") return { ok: true, status: 200, json: async () => ({ tags: [{ name: "backend", color: "#a689f5" }, { name: "срочно", color: "#4cc38a" }] }) };
    if (url.includes("/events")) return { ok: true, status: 200, json: async () => ({ events: [], cursor: 0 }) };
    return { ok: true, status: 200, json: async () => ({ tags: [] }) };
  };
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
  const { JobView } = await server.ssrLoadModule("/src/job-page.jsx");
  let refreshed = 0;
  const detail = { ticket: { ...ticket, state: "done", tags: [{ name: "backend", color: "#a689f5" }] }, runs: [] };
  await act(async () => root.render(React.createElement(JobView, { detail, onChange: () => { refreshed++; } })));

  const chip = document.querySelector(".job-tags .tag-chip");
  assert.equal(chip.textContent, "backend");
  assert.equal(chip.style.getPropertyValue("--tag"), "#a689f5");
  assert.deepEqual([...document.querySelectorAll(".tag-editor datalist option")].map(option => option.value), ["срочно"], "known tags the job lacks are offered");

  const input = document.querySelector(".tag-add-input");
  const setValue = Object.getOwnPropertyDescriptor(dom.window.HTMLInputElement.prototype, "value").set;
  await act(async () => {
    setValue.call(input, " новая ");
    input.dispatchEvent(new dom.window.Event("input", { bubbles: true }));
  });
  await act(async () => document.querySelector(".tag-add-button").dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.deepEqual(calls.filter(call => call.method === "PUT").at(-1), { url: "/api/v1/tickets/t_1/tags", method: "PUT", body: { tags: ["backend", "новая"] } });
  assert.equal(refreshed, 1);

  await act(async () => document.querySelector(".tag-chip-remove").dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  assert.deepEqual(calls.filter(call => call.method === "PUT").at(-1).body, { tags: [] });
  assert.equal(refreshed, 2);
});
