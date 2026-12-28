import assert from "node:assert/strict";
import test from "node:test";
import React, { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

function makeTicket(index, { state = "done", source = "api", minutesAgo = index } = {}) {
  const time = new Date(Date.UTC(2026, 10, 24, 12, 0, 0) - minutesAgo * 60_000).toISOString();
  return {
    id: `t_${String(index).padStart(4, "0")}`,
    title: `Job #${index}`,
    repo: "owner/repo",
    agent: "default",
    state,
    source,
    created_at: time,
    updated_at: time,
  };
}

function setupDOM(initialView = "board") {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/jobs" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "HTMLElement", "MouseEvent", "Event", "localStorage", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  globalThis.IS_REACT_ACT_ENVIRONMENT = true;
  dom.window.localStorage.setItem("m-factory-jobs-view", initialView);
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

test("Board caps Done to 20 cards, keeps Queued and Running uncapped, and jumps to paginated List past 200 jobs", { timeout: 30000 }, async context => {
  const { dom, cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  // 23 active jobs (12 queued + 11 running) + 215 finished jobs = 238 total (> 200 cliff).
  const queued = Array.from({ length: 12 }, (_, i) => makeTicket(i + 1, { state: "working", source: "web", minutesAgo: 400 + i }));
  const running = Array.from({ length: 11 }, (_, i) => makeTicket(100 + i, { state: "working", source: "jira", minutesAgo: 300 + i }));
  const finished = Array.from({ length: 215 }, (_, i) => makeTicket(1000 + i, {
    state: i % 5 === 0 ? "failed" : "done",
    source: i % 2 === 0 ? "jira" : "api",
    minutesAgo: i,
  }));
  const all = [...finished, ...running, ...queued];
  const runningSet = new Set(running.map(ticket => ticket.id));
  const runners = [{ name: "runner-1", jobs: running.map(ticket => ({ ticket_id: ticket.id, step: "work" })) }];
  const requests = [];

  globalThis.fetch = async url => {
    requests.push(url);
    const parsed = new URL(url, "http://localhost");
    const source = parsed.searchParams.get("source") || "";
    const stateParam = parsed.searchParams.get("state") || "";
    const view = parsed.searchParams.get("view") || "";

    const matchesSource = ticket => !source || ticket.source === source;
    const states = stateParam ? stateParam.split(",") : [];
    const matchesState = ticket => {
      if (!states.length) return true;
      return states.some(st => {
        if (st === "running") return ticket.state === "working" && runningSet.has(ticket.id);
        if (st === "queued") return ticket.state === "working" && !runningSet.has(ticket.id);
        return ticket.state === st;
      });
    };

    const bySource = all.filter(matchesSource);
    const counts = {
      queued: bySource.filter(t => t.state === "working" && !runningSet.has(t.id)).length,
      running: bySource.filter(t => t.state === "working" && runningSet.has(t.id)).length,
      done: bySource.filter(t => t.state === "done" || t.state === "pr_ready").length,
      failed: bySource.filter(t => t.state === "failed").length,
      needs_person: bySource.filter(t => t.state === "pr_ready").length,
      cancelled: bySource.filter(t => t.state === "cancelled").length,
    };
    const sources = ["api", "jira", "web"];
    const matching = bySource.filter(matchesState);

    if (view === "board") {
      const doneLimit = Number(parsed.searchParams.get("done_limit") || 20);
      // Like the server: a failed job stays on the board, uncapped, beside the active ones.
      const active = matching.filter(t => t.state === "working" || t.state === "pr_ready" || t.state === "failed");
      const done = matching.filter(t => t.state !== "working" && t.state !== "pr_ready" && t.state !== "failed");
      const capped = done.slice(0, doneLimit);
      return {
        ok: true,
        status: 200,
        json: async () => ({
          tickets: [...active, ...capped],
          total: active.length + done.length,
          limit: doneLimit,
          offset: 0,
          has_more: done.length > capped.length,
          done_total: done.length,
          done_limit: doneLimit,
          counts,
          sources,
        }),
      };
    }

    const limit = Number(parsed.searchParams.get("limit") || 50);
    const offset = Number(parsed.searchParams.get("offset") || 0);
    const page = matching.slice(offset, offset + limit);
    return {
      ok: true,
      status: 200,
      json: async () => ({
        tickets: page,
        total: matching.length,
        limit,
        offset,
        has_more: offset + page.length < matching.length,
        counts,
        sources,
      }),
    };
  };

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { runners, onSignedOut() {} })));

  // Board shows all 12 Queued, all 11 Running plus the 43 failed jobs, and caps Done to 20 cards of 172.
  await eventually(() => assert.equal(document.querySelectorAll('[aria-labelledby="board-done"] .board-card').length, 20));
  assert.equal(document.querySelectorAll('[aria-labelledby="board-queued"] .board-card').length, 12, "all Queued jobs stay visible");
  assert.equal(document.querySelectorAll('[aria-labelledby="board-running"] .board-card').length, 54, "all Running jobs and every failed job stay visible");
  assert.equal(document.querySelectorAll('[aria-labelledby="board-running"] .board-card[data-state="failed"]').length, 43, "failed jobs stay in Running");
  assert.equal(document.querySelector('#board-done .board-count').textContent, "172");
  assert.match(document.querySelector(".board-column-summary").textContent, /Показаны 20 из 172/);

  // Footer button switches to List view and fetches page 1 (limit=50&offset=0).
  const viewAll = document.querySelector(".board-view-all");
  assert.equal(viewAll.textContent, "Все в списке");
  await act(async () => viewAll.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));

  await eventually(() => assert.equal(document.querySelectorAll("table.jobs tbody tr").length, 50));
  assert.equal(dom.window.localStorage.getItem("m-factory-jobs-view"), "list");
  assert.equal(document.querySelector(".pagination-summary").textContent, "Показаны 1–50 из 238");
  assert.equal(document.querySelector(".pagination-page").textContent, "Страница 1 из 5");

  const prevButton = () => [...document.querySelectorAll(".pagination button")].find(btn => btn.textContent.includes("Назад"));
  const nextButton = () => [...document.querySelectorAll(".pagination button")].find(btn => btn.textContent.includes("Вперёд"));
  assert.equal(prevButton().disabled, true);
  assert.equal(nextButton().disabled, false);

  // Navigate to Page 5 (offset 200), proving rows beyond 200 are browsable.
  for (let expectedPage = 2; expectedPage <= 5; expectedPage++) {
    await act(async () => nextButton().dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
    await eventually(() => assert.equal(document.querySelector(".pagination-page").textContent, `Страница ${expectedPage} из 5`));
  }
  assert.equal(document.querySelector(".pagination-summary").textContent, "Показаны 201–238 из 238");
  assert.equal(document.querySelectorAll("table.jobs tbody tr").length, 38);
  assert.equal(prevButton().disabled, false);
  assert.equal(nextButton().disabled, true);
  assert.ok(requests.some(url => url.includes("limit=50&offset=200")), `expected offset=200 request, got ${requests.join(", ")}`);

  // Step back to Page 4.
  await act(async () => prevButton().dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  await eventually(() => assert.equal(document.querySelector(".pagination-page").textContent, "Страница 4 из 5"));
  assert.equal(document.querySelector(".pagination-summary").textContent, "Показаны 151–200 из 238");

  // Applying a quick filter resets to Page 1 and queries with state=failed.
  const failedChip = document.querySelector('.filter-chip[data-filter="failed"]');
  assert.equal(failedChip.querySelector(".filter-chip-count").textContent, "43", "chip counts span all 238 jobs");
  await act(async () => failedChip.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  await eventually(() => assert.equal(document.querySelectorAll("table.jobs tbody tr").length, 43));
  assert.equal(document.querySelector(".pagination"), null, "single-page results hide pagination controls");
  assert.ok(requests.some(url => url.includes("state=failed&limit=50&offset=0")));
});

test("Board cards and List rows show Low, Medium, and High merge-gate risk badges and omit them when absent", { timeout: 30000 }, async context => {
  const { dom, cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  const tickets = [
    {
      ...makeTicket(1, { state: "done", source: "jira", minutesAgo: 1 }),
      title: "Auto-merged low risk",
      pr_number: 101,
      pr_state: "merged",
      merge_gate_decision: "approve",
      merge_gate_risk: "low",
      merge_gate_reason: "Small docs update covered by tests.",
    },
    {
      ...makeTicket(2, { state: "pr_ready", source: "jira", minutesAgo: 2 }),
      title: "Held medium risk",
      pr_number: 102,
      pr_state: "open",
      merge_gate_decision: "approve",
      merge_gate_risk: "medium",
      merge_gate_reason: "Changes API response schema.",
    },
    {
      ...makeTicket(3, { state: "pr_ready", source: "api", minutesAgo: 3 }),
      title: "Held high risk",
      pr_number: 103,
      pr_state: "open",
      merge_gate_decision: "human_review",
      merge_gate_risk: "high",
      merge_gate_reason: "Alters authentication token handling.",
    },
    {
      ...makeTicket(4, { state: "working", source: "web", minutesAgo: 4 }),
      title: "Plain queued job",
    },
    {
      ...makeTicket(5, { state: "pr_ready", source: "api", minutesAgo: 5 }),
      title: "Legacy PR without merge gate",
      pr_number: 105,
      pr_state: "open",
    },
  ];

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true })));

  const cardByTitle = title => [...document.querySelectorAll(".board-card")].find(card => card.querySelector(".board-card-title")?.textContent === title);

  const lowCard = cardByTitle("Auto-merged low risk");
  assert.ok(lowCard.querySelector(".board-card-foot .pr-chip"), "PR chip stays in card footer");
  const lowBadge = lowCard.querySelector('.board-card-foot .risk-badge[data-risk="low"]');
  assert.ok(lowBadge, "expected Low risk badge in .board-card-foot");
  assert.equal(lowBadge.textContent, "Низкий");
  assert.match(lowBadge.getAttribute("title"), /Small docs update covered by tests\./);

  const mediumCard = cardByTitle("Held medium risk");
  assert.ok(mediumCard.querySelector(".board-card-foot .pr-chip"));
  const mediumBadge = mediumCard.querySelector('.board-card-foot .risk-badge[data-risk="medium"]');
  assert.ok(mediumBadge, "expected Medium risk badge in .board-card-foot");
  assert.equal(mediumBadge.textContent, "Средний");

  const highCard = cardByTitle("Held high risk");
  assert.ok(highCard.querySelector(".board-card-foot .pr-chip"));
  const highBadge = highCard.querySelector('.board-card-foot .risk-badge[data-risk="high"]');
  assert.ok(highBadge, "expected High risk badge in .board-card-foot");
  assert.equal(highBadge.textContent, "Высокий");

  const plainCard = cardByTitle("Plain queued job");
  assert.equal(plainCard.querySelector(".preset-badge")?.textContent, "default", "queued card shows its preset badge");
  assert.equal(plainCard.querySelector(".pr-chip"), null);
  assert.equal(plainCard.querySelector(".risk-badge"), null);

  const legacyCard = cardByTitle("Legacy PR without merge gate");
  assert.ok(legacyCard.querySelector(".board-card-foot .pr-chip"));
  assert.equal(legacyCard.querySelector(".risk-badge"), null, "card without merge_gate_risk shows no risk badge");

  // Switch to List view and verify the Risk column renders matching badges cleanly.
  const listButton = [...document.querySelectorAll(".range button")].find(button => button.textContent.includes("Список"));
  await act(async () => listButton.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));

  assert.equal(document.querySelector("table.jobs thead th.job-risk")?.textContent, "Риск");
  const rowByTitle = title => [...document.querySelectorAll("table.jobs tbody tr")].find(row => row.querySelector(".job-title")?.textContent === title);

  assert.equal(rowByTitle("Auto-merged low risk").querySelector('.job-risk .risk-badge[data-risk="low"]')?.textContent, "Низкий");
  assert.equal(rowByTitle("Held medium risk").querySelector('.job-risk .risk-badge[data-risk="medium"]')?.textContent, "Средний");
  assert.equal(rowByTitle("Held high risk").querySelector('.job-risk .risk-badge[data-risk="high"]')?.textContent, "Высокий");
  assert.equal(rowByTitle("Plain queued job").querySelector(".job-risk .risk-badge"), null);
  assert.equal(rowByTitle("Legacy PR without merge gate").querySelector(".job-risk .risk-badge"), null);
});

test("Board places auto-merging PRs waiting on CI in Running with Waiting for CI status, not Review", { timeout: 30000 }, async context => {
  const { dom, cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  const tickets = [
    {
      ...makeTicket(1, { state: "pr_ready", source: "jira", minutesAgo: 1 }),
      title: "Approved PR waiting on CI",
      pr_number: 201,
      pr_state: "open",
      shipping: '{"since":"2026-11-27T15:00:00Z","head":"abc"}',
    },
    {
      ...makeTicket(2, { state: "pr_ready", source: "jira", minutesAgo: 2 }),
      title: "Held PR needing review",
      pr_number: 202,
      pr_state: "open",
      shipping: '{"hold":"merge gate requires human review"}',
    },
  ];

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true })));

  const runningTitles = [...document.querySelectorAll('[aria-labelledby="board-running"] .board-card-title')].map(el => el.textContent);
  const reviewTitles = [...document.querySelectorAll('[aria-labelledby="board-needs_review"] .board-card-title')].map(el => el.textContent);
  assert.deepEqual(runningTitles, ["Approved PR waiting on CI"]);
  assert.deepEqual(reviewTitles, ["Held PR needing review"]);

  const ciCard = document.querySelector('[aria-labelledby="board-running"] .board-card[data-state="waiting_for_ci"]');
  assert.ok(ciCard, "expected waiting_for_ci card in Running column");
  assert.match(ciCard.querySelector(".pill.pill-info")?.textContent || "", /Ожидает CI/);

  // Switch to List view and confirm the Status column distinguishes Waiting for CI from Needs you.
  const listButton = [...document.querySelectorAll(".range button")].find(button => button.textContent.includes("Список"));
  await act(async () => listButton.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  const rowByTitle = title => [...document.querySelectorAll("table.jobs tbody tr")].find(row => row.querySelector(".job-title")?.textContent === title);
  assert.match(rowByTitle("Approved PR waiting on CI").querySelector(".pill.pill-info")?.textContent || "", /Ожидает CI/);
  assert.match(rowByTitle("Held PR needing review").querySelector(".pill.pill-warning")?.textContent || "", /Нужны вы/);
});

test("Board places waiting gate jobs in Review with a Gate badge and includes them in Needs a person", { timeout: 30000 }, async context => {
  const { dom, cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  const tickets = [
    {
      ...makeTicket(1, { state: "waiting", source: "jira", minutesAgo: 1 }),
      title: "Approve production deploy",
      gate: { step: "approve-prod", message: "Promote build to production?" },
    },
    {
      ...makeTicket(2, { state: "pr_ready", source: "jira", minutesAgo: 2 }),
      title: "Open PR needing review",
      pr_number: 301,
      pr_state: "open",
    },
    {
      ...makeTicket(3, { state: "done", source: "api", minutesAgo: 3 }),
      title: "Finished job",
    },
  ];

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true })));

  const reviewTitles = [...document.querySelectorAll('[aria-labelledby="board-needs_review"] .board-card-title')].map(el => el.textContent);
  assert.deepEqual(reviewTitles, ["Approve production deploy", "Open PR needing review"]);
  assert.equal(document.querySelector("#board-needs_review .board-count")?.textContent, "2");

  const gateCard = document.querySelector('[aria-labelledby="board-needs_review"] .board-card[data-state="waiting"]');
  assert.ok(gateCard, "expected waiting card in Review column");
  const gateBadge = gateCard.querySelector(".board-card-foot .gate-badge");
  assert.ok(gateBadge, "expected Gate badge in waiting card footer");
  assert.equal(gateBadge.textContent, "Gate");
  assert.match(gateBadge.getAttribute("title") || "", /Promote build to production\?/);

  // Needs a person filter counts and matches both waiting and pr_ready jobs.
  const needsPersonChip = document.querySelector('.filter-chip[data-filter="needs_person"]');
  assert.equal(needsPersonChip.querySelector(".filter-chip-count")?.textContent, "2");
  await act(async () => needsPersonChip.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  const filteredTitles = [...document.querySelectorAll(".board-card-title")].map(el => el.textContent);
  assert.deepEqual(filteredTitles, ["Approve production deploy", "Open PR needing review"]);

  // Switch to List view and verify Waiting status pill renders cleanly.
  const listButton = [...document.querySelectorAll(".range button")].find(button => button.textContent.includes("Список"));
  await act(async () => listButton.dispatchEvent(new dom.window.MouseEvent("click", { bubbles: true })));
  const rowByTitle = title => [...document.querySelectorAll("table.jobs tbody tr")].find(row => row.querySelector(".job-title")?.textContent === title);
  assert.match(rowByTitle("Approve production deploy").querySelector(".pill.pill-warning")?.textContent || "", /Ожидает/);
});

test("Board cards show preset badges and Trigger source icon so parent and child jobs are distinct", { timeout: 30000 }, async context => {
  const { dom, cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  const tickets = [
    {
      ...makeTicket(1, { state: "done", source: "jira", minutesAgo: 2 }),
      title: "Ship billing v2",
      pipeline: "feature",
      agent: "feature",
    },
    {
      ...makeTicket(2, { state: "working", source: "trigger", minutesAgo: 1 }),
      title: "Ship billing v2",
      preset: "deploy",
      agent: "",
      parent_ticket_id: "t_0001",
    },
  ];

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true })));

  const doneCard = document.querySelector('[aria-labelledby="board-done"] .board-card');
  const queuedCard = document.querySelector('[aria-labelledby="board-queued"] .board-card');
  assert.equal(doneCard.querySelector(".preset-badge")?.textContent, "feature");
  assert.equal(doneCard.querySelector(".preset-badge")?.getAttribute("title"), "Пайплайн: feature");
  assert.equal(queuedCard.querySelector(".preset-badge")?.textContent, "deploy");
  assert.equal(queuedCard.querySelector(".preset-badge")?.getAttribute("title"), "Пайплайн: deploy");
  assert.ok(queuedCard.querySelector('.source[data-source="trigger"] svg'), "trigger source renders its icon");
  assert.equal(queuedCard.querySelector('.source[data-source="trigger"]')?.getAttribute("title"), "Триггер");

  // List view column header says Pipeline and reads pipeline || preset || agent.
  await act(async () => [...document.querySelectorAll(".range button")].find(btn => btn.textContent === "Список").click());
  assert.equal(document.querySelector("table.jobs thead th.job-preset")?.textContent, "Пайплайн");
  assert.deepEqual([...document.querySelectorAll("table.jobs tbody td.job-preset")].map(td => td.textContent), ["deploy", "feature"]);
});

test("Jobs empty state renders structured panel with role-aware New job CTA, Automations link, and API pointer", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("board");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => {
    await act(async () => root.unmount());
    await server.close();
    cleanup();
  });

  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");

  for (const role of ["admin", "member"]) {
    await act(async () => root.render(React.createElement(JobsPage, { tickets: [], runners: [], loaded: true, role })));
    const panel = document.querySelector("section.panel.jobs-empty");
    assert.ok(panel, `${role} sees structured jobs-empty panel`);
    assert.match(panel.textContent, /Задач пока нет/);
    assert.match(panel.textContent, /POST \/m-factory\/run/);
    assert.ok(panel.querySelector('a[href="#/new"]'), `${role} sees New job CTA`);
    assert.ok(panel.querySelector('a[href="#/automations"]'), `${role} sees Automations link`);
  }

  await act(async () => root.render(React.createElement(JobsPage, { tickets: [], runners: [], loaded: true, role: "viewer" })));
  const viewerPanel = document.querySelector("section.panel.jobs-empty");
  assert.ok(viewerPanel, "viewer sees structured jobs-empty panel");
  assert.equal(document.querySelector('a[href="#/new"]'), null, "viewer must not see New job CTA");
  assert.ok(viewerPanel.querySelector('a[href="#/automations"]'), "viewer still sees Automations pointer");
  assert.match(viewerPanel.textContent, /POST \/m-factory\/run/);
});

test("tag filters use each tag's colour and toggle selection", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("list");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => { await act(async () => root.unmount()); await server.close(); cleanup(); });
  const tickets = [
    { ...makeTicket(1), tags: [{ name: "Красная", color: "#ff0000" }] },
    { ...makeTicket(2), tags: [{ name: "Синяя", color: "#0000ff" }] },
  ];
  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true })));
  const buttons = [...document.querySelectorAll('.tag-filter-chip')];
  assert.deepEqual(buttons.map(button => button.style.getPropertyValue('--tag')), ['#ff0000', '#0000ff']);
  await act(async () => buttons[0].click());
  assert.equal(buttons[0].getAttribute('aria-pressed'), 'true');
  assert.match(document.body.textContent, /Job #1/);
  assert.doesNotMatch(document.body.textContent, /Job #2/);
  await act(async () => buttons[0].click());
  assert.equal(buttons[0].getAttribute('aria-pressed'), 'false');
  assert.match(document.body.textContent, /Job #2/);
});

test("project filter selects and clears the repository", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("list");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => { await act(async () => root.unmount()); await server.close(); cleanup(); });
  const tickets = [{ ...makeTicket(1), repo: "owner/one" }, { ...makeTicket(2), repo: "owner/two" }];
  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true })));
  const buttons = [...document.querySelectorAll('[aria-label="Фильтр по проектам"] button')];
  assert.deepEqual(buttons.map(button => button.textContent), ["Все проекты", "owner/one", "owner/two"]);
  await act(async () => buttons[1].click());
  assert.equal(buttons[1].getAttribute("aria-pressed"), "true");
  assert.match(document.body.textContent, /Job #1/);
  assert.doesNotMatch(document.body.textContent, /Job #2/);
  await act(async () => buttons[1].click());
  assert.match(document.body.textContent, /Job #2/);
});

test("source filter uses buttons and can be cleared", { timeout: 30000 }, async context => {
  const { cleanup } = setupDOM("list");
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom", logLevel: "silent" });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.getElementById("root"));
  context.after(async () => { await act(async () => root.unmount()); await server.close(); cleanup(); });
  const tickets = [makeTicket(1, { source: "jira" }), makeTicket(2, { source: "web" })];
  const { JobsPage } = await server.ssrLoadModule("/src/jobs-page.jsx");
  await act(async () => root.render(React.createElement(JobsPage, { tickets, runners: [], loaded: true })));
  const group = document.querySelector('[aria-label="Фильтр по источникам"]');
  const jira = [...group.querySelectorAll('button')].find(button => button.textContent === 'Jira');
  assert.ok(jira);
  await act(async () => jira.click());
  assert.equal(jira.getAttribute('aria-pressed'), 'true');
  assert.match(document.body.textContent, /Job #1/);
  assert.doesNotMatch(document.body.textContent, /Job #2/);
  await act(async () => jira.click());
  assert.equal(jira.getAttribute('aria-pressed'), 'false');
  assert.match(document.body.textContent, /Job #2/);
});
