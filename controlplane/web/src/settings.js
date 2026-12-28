import { t, locale } from "./i18n.js";
import { countOf } from "./lib/plural.js";

// The Settings area's pages and words, kept apart from the pages so they can be tested.

// settingsResourceCache keeps the last loaded response per API key so switching
// Settings tabs renders immediately while revalidating in the background.
export const settingsResourceCache = new Map();
let settingsCacheGen = 0;

export function settingsCacheGeneration() {
  return settingsCacheGen;
}

export function clearSettingsCache() {
  settingsCacheGen++;
  settingsResourceCache.clear();
}

// settingsPages lists each page by its route and its name in the side nav.
export const settingsPages = [
  ["overview", t("Обзор")],
  ["projects", t("Проекты")],
  ["forges", t("Хостинги")],
  ["tokens", t("Токены")],
  ["team", t("Команда")],
  ["factory", t("Фабрика")],
  ["account", t("Мой аккаунт")],
  ["interface", t("Интерфейс")],
];

const adminOnlySettings = new Set(["overview", "projects", "forges", "tokens", "team"]);

// visibleSettingsPages filters Settings tabs by RBAC role.
export function visibleSettingsPages(role = "admin") {
  if (role === "admin") return settingsPages;
  return settingsPages.filter(([name]) => !adminOnlySettings.has(name));
}

// defaultSettingsPage chooses the default Settings tab for a role.
export function defaultSettingsPage(role = "admin") {
  return role === "admin" ? "overview" : "account";
}

// checkLink is the page that holds more about a setup check, and what its
// link is called. Most are Settings pages. Runners have a page of their own.
const checkLinks = {
  Gitea: ["#/settings/forges", t("Открыть настройки Gitea")],
  GitHub: ["#/settings/forges", t("Открыть настройки GitHub")],
  "Gitea issues": ["#/settings/forges", t("Открыть настройки Gitea")],
  Projects: ["#/settings/projects", t("Открыть настройки проектов")],
  Agents: ["#/settings/factory", t("Открыть фабрику")],
  Factory: ["#/settings/factory", t("Открыть фабрику")],
  Runner: ["#/runners", t("Открыть раннеры")],
};
export function checkLink(name) {
  return checkLinks[name] || ["", ""];
}

// pollLabel says how often an issue tracker is asked, such as t("Каждые 1 мин 30 с").
export function pollLabel(seconds) {
  if (!seconds) return "";
  const minutes = Math.floor(seconds / 60);
  const rest = seconds % 60;
  if (!minutes) return t("Каждые {seconds} с", { seconds: rest });
  return rest ? t("Каждые {minutes} мин {seconds} с", { minutes, seconds: rest }) : t("Каждые {minutes} мин", { minutes });
}

// tokenKinds lists the role and scope combinations offered when creating a token.
export const tokenKinds = [
  {
    value: "operator",
    label: t("Человек (полный доступ)"),
    role: "operator",
    scope: "",
    hint: t("Входит в веб-приложение и работает с API, MCP и CLI."),
  },
  {
    value: "operator:run",
    label: t("Бот — запуск и просмотр (MCP / API)"),
    role: "operator",
    scope: "run",
    hint: t("Просматривает задачи и их вывод, запускает, перезапускает и отменяет задачи через MCP и API. Не может войти в веб-приложение и менять настройки."),
  },
  {
    value: "operator:read",
    label: t("Бот — только чтение (MCP / API)"),
    role: "operator",
    scope: "read",
    hint: t("Просматривает задачи, автоматизации, статистику и вывод через MCP и API. Не может запускать, перезапускать и отменять задачи."),
  },
  {
    value: "runner",
    label: t("Раннер"),
    role: "runner",
    scope: "",
    hint: t("Забирает прогоны и отчитывается о них."),
  },
];

export function tokenKind(value) {
  return tokenKinds.find(kind => kind.value === value) || tokenKinds[0];
}

// roleLabel says what a token's role lets it do.
const roles = {
  operator: [t("Человек"), t("Входит в веб-приложение и работает с API, MCP и CLI.")],
  runner: [t("Раннер"), t("Забирает прогоны и отчитывается о них.")],
  all: [t("Человек и раннер"), t("Создан до появления ролей, поэтому умеет и то и другое. Замените его двумя отдельными токенами.")],
};
export function roleLabel(role, scope = "") {
  if (role === "operator" && scope) {
    return [t("Бот"), t("Токен бота с ограниченной областью для MCP и API.")];
  }
  return roles[role] || [role, ""];
}

// scopeLabel describes an operator token's scope badge, or returns null when unscoped.
const scopes = {
  run: ["scope: run", t("Может просматривать, запускать, перезапускать и отменять задачи через MCP и API.")],
  read: ["scope: read", t("Только чтение задач, автоматизаций, статистики и вывода через MCP и API.")],
};
export function scopeLabel(scope = "") {
  if (!scope) return null;
  return scopes[scope] || [`scope: ${scope}`, ""];
}

// tokenLine says how many tokens are active and how many are revoked.
export function tokenLine(tokens = []) {
  const active = tokens.filter(token => !token.revoked_at).length;
  const revoked = tokens.length - active;
  const words = countOf(active, "активный токен", "активных токена", "активных токенов");
  return revoked ? `${words}, ${countOf(revoked, "отозван", "отозвано", "отозвано")}.` : `${words}.`;
}

// tokenPrefixLabel formats a token's stored prefix for display, or says when a
// legacy token has none.
export function tokenPrefixLabel(prefix) {
  return prefix ? `${prefix}…` : t("Без префикса");
}

// validateTokenName trims a token name and reports any problem before sending.
export function validateTokenName(value = "") {
  const name = value.trim();
  if (!name) return { name: "", error: "" };
  if (name.includes("/")) return { name, error: t("Имя токена не может содержать /.") };
  return { name, error: "" };
}

const dateFormat = new Intl.DateTimeFormat(locale(), { month: "short", day: "numeric", year: "numeric", timeZone: "UTC" });

// dayLabel is a date a person reads, such as t("20 нояб. 2026 г.").
export function dayLabel(value) {
  const time = Date.parse(value);
  return Number.isFinite(time) ? dateFormat.format(time) : "";
}

// factoryLayoutLabel names how the loaded factory stores pipelines on disk.
export function factoryLayoutLabel(layout = "") {
  if (layout === "consolidated") return t("Один файл");
  if (layout === "directory") return t("Каталог");
  return "";
}

// factoryEditLocations normalizes the edit paths reported by /api/v1/factory.
export function factoryEditLocations(factory) {
  const loc = factory?.edit_locations || {};
  const fallbackPipelines = factory?.layout === "consolidated" ? "factory/factory.yaml" : "factory/pipelines/";
  return {
    pipelines: loc.pipelines || fallbackPipelines,
    agents: loc.agents || "factory/agents/",
    scripts: loc.scripts || "factory/scripts/",
    automations: loc.automations || "factory/automations/",
    default_pipeline: loc.default_pipeline || "config.yaml",
  };
}

// factorySummaryLine summarizes the counts shown on the read-only Factory page.
export function factorySummaryLine(pipelines = [], agents = [], automations = []) {
  const p = countOf(pipelines.length, "пайплайн", "пайплайна", "пайплайнов");
  const a = countOf(agents.length, "агент", "агента", "агентов");
  if (!automations.length) return t("{pipelines} и {agents}.", { pipelines: p, agents: a });
  const m = countOf(automations.length, "автоматизация", "автоматизации", "автоматизаций");
  return t("{pipelines}, {agents} и {automations}.", { pipelines: p, agents: a, automations: m });
}

// automationsByPipeline groups linked automations by their target pipeline name.
export function automationsByPipeline(automations = []) {
  const grouped = new Map();
  for (const automation of automations) {
    const pipeline = automation?.pipeline || automation?.preset || "";
    if (!pipeline) continue;
    let list = grouped.get(pipeline);
    if (!list) {
      list = [];
      grouped.set(pipeline, list);
    }
    list.push(automation);
  }
  for (const list of grouped.values()) {
    list.sort((a, b) => (a.name || "").localeCompare(b.name || ""));
  }
  return grouped;
}

// stepKind classifies a pipeline step as a gate, a downstream trigger, a direct
// agent step, a shell script that invokes agents, or a pure shell step.
export function stepKind(step) {
  if (step?.gate) return "gate";
  if (step?.trigger) return "trigger";
  const agents = step?.agents || [];
  if (!agents.length) return "shell";
  const run = (step?.run || "").trim();
  const scripts = step?.scripts || [];
  if (!scripts.length && agents.length === 1 && (!run || run === `m-runner agent ${agents[0].name}`)) {
    return "agent";
  }
  return "script_agent";
}

export function stepKindLabel(step) {
  const kind = stepKind(step);
  if (kind === "gate") return "Gate";
  if (kind === "trigger") return t("Триггер");
  if (kind === "agent") return t("Агент");
  if (kind === "script_agent") return t("Скрипт · Агент");
  return "Shell";
}

// stepShellPreview is the first line of a shell-only step's command, for its
// compact pipeline node.
export function stepShellPreview(step) {
  if (step?.gate || step?.trigger || (step?.agents || []).length > 0) return "";
  return (step?.run || "").trim().split("\n")[0]?.trim() || "";
}

// stepNodePreview is the short preview shown inside a compact pipeline node for
// non-agent steps (gate message, trigger target pipeline, or shell command).
export function stepNodePreview(step) {
  const kind = stepKind(step);
  if (kind === "gate") return (step?.gate?.message || "").trim().split("\n")[0]?.trim() || "";
  if (kind === "trigger") {
    const target = step?.trigger?.pipeline || step?.trigger?.preset;
    return target ? `→ ${target}` : "";
  }
  if (kind === "shell") return stepShellPreview(step);
  return "";
}

// sortedEntries returns [key, value] pairs of an object in alphabetical key order.
export function sortedEntries(map) {
  if (!map || typeof map !== "object") return [];
  return Object.entries(map).sort(([a], [b]) => a.localeCompare(b));
}

// durationShort formats milliseconds as a compact duration such as t("5 мин") or t("1 ч 30 мин").
export function durationShort(millis) {
  if (!millis || millis <= 0) return "";
  const totalSeconds = Math.round(millis / 1000);
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const seconds = totalSeconds % 60;
  const parts = [];
  if (hours) parts.push(t("{hours} ч", { hours }));
  if (minutes) parts.push(t("{minutes} мин", { minutes }));
  if (seconds && !hours) parts.push(t("{seconds} с", { seconds }));
  return parts.join(" ");
}

// agentOverridden reports whether a step runs an agent on a different harness
// or model than the agent file's own front matter.
export function agentOverridden(stepAgent, fileAgent) {
  if (!stepAgent || !fileAgent) return false;
  return stepAgent.harness !== fileAgent.harness || (stepAgent.model || "") !== (fileAgent.model || "");
}

// agentFrontMatter formats an agent file's front matter fields as YAML lines.
export function agentFrontMatter(agent) {
  if (!agent) return "";
  const lines = [];
  if (agent.harness) lines.push(`harness: ${agent.harness}`);
  if (agent.model) lines.push(`model: ${agent.model}`);
  if (agent.command) lines.push(`command: ${agent.command}`);
  return lines.join("\n");
}

// groupAgents organizes agent files so reusable roles stand out, agents with
// identical prompts collapse into one group, pipeline-specific agents group by
// pipeline, and unused agents can stay collapsed.
export function groupAgents(agents = []) {
  const agentPipelines = agent => agent.pipelines || agent.presets || [];
  const active = [];
  const unused = [];
  for (const agent of agents) {
    if (agentPipelines(agent).length > 0) active.push(agent);
    else unused.push(agent);
  }

  const byPrompt = new Map();
  const activeBuckets = [];
  for (const agent of active) {
    const promptKey = (agent.prompt || "").trim();
    if (promptKey) {
      let bucket = byPrompt.get(promptKey);
      if (!bucket) {
        bucket = [];
        byPrompt.set(promptKey, bucket);
        activeBuckets.push(bucket);
      }
      bucket.push(agent);
    } else {
      activeBuckets.push([agent]);
    }
  }

  const makeGroup = variants => {
    const sorted = [...variants].sort((a, b) =>
      agentPipelines(b).length - agentPipelines(a).length ||
      a.name.length - b.name.length ||
      a.name.localeCompare(b.name),
    );
    const primary = sorted[0];
    const pipelineSet = new Set();
    const uses = [];
    for (const variant of sorted) {
      const variantPipelines = agentPipelines(variant);
      for (const pipeline of variantPipelines) pipelineSet.add(pipeline);
      const variantUses = variant.uses?.length
        ? variant.uses.map(use => ({ ...use, pipeline: use.pipeline || use.preset || "" }))
        : variantPipelines.map(pipeline => ({ pipeline, step: "", harness: variant.harness, model: variant.model || "" }));
      for (const use of variantUses) uses.push({ ...use, agent: variant.name });
    }
    const harnesses = [...new Set(sorted.map(variant => variant.harness).filter(Boolean))];
    return {
      key: primary.name,
      primary,
      variants: sorted,
      pipelines: [...pipelineSet].sort((a, b) => a.localeCompare(b)),
      uses,
      harnesses,
      prompt: (primary.prompt || "").trim(),
    };
  };

  const groups = activeBuckets.map(makeGroup).sort((a, b) => a.primary.name.localeCompare(b.primary.name));
  const shared = [];
  const singlePipeline = [];
  for (const group of groups) {
    if (group.pipelines.length > 1 || group.variants.length > 1) shared.push(group);
    else singlePipeline.push(group);
  }

  const byPipeline = new Map();
  for (const group of singlePipeline) {
    const pipeline = group.pipelines[0];
    if (!byPipeline.has(pipeline)) byPipeline.set(pipeline, []);
    byPipeline.get(pipeline).push(group);
  }
  const pipelineNames = [...byPipeline.keys()].sort((a, b) => a.localeCompare(b));
  const unusedGroups = unused.map(agent => makeGroup([agent])).sort((a, b) => a.primary.name.localeCompare(b.primary.name));

  if (shared.length > 0) {
    return {
      primary: shared,
      pipelineGroups: pipelineNames.map(pipeline => ({ pipeline, groups: byPipeline.get(pipeline) })),
      unused: unusedGroups,
      hasShared: true,
    };
  }
  if (pipelineNames.length > 1) {
    return {
      primary: [],
      pipelineGroups: pipelineNames.map(pipeline => ({ pipeline, groups: byPipeline.get(pipeline) })),
      unused: unusedGroups,
      hasShared: false,
    };
  }
  return {
    primary: singlePipeline,
    pipelineGroups: [],
    unused: unusedGroups,
    hasShared: false,
  };
}
