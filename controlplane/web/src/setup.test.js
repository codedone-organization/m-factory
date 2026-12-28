import assert from "node:assert/strict";
import test from "node:test";
import React from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { createServer } from "vite";
import { missingSteps, repoName, settingsNeedAttention, setupLine, shouldOpenSetup } from "./setup.js";

const checks = (...states) => ({ checks: states.map(([name, ok, required = true]) => ({ name, ok, required })) });

async function loadSetupPage(context) {
  const server = await createServer({ server: { middlewareMode: true, hmr: false }, appType: "custom" });
  context.after(() => server.close());
  return server.ssrLoadModule("/src/setup-page.jsx");
}

test("only required checks that fail are missing", () => {
  const setup = checks(["Gitea", true], ["Runner", false]);
  assert.deepEqual(missingSteps(setup).map(check => check.name), ["Runner"]);
  assert.equal(setupLine(setup), "Выполнено обязательных шагов: 1 из 2.");
  assert.equal(setupLine(checks(["Gitea", true])), "M-Factory готов принимать задачи.");
});

test("a pasted Gitea link becomes owner/name", () => {
  assert.equal(repoName(" https://gitea.test/owner/repo/ "), "owner/repo");
  assert.equal(repoName("https://example.com/gitea/owner/repo.git"), "owner/repo");
  assert.equal(repoName("owner/repo.git"), "owner/repo");
  assert.equal(repoName("owner/my.repo"), "owner/my.repo");
  assert.equal(repoName("owner/.hidden"), "");
  for (const bad of ["", "owner", "owner/", "a/b/c", "owner/re po"]) assert.equal(repoName(bad), "", bad);
});

test("a new install opens on setup, but a deep link stays where it points", () => {
  const unready = checks(["Runner", false]);
  assert.equal(shouldOpenSetup(unready, ""), true);
  assert.equal(shouldOpenSetup(unready, "#/dashboard"), true);
  assert.equal(shouldOpenSetup(unready, "#/jobs/t_1"), false);
  assert.equal(shouldOpenSetup(checks(["Runner", true]), ""), false);
});

test("Settings need attention only while a required setup step is missing", () => {
  const ready = checks(["Runner", true]);
  assert.equal(settingsNeedAttention(ready), false);
  assert.equal(settingsNeedAttention(checks(["Runner", false])), true);
  assert.equal(shouldOpenSetup(ready, "#/dashboard"), false);
});

test("OverviewPage and ProjectsPage render immediately from initial setup and show layout-matched skeletons on cold load", async context => {
  const { OverviewPage, ProjectsPage } = await loadSetupPage(context);
  const initialSetup = {
    ready: true,
    checks: [
      { name: "Gitea", ok: true, required: true, detail: "Connected to https://gitea.test as merger." },
      { name: "Runner", ok: true, required: true, detail: "1 runner online" },
    ],
    projects: [{ repo: "owner/web", source: "app", added_by: "alice" }],
  };

  // Cold loads show skeletons with accessible status labels and preserved header subtitle geometry.
  const coldOverview = renderToStaticMarkup(React.createElement(OverviewPage, { onSignedOut: () => {} }));
  assert.match(coldOverview, /class="page-sub"[^>]*><span class="skeleton skeleton-sub"/);
  assert.match(coldOverview, /class="settings-skeleton" role="status" aria-busy="true"/);
  assert.match(coldOverview, /<span class="sr-only">Проверка настройки<\/span>/);
  assert.doesNotMatch(coldOverview, /<p class="page-note" role="status">/);

  const coldProjects = renderToStaticMarkup(React.createElement(ProjectsPage, { onSignedOut: () => {} }));
  assert.match(coldProjects, /class="page-sub"[^>]*><span class="skeleton skeleton-sub"/);
  assert.match(coldProjects, /class="settings-skeleton setup-projects" role="status" aria-busy="true"/);
  assert.match(coldProjects, /<span class="sr-only">Загрузка проектов<\/span>/);
  assert.doesNotMatch(coldProjects, /<p class="page-note" role="status">/);

  // Warm loads with initial setup render checklist and projects immediately without skeletons.
  const warmOverview = renderToStaticMarkup(React.createElement(OverviewPage, { setup: initialSetup, onSignedOut: () => {} }));
  assert.match(warmOverview, /M-Factory готов принимать задачи\./);
  assert.match(warmOverview, /Connected to https:\/\/gitea.test as merger/);
  assert.match(warmOverview, /class="panel setup-ready"/);
  assert.match(warmOverview, /href="#\/new"[^>]*>.*Запустить первую задачу/);
  assert.doesNotMatch(warmOverview, /settings-skeleton/);
  assert.doesNotMatch(warmOverview, /Проверка настройки/);

  // Unready setup hides the Start your first job CTA.
  const unreadyOverview = renderToStaticMarkup(React.createElement(OverviewPage, {
    setup: {
      ready: false,
      checks: [
        { name: "Gitea", ok: false, required: true, detail: "The control plane has no GITEA_TOKEN." },
        { name: "Runner", ok: false, required: true, detail: "No runner has connected yet." },
      ],
      projects: [],
    },
    onSignedOut: () => {},
  }));
  assert.doesNotMatch(unreadyOverview, /setup-ready/);
  assert.doesNotMatch(unreadyOverview, /Запустить первую задачу/);

  const warmProjects = renderToStaticMarkup(React.createElement(ProjectsPage, { setup: initialSetup, onSignedOut: () => {} }));
  assert.match(warmProjects, /Подключено репозиториев: 1\./);
  assert.match(warmProjects, /owner\/web/);
  assert.doesNotMatch(warmProjects, /settings-skeleton/);
  assert.doesNotMatch(warmProjects, /Загрузка проектов/);
});
