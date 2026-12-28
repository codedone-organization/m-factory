import assert from "node:assert/strict";
import test from "node:test";
import { agentFrontMatter, agentOverridden, automationsByPipeline, checkLink, dayLabel, durationShort, factoryEditLocations, factoryLayoutLabel, factorySummaryLine, groupAgents, pollLabel, roleLabel, scopeLabel, settingsPages, sortedEntries, stepKind, stepKindLabel, stepNodePreview, stepShellPreview, tokenKind, tokenKinds, tokenLine, tokenPrefixLabel, validateTokenName } from "./settings.js";

test("the side nav lists one page per topic, overview first", () => {
  assert.deepEqual(settingsPages.map(([page]) => page), ["overview", "projects", "forges", "tokens", "team", "factory", "account", "interface"]);
  assert.deepEqual(settingsPages.find(([page]) => page === "forges"), ["forges", "Хостинги"]);
});

test("a setup check links to the page that holds more about it", () => {
  assert.deepEqual(checkLink("Gitea"), ["#/settings/forges", "Открыть настройки Gitea"]);
  assert.deepEqual(checkLink("GitHub"), ["#/settings/forges", "Открыть настройки GitHub"]);
  assert.deepEqual(checkLink("Gitea issues"), ["#/settings/forges", "Открыть настройки Gitea"]);
  assert.deepEqual(checkLink("Projects"), ["#/settings/projects", "Открыть настройки проектов"]);
  assert.deepEqual(checkLink("Agents"), ["#/settings/factory", "Открыть фабрику"]);
  assert.deepEqual(checkLink("Factory"), ["#/settings/factory", "Открыть фабрику"]);
  assert.deepEqual(checkLink("Runner"), ["#/runners", "Открыть раннеры"], "runners have a page of their own");
  assert.deepEqual(checkLink("Unknown"), ["", ""]);
});

test("the poll interval reads in minutes and seconds", () => {
  assert.equal(pollLabel(60), "Каждые 1 мин");
  assert.equal(pollLabel(90), "Каждые 1 мин 30 с");
  assert.equal(pollLabel(15), "Каждые 15 с");
  assert.equal(pollLabel(0), "");
});

test("roles, scopes and token counts read as words", () => {
  assert.equal(roleLabel("operator")[0], "Человек");
  assert.equal(roleLabel("operator", "run")[0], "Бот");
  assert.equal(roleLabel("operator", "read")[0], "Бот");
  assert.equal(roleLabel("runner")[0], "Раннер");
  assert.equal(roleLabel("all")[0], "Человек и раннер");
  assert.equal(scopeLabel(""), null);
  assert.equal(scopeLabel("run")[0], "scope: run");
  assert.equal(scopeLabel("read")[0], "scope: read");
  assert.deepEqual(tokenKinds.map(k => k.label), [
    "Человек (полный доступ)",
    "Бот — запуск и просмотр (MCP / API)",
    "Бот — только чтение (MCP / API)",
    "Раннер",
  ]);
  assert.deepEqual(tokenKind("operator:run"), tokenKinds[1]);
  assert.deepEqual(tokenKind("operator:read"), tokenKinds[2]);
  assert.deepEqual(tokenKind("unknown"), tokenKinds[0]);
  assert.equal(tokenLine([{}, {}]), "2 активных токена.");
  assert.equal(tokenLine([{}, { revoked_at: "2026-11-20T00:00:00Z" }]), "1 активный токен, 1 отозван.");
  assert.equal(tokenPrefixLabel("mch_ab12"), "mch_ab12…");
  assert.equal(tokenPrefixLabel(""), "Без префикса");
  assert.equal(tokenPrefixLabel(undefined), "Без префикса");
  assert.deepEqual(validateTokenName("  ada  "), { name: "ada", error: "" });
  assert.deepEqual(validateTokenName("   "), { name: "", error: "" });
  assert.deepEqual(validateTokenName("a/b"), { name: "a/b", error: "Имя токена не может содержать /." });
  assert.equal(dayLabel("2026-11-20T12:00:00Z"), "20 нояб. 2026 г.");
  assert.equal(dayLabel("nope"), "");
});

test("factory helpers format layout, edit locations, summary counts, and linked automations", () => {
  assert.equal(factoryLayoutLabel("consolidated"), "Один файл");
  assert.equal(factoryLayoutLabel("directory"), "Каталог");
  assert.equal(factoryLayoutLabel(""), "");

  assert.deepEqual(factoryEditLocations({ layout: "consolidated" }), {
    pipelines: "factory/factory.yaml",
    agents: "factory/agents/",
    scripts: "factory/scripts/",
    automations: "factory/automations/",
    default_pipeline: "config.yaml",
  });
  assert.deepEqual(factoryEditLocations({
    layout: "directory",
    edit_locations: { pipelines: "factory/pipelines/ and factory/presets/" },
  }), {
    pipelines: "factory/pipelines/ and factory/presets/",
    agents: "factory/agents/",
    scripts: "factory/scripts/",
    automations: "factory/automations/",
    default_pipeline: "config.yaml",
  });

  assert.equal(factorySummaryLine([{}], [{}, {}], []), "1 пайплайн и 2 агента.");
  assert.equal(factorySummaryLine([{}, {}], [{}], [{}]), "2 пайплайна, 1 агент и 1 автоматизация.");
  assert.equal(factorySummaryLine([], [], [{}, {}]), "0 пайплайнов, 0 агентов и 2 автоматизации.");

  const byPipeline = automationsByPipeline([
    { name: "z-nightly", pipeline: "default" },
    { name: "a-morning", preset: "default" },
    { name: "triage", pipeline: "quick" },
  ]);
  assert.deepEqual(byPipeline.get("default").map(a => a.name), ["a-morning", "z-nightly"]);
  assert.deepEqual(byPipeline.get("quick").map(a => a.name), ["triage"]);
});

test("preset steps distinguish gate, trigger, direct agent, script+agent, and shell steps", () => {
  const shell = { name: "checkout", run: "checkout.sh\n# comment", agents: [] };
  const agent = { name: "implement", run: "m-runner agent implement", agents: [{ name: "implement", harness: "claude" }] };
  const scriptAgent = { name: "review", run: "review.sh", scripts: [{ path: "scripts/review.sh", content: "m-runner agent review" }], agents: [{ name: "review", harness: "claude" }] };
  const gate = { name: "approve-prod", gate: { message: "Promote to production?\nSecond line", timeout_millis: 86400000, details: "smoke.md" }, agents: [] };
  const trigger = { name: "deploy-staging", trigger: { pipeline: "deploy", vars: { env: "staging", region: "us" } }, agents: [] };
  const legacyTrigger = { name: "deploy-legacy", trigger: { preset: "rollback" }, agents: [] };

  assert.equal(stepKind(shell), "shell");
  assert.equal(stepKindLabel(shell), "Shell");
  assert.equal(stepShellPreview(shell), "checkout.sh");
  assert.equal(stepNodePreview(shell), "checkout.sh");

  assert.equal(stepKind(agent), "agent");
  assert.equal(stepKindLabel(agent), "Агент");
  assert.equal(stepShellPreview(agent), "");
  assert.equal(stepNodePreview(agent), "");

  assert.equal(stepKind(scriptAgent), "script_agent");
  assert.equal(stepKindLabel(scriptAgent), "Скрипт · Агент");
  assert.equal(stepShellPreview(scriptAgent), "");
  assert.equal(stepNodePreview(scriptAgent), "");

  assert.equal(stepKind(gate), "gate");
  assert.equal(stepKindLabel(gate), "Gate");
  assert.equal(stepShellPreview(gate), "");
  assert.equal(stepNodePreview(gate), "Promote to production?");

  assert.equal(stepKind(trigger), "trigger");
  assert.equal(stepKindLabel(trigger), "Триггер");
  assert.equal(stepShellPreview(trigger), "");
  assert.equal(stepNodePreview(trigger), "→ deploy");
  assert.equal(stepNodePreview(legacyTrigger), "→ rollback");

  assert.deepEqual(sortedEntries({ z: "1", a: "2" }), [["a", "2"], ["z", "1"]]);
  assert.deepEqual(sortedEntries(null), []);
});

test("durations, front matter, and override detection format cleanly", () => {
  assert.equal(durationShort(0), "");
  assert.equal(durationShort(45000), "45 с");
  assert.equal(durationShort(5 * 60 * 1000), "5 мин");
  assert.equal(durationShort(90 * 60 * 1000), "1 ч 30 мин");
  assert.equal(durationShort(60 * 60 * 1000), "1 ч");
  assert.equal(agentFrontMatter({ harness: "codex", model: "gpt-5", command: "/opt/codex" }), "harness: codex\nmodel: gpt-5\ncommand: /opt/codex");
  assert.equal(agentFrontMatter({ harness: "claude" }), "harness: claude");
  assert.equal(agentOverridden({ harness: "claude", model: "" }, { harness: "claude", model: "" }), false);
  assert.equal(agentOverridden({ harness: "agy", model: "gemini-4-neon-high" }, { harness: "claude", model: "" }), true);
  assert.equal(agentOverridden({ harness: "claude", model: "opus" }, { harness: "claude", model: "sonnet" }), true);
});

test("groupAgents separates reusable roles, collapses identical prompts, groups pipeline-specific agents, and isolates unused agents", () => {
  // Single pipeline keeps active agents flat and separates unused ones.
  const single = groupAgents([
    { name: "implement", harness: "claude", prompt: "Implement.", pipelines: ["default"] },
    { name: "unused", harness: "codex", prompt: "Unused.", pipelines: [] },
  ]);
  assert.equal(single.hasShared, false);
  assert.deepEqual(single.primary.map(group => group.key), ["implement"]);
  assert.deepEqual(single.pipelineGroups, []);
  assert.deepEqual(single.unused.map(group => group.key), ["unused"]);

  // Shared roles, duplicate-prompt variants, pipeline-specific agents, and unused agents (supporting legacy presets field).
  const mixed = groupAgents([
    { name: "implement", harness: "claude", prompt: "Implement the task.", pipelines: ["default"] },
    { name: "implement-neon", harness: "agy", model: "gemini-4-neon-high", prompt: "  Implement the task.\n", presets: ["neon"] },
    { name: "review", harness: "claude", prompt: "Review the diff.", pipelines: ["default", "neon"] },
    { name: "writer", harness: "claude", prompt: "Write a spec.", pipelines: ["spec"] },
    { name: "scratch", harness: "pi", prompt: "Old prompt.", pipelines: [] },
  ]);
  assert.equal(mixed.hasShared, true);
  assert.deepEqual(mixed.primary.map(group => group.key), ["implement", "review"]);
  assert.deepEqual(mixed.primary[0].variants.map(v => v.name), ["implement", "implement-neon"]);
  assert.deepEqual(mixed.primary[0].pipelines, ["default", "neon"]);
  assert.deepEqual(mixed.primary[0].harnesses, ["claude", "agy"]);
  assert.equal(mixed.pipelineGroups.length, 1);
  assert.equal(mixed.pipelineGroups[0].pipeline, "spec");
  assert.deepEqual(mixed.pipelineGroups[0].groups.map(group => group.key), ["writer"]);
  assert.deepEqual(mixed.unused.map(group => group.key), ["scratch"]);

  // Multiple pipelines with completely disjoint agents group by pipeline.
  const disjoint = groupAgents([
    { name: "coder", harness: "claude", prompt: "Code.", pipelines: ["coding"] },
    { name: "writer", harness: "agy", prompt: "Write.", presets: ["spec"] },
  ]);
  assert.equal(disjoint.hasShared, false);
  assert.deepEqual(disjoint.primary, []);
  assert.deepEqual(disjoint.pipelineGroups.map(entry => entry.pipeline), ["coding", "spec"]);
});
