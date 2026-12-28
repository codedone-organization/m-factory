import assert from "node:assert/strict";
import test from "node:test";
import React, { act } from "react";
import { JSDOM } from "jsdom";
import { createServer } from "vite";

// Pages that show a repository show its code host too, and the settings show
// each host. These render the pages against a control plane with Gitea and
// GitHub both set up.

async function eventually(check, attempts = 80) {
  for (let i = 0; i < attempts; i++) {
    try { check(); return; } catch (error) { if (i === attempts - 1) throw error; }
    await act(() => new Promise(resolve => setTimeout(resolve, 20)));
  }
}

const reply = (status, body) => ({ ok: status < 400, status, json: async () => body });

async function setupDOM(context, { url = "http://localhost/#/", fetchImpl }) {
  const dom = new JSDOM('<div id="root"></div>', { url });
  const previous = new Map();
  for (const name of ["window", "document", "navigator", "localStorage", "Event", "MouseEvent", "HTMLElement", "getComputedStyle", "fetch", "IS_REACT_ACT_ENVIRONMENT"]) {
    previous.set(name, Object.getOwnPropertyDescriptor(globalThis, name));
    if (name in dom.window) Object.defineProperty(globalThis, name, { configurable: true, writable: true, value: dom.window[name] });
  }
  globalThis.fetch = fetchImpl;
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
  return {
    server,
    async render(element) {
      globalThis.IS_REACT_ACT_ENVIRONMENT = true;
      await act(async () => root?.unmount());
      const { createRoot } = await import("react-dom/client");
      root = createRoot(document.getElementById("root"));
      await act(async () => { root.render(element); });
      return root;
    },
  };
}

function setValue(element, value) {
  const setter = Object.getOwnPropertyDescriptor(Object.getPrototypeOf(element), "value").set;
  setter.call(element, value);
  element.dispatchEvent(new window.Event("input", { bubbles: true }));
}

const badge = (root, forge) => root?.querySelector(`.forge-badge[data-forge="${forge}"]`);
const checkFor = (name, ok, extra = {}) => ({ name, ok, required: true, detail: `${name} detail`, ...extra });

test("Projects: a host is chosen when both are set up, a pasted link picks its own, and a name taken on the other host reads in Russian", { timeout: 30000 }, async context => {
  const posted = [];
  let projects = [
    { repo: "owner/web", forge: "gitea", source: "config" },
    { repo: "acme/app", forge: "github", source: "app", added_by: "alice" },
  ];
  let checks = [checkFor("Gitea", true), checkFor("GitHub", true), checkFor("Runner", true), checkFor("Projects", true)];
  const setup = () => ({ ready: true, checks, projects });
  const env = await setupDOM(context, {
    url: "http://localhost/#/settings/projects",
    fetchImpl: async (url, options = {}) => {
      if (url === "/api/v1/setup") return reply(200, setup());
      if (url === "/api/v1/projects" && options.method === "POST") {
        const body = JSON.parse(options.body);
        posted.push(body);
        if (body.repo === "owner/web") return reply(409, { error: "owner/web is already connected on Gitea; a repository name must be unique across code hosts" });
        projects = [...projects, { repo: body.repo, forge: body.forge, source: "app", added_by: "alice" }];
        return reply(200, setup());
      }
      return reply(404, { error: `unexpected ${url}` });
    },
  });
  const { setForgeURLs } = await env.server.ssrLoadModule("/src/forges.js");
  setForgeURLs({ gitea: "https://gitea.test", github: "https://github.com" });
  const { ProjectsPage } = await env.server.ssrLoadModule("/src/setup-page.jsx");
  await env.render(React.createElement(ProjectsPage, { onSignedOut: () => {} }));
  await eventually(() => assert.equal(document.querySelectorAll(".project-row").length, 2));

  // Each project shows the host it lives on.
  const rows = [...document.querySelectorAll(".project-row")];
  assert.equal(badge(rows[0], "gitea").getAttribute("aria-label"), "Gitea");
  assert.equal(badge(rows[1], "github").getAttribute("aria-label"), "GitHub");
  assert.equal(badge(rows[1], "github").getAttribute("title"), "Хостинг: GitHub");
  assert.match(document.querySelector(".setup-projects .page-note").textContent, /репозиторий Gitea или GitHub/);

  // Two hosts: a choice, Gitea first, as the API defaults.
  const radios = () => [...document.querySelectorAll('.project-forge input[type="radio"]')];
  assert.equal(document.querySelector(".project-forge legend").textContent, "Хостинг");
  assert.deepEqual(radios().map(radio => [radio.value, radio.checked]), [["gitea", true], ["github", false]]);
  assert.deepEqual([...document.querySelectorAll(".segmented-option")].map(option => option.textContent), ["Gitea", "GitHub"]);
  await act(async () => radios()[1].click());
  await eventually(() => assert.equal(radios()[1].checked, true));
  assert.equal(document.querySelector('.segmented-option[data-selected] input').value, "github");
  assert.match(document.querySelector("#project-repo").getAttribute("placeholder"), /ссылка на GitHub/);
  await act(async () => setValue(document.querySelector("#project-repo"), "acme/lib"));
  await act(async () => document.querySelector('form.project-add button[type="submit"]').click());
  await eventually(() => assert.equal(document.querySelectorAll(".project-row").length, 3));
  assert.deepEqual(posted.at(-1), { repo: "acme/lib", forge: "github" });

  // A pasted link to the other host picks it.
  await act(async () => radios()[1].click());
  await act(async () => setValue(document.querySelector("#project-repo"), "https://gitea.test/owner/docs.git"));
  await eventually(() => assert.equal(radios()[0].checked, true));
  await act(async () => document.querySelector('form.project-add button[type="submit"]').click());
  await eventually(() => assert.equal(document.querySelectorAll(".project-row").length, 4));
  assert.deepEqual(posted.at(-1), { repo: "owner/docs", forge: "gitea" });

  // The same owner/name on the other host is a conflict, said in Russian.
  await act(async () => radios()[1].click());
  await act(async () => setValue(document.querySelector("#project-repo"), "owner/web"));
  await act(async () => document.querySelector('form.project-add button[type="submit"]').click());
  await eventually(() => assert.equal(document.querySelector('.setup-projects [role="alert"]')?.textContent, "Репозиторий owner/web уже подключён на Gitea. Добавить его на GitHub нельзя: имя owner/name должно быть уникальным среди всех хостингов."));
  assert.deepEqual(posted.at(-1), { repo: "owner/web", forge: "github" });

  // One host: no choice, and its name is sent.
  checks = [checkFor("GitHub", true), checkFor("Runner", true), checkFor("Projects", true)];
  projects = [{ repo: "acme/app", forge: "github", source: "config" }];
  await env.render(React.createElement(ProjectsPage, { onSignedOut: () => {} }));
  await eventually(() => assert.equal(document.querySelectorAll(".project-row").length, 1));
  assert.equal(document.querySelector(".project-forge"), null, "no choice with one host");
  assert.match(document.querySelector(".setup-projects .page-note").textContent, /репозиторий GitHub,/);
  await act(async () => setValue(document.querySelector("#project-repo"), "acme/one"));
  await act(async () => document.querySelector('form.project-add button[type="submit"]').click());
  await eventually(() => assert.deepEqual(posted.at(-1), { repo: "acme/one", forge: "github" }));
});

test("Overview: one readiness item per host, each with its mark and a link to Хостинги", { timeout: 30000 }, async context => {
  const env = await setupDOM(context, {
    url: "http://localhost/#/settings/overview",
    fetchImpl: async url => {
      if (url === "/api/v1/setup") return reply(200, {
        ready: false,
        checks: [
          checkFor("Gitea", true, { detail: "Connected to https://gitea.test as merger. Runners push as m-factory-bot." }),
          checkFor("GitHub", false, { detail: "The control plane has no GITHUB_TOKEN.", fix: "Set GITHUB_TOKEN on the control plane.", link: "https://example.com/github.md" }),
          checkFor("Runner", true),
        ],
        projects: [],
      });
      return reply(404, { error: `unexpected ${url}` });
    },
  });
  const { OverviewPage } = await env.server.ssrLoadModule("/src/setup-page.jsx");
  await env.render(React.createElement(OverviewPage, { onSignedOut: () => {} }));
  await eventually(() => assert.equal(document.querySelectorAll(".setup-check").length, 3));
  const gitea = document.querySelector('.setup-check[data-forge="gitea"]');
  const github = document.querySelector('.setup-check[data-forge="github"]');
  assert.match(gitea.textContent, /^ГотовоGitea/);
  assert.match(github.textContent, /^НужноGitHubThe control plane has no GITHUB_TOKEN\./);
  assert.ok(gitea.querySelector(".setup-check-name svg"), "the host's mark sits beside its name");
  assert.ok(github.querySelector(".setup-check-name svg"));
  assert.equal(gitea.querySelector('a[aria-label="Открыть настройки Gitea"]').getAttribute("href"), "#/settings/forges");
  assert.equal(github.querySelector('a[aria-label="Открыть настройки GitHub"]').getAttribute("href"), "#/settings/forges");
  assert.equal(document.querySelector('.setup-check:not([data-forge]) .setup-check-name'), null, "other checks keep a plain name");
  assert.match(document.querySelector(".page-sub").textContent, /Выполнено обязательных шагов: 2 из 3/);
});

test("Хостинги: a block per host with its token, merge mode, Steward and each repository's boundary; Gitea issues only on Gitea", { timeout: 30000 }, async context => {
  const env = await setupDOM(context, {
    url: "http://localhost/#/settings/forges",
    fetchImpl: async url => {
      if (url === "/api/v1/settings/forges") return reply(200, { forges: [
        {
          forge: "gitea", name: "Gitea", configured: true, url: "https://gitea.test", handle: "m-factory-bot", token_env: "GITEA_TOKEN", merger: { login: "merger" }, version: "1.24.7",
          auto_merge: true, steward_retries: 1, docs: "https://example.com/gitea.md",
          issues: { enabled: false, allowed_users: [], repositories: [] }, gitea_issues: { enabled: false, allowed_users: [], repositories: [], docs: "https://example.com/gitea-issues.md" },
          repositories: [{ repo: "owner/web", forge: "gitea", default_branch: "main", protected: true, can_merge: true, admin: false, warnings: [] }],
        },
        {
          forge: "github", name: "GitHub", configured: true, url: "https://github.com", handle: "gh-bot", token_env: "GITHUB_TOKEN", merger: { login: "gh-merger" },
          auto_merge: false, steward_retries: 0, docs: "https://example.com/github.md", issues: { enabled: false, allowed_users: [], repositories: [] },
          repositories: [
            { repo: "acme/app", forge: "github", default_branch: "main", protected: true, can_merge: false, admin: false, warnings: [], problem: "branch main does not let gh-merger merge; let it bypass the ruleset that restricts updates, or add it to the branch's push restrictions." },
            { repo: "acme/secret", forge: "github", protected: false, can_merge: false, admin: false, warnings: [], problem: "M-Factory could not read this repository from GitHub: 404 Not Found" },
          ],
        },
      ] });
      return reply(404, { error: `unexpected ${url}` });
    },
  });
  const { ForgesPage, clearSettingsCache } = await env.server.ssrLoadModule("/src/settings-pages.jsx");
  clearSettingsCache();
  await env.render(React.createElement(ForgesPage, { onSignedOut: () => {} }));
  await eventually(() => assert.equal(document.querySelectorAll(".forge-card").length, 2));
  assert.equal(document.querySelector("h1").textContent, "Хостинги");
  assert.equal(document.querySelector(".page-sub").textContent, "Настроены Gitea и GitHub. Требуют внимания: 2 репозитория.");
  assert.equal(document.querySelector(".forge-off"), null, "every host is set up, so there is no hint");

  const [gitea, github] = document.querySelectorAll(".forge-card");
  assert.deepEqual([gitea.dataset.forge, github.dataset.forge], ["gitea", "github"]);
  assert.equal(github.querySelector("h2").textContent, "GitHub");
  assert.match(gitea.querySelector(".forge-card-head").textContent, /1\.24\.7/);
  assert.doesNotMatch(github.querySelector(".forge-card-head").textContent, /\d+\.\d+/, "GitHub reports no version");
  const facts = card => card.querySelector(".settings-facts").textContent;
  assert.match(facts(github), /Адрес.*https:\/\/github\.com.*github\.url/);
  assert.match(facts(github), /Аккаунт раннеров.*gh-bot.*GITHUB_TOKEN/);
  assert.match(facts(github), /Аккаунт для merge.*gh-merger.*ruleset/);
  assert.match(facts(github), /Токен.*GITHUB_TOKEN.*Работает/);
  assert.match(facts(github), /Автоматический merge.*Режим наблюдения/);
  assert.match(facts(github), /PR Steward.*Выключен/);
  assert.match(facts(gitea), /PR Steward.*До 1 повторной попытки/);
  assert.ok(gitea.querySelector('[aria-labelledby="gitea-issues-title"]'));
  assert.equal(github.querySelector('[aria-labelledby="gitea-issues-title"]'), null, "issues settings are Gitea's only");
  assert.equal(github.querySelector(".page-note a").getAttribute("href"), "https://example.com/github.md#protect-the-branches");

  const [app, secret] = github.querySelectorAll(".forge-repo-row");
  assert.deepEqual([...app.querySelectorAll(".forge-boundary .pill")].map(pill => [pill.dataset.check, pill.textContent]), [
    ["protected", "Ветка защищена"],
    ["merge", "gh-merger не может мержить"],
    ["runner", "Раннер: проверка перед прогоном"],
  ]);
  assert.ok(app.querySelector('.forge-boundary .pill-warning[data-check="merge"]'));
  assert.match(app.querySelector(".forge-problem").textContent, /^gh-merger не может мержить в main\.Разрешите gh-merger обходить ruleset/);
  assert.equal(secret.querySelector(".forge-boundary"), null, "an unread repository has no boundary to show");
  assert.match(secret.querySelector(".forge-problem-text").textContent, /M-Factory не может прочитать этот репозиторий в GitHub\./);
  assert.match(secret.querySelector(".forge-problem").textContent, /404 Not Found/);
  assert.match(secret.querySelector(".forge-problem-fix").textContent, /Administration: read/);
});

test("Хостинги: a host whose token fails says so and how to fix it; a host not set up gets a hint", { timeout: 30000 }, async context => {
  const env = await setupDOM(context, {
    url: "http://localhost/#/settings/forges",
    fetchImpl: async url => {
      if (url === "/api/v1/settings/forges") return reply(200, { forges: [
        { forge: "gitea", name: "Gitea", configured: false, token_env: "GITEA_TOKEN", merger: { error: "Gitea is not set up: add a gitea: section to config.yaml." }, issues: {}, gitea_issues: { enabled: false }, repositories: [], docs: "https://example.com/gitea.md" },
        {
          forge: "github", name: "GitHub", configured: true, url: "https://github.com", handle: "gh-bot", token_env: "GITHUB_TOKEN",
          merger: { error: "github: set GITHUB_TOKEN to a token for the account that merges into protected branches" },
          auto_merge: true, steward_retries: 2, docs: "https://example.com/github.md",
          repositories: [{ repo: "acme/app", forge: "github", warnings: [], problem: "M-Factory cannot sign in to GitHub, so it cannot check this repository." }],
        },
      ] });
      return reply(404, { error: `unexpected ${url}` });
    },
  });
  const { ForgesPage, clearSettingsCache } = await env.server.ssrLoadModule("/src/settings-pages.jsx");
  clearSettingsCache();
  await env.render(React.createElement(ForgesPage, { onSignedOut: () => {} }));
  await eventually(() => assert.equal(document.querySelectorAll(".forge-card").length, 1));
  assert.equal(document.querySelector(".page-sub").textContent, "Настроен GitHub. M-Factory не может войти в GitHub. Требует внимания: 1 репозиторий.");
  const github = document.querySelector('.forge-card[data-forge="github"]');
  assert.match(github.querySelector(".forge-card-head").textContent, /GitHubНет доступа/);
  assert.match(github.querySelector(".settings-facts").textContent, /Аккаунт для merge.*Неизвестен: M-Factory не может войти в GitHub\./);
  assert.match(github.querySelector(".settings-facts").textContent, /Токен.*GITHUB_TOKEN.*Не задан.*У control plane нет GITHUB_TOKEN\..*Задайте GITHUB_TOKEN на control plane/);
  assert.match(github.querySelector(".forge-problem").textContent, /M-Factory не может войти в GitHub, поэтому не может проверить этот репозиторий\..*Сначала исправьте токен выше\./);
  const off = document.querySelector('.forge-off-row[data-forge="gitea"]');
  assert.match(off.textContent, /^Gitea не настроен\. Чтобы работать с репозиториями на Gitea, добавьте в config\.yaml раздел gitea: с url и handle, задайте GITEA_TOKEN/);
  assert.equal(off.querySelector("a").getAttribute("href"), "https://example.com/gitea.md");
  assert.equal(document.querySelector('[aria-labelledby="gitea-issues-title"]'), null, "no Gitea issues settings without Gitea");
});

test("Jobs, a job, New job and Automations show each repository's host", { timeout: 30000 }, async context => {
  const tickets = [
    { id: "t_1", title: "Fix login", repo: "acme/app", forge: "github", source: "web", state: "done", pr_number: 7, pr_state: "merged", created_by: "alice", created_at: "2026-11-28T00:00:00Z", updated_at: "2026-11-28T00:00:00Z" },
    { id: "t_2", title: "Docs", repo: "owner/web", forge: "gitea", source: "web", state: "queued", created_by: "alice", created_at: "2026-11-28T00:00:00Z", updated_at: "2026-11-28T00:00:00Z" },
  ];
  const repositories = { repositories: ["owner/web", "acme/app", "owner/api"], forges: { "owner/web": "gitea", "acme/app": "github", "owner/api": "gitea" } };
  const env = await setupDOM(context, {
    url: "http://localhost/#/jobs",
    fetchImpl: async url => {
      if (url.startsWith("/api/v1/tickets?")) return reply(200, { tickets, total: 2, offset: 0, has_more: false, done_total: 1 });
      if (url === "/api/v1/tickets/t_1") return reply(200, { ticket: { ...tickets[0], agent: "ship", pipeline: "default" }, entries: [], runs: [] });
      if (url === "/api/v1/repositories") return reply(200, repositories);
      if (url === "/api/v1/pipelines") return reply(200, { default: "default", pipelines: [{ name: "default", steps: [{ name: "implement", agents: [] }] }] });
      if (url === "/api/v1/runners") return reply(200, { runners: [], queue: { waiting: 0 } });
      if (url === "/api/v1/automations") return reply(200, { automations: [
        { name: "nightly", repo: "acme/app", pipeline: "default", editable: true },
        { name: "weekly", repo: "owner/web", pipeline: "default", editable: true },
      ] });
      return reply(404, { error: `unexpected ${url}` });
    },
  });
  const { setForgeURLs } = await env.server.ssrLoadModule("/src/forges.js");
  setForgeURLs({ gitea: "https://gitea.test", github: "https://github.com" });

  // Board cards and list rows.
  const { JobsPage } = await env.server.ssrLoadModule("/src/jobs-page.jsx");
  await env.render(React.createElement(JobsPage, { runners: [], onSignedOut: () => {} }));
  await eventually(() => assert.equal(document.querySelectorAll(".board-card").length, 2));
  const card = [...document.querySelectorAll(".board-card")].find(item => item.textContent.includes("Fix login"));
  assert.equal(badge(card.querySelector(".board-card-repo"), "github").getAttribute("aria-label"), "GitHub");
  assert.match(card.querySelector(".board-card-repo").textContent, /acme\/app/);
  assert.equal(card.querySelector(".pr-chip").getAttribute("href"), "https://github.com/acme/app/pull/7", "a GitHub pull request links to GitHub");
  await act(async () => [...document.querySelectorAll(".range button")].find(button => button.textContent === "Список").click());
  await eventually(() => assert.equal(document.querySelectorAll("table.jobs tbody tr").length, 2));
  const repoCells = [...document.querySelectorAll("table.jobs .job-repo")];
  assert.deepEqual(repoCells.map(cell => [cell.querySelector(".forge-badge").dataset.forge, cell.textContent]).sort(), [["gitea", "owner/web"], ["github", "acme/app"]]);

  // The job page: next to the repository and the pull request.
  const { JobPage } = await env.server.ssrLoadModule("/src/job-page.jsx");
  await env.render(React.createElement(JobPage, { jobID: "t_1", onSignedOut: () => {} }));
  await eventually(() => assert.ok(document.querySelector(".job-facts")));
  const fact = name => [...document.querySelectorAll(".job-facts > div")].find(item => item.querySelector("dt").textContent === name).querySelector("dd");
  assert.ok(badge(fact("Репозиторий"), "github"));
  assert.equal(fact("Репозиторий").textContent, "acme/app");
  assert.ok(badge(fact("Pull request"), "github"));
  assert.equal(fact("Pull request").querySelector("a").getAttribute("href"), "https://github.com/acme/app/pull/7");

  // New job: repositories grouped by host, the selected one's mark in the field.
  const { NewJobPage } = await env.server.ssrLoadModule("/src/new-job-page.jsx");
  await env.render(React.createElement(NewJobPage, { onSignedOut: () => {} }));
  await eventually(() => assert.ok(document.querySelector("#new-job-repo")));
  const select = document.querySelector("#new-job-repo");
  assert.deepEqual([...select.querySelectorAll("optgroup")].map(group => [group.label, [...group.querySelectorAll("option")].map(option => option.value)]), [
    ["Gitea", ["owner/web", "owner/api"]],
    ["GitHub", ["acme/app"]],
  ]);
  const lead = () => document.querySelector("#new-job-repo").closest(".select-field").querySelector(".select-field-lead .forge-badge");
  assert.equal(lead().dataset.forge, "gitea");
  await act(async () => {
    select.value = "acme/app";
    select.dispatchEvent(new window.Event("change", { bubbles: true }));
  });
  await eventually(() => assert.equal(lead().dataset.forge, "github"));

  // Automations: the list and the editor's picker.
  const { AutomationsView } = await env.server.ssrLoadModule("/src/automations-view.jsx");
  await env.render(React.createElement(AutomationsView, { onSignedOut: () => {}, createOpen: true, onCloseCreate: () => {} }));
  await eventually(() => assert.ok(badge(document.querySelector('tr[data-automation="nightly"]'), "github")));
  assert.ok(badge(document.querySelector('tr[data-automation="weekly"]'), "gitea"));
  await eventually(() => assert.equal(document.querySelectorAll("#automation-edit-repo optgroup").length, 2));
  assert.equal(document.querySelector("#automation-edit-repo").closest(".select-field").querySelector(".forge-badge").dataset.forge, "gitea");
});

test("pickers do not group, and show no mark, while the host is unknown", { timeout: 30000 }, async context => {
  const env = await setupDOM(context, {
    url: "http://localhost/#/new",
    fetchImpl: async url => {
      if (url === "/api/v1/repositories") return reply(200, { repositories: ["owner/web", "owner/api"] });
      if (url === "/api/v1/pipelines") return reply(200, { default: "default", pipelines: [{ name: "default", steps: [{ name: "implement", agents: [] }] }] });
      if (url === "/api/v1/runners") return reply(200, { runners: [], queue: { waiting: 0 } });
      return reply(404, { error: `unexpected ${url}` });
    },
  });
  const { NewJobPage } = await env.server.ssrLoadModule("/src/new-job-page.jsx");
  await env.render(React.createElement(NewJobPage, { onSignedOut: () => {} }));
  await eventually(() => assert.ok(document.querySelector("#new-job-repo")));
  assert.equal(document.querySelectorAll("#new-job-repo optgroup").length, 0);
  assert.deepEqual([...document.querySelectorAll("#new-job-repo option")].map(option => option.value), ["owner/web", "owner/api"]);
  const field = document.querySelector("#new-job-repo").closest(".select-field");
  assert.equal(field.querySelector(".select-field-lead"), null);
  assert.equal(field.classList.contains("select-field-leading"), false);
});

test("Хостинги: single_account shows a warning banner and turns the branch problem into a warning", { timeout: 30000 }, async context => {
  const env = await setupDOM(context, {
    url: "http://localhost/#/settings/forges",
    fetchImpl: async url => {
      if (url === "/api/v1/settings/forges") return reply(200, { forges: [
        { forge: "gitea", name: "Gitea", configured: false, token_env: "GITEA_TOKEN", merger: { error: "Gitea is not set up: add a gitea: section to config.yaml." }, issues: {}, gitea_issues: { enabled: false }, repositories: [], docs: "https://example.com/gitea.md" },
        {
          forge: "github", name: "GitHub", configured: true, url: "https://github.com", handle: "codedone-bot", token_env: "GITHUB_TOKEN", merger: { login: "codedone-bot" },
          auto_merge: true, steward_retries: 2, single_account: true, docs: "https://example.com/github.md", issues: { enabled: false, allowed_users: [], repositories: [] },
          repositories: [{ repo: "acme/app", forge: "github", default_branch: "main", protected: false, can_merge: true, admin: false,
            warnings: ["single_account is on, so this is allowed: branch main is not protected, so an agent could push to it. An agent can change this branch without the merge gate."] }],
        },
      ] });
      return reply(404, { error: `unexpected ${url}` });
    },
  });
  const { ForgesPage, clearSettingsCache } = await env.server.ssrLoadModule("/src/settings-pages.jsx");
  clearSettingsCache();
  await env.render(React.createElement(ForgesPage, { onSignedOut: () => {} }));
  await eventually(() => assert.equal(document.querySelectorAll(".forge-card").length, 1));
  const github = document.querySelector('.forge-card[data-forge="github"]');
  const banner = github.querySelector(".forge-single-account");
  assert.ok(banner, "single_account has a banner");
  assert.match(banner.textContent, /Один аккаунт для раннеров и merge.*github\.single_account: true/);
  assert.match(banner.textContent, /codedone-bot.*в обход merge gate.*только для песочницы/i);
  assert.equal(banner.querySelector("a").getAttribute("href"), "https://example.com/github.md#single-account");
  const row = github.querySelector(".forge-repo-row");
  assert.equal(row.querySelector(".forge-problem"), null, "with single_account the branch is not a problem");
  assert.match(row.querySelector(".settings-warnings").textContent, /Включён single_account: ветка main не защищена/);
});
