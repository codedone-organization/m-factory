import assert from "node:assert/strict";
import test from "node:test";
import { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

const check = (name, ok, required = true) => ({ name, ok, required, detail: `${name} detail`, fix: ok ? "" : `Fix ${name}` });
// giteaForges is /api/v1/settings/forges with Gitea set up and GitHub not.
const giteaForges = settings => ({ forges: [
  { forge: "gitea", name: "Gitea", configured: true, token_env: "GITEA_TOKEN", steward_retries: 2, merger: { login: "merger" }, docs: "https://example.com/gitea.md", ...settings, repositories: (settings.repositories || []).map(repo => ({ forge: "gitea", can_merge: true, ...repo })) },
  { forge: "github", name: "GitHub", configured: false, token_env: "GITHUB_TOKEN", merger: { error: "GitHub is not set up: add a github: section to config.yaml." }, repositories: [], docs: "https://example.com/github.md" },
] });

test("Settings: a new install opens on the overview, each page has a route, and projects and tokens change", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "HTMLElement", "getComputedStyle", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  let projects = [];
  let runner = false;
  let signedIn = true;
  const added = [];
  const created = [];
  const regenerated = [];
  const revoked = [];
  let copiedText = "";
  Object.defineProperty(dom.window.navigator, "clipboard", {
    configurable: true,
    value: { writeText: async value => { copiedText = value; } },
  });
  const setup = () => ({
    ready: projects.length > 0,
    checks: [
      check("Gitea", true),
      check("Runner", runner),
      check("Projects", projects.length > 0),
    ],
    projects,
  });
  const now = new Date().toISOString();
  let tokens = [
    { name: "alice", role: "operator", prefix: "mch_1a2b", created_at: "2026-11-01T12:00:00Z", last_used_at: now, current: true },
    { name: "vm-runner", role: "runner", created_at: "2026-11-02T12:00:00Z" },
    { name: "old", role: "all", created_at: "2026-10-01T12:00:00Z", revoked_at: "2026-10-05T12:00:00Z" },
  ];
  const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });
  globalThis.fetch = async (url, options = {}) => {
    if (url === "/api/v1/auth/status") return reply(200, { authenticated: signedIn, methods: [], token_signin_enabled: true });
    if (!signedIn) return reply(401, { error: "a token is required" });
    if (url === "/api/v1/me") return reply(200, { auth_method: "token", role: "admin", version: "v1.0.0", token_name: "alice" });
    if (url === "/api/v1/repositories") return reply(200, { repositories: [], name: "alice" });
    if (url === "/api/v1/setup") return reply(200, setup());
    if (url === "/api/v1/projects" && options.method === "POST") {
      const { repo } = JSON.parse(options.body);
      added.push(repo);
      if (repo === "owner/missing") return reply(400, { error: "cannot read owner/missing on Gitea: repository does not exist" });
      projects = [{ repo, source: "app", added_by: "alice" }];
      return reply(200, setup());
    }
    if (url === "/api/v1/projects/owner/web" && options.method === "DELETE") { projects = []; return reply(200, setup()); }
    if (url === "/api/v1/settings/forges") return reply(200, { forges: [
      {
        forge: "gitea", name: "Gitea", configured: true, url: "https://gitea.test", handle: "m-factory-bot", token_env: "GITEA_TOKEN", merger: { login: "merger" }, version: "1.24.7", auto_merge: true, steward_retries: 2, docs: "https://example.com/gitea.md",
        gitea_issues: { enabled: false, allowed_users: [], repositories: [], docs: "https://example.com/gitea-issues.md#set-it-up" },
        repositories: [
          { repo: "owner/web", forge: "gitea", default_branch: "main", protected: true, can_merge: true, admin: false, warnings: [] },
          { repo: "owner/api", forge: "gitea", default_branch: "trunk", protected: false, can_merge: true, admin: true, warnings: ["merger is an admin of this repository, so it can get around branch protection. Give it write access and a place in the merge allowlist instead."], problem: "branch trunk is not protected, so an agent could push to it." },
        ],
      },
      { forge: "github", name: "GitHub", configured: false, token_env: "GITHUB_TOKEN", merger: { error: "GitHub is not set up: add a github: section to config.yaml." }, repositories: [], docs: "https://example.com/github.md" },
    ] });
    if (url === "/api/v1/tokens" && (!options.method || options.method === "GET")) return reply(200, { tokens });
    if (url === "/api/v1/tokens" && options.method === "POST") {
      const { name, role, scope } = JSON.parse(options.body);
      created.push(scope ? { name, role, scope } : { name, role });
      if (tokens.some(token => token.name === name && !token.revoked_at)) return reply(409, { error: "an active token with this name exists" });
      const secret = `mch_abcd${"0".repeat(60)}`;
      const prefix = secret.slice(0, 8);
      const entry = { name, role, ...(scope ? { scope } : {}), prefix, created_at: now };
      tokens = [...tokens, entry];
      return reply(201, { token: secret, name, role, ...(scope ? { scope } : {}), prefix, tokens });
    }
    if (url.startsWith("/api/v1/tokens/") && url.endsWith("/regenerate") && options.method === "POST") {
      const name = decodeURIComponent(url.slice("/api/v1/tokens/".length, -"/regenerate".length));
      regenerated.push(name);
      const existing = tokens.find(token => token.name === name && !token.revoked_at);
      if (!existing) return reply(404, { error: `no active token is named ${name}` });
      const secret = `mch_ef99${"1".repeat(60)}`;
      const prefix = secret.slice(0, 8);
      tokens = [
        ...tokens.map(token => token === existing ? { ...token, revoked_at: now, current: false } : token),
        { name, role: existing.role, ...(existing.scope ? { scope: existing.scope } : {}), prefix, created_at: now, current: existing.current },
      ];
      return reply(200, { token: secret, name, role: existing.role, ...(existing.scope ? { scope: existing.scope } : {}), prefix, tokens });
    }
    if (url.startsWith("/api/v1/tokens/") && options.method === "DELETE") {
      const name = decodeURIComponent(url.slice("/api/v1/tokens/".length));
      revoked.push(name);
      if (name === "alice") { signedIn = false; return { ok: true, status: 204, json: async () => null }; }
      tokens = tokens.map(token => token.name === name && !token.revoked_at ? { ...token, revoked_at: now } : token);
      return reply(200, { tokens });
    }
    if (url === "/api/v1/factory") return reply(200, {
      layout: "consolidated",
      schema_version: "1",
      name: "gradientwork",
      description: "Engineering jobs for Gradientwork.",
      default_pipeline: "default",
      edit_locations: {
        pipelines: "factory/factory.yaml",
        agents: "factory/agents/",
        scripts: "factory/scripts/",
        automations: "factory/automations/",
        default_pipeline: "config.yaml",
      },
      pipelines: [
        {
          name: "default",
          description: "Implement and open a pull request.",
          source: "factory/factory.yaml",
          timeout_millis: 3600000,
          steps: [
            { name: "checkout", run: "checkout.sh", scripts: [{ path: "scripts/checkout.sh", content: "#!/bin/sh\ngit clone repo\n" }], timeout_millis: 300000, agents: [] },
            { name: "implement", run: "m-runner agent implement", agents: [{ name: "implement", harness: "claude", model: "opus" }] },
            { name: "review", run: "review.sh", scripts: [{ path: "scripts/review.sh", content: "#!/bin/sh\nm-runner agent review\n" }], agents: [{ name: "review", harness: "claude", model: "sonnet" }] },
          ],
        },
        {
          name: "neon",
          description: "Default pipeline on Antigravity.",
          source: "factory/factory.yaml",
          extends: "default",
          harness: "agy",
          model: "gemini-4-neon-high",
          timeout_millis: 3600000,
          steps: [
            { name: "checkout", run: "checkout.sh", scripts: [{ path: "scripts/checkout.sh", content: "#!/bin/sh\ngit clone repo\n" }], timeout_millis: 300000, agents: [] },
            { name: "implement", run: "m-runner agent implement", agents: [{ name: "implement", harness: "agy", model: "gemini-4-neon-high" }] },
            { name: "review", run: "review.sh", scripts: [{ path: "scripts/review.sh", content: "#!/bin/sh\nm-runner agent review\n" }], agents: [{ name: "review", harness: "claude", model: "opus" }] },
          ],
        },
      ],
      agents: [
        {
          name: "implement",
          source: "factory/agents/implement.md",
          harness: "claude",
          model: "opus",
          prompt: "Implement the requested change with tests.",
          presets: ["default", "neon"],
          uses: [
            { preset: "default", step: "implement", harness: "claude", model: "opus" },
            { preset: "neon", step: "implement", harness: "agy", model: "gemini-4-neon-high" },
          ],
        },
        {
          name: "review",
          source: "factory/agents/review.md",
          harness: "claude",
          model: "sonnet",
          prompt: "Review the diff carefully.",
          presets: ["default", "neon"],
          uses: [
            { preset: "default", step: "review", harness: "claude", model: "sonnet" },
            { preset: "neon", step: "review", harness: "claude", model: "opus" },
          ],
        },
        {
          name: "implement-legacy",
          source: "factory/agents/implement-legacy.md",
          harness: "codex",
          model: "gpt-5",
          prompt: "Implement the requested change with tests.",
          presets: ["legacy"],
          uses: [
            { preset: "legacy", step: "implement", harness: "codex", model: "gpt-5" },
          ],
        },
        {
          name: "spec-writer",
          source: "factory/agents/spec-writer.md",
          harness: "agy",
          prompt: "Write a detailed specification.",
          presets: ["spec"],
          uses: [
            { preset: "spec", step: "write", harness: "agy" },
          ],
        },
        {
          name: "unused-codex",
          source: "factory/agents/unused-codex.md",
          harness: "codex",
          prompt: "Legacy unused instructions.",
          presets: [],
          uses: [],
        },
      ],
      automations: [
        {
          name: "nightly",
          pipeline: "default",
          repo: "owner/web",
          schedule: "0 9 * * *",
          timezone: "UTC",
          source: "file",
          location: "factory/automations/nightly.md",
          editable: false,
        },
        {
          name: "triage",
          pipeline: "neon",
          repo: "owner/api",
          source: "app",
          editable: true,
        },
      ],
    });
    if (url === "/api/v1/tickets") return reply(200, { tickets: [] });
    if (url === "/api/v1/runners") return reply(200, { runners: [], queue: { waiting: 0 } });
    return reply(404, { error: `no route ${url}` });
  };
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

  const heading = () => document.querySelector("h1")?.textContent;
  const marked = () => document.querySelector('.settings-nav a[aria-current="page"]')?.textContent;
  const go = async hash => act(async () => {
    window.location.hash = hash;
    window.dispatchEvent(new window.HashChangeEvent("hashchange"));
  });

  // A new install opens on the overview until every required step is done.
  await eventually(() => assert.equal(window.location.hash, "#/settings/overview"));
  window.dispatchEvent(new window.HashChangeEvent("hashchange"));
  await eventually(() => assert.equal(heading(), "Обзор"));
  assert.equal(marked(), "Обзор");
  assert.equal(document.querySelector('nav[aria-label="Основная навигация"] a[aria-current="page"]').textContent, "Настройки");
  assert.deepEqual([...document.querySelectorAll(".settings-nav a")].map(link => link.getAttribute("href")), ["#/settings/overview", "#/settings/projects", "#/settings/forges", "#/settings/tokens", "#/settings/team", "#/settings/factory", "#/settings/account", "#/settings/interface"]);
  assert.equal(document.querySelector('.settings-nav a[href="#/settings/forges"]').textContent, "Хостинги");
  await eventually(() => assert.match(document.querySelector(".page-sub").textContent, /Выполнено обязательных шагов: 1 из 3/));
  assert.ok(document.querySelector('[aria-label="Настройки требуют внимания"]'));
  assert.ok(document.querySelector('a[aria-label="Открыть настройки проектов"][href="#/settings/projects"]'));
  assert.ok(document.querySelector('a[aria-label="Открыть раннеры"][href="#/runners"]'), "the runner check links to the runners page");

  // A runner started elsewhere shows up when the window comes back into focus.
  runner = true;
  await act(async () => window.dispatchEvent(new window.Event("focus")));
  await eventually(() => assert.match(document.querySelector(".page-sub").textContent, /Выполнено обязательных шагов: 2 из 3/));
  assert.match(document.querySelector(".setup-checks").textContent, /Fix Projects/);

  // The old setup page redirects to the overview.
  await go("#/jobs");
  await eventually(() => assert.equal(heading(), "Задачи"));
  await go("#/setup");
  await eventually(() => assert.equal(window.location.hash, "#/settings/overview"));
  await eventually(() => assert.equal(heading(), "Обзор"));

  // Projects: add and remove.
  await go("#/settings/projects");
  await eventually(() => assert.equal(heading(), "Проекты"));
  assert.equal(marked(), "Проекты");
  await eventually(() => assert.ok(document.querySelector("#project-repo")));
  await type("#project-repo", "not a repo");
  assert.equal(document.querySelector(".project-add button").disabled, true);
  await type("#project-repo", "owner/missing");
  await act(async () => document.querySelector(".project-add button").click());
  await eventually(() => assert.match(document.querySelector('[role="alert"]').textContent, /Cannot read owner\/missing on Gitea/));
  await type("#project-repo", "https://gitea.test/owner/web");
  await act(async () => document.querySelector(".project-add button").click());
  await eventually(() => assert.match(document.querySelector(".project-row")?.textContent || "", /owner\/webДобавил\(а\) alice/));
  assert.deepEqual(added, ["owner/missing", "owner/web"]);
  assert.equal(document.querySelector('[aria-label="Настройки требуют внимания"]'), null);
  await act(async () => document.querySelector('[aria-label="Удалить owner/web"]').click());
  await eventually(() => assert.match(document.querySelector(".empty").textContent, /Проектов пока нет/));

  // Хостинги: the old Gitea route redirects; one block for Gitea with its address, both accounts, its token,
  // auto-merge, PR Steward and the boundary on each repository; GitHub, not set up, says how to set it up.
  await go("#/settings/gitea");
  await eventually(() => assert.equal(window.location.hash, "#/settings/forges"));
  await eventually(() => assert.equal(heading(), "Хостинги"));
  assert.equal(marked(), "Хостинги");
  const giteaCard = () => document.querySelector('.forge-card[data-forge="gitea"]');
  await eventually(() => assert.match(giteaCard()?.querySelector(".settings-facts")?.textContent || "", /merger/));
  assert.equal(document.querySelectorAll(".forge-card").length, 1, "only configured hosts get a block");
  assert.match(document.querySelector(".page-sub").textContent, /^Настроен Gitea\. Требует внимания: 1 репозиторий\.$/);
  assert.match(giteaCard().querySelector(".forge-card-head").textContent, /Gitea1\.24\.7Подключён/);
  const giteaFacts = giteaCard().querySelector(".settings-facts").textContent;
  assert.match(giteaFacts, /Адрес.*https:\/\/gitea\.test/);
  assert.match(giteaFacts, /Аккаунт раннеров.*m-factory-bot/);
  assert.match(giteaFacts, /Токен.*GITEA_TOKEN.*Работает/);
  assert.match(giteaFacts, /Автоматический merge.*Вкл\./);
  assert.match(giteaFacts, /PR Steward.*До 2 повторных попыток/);
  assert.ok(giteaCard().querySelector('[aria-labelledby="gitea-issues-title"]'), "Gitea issues settings stay on the Gitea block");
  const rows = [...giteaCard().querySelectorAll(".forge-repo-row")];
  assert.deepEqual(rows.map(row => row.dataset.repo), ["owner/web", "owner/api"]);
  assert.deepEqual([...rows[0].querySelectorAll(".forge-boundary .pill")].map(pill => pill.textContent), ["Ветка защищена", "merger может мержить", "Раннер: проверка перед прогоном"]);
  assert.deepEqual([...rows[1].querySelectorAll(".forge-boundary .pill")].map(pill => pill.textContent), ["Ветка не защищена", "merger может мержить", "Раннер может обновить ветку"]);
  assert.equal(rows[0].querySelector(".forge-problem"), null);
  assert.match(rows[1].querySelector(".forge-problem").textContent, /Ветка trunk не защищена: агент может пушить в неё напрямую\..*уберите m-factory-bot из списков разрешённых для push и merge и добавьте merger в список разрешённых для merge/);
  assert.equal(rows[1].querySelectorAll(".settings-warnings li").length, 1);
  assert.match(rows[1].querySelector(".settings-warnings").textContent, /merger — админ этого репозитория/);
  const githubOff = document.querySelector('.forge-off-row[data-forge="github"]');
  assert.match(githubOff.textContent, /GitHub не настроен\..*github:.*GITHUB_TOKEN/);
  assert.equal(githubOff.querySelector("a").getAttribute("href"), "https://example.com/github.md");

  // Factory: #/settings/presets and #/settings/pipelines redirect cleanly to #/settings/factory; shows identity, edit locations, horizontal pipelines, extends/override badges, click-to-inspect scripts & prompts, grouped agents, linked automations, and read-only.
  await go("#/settings/presets");
  await eventually(() => assert.equal(window.location.hash, "#/settings/factory"));
  await eventually(() => assert.equal(heading(), "Фабрика"));
  assert.equal(marked(), "Фабрика");
  await eventually(() => assert.deepEqual([...document.querySelectorAll('[aria-label="Шаги default"] .step-name')].map(name => name.textContent), ["checkout", "implement", "review"]));
  assert.match(document.querySelector(".page-sub").textContent, /2 пайплайна, 5 агентов и 2 автоматизации\./);
  assert.match(document.querySelector(".page-note").textContent, /factory\/factory\.yaml/);
  const factoryDetails = document.querySelector('[aria-label="Сведения о фабрике"]').textContent;
  assert.match(factoryDetails, /Название.*gradientwork.*Engineering jobs for Gradientwork\./);
  assert.match(factoryDetails, /Структура.*Один файл.*factory\/factory\.yaml.*Схема v1/);
  assert.match(factoryDetails, /Пайплайн по умолчанию.*default.*config\.yaml/);
  assert.match(factoryDetails, /Где редактировать.*factory\/factory\.yaml.*factory\/agents\/.*factory\/scripts\/.*factory\/automations\//);
  assert.equal(document.querySelectorAll(".preset-pipeline").length, 2, "each pipeline renders a horizontal pipeline");
  const neonCard = [...document.querySelectorAll(".preset-card")].find(card => card.textContent.includes("neon"));
  assert.match(neonCard.querySelector(".preset-source").textContent, /factory\/factory\.yaml/);
  assert.match(neonCard.textContent, /расширяет default/);
  assert.match(neonCard.textContent, /Antigravity.*gemini-4-neon-high/);
  assert.match(neonCard.querySelector(".preset-meta").textContent, /Автоматизации.*triage.*Приложение.*Вручную.*owner\/api/);
  assert.match(neonCard.querySelector('[aria-label="Шаги neon"]').textContent, /Shell.*checkout\.sh/);
  assert.match(neonCard.querySelector('[aria-label="Шаги neon"]').textContent, /Агент.*переопределён/);

  // Clicking a shell step opens its command and script; clicking again closes it.
  await act(async () => neonCard.querySelector('button[aria-label*="checkout"]').click());
  assert.match(neonCard.querySelector(".step-inspector").textContent, /factory\/scripts\/checkout\.sh/);
  assert.match(neonCard.querySelector(".step-inspector").textContent, /git clone repo/);
  await act(async () => neonCard.querySelector('button[aria-label="Закрыть подробности шага"]').click());
  assert.equal(neonCard.querySelector(".step-inspector"), null);

  // Clicking an overridden script+agent step shows script, effective model, override indicator, front matter, and prompt.
  await act(async () => neonCard.querySelector('button[aria-label*="review"]').click());
  const reviewInspector = neonCard.querySelector(".step-inspector").textContent;
  assert.match(reviewInspector, /factory\/scripts\/review\.sh/);
  assert.match(reviewInspector, /factory\/agents\/review\.md/);
  assert.match(reviewInspector, /Переопределён/);
  assert.match(reviewInspector, /harness: claude/);
  assert.match(reviewInspector, /Review the diff carefully\./);

  // Agents list groups reusable roles, collapses duplicate prompts into one row, and collapses preset-specific & unused agents behind toggles.
  const reusableRows = [...document.querySelectorAll('[aria-label="Переиспользуемые агенты"] .agent-row')];
  assert.equal(reusableRows.length, 2);
  assert.match(reusableRows[0].textContent, /implement.*2 варианта · один промпт.*default, legacy, neon/);
  await act(async () => reusableRows[0].querySelector("button.agent-row-toggle").click());
  const groupedInspector = reusableRows[0].querySelector(".agent-inspector").textContent;
  assert.match(groupedInspector, /Варианты с этим промптом/);
  assert.match(groupedInspector, /factory\/agents\/implement\.md/);
  assert.match(groupedInspector, /factory\/agents\/implement-legacy\.md/);
  assert.match(groupedInspector, /neon.*implement.*gemini-4-neon-high.*Переопределён/);
  assert.match(groupedInspector, /Implement the requested change with tests\./);

  // Expanding a single reusable agent shows its front matter, uses with override status, and prompt.
  await act(async () => reusableRows[1].querySelector("button.agent-row-toggle").click());
  const singleInspector = reusableRows[1].querySelector(".agent-inspector").textContent;
  assert.match(singleInspector, /factory\/agents\/review\.md/);
  assert.match(singleInspector, /harness: claude/);
  assert.match(singleInspector, /model: sonnet/);
  assert.match(singleInspector, /neon.*review.*opus.*Переопределён/);
  assert.match(singleInspector, /Review the diff carefully\./);

  // Pipeline-specific agents are collapsed behind a toggle when reusable roles exist.
  assert.equal(document.querySelector('[aria-label="Агенты только в spec"]'), null);
  const pipelineSpecificToggle = [...document.querySelectorAll("button")].find(button => /Показать агентов отдельных пайплайнов \(1\)/.test(button.textContent));
  assert.ok(pipelineSpecificToggle);
  await act(async () => pipelineSpecificToggle.click());
  assert.match(document.querySelector('[aria-label="Агенты только в spec"]').textContent, /spec-writer.*Antigravity по умолчанию.*spec/);

  assert.equal(document.querySelector('[aria-label="Неиспользуемые агенты"]'), null, "unused agents are collapsed by default");
  const unusedToggle = [...document.querySelectorAll("button")].find(button => /Показать неиспользуемые \(1\)/.test(button.textContent));
  assert.ok(unusedToggle);
  await act(async () => unusedToggle.click());
  assert.match(document.querySelector('[aria-label="Неиспользуемые агенты"]').textContent, /unused-codex.*Codex по умолчанию.*Без пайплайна/);
  const linkedAutomations = document.querySelector('[aria-label="Связанные автоматизации"]').textContent;
  assert.match(linkedAutomations, /nightly.*Файл.*Пайплайн default.*factory\/automations\/nightly\.md.*0 9 \* \* \* UTC.*owner\/web/);
  assert.match(linkedAutomations, /triage.*Приложение.*Пайплайн neon.*Управляется в автоматизациях.*Вручную.*owner\/api/);
  assert.equal(document.querySelector(".settings-body form, .settings-body input, .settings-body textarea"), null, "nothing here edits the factory");

  // Tokens: revoked tokens are hidden by default, prefixes and "No prefix" show on rows, and tokens can be created, regenerated and revoked.
  await go("#/settings/tokens");
  await eventually(() => assert.equal(heading(), "Токены"));
  assert.equal(marked(), "Токены");
  await eventually(() => assert.equal(document.querySelectorAll('[aria-label="Токены"] .token-row').length, 2));
  assert.equal(document.querySelectorAll('.token-row[data-revoked]').length, 0, "revoked tokens are hidden by default");
  assert.match(document.querySelector(".page-sub").textContent, /2 активных токена, 1 отозван/);
  const initialRows = [...document.querySelectorAll('[aria-label="Токены"] .token-row')];
  assert.match(initialRows[0].textContent, /alice.*Вы.*Человек.*mch_1a2b…/);
  assert.match(initialRows[1].textContent, /vm-runner.*Раннер.*Без префикса/);

  // Expanding the collapsed revoked toggle reveals revoked tokens, and collapsing hides them again.
  const revokedToggle = () => [...document.querySelectorAll("button")].find(button => /отозванные \(\d+\)/.test(button.textContent));
  assert.match(revokedToggle().textContent, /Показать отозванные \(1\)/);
  await act(async () => revokedToggle().click());
  assert.equal(document.querySelectorAll('[aria-label="Отозванные токены"] .token-row[data-revoked]').length, 1);
  assert.equal(document.querySelector('[aria-label="Отозвать old"]'), null, "a revoked token cannot be revoked again");
  assert.match(revokedToggle().textContent, /Скрыть отозванные \(1\)/);
  await act(async () => revokedToggle().click());
  assert.equal(document.querySelector('[aria-label="Отозванные токены"]'), null);

  // Creating a new token exposes Person, Bot (run & read-only), and Runner options, shows the full value once with a copy button, and adds its row with a prefix.
  await act(async () => [...document.querySelectorAll("button")].find(button => button.textContent.includes("Новый токен")).click());
  assert.deepEqual(
    [...document.querySelectorAll("#token-role option")].map(option => option.textContent),
    ["Человек (полный доступ)", "Бот — запуск и просмотр (MCP / API)", "Бот — только чтение (MCP / API)", "Раннер"],
  );
  await type("#token-name", "mac-mini");
  await act(async () => {
    const select = document.querySelector("#token-role");
    select.value = "runner";
    select.dispatchEvent(new window.Event("change", { bubbles: true }));
  });
  await act(async () => document.querySelector('.token-form button[type="submit"]').click());
  await eventually(() => assert.ok(document.querySelector('[aria-label="Значение нового токена"]')));
  assert.deepEqual(created, [{ name: "mac-mini", role: "runner" }]);
  const reveal = document.querySelector('[aria-label="Значение нового токена"]');
  assert.match(reveal.textContent, /повторно он не будет показан/i);
  assert.equal(reveal.querySelector(".token-secret").textContent, `mch_abcd${"0".repeat(60)}`);
  await act(async () => [...reveal.querySelectorAll("button")].find(button => button.textContent.includes("Копировать")).click());
  assert.equal(copiedText, `mch_abcd${"0".repeat(60)}`);
  assert.match(reveal.textContent, /Скопировано/);
  assert.equal(document.querySelectorAll('[aria-label="Токены"] .token-row').length, 3);
  assert.match(document.querySelectorAll('[aria-label="Токены"] .token-row')[2].textContent, /mac-mini.*Раннер.*mch_abcd…/);
  await act(async () => document.querySelector('[aria-label="Скрыть токен"]').click());
  assert.equal(document.querySelector('[aria-label="Значение нового токена"]'), null);

  // Creating scoped bot tokens sends role=operator with scope=run/read and shows scope badges on each row.
  await act(async () => [...document.querySelectorAll("button")].find(button => button.textContent.includes("Новый токен")).click());
  await type("#token-name", "grokbot");
  await act(async () => {
    const select = document.querySelector("#token-role");
    select.value = "operator:run";
    select.dispatchEvent(new window.Event("change", { bubbles: true }));
  });
  await act(async () => document.querySelector('.token-form button[type="submit"]').click());
  await eventually(() => assert.equal(document.querySelectorAll('[aria-label="Токены"] .token-row').length, 4));
  assert.deepEqual(created[1], { name: "grokbot", role: "operator", scope: "run" });
  assert.match(document.querySelectorAll('[aria-label="Токены"] .token-row')[3].textContent, /grokbot.*Бот.*scope: run.*mch_abcd…/);
  await act(async () => document.querySelector('[aria-label="Скрыть токен"]').click());

  await act(async () => [...document.querySelectorAll("button")].find(button => button.textContent.includes("Новый токен")).click());
  await type("#token-name", "watcher");
  await act(async () => {
    const select = document.querySelector("#token-role");
    select.value = "operator:read";
    select.dispatchEvent(new window.Event("change", { bubbles: true }));
  });
  await act(async () => document.querySelector('.token-form button[type="submit"]').click());
  await eventually(() => assert.equal(document.querySelectorAll('[aria-label="Токены"] .token-row').length, 5));
  assert.deepEqual(created[2], { name: "watcher", role: "operator", scope: "read" });
  assert.match(document.querySelectorAll('[aria-label="Токены"] .token-row')[4].textContent, /watcher.*Бот.*scope: read.*mch_abcd…/);
  await act(async () => document.querySelector('[aria-label="Скрыть токен"]').click());

  // Regenerating a legacy token asks first, reveals the new token once, updates its prefix, and keeps revoked rows hidden.
  await act(async () => document.querySelector('[aria-label="Перевыпустить vm-runner"]').click());
  assert.deepEqual(regenerated, [], "regenerating asks first");
  assert.match(document.querySelector('[aria-label="Перевыпустить vm-runner?"]').textContent, /обновите раннер/);
  await act(async () => [...document.querySelectorAll('[aria-label="Перевыпустить vm-runner?"] button')].find(button => button.textContent === "Перевыпустить").click());
  await eventually(() => assert.equal(document.querySelector(".token-secret")?.textContent, `mch_ef99${"1".repeat(60)}`));
  assert.deepEqual(regenerated, ["vm-runner"]);
  const vmRow = [...document.querySelectorAll('[aria-label="Токены"] .token-row')].find(row => row.textContent.includes("vm-runner"));
  assert.match(vmRow.textContent, /mch_ef99…/);
  assert.doesNotMatch(vmRow.textContent, /Без префикса/);
  assert.match(revokedToggle().textContent, /Показать отозванные \(2\)/);

  // Navigating away and back never shows the plaintext token again.
  await go("#/settings/forges");
  await eventually(() => assert.equal(heading(), "Хостинги"));
  await go("#/settings/tokens");
  await eventually(() => assert.equal(heading(), "Токены"));
  await eventually(() => assert.equal(document.querySelectorAll('[aria-label="Токены"] .token-row').length, 5));
  assert.equal(document.querySelector('[aria-label="Значение нового токена"]'), null);

  // Revoking asks first, hides the revoked token from the active list, and revoking your own signs you out.
  await act(async () => document.querySelector('[aria-label="Отозвать vm-runner"]').click());
  assert.deepEqual(revoked, [], "revoking asks first");
  assert.match(document.querySelector('[aria-label="Отозвать vm-runner?"]').textContent, /Его раннер остановится/);
  await act(async () => [...document.querySelectorAll('[aria-label="Отозвать vm-runner?"] button')].find(button => button.textContent === "Отозвать").click());
  await eventually(() => assert.equal(document.querySelectorAll('[aria-label="Токены"] .token-row').length, 4));
  assert.match(revokedToggle().textContent, /Показать отозванные \(3\)/);
  assert.deepEqual(revoked, ["vm-runner"]);
  await act(async () => document.querySelector('[aria-label="Отозвать alice"]').click());
  await act(async () => [...document.querySelectorAll('[aria-label="Отозвать alice?"] button')].find(button => button.textContent === "Отозвать").click());
  await eventually(() => assert.ok(document.querySelector("#token"), "signed out"));
});

test("Settings: cold loads show layout-matched skeletons, cached tab switches render immediately while revalidating, errors show cleanly, and sign-out clears the cache", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/settings/overview" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "HTMLElement", "getComputedStyle", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }

  let signedIn = true;
  let giteaHandle = "m-factory-bot";
  let setupVersion = 1;
  let holdRoutes = new Set(["/api/v1/setup", "/api/v1/settings/forges", "/api/v1/tokens", "/api/v1/factory"]);
  let failRoutes = new Map();
  const pending = new Map();
  const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });

  const makeSetup = () => ({
    ready: true,
    checks: [
      check("Gitea", true),
      check("Runner", true),
      check("Projects", true),
    ],
    projects: [{ repo: `owner/web-v${setupVersion}`, source: "app", added_by: "alice" }],
  });
  const makeGitea = () => ({
    handle: giteaHandle,
    auto_merge: false,
    url: "https://gitea.test",
    merger: { login: "merger" },
    repositories: [{ repo: "owner/web", default_branch: "main", protected: true, admin: false, warnings: [] }],
  });
  const makeTokens = () => ({
    tokens: [{ name: "alice", role: "operator", prefix: "mch_1a2b", created_at: "2026-11-01T12:00:00Z", current: true }],
  });
  const makeFactory = () => ({
    layout: "directory",
    default_pipeline: "default",
    edit_locations: {
      pipelines: "factory/pipelines/",
      agents: "factory/agents/",
      scripts: "factory/scripts/",
      automations: "factory/automations/",
      default_pipeline: "config.yaml",
    },
    pipelines: [{ name: "default", description: "Default pipeline.", source: "factory/pipelines/default.yaml", steps: [{ name: "checkout", run: "checkout.sh", agents: [] }] }],
    agents: [{ name: "implement", source: "factory/agents/implement.md", harness: "claude", model: "opus", prompt: "Implement.", pipelines: ["default"], uses: [] }],
    automations: [],
  });

  const respond = url => {
    if (failRoutes.has(url)) return reply(500, { error: failRoutes.get(url) });
    if (url === "/api/v1/setup") return reply(200, makeSetup());
    if (url === "/api/v1/settings/forges") return reply(200, giteaForges(makeGitea()));
    if (url === "/api/v1/tokens") return reply(200, makeTokens());
    if (url === "/api/v1/factory") return reply(200, makeFactory());
    return reply(404, { error: `no route ${url}` });
  };

  globalThis.fetch = async (url, options = {}) => {
    if (url === "/api/v1/auth/status") {
      return reply(200, { authenticated: signedIn, methods: [], token_signin_enabled: true });
    }
    if (url === "/api/v1/session" && options.method === "POST") {
      signedIn = true;
      return reply(200, { name: "alice" });
    }
    if (url === "/api/v1/session" && options.method === "DELETE") {
      signedIn = false;
      return { ok: true, status: 204, json: async () => null };
    }
    if (!signedIn) return reply(401, { error: "a token is required" });
    if (url === "/api/v1/me") return reply(200, { auth_method: "token", role: "admin", version: "v1.0.0", token_name: "alice" });
    if (url === "/api/v1/repositories") return reply(200, { repositories: [], name: "alice" });
    if (url === "/api/v1/runners") return reply(200, { runners: [], queue: { waiting: 0 } });
    if (holdRoutes.has(url)) {
      return new Promise(resolve => {
        if (!pending.has(url)) pending.set(url, []);
        pending.get(url).push(() => resolve(respond(url)));
      });
    }
    return respond(url);
  };

  const release = async url => {
    await eventually(() => assert.ok((pending.get(url) || []).length > 0, `expected pending request for ${url}`));
    const resolvers = pending.get(url).splice(0);
    await act(async () => { for (const done of resolvers) done(); });
  };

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

  const heading = () => document.querySelector("h1")?.textContent;
  const go = async hash => act(async () => {
    window.location.hash = hash;
    window.dispatchEvent(new window.HashChangeEvent("hashchange"));
  });

  // Cold load on Overview: shows layout-matched skeleton with subtitle skeleton and role="status", no bare page-note.
  await eventually(() => assert.equal(heading(), "Обзор"));
  assert.ok(document.querySelector(".settings-head .page-sub .skeleton-sub"), "subtitle geometry reserved while loading");
  assert.equal(document.querySelector(".settings-skeleton")?.getAttribute("role"), "status");
  assert.match(document.querySelector(".settings-skeleton").textContent, /Проверка настройки/);
  assert.equal(document.querySelectorAll(".settings-skeleton .setup-check").length, 4);
  assert.equal(document.querySelector("p.page-note[role='status']"), null);
  assert.equal(document.querySelector(".settings-refresh"), null, "no refresh indicator during cold load");

  // Cold load on Projects (while setup is still held): shows layout-matched projects skeleton.
  await go("#/settings/projects");
  await eventually(() => assert.equal(heading(), "Проекты"));
  assert.ok(document.querySelector(".settings-head .page-sub .skeleton-sub"));
  assert.match(document.querySelector(".settings-skeleton").textContent, /Загрузка проектов/);
  assert.equal(document.querySelectorAll(".settings-skeleton .project-row").length, 2);

  // Cold load on Хостинги, Tokens, Presets: each shows layout-matched skeletons and header action placeholders.
  await go("#/settings/forges");
  await eventually(() => assert.equal(heading(), "Хостинги"));
  assert.ok(document.querySelector(".settings-head .page-sub .skeleton-sub"));
  assert.match(document.querySelector(".settings-skeleton").textContent, /Запрос к хостингам/);
  assert.equal(document.querySelectorAll(".settings-skeleton .settings-fact").length, 3);

  await go("#/settings/tokens");
  await eventually(() => assert.equal(heading(), "Токены"));
  assert.ok(document.querySelector(".settings-head .page-sub .skeleton-sub"));
  assert.ok(document.querySelector(".settings-head-actions .skeleton-button"), "Tokens reserves New token button geometry");
  assert.match(document.querySelector(".settings-skeleton").textContent, /Загрузка токенов/);
  assert.equal(document.querySelectorAll(".settings-skeleton .token-row").length, 3);

  await go("#/settings/factory");
  await eventually(() => assert.equal(heading(), "Фабрика"));
  assert.ok(document.querySelector(".settings-head .page-sub .skeleton-sub"));
  assert.match(document.querySelector(".settings-skeleton").textContent, /Загрузка фабрики/);
  assert.equal(document.querySelectorAll(".settings-skeleton .preset-card").length, 2);

  // Cold error state replaces the skeleton with role="alert" without leaving a loading status behind.
  failRoutes.set("/api/v1/settings/forges", "gitea rate limit exceeded");
  holdRoutes.delete("/api/v1/settings/forges");
  await go("#/settings/forges");
  await eventually(() => assert.match(document.querySelector('[role="alert"]')?.textContent || "", /Gitea rate limit exceeded\./));
  assert.equal(document.querySelector(".settings-skeleton"), null);
  assert.ok(document.querySelector(".settings-head .page-sub"), "header keeps subtitle row height on error");
  failRoutes.delete("/api/v1/settings/forges");

  // Populate caches for all tabs by releasing requests cleanly.
  holdRoutes = new Set();
  for (const resolvers of pending.values()) {
    await act(async () => { for (const done of resolvers.splice(0)) done(); });
  }
  await go("#/settings/overview");
  await eventually(() => assert.match(document.querySelector(".page-sub")?.textContent || "", /M-Factory готов принимать задачи\./));
  await go("#/settings/forges");
  await eventually(() => assert.match(document.querySelector(".settings-facts")?.textContent || "", /m-factory-bot/));
  assert.match(document.querySelector(".settings-facts").textContent, /Автоматический merge.*Режим наблюдения/);
  await go("#/settings/tokens");
  await eventually(() => assert.equal(document.querySelectorAll('[aria-label="Токены"] .token-row').length, 1));
  await go("#/settings/factory");
  await eventually(() => assert.equal(document.querySelectorAll(".preset-card").length, 1));

  // Now hold requests again and switch between cached tabs: cached data renders immediately with no skeleton flash.
  holdRoutes = new Set(["/api/v1/setup", "/api/v1/settings/forges", "/api/v1/tokens", "/api/v1/factory"]);
  setupVersion = 2;
  await go("#/settings/projects");
  assert.equal(heading(), "Проекты");
  assert.equal(document.querySelector(".settings-skeleton"), null, "Projects renders from setup prop immediately");
  assert.match(document.querySelector(".project-row")?.textContent || "", /owner\/web-v1/);
  assert.equal(document.querySelector('[aria-label="Удалить owner/web-v1"]').disabled, false, "background refresh does not disable actions");
  assert.ok(document.querySelector('.settings-refresh[aria-label="Обновление: Проекты"]'), "shows subtle refresh indicator");
  await release("/api/v1/setup");
  await eventually(() => assert.match(document.querySelector(".project-row")?.textContent || "", /owner\/web-v2/));
  await eventually(() => assert.equal(document.querySelector(".settings-refresh"), null));

  giteaHandle = "m-factory-bot-v2";
  await go("#/settings/forges");
  assert.equal(heading(), "Хостинги");
  assert.equal(document.querySelector(".settings-skeleton"), null, "Gitea renders cached data immediately");
  assert.match(document.querySelector(".settings-facts").textContent, /m-factory-bot/);
  assert.ok(document.querySelector('.settings-refresh[aria-label="Обновление: Хостинги"]'));
  await release("/api/v1/settings/forges");
  await eventually(() => assert.match(document.querySelector(".settings-facts").textContent, /m-factory-bot-v2/));
  await eventually(() => assert.equal(document.querySelector(".settings-refresh"), null));

  // Tokens and Presets also render immediately from SWR cache while background refresh is pending.
  await go("#/settings/tokens");
  assert.equal(document.querySelector(".settings-skeleton"), null);
  assert.equal(document.querySelectorAll('[aria-label="Токены"] .token-row').length, 1);
  assert.ok(document.querySelector('.settings-refresh[aria-label="Обновление: Токены"]'));
  await release("/api/v1/tokens");
  await eventually(() => assert.equal(document.querySelector(".settings-refresh"), null));

  await go("#/settings/factory");
  assert.equal(document.querySelector(".settings-skeleton"), null);
  assert.equal(document.querySelectorAll(".preset-card").length, 1);
  assert.ok(document.querySelector('.settings-refresh[aria-label="Обновление: Фабрика"]'));
  await release("/api/v1/factory");
  await eventually(() => assert.equal(document.querySelector(".settings-refresh"), null));

  // Signing out clears both the SWR resource cache and setup state so the next session cold-loads with skeletons.
  await act(async () => document.querySelector('button[aria-label="Выйти"]').click());
  await eventually(() => assert.ok(document.querySelector("#token")));
  await type("#token", "good");
  await act(async () => document.querySelector("form button").click());
  await eventually(() => assert.equal(heading(), "Фабрика"));
  assert.ok(document.querySelector(".settings-skeleton"), "Factory cache was cleared on sign-out");
  assert.equal(document.querySelector(".preset-card:not(.settings-skeleton .preset-card)"), null);

  await go("#/settings/overview");
  await eventually(() => assert.equal(heading(), "Обзор"));
  assert.ok(document.querySelector(".settings-skeleton"), "setup state was cleared on sign-out");
});

test("Settings: mutations on cached Projects and Tokens tabs are not overwritten by stale in-flight background GETs", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/settings/tokens" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "HTMLElement", "getComputedStyle", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }

  const now = new Date().toISOString();
  let projects = [{ repo: "owner/web", source: "app", added_by: "alice" }];
  let tokens = [
    { name: "alice", role: "operator", prefix: "mch_1a2b", created_at: "2026-11-01T12:00:00Z", current: true },
  ];
  let holdRoutes = new Set();
  const pending = new Map();
  const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });

  const makeSetup = () => ({
    ready: projects.length > 0,
    checks: [
      check("Gitea", true),
      check("Runner", true),
      check("Projects", projects.length > 0),
    ],
    projects: projects.map(project => ({ ...project })),
  });

  globalThis.fetch = async (url, options = {}) => {
    const method = options.method || "GET";
    if (url === "/api/v1/auth/status") return reply(200, { authenticated: true, methods: [], token_signin_enabled: true });
    if (url === "/api/v1/me") return reply(200, { auth_method: "token", role: "admin", version: "v1.0.0", token_name: "alice" });
    if (url === "/api/v1/repositories") return reply(200, { repositories: [], name: "alice" });
    if (url === "/api/v1/runners") return reply(200, { runners: [], queue: { waiting: 0 } });
    if (url === "/api/v1/settings/forges") return reply(200, giteaForges({
      handle: "m-factory-bot",
      auto_merge: false,
      app: { id: 42, name: "mfactoryagent[bot]" },
      repositories: [],
    }));
    if (url === "/api/v1/setup" && method === "GET") {
      // Snapshot the pre-mutation response when the request starts.
      const snapshot = makeSetup();
      if (holdRoutes.has(url)) {
        return new Promise(resolve => {
          if (!pending.has(url)) pending.set(url, []);
          pending.get(url).push(() => resolve(reply(200, snapshot)));
        });
      }
      return reply(200, snapshot);
    }
    if (url === "/api/v1/projects" && method === "POST") {
      const { repo } = JSON.parse(options.body);
      projects = [...projects, { repo, source: "app", added_by: "alice" }];
      return reply(200, makeSetup());
    }
    if (url.startsWith("/api/v1/projects/") && method === "DELETE") {
      const repo = url.slice("/api/v1/projects/".length).split("/").map(decodeURIComponent).join("/");
      projects = projects.filter(project => project.repo !== repo);
      return reply(200, makeSetup());
    }
    if (url === "/api/v1/tokens" && method === "GET") {
      // Snapshot the pre-mutation token list when the request starts.
      const snapshot = { tokens: tokens.map(token => ({ ...token })) };
      if (holdRoutes.has(url)) {
        return new Promise(resolve => {
          if (!pending.has(url)) pending.set(url, []);
          pending.get(url).push(() => resolve(reply(200, snapshot)));
        });
      }
      return reply(200, snapshot);
    }
    if (url === "/api/v1/tokens" && method === "POST") {
      const { name, role } = JSON.parse(options.body);
      const secret = `mch_abcd${"0".repeat(60)}`;
      const prefix = secret.slice(0, 8);
      tokens = [...tokens, { name, role, prefix, created_at: now }];
      return reply(201, { token: secret, name, role, prefix, tokens: tokens.map(token => ({ ...token })) });
    }
    return reply(404, { error: `no route ${url}` });
  };

  const releaseAll = async url => {
    await eventually(() => assert.ok((pending.get(url) || []).length > 0, `expected pending request for ${url}`));
    const resolvers = pending.get(url).splice(0);
    await act(async () => { for (const done of resolvers) done(); });
  };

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

  const heading = () => document.querySelector("h1")?.textContent;
  const go = async hash => act(async () => {
    window.location.hash = hash;
    window.dispatchEvent(new window.HashChangeEvent("hashchange"));
  });

  // Warm the Tokens cache and App's setup state.
  await eventually(() => assert.equal(heading(), "Токены"));
  await eventually(() => assert.equal(document.querySelectorAll('[aria-label="Токены"] .token-row').length, 1));
  await go("#/settings/forges");
  await eventually(() => assert.equal(heading(), "Хостинги"));

  // Tokens: return to cached tab with mount-time GET held, create a token before the GET resolves.
  holdRoutes = new Set(["/api/v1/tokens", "/api/v1/setup"]);
  await go("#/settings/tokens");
  assert.equal(heading(), "Токены");
  assert.equal(document.querySelectorAll('[aria-label="Токены"] .token-row').length, 1);
  await eventually(() => assert.equal((pending.get("/api/v1/tokens") || []).length, 1));

  await act(async () => [...document.querySelectorAll("button")].find(button => button.textContent.includes("Новый токен")).click());
  await type("#token-name", "mac-mini");
  await act(async () => document.querySelector('.token-form button[type="submit"]').click());
  await eventually(() => assert.equal(document.querySelectorAll('[aria-label="Токены"] .token-row').length, 2));
  assert.match(document.querySelector('[aria-label="Токены"]').textContent, /mac-mini/);

  // Resolving the stale pre-mutation GET must not clobber component state or resourceCache.
  await releaseAll("/api/v1/tokens");
  await act(async () => new Promise(resolve => setTimeout(resolve, 40)));
  assert.equal(document.querySelectorAll('[aria-label="Токены"] .token-row').length, 2);
  assert.match(document.querySelector('[aria-label="Токены"]').textContent, /mac-mini/);

  await go("#/settings/forges");
  await eventually(() => assert.equal(heading(), "Хостинги"));
  await go("#/settings/tokens");
  assert.equal(heading(), "Токены");
  assert.equal(document.querySelectorAll('[aria-label="Токены"] .token-row').length, 2, "resourceCache kept the created token");
  assert.match(document.querySelector('[aria-label="Токены"]').textContent, /mac-mini/);
  await releaseAll("/api/v1/tokens");

  // Projects: mount with cached setup while mount-time GET is held, add a project before the GET resolves.
  await go("#/settings/projects");
  assert.equal(heading(), "Проекты");
  assert.equal(document.querySelectorAll(".project-row").length, 1);
  await eventually(() => assert.equal((pending.get("/api/v1/setup") || []).length, 1));

  await type("#project-repo", "owner/api");
  await act(async () => document.querySelector(".project-add button").click());
  await eventually(() => assert.equal(document.querySelectorAll(".project-row").length, 2));
  assert.match(document.querySelector(".setup-projects").textContent, /owner\/api/);

  // Resolving the stale mount-time GET must not clobber local or App setup state.
  await releaseAll("/api/v1/setup");
  await act(async () => new Promise(resolve => setTimeout(resolve, 40)));
  assert.equal(document.querySelectorAll(".project-row").length, 2);
  assert.match(document.querySelector(".setup-projects").textContent, /owner\/api/);

  // Switching away and back proves App's setup state also retained the mutation.
  await go("#/settings/forges");
  await eventually(() => assert.equal(heading(), "Хостинги"));
  await go("#/settings/projects");
  assert.equal(heading(), "Проекты");
  assert.equal(document.querySelectorAll(".project-row").length, 2, "App setup state kept the added project");
  assert.match(document.querySelector(".setup-projects").textContent, /owner\/api/);
  await releaseAll("/api/v1/setup");

  // Projects: trigger a focus refresh() GET, remove a project before it resolves, then resolve the stale refresh().
  await act(async () => window.dispatchEvent(new window.Event("focus")));
  await eventually(() => assert.equal((pending.get("/api/v1/setup") || []).length, 1));

  await act(async () => document.querySelector('[aria-label="Удалить owner/api"]').click());
  await eventually(() => assert.equal(document.querySelectorAll(".project-row").length, 1));
  assert.doesNotMatch(document.querySelector(".setup-projects").textContent, /owner\/api/);

  await releaseAll("/api/v1/setup");
  await act(async () => new Promise(resolve => setTimeout(resolve, 40)));
  assert.equal(document.querySelectorAll(".project-row").length, 1, "stale focus refresh did not re-add removed project");
  assert.doesNotMatch(document.querySelector(".setup-projects").textContent, /owner\/api/);

  // A subsequent focus refresh started after the mutation still applies newer server state.
  holdRoutes = new Set();
  projects = [...projects, { repo: "owner/mobile", source: "app", added_by: "alice" }];
  await act(async () => window.dispatchEvent(new window.Event("focus")));
  await eventually(() => assert.match(document.querySelector(".setup-projects").textContent, /owner\/mobile/));
});

test("Settings surfaces gate/trigger presets, inputs/on_merge/runs_on, gitea_issues, and reload copy", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/settings/overview" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "HTMLElement", "getComputedStyle", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }

  let giteaIssuesEnabled = true;
  const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });

  globalThis.fetch = async url => {
    if (url === "/api/v1/auth/status") return reply(200, { authenticated: true, methods: [], token_signin_enabled: true });
    if (url === "/api/v1/me") return reply(200, { auth_method: "token", role: "admin", version: "v1.0.0", token_name: "alice" });
    if (url === "/api/v1/repositories") return reply(200, { repositories: ["owner/app"], name: "alice" });
    if (url === "/api/v1/runners") return reply(200, { runners: [], queue: { waiting: 0 } });
    if (url === "/api/v1/setup") return reply(200, {
      ready: true,
      checks: [
        check("Gitea", true),
        check("Runner", true),
        check("Projects", true),
        giteaIssuesEnabled
          ? { name: "Gitea issues", ok: true, required: false, detail: 'On. Open issues labeled "m-factory" in 2 watched repositories start jobs.' }
          : { name: "Gitea issues", ok: false, required: false, detail: "Off. This is optional.", fix: "Add a gitea_issues section to config.yaml with allowed_users to start jobs from labeled Gitea issues.", link: "https://example.com/gitea-issues.md#set-it-up" },
      ],
      projects: [{ repo: "owner/app", source: "config" }],
    });
    if (url === "/api/v1/settings/forges") return reply(200, giteaForges({
      handle: "m-factory-bot",
      auto_merge: true,
      gitea_issues: giteaIssuesEnabled
        ? {
            enabled: true,
            label: "m-factory",
            in_progress_label: "in-progress",
            allowed_users: ["alice", "bob"],
            repositories: ["owner/app", "owner/docs"],
            preset: "default",
            poll_seconds: 60,
            max_jobs_per_hour: 10,
            docs: "https://example.com/gitea-issues.md#set-it-up",
          }
        : {
            enabled: false,
            allowed_users: [],
            repositories: [],
            docs: "https://example.com/gitea-issues.md#set-it-up",
          },
      repositories: [{ repo: "owner/app", default_branch: "main", protected: true, admin: false, warnings: [] }],
    }));
    if (url === "/api/v1/factory") return reply(200, {
      layout: "directory",
      default_pipeline: "release",
      edit_locations: {
        pipelines: "factory/pipelines/ and factory/presets/",
        agents: "factory/agents/",
        scripts: "factory/scripts/",
        automations: "factory/automations/",
        default_pipeline: "config.yaml",
      },
      pipelines: [
        {
          name: "release",
          description: "Build, pause for approval, and trigger deploy.",
          source: "factory/presets/release.yaml",
          runs_on: ["macos", "release"],
          timeout_millis: 3600000,
          inputs: {
            version: { description: "Release tag to build" },
            channel: { description: "Target channel", default: "stable" },
            notes: { default: "" },
          },
          on_merge: [
            { pipeline: "notify", vars: { env: "prod", channel: "releases" } },
          ],
          steps: [
            { name: "build", run: "build.sh", agents: [] },
            { name: "approve-prod", gate: { message: "Promote to production?", timeout_millis: 86400000, details: "smoke.md" }, agents: [] },
            { name: "deploy-staging", trigger: { pipeline: "deploy", vars: { region: "us-east", env: "staging" } }, agents: [] },
          ],
        },
      ],
      agents: [],
      automations: [],
    });
    return reply(404, { error: `no route ${url}` });
  };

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

  const heading = () => document.querySelector("h1")?.textContent;
  const go = async hash => act(async () => {
    window.location.hash = hash;
    window.dispatchEvent(new window.HashChangeEvent("hashchange"));
  });

  // Overview shows the optional Gitea issues check linking to Gitea settings.
  await eventually(() => assert.equal(heading(), "Обзор"));
  await eventually(() => assert.match(document.querySelector(".setup-checks")?.textContent || "", /Gitea issues.*Open issues labeled "m-factory" in 2 watched repositories/));
  assert.ok(document.querySelectorAll('a[aria-label="Открыть настройки Gitea"][href="#/settings/forges"]').length >= 2);

  // Settings → Хостинги shows gitea_issues configuration when enabled and setup instructions when disabled.
  await go("#/settings/forges");
  await eventually(() => assert.equal(heading(), "Хостинги"));
  await eventually(() => assert.ok(document.querySelector('[aria-labelledby="gitea-issues-title"]')));
  const issuesSection = () => document.querySelector('[aria-labelledby="gitea-issues-title"]').textContent;
  assert.match(issuesSection(), /Issue в Gitea.*Вкл\./);
  assert.match(issuesSection(), /Лейбл-триггер.*m-factory/);
  assert.match(issuesSection(), /Лейбл «в работе».*in-progress/);
  assert.match(issuesSection(), /Отслеживаемые репозитории.*owner\/app.*owner\/docs/);
  assert.match(issuesSection(), /Разрешённые пользователи.*alice.*bob/);
  assert.match(issuesSection(), /Пайплайн.*default/);
  assert.match(issuesSection(), /Интервал опроса.*Каждые 1 мин/);
  assert.match(issuesSection(), /Лимит.*10 задач в час/);

  giteaIssuesEnabled = false;
  await go("#/settings/overview");
  await eventually(() => assert.match(document.querySelector(".setup-checks")?.textContent || "", /НеобязательноGitea issues.*Off\. This is optional\./));
  await go("#/settings/forges");
  await eventually(() => assert.match(issuesSection(), /Issue в Gitea.*Выкл\./));
  assert.match(issuesSection(), /gitea_issues.*allowed_users.*m-factory reload/);

  // Settings → Factory (reached via legacy #/settings/pipelines) displays directory layout, exact preset edit path, gate, trigger, inputs, on_merge, runs_on, empty agents/automations states, and reload copy.
  await go("#/settings/pipelines");
  await eventually(() => assert.equal(window.location.hash, "#/settings/factory"));
  await eventually(() => assert.equal(heading(), "Фабрика"));
  await eventually(() => assert.ok(document.querySelector(".preset-card")));
  assert.match(document.querySelector('[aria-label="Сведения о фабрике"]').textContent, /Структура.*Каталог.*factory\/pipelines\/ and factory\/presets\//);
  const card = document.querySelector(".preset-card");
  assert.match(card.querySelector(".preset-source").textContent, /factory\/presets\/release\.yaml/);
  assert.match(document.querySelector('[aria-labelledby="agents-title"] .empty').textContent, /Агентов нет\./);
  assert.match(document.querySelector('[aria-labelledby="automations-title"] .empty').textContent, /С этой фабрикой пока не связано ни одной автоматизации\./);

  // Header shows runs_on runner labels.
  assert.match(card.querySelector(".preset-runs-on").textContent, /Выполняется на.*macos.*release/);

  // Metadata displays inputs (required, default, optional) and on_merge (pipeline + sorted vars).
  const metaText = card.querySelector(".preset-meta").textContent;
  assert.match(metaText, /Входные параметры/);
  assert.match(metaText, /version.*Обязательный.*Release tag to build/);
  assert.match(metaText, /channel.*по умолчанию stable.*Target channel/);
  assert.match(metaText, /notes.*необязательный/);
  assert.match(metaText, /После merge.*notify.*channel=releases.*env=prod/);

  // Pipeline nodes classify gate and trigger accurately (never as Shell).
  const gateNode = card.querySelector('li[data-kind="gate"]');
  assert.ok(gateNode, "gate step has data-kind=gate");
  assert.match(gateNode.textContent, /approve-prod.*Gate · 24 ч.*Promote to production\?/);
  assert.doesNotMatch(gateNode.textContent, /Shell/);

  const triggerNode = card.querySelector('li[data-kind="trigger"]');
  assert.ok(triggerNode, "trigger step has data-kind=trigger");
  assert.match(triggerNode.textContent, /deploy-staging.*Триггер.*→ deploy/);
  assert.doesNotMatch(triggerNode.textContent, /Shell/);

  // Clicking the gate step opens StepInspector with message, timeout, and details file.
  await act(async () => gateNode.querySelector("button").click());
  const gateInspector = card.querySelector(".step-inspector").textContent;
  assert.match(gateInspector, /approve-prod.*Gate.*Тайм-аут 24 ч/);
  assert.match(gateInspector, /Сообщение gate.*Promote to production\?/);
  assert.match(gateInspector, /Файл с подробностями.*smoke\.md/);
  assert.doesNotMatch(gateInspector, /Нет сведений о команде или скрипте/);

  // Clicking the trigger step opens StepInspector with target pipeline and sorted variables.
  await act(async () => triggerNode.querySelector("button").click());
  const triggerInspector = card.querySelector(".step-inspector").textContent;
  assert.match(triggerInspector, /deploy-staging.*Триггер/);
  assert.match(triggerInspector, /Целевой пайплайн.*deploy/);
  assert.match(triggerInspector, /Переменные.*env.*staging.*region.*us-east/);
  assert.doesNotMatch(triggerInspector, /No command or script details available/);
});

test("FactoryPage renders layout-appropriate empty states for consolidated and directory layouts", { timeout: 30000 }, async context => {
  const dom = new JSDOM('<div id="root"></div>', { url: "http://localhost/#/settings/factory" });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "HTMLElement", "getComputedStyle", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  let layout = "consolidated";
  const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });
  globalThis.fetch = async url => {
    if (url === "/api/v1/auth/status") return reply(200, { authenticated: true, methods: [], token_signin_enabled: true });
    if (url === "/api/v1/me") return reply(200, { auth_method: "token", role: "admin", version: "v1.0.0", token_name: "alice" });
    if (url === "/api/v1/setup") return reply(200, { ready: true, checks: [], projects: [] });
    if (url === "/api/v1/runners") return reply(200, { runners: [], queue: { waiting: 0 } });
    if (url === "/api/v1/factory") return reply(200, {
      layout,
      ...(layout === "consolidated" ? { schema_version: "1" } : {}),
      default_pipeline: "",
      edit_locations: {
        pipelines: layout === "consolidated" ? "factory/factory.yaml" : "factory/pipelines/",
        agents: "factory/agents/",
        scripts: "factory/scripts/",
        automations: "factory/automations/",
        default_pipeline: "config.yaml",
      },
      pipelines: [],
      agents: [],
      automations: [],
    });
    return reply(404, { error: `no route ${url}` });
  };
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

  await eventually(() => assert.match(document.querySelector('[aria-labelledby="pipelines-title"] .empty')?.textContent || "", /pipelines:.*factory\/factory\.yaml/));
  assert.match(document.querySelector('[aria-labelledby="agents-title"] .empty').textContent, /factory\/agents\//);
  assert.match(document.querySelector('[aria-labelledby="automations-title"] .empty').textContent, /factory\/automations\//);
  assert.equal(document.querySelector(".settings-body form, .settings-body input, .settings-body textarea"), null);

  layout = "directory";
  await act(async () => {
    window.location.hash = "#/settings/account";
    window.dispatchEvent(new window.HashChangeEvent("hashchange"));
  });
  await eventually(() => assert.equal(document.querySelector("h1")?.textContent, "Мой аккаунт"));
  await act(async () => {
    window.location.hash = "#/settings/factory";
    window.dispatchEvent(new window.HashChangeEvent("hashchange"));
  });
  await eventually(() => assert.match(document.querySelector('[aria-labelledby="pipelines-title"] .empty')?.textContent || "", /Добавьте YAML-файл в factory\/pipelines\//));
});

async function type(selector, value) {
  const element = document.querySelector(selector);
  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(element), "value").set;
  await act(async () => {
    setter.call(element, value);
    element.dispatchEvent(new window.Event("input", { bubbles: true }));
  });
}

async function eventually(check, attempts = 60) {
  for (let i = 0; i < attempts; i++) {
    try { check(); return; } catch (error) { if (i === attempts - 1) throw error; }
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
}
