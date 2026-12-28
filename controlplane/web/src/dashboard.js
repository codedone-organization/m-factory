// Helpers for the dashboard. They take the /api/v1/stats reply.
import { harnessLabel } from "./agents.js";
import { locale, pluralWord, t } from "./i18n.js";
import { formatDuration } from "./jobs.js";
import { plural as pluralForm } from "./lib/plural.js";

export const ranges = [7, 14, 30];

export const tabs = [
  ["overview", t("Обзор")],
  ["models", t("Модели")],
  ["spending", t("Расходы")],
];

export function formatPercent(rate) {
  return Number.isFinite(rate) ? `${Math.round(rate * 100)}%` : t("Пока нет");
}

export function formatMillis(milliseconds) {
  return Number.isFinite(milliseconds) ? formatDuration(milliseconds) : t("Пока нет");
}

export function formatCount(value) {
  return new Intl.NumberFormat(locale()).format(value || 0);
}

// decimal writes a number with the interface language's decimal mark: 12,3
// in Russian, 12.3 in English.
function decimal(value, digits) {
  const mark = new Intl.NumberFormat(locale()).formatToParts(1.5).find(part => part.type === "decimal")?.value || ".";
  return value.toFixed(digits).replace(".", mark);
}

// A compact token count: 950, 12,3 тыс., 4,1 млн.
export function formatTokens(value) {
  const count = value || 0;
  if (count < 1000) return String(count);
  if (count < 1_000_000) return t("{count} тыс.", { count: decimal(count / 1000, count < 10_000 ? 1 : 0) });
  return t("{count} млн", { count: decimal(count / 1_000_000, 1) });
}

// formatUSD formats a reported dollar amount: $0,004, $0,42, $12,50, $1 234,50.
export function formatUSD(value) {
  if (!Number.isFinite(value)) return t("Пока нет");
  if (value >= 1000) {
    return `$${new Intl.NumberFormat(locale(), { minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(value)}`;
  }
  if (value > 0 && value < 0.01) return `$${decimal(value, 3)}`;
  return `$${decimal(value, 2)}`;
}

// formatSpend displays reported USD spend while never presenting unmetered or
// unknown-cost runs as $0.00.
export function formatSpend({ cost = 0, has_cost: hasCost = false, cost_unknown: unknown = 0, tokens = 0 } = {}) {
  const reported = hasCost || cost > 0;
  if (reported && cost > 0) return `${formatUSD(cost)}${unknown > 0 ? "+" : ""}`;
  if (reported && !unknown) return `$${decimal(0, 2)}`;
  if (unknown > 0 || tokens > 0) return t("Нет данных");
  return t("Пока нет");
}

// formatMedianCost displays median per-step cost, or "Нет данных" when a
// harness does not report USD cost.
export function formatMedianCost({ median_cost: medianCost, has_cost: hasCost = false, cost_unknown: unknown = 0 } = {}) {
  if (Number.isFinite(medianCost) && (hasCost || medianCost > 0)) {
    return `${formatUSD(medianCost)}${unknown > 0 ? "+" : ""}`;
  }
  if (unknown > 0) return t("Нет данных");
  return t("Пока нет");
}

// formatCostPerPR formats cost per merged PR without claiming $0.00 when runs
// had unreported cost. When USD cost is unreported and tokens were recorded,
// it falls back to tokens per merged PR.
export function formatCostPerPR(value, { mergedPRs = 0, costUnknown = 0, tokens = 0 } = {}) {
  if (Number.isFinite(value)) return `${formatUSD(value)}${costUnknown > 0 ? "+" : ""}`;
  if (mergedPRs > 0 && tokens > 0) return `${formatTokens(Math.round(tokens / mergedPRs))} / PR`;
  if (mergedPRs > 0 && costUnknown > 0) return t("Нет данных");
  return t("Пока нет");
}

// mergedWindow returns merged PR counts for today (the last UTC day in daily)
// and the trailing up-to-7 UTC days.
export function mergedWindow(daily = []) {
  const today = daily.length ? (daily[daily.length - 1]?.merged || 0) : 0;
  const last7d = daily.slice(-7).reduce((sum, day) => sum + (day?.merged || 0), 0);
  return { today, last7d };
}

// handsFreeMerges computes the share and count of merged PRs that landed
// without a human review.
export function handsFreeMerges(cycle = {}) {
  const merged = cycle?.merged || 0;
  const reviewed = Math.min(Math.max(cycle?.reviewed || 0, 0), merged);
  const auto = merged - reviewed;
  return { merged, auto, rate: merged > 0 ? auto / merged : NaN };
}

// handsFreeDetail pairs the hands-free merge count with PR Steward saves
// for the Overview Hands-free merges KPI tile.
export function handsFreeDetail(cycle = {}, steward = {}) {
  const { merged, auto } = handsFreeMerges(cycle);
  const rescued = steward?.rescued || 0;
  if (merged > 0) {
    return `${t("{count} из {total}", { count: formatCount(auto), total: nouns.mergedPR(merged) })} · ${nouns.stewardSave(rescued)}`;
  }
  if (rescued > 0) return `${t("Нет смерженных PR")} · ${nouns.stewardSave(rescued)}`;
  return t("Нет смерженных PR");
}

// hasDashboardActivity reports whether /api/v1/stats contains any jobs, runs,
// or pull requests in the selected range.
export function hasDashboardActivity(stats) {
  if (!stats) return false;
  return (stats.jobs?.total || 0) > 0
    || (stats.runs?.total || 0) > 0
    || (stats.prs?.opened || 0) > 0
    || (stats.prs?.merged || 0) > 0;
}

// dashboardEmptyState distinguishes a brand-new workspace with no jobs yet
// ("workspace") from an active workspace whose current repo/range filter
// matched nothing ("filtered"), or null when the range has data.
export function dashboardEmptyState(stats, { repo = "" } = {}) {
  if (!stats || hasDashboardActivity(stats)) return null;
  const hasWorkspaceHistory = Boolean(repo)
    || (stats.repositories?.length || 0) > 0
    || (stats.repos?.length || 0) > 0
    || (stats.month_spend?.runs || 0) > 0;
  return hasWorkspaceHistory ? "filtered" : "workspace";
}

// jobsDetail summarises active/waiting job counts and run success rate for
// the Overview Jobs KPI tile.
export function jobsDetail(jobs = {}, successRate = null) {
  const parts = [plural(jobs?.active || 0, "активна", "активны", "активны")];
  if ((jobs?.waiting || 0) > 0) parts.push(plural(jobs.waiting, "ожидает", "ожидают", "ожидают"));
  parts.push(Number.isFinite(successRate) ? t("{percent} успешных прогонов", { percent: formatPercent(successRate) }) : t("Нет завершённых прогонов"));
  return parts.join(" · ");
}

// runsActiveDetail summarises active and waiting jobs for the Overview Runs stat tile.
export function runsActiveDetail(jobs = {}) {
  const active = jobs?.active || 0;
  const base = `${nouns.job(active)} ${pluralWord(active, "активна", "активны", "активны")}`;
  return (jobs?.waiting || 0) > 0 ? `${base} · ${plural(jobs.waiting, "ожидает", "ожидают", "ожидают")}` : base;
}

// unreportedNote counts runs or steps whose harness did not report a cost.
// unit is "run" or "step".
export function unreportedNote(count, unit = "run") {
  if (!(count > 0)) return "";
  return t("{count} без данных о стоимости", { count: (nouns[unit] || nouns.run)(count) });
}

// monthLabel formats a UTC YYYY-MM string as "нояб. 2026".
export function monthLabel(month) {
  if (!month) return t("Этот месяц");
  const date = new Date(`${month}-01T00:00:00Z`);
  if (Number.isNaN(date.getTime())) return month;
  const name = new Intl.DateTimeFormat(locale(), { month: "short", timeZone: "UTC" }).format(date);
  return `${name} ${date.getUTCFullYear()}`;
}

// modelLabel names a model, or "<Harness>: по умолчанию" when the agent uses
// the harness's default model.
export function modelLabel(entry) {
  return entry?.model || t("{harness}: по умолчанию", { harness: harnessLabel(entry?.harness || "") });
}

// monthSpendOf reads month_spend from /api/v1/stats, falling back to range
// fields when an older mock omits month_spend.
export function monthSpendOf(stats) {
  if (stats?.month_spend) return stats.month_spend;
  const cost = stats?.cost || 0;
  return {
    month: "",
    cost,
    has_cost: Boolean(stats?.has_cost || cost > 0),
    tokens: stats?.tokens || 0,
    runs: stats?.runs?.total || 0,
    cost_unknown: stats?.cost_unknown || 0,
    merged_prs: stats?.prs?.merged || 0,
    cost_per_merged_pr: stats?.cost_per_merged_pr ?? null,
  };
}

export function spendShare(part, total) {
  return total > 0 && Number.isFinite(part) ? part / total : NaN;
}

export function sortBySpend(rows = []) {
  return [...rows].sort((a, b) => (b.cost || 0) - (a.cost || 0) || (b.tokens || 0) - (a.tokens || 0) || (a.name || "").localeCompare(b.name || ""));
}

export function dailyTouchTrend(daily = []) {
  return daily.map(day => (day.merged > 0 ? (day.touches || 0) / day.merged : 0));
}

export function statsPath(days, repo = "") {
  return repo ? `/api/v1/stats?days=${days}&repo=${encodeURIComponent(repo)}` : `/api/v1/stats?days=${days}`;
}

export function availableRepos(stats, selectedRepo = "") {
  const names = new Set(stats?.repositories?.length ? stats.repositories : (stats?.repos || []).map(group => group.name));
  if (selectedRepo) names.add(selectedRepo);
  return [...names].filter(Boolean).sort((a, b) => a.localeCompare(b));
}

// niceMax rounds a chart's top up to 1, 2 or 5 times a power of ten, so the
// gridlines land on round numbers.
export function niceMax(value) {
  if (!(value > 0)) return 1;
  const power = 10 ** Math.floor(Math.log10(value));
  for (const step of [1, 2, 5, 10]) {
    const candidate = Math.round(step * power * 1e6) / 1e6;
    if (candidate >= value) return candidate;
  }
  return Math.round(10 * power * 1e6) / 1e6;
}

export const outcomes = [
  ["succeeded", t("Успешно")],
  ["failed", t("Ошибка")],
  ["cancelled", t("Отменено")],
];

export function runsOn(day) {
  return outcomes.reduce((total, [key]) => total + (day[key] || 0), 0);
}

// The day as a reader says it, in UTC like the API: "18 нояб.".
export function dayLabel(day) {
  const date = new Date(`${day}T00:00:00Z`);
  return Number.isNaN(date.getTime()) ? day : date.toLocaleDateString(locale(), { month: "short", day: "numeric", timeZone: "UTC" });
}

// The share of a group's finished jobs that ended done.
export function doneRate(group) {
  const jobs = group?.jobs || {};
  const finished = (jobs.done || 0) + (jobs.failed || 0);
  return finished ? jobs.done / finished : NaN;
}

// sparkPoints places a series in a width by height box for a sparkline: the
// first value at the left edge, the last at the right, the top at the largest.
export function sparkPoints(values, width, height) {
  if (values.length < 2) return [];
  const top = Math.max(...values) || 1;
  return values.map((value, index) => [
    Math.round((index / (values.length - 1)) * width * 100) / 100,
    Math.round((height - (value / top) * height) * 100) / 100,
  ]);
}

// A ratio such as touches per pull request: 0, 1,5, 12.
export function formatRatio(value) {
  if (!Number.isFinite(value)) return t("Пока нет");
  return value >= 10 || Number.isInteger(value) ? String(Math.round(value)) : decimal(value, 1);
}

// plural is a count followed by its noun in the Russian form for that count:
// one (1, 21), few (2–4) or many (5–20, 0).
export function plural(count, one, few, many) {
  return `${formatCount(count)} ${pluralForm(count, one, few, many)}`;
}

// The nouns the dashboard counts: each is a count followed by its noun.
export const nouns = {
  job: count => plural(count, "задача", "задачи", "задач"),
  run: count => plural(count, "прогон", "прогона", "прогонов"),
  step: count => plural(count, "шаг", "шага", "шагов"),
  mergedPR: count => plural(count, "смерженного PR", "смерженных PR", "смерженных PR"),
  openedPR: count => plural(count, "открытого PR", "открытых PR", "открытых PR"),
  evaluatedPR: count => plural(count, "оценённого PR", "оценённых PR", "оценённых PR"),
  stewardSave: count => plural(count, "спасение PR Steward", "спасения PR Steward", "спасений PR Steward"),
};

// The kinds of human touch, in the order the dashboard names them.
export function touchParts(touches) {
  return [
    plural(touches?.replies || 0, "ответ", "ответа", "ответов"),
    plural(touches?.reruns || 0, "перезапуск", "перезапуска", "перезапусков"),
    plural(touches?.reviews || 0, "ревью", "ревью", "ревью"),
  ].join(", ");
}

// autoMergeRate returns the share of merge-gate evaluated tickets that
// auto-merged with zero human reviews, or NaN when none were evaluated.
export function autoMergeRate(mergeGate) {
  const evaluated = mergeGate?.evaluated || 0;
  return evaluated > 0 ? (mergeGate.auto_merged || 0) / evaluated : NaN;
}

// mergeGateRiskParts summarises evaluated tickets by risk level.
export function mergeGateRiskParts(mergeGate) {
  if (!(mergeGate?.evaluated > 0)) return "";
  return [
    t("{count} с низким", { count: formatCount(mergeGate.low_risk || 0) }),
    t("{count} со средним", { count: formatCount(mergeGate.medium_risk || 0) }),
    t("{count} с высоким риском", { count: formatCount(mergeGate.high_risk || 0) }),
  ].join(" · ");
}

// The steps a factory's pipelines name. Each keeps its color whatever the range,
// so a step never changes color when another is run more.
const knownSteps = ["implement", "review", "revise", "publish"];
const stepColors = ["var(--chart-1)", "var(--chart-2)", "var(--chart-3)", "var(--chart-4)"];
const otherStep = { key: "step:other", label: t("Другие"), color: "var(--faint)" };

// stepSeries gives each step that ran a series for the steps chart. The known
// steps keep their own color; other steps take the free colors, most run
// first, and any left over fold into Other. steps is most run first.
export function stepSeries(steps) {
  const series = [];
  const free = stepColors.filter((_, index) => !steps.includes(knownSteps[index]));
  const folded = [];
  for (const name of steps) {
    const known = knownSteps.indexOf(name);
    if (known >= 0) series.push({ key: `step:${name}`, label: label(name), color: stepColors[known], names: [name], order: known });
    else if (free.length) series.push({ key: `step:${name}`, label: label(name), color: free.shift(), names: [name], order: stepColors.length + series.length });
    else folded.push(name);
  }
  series.sort((a, b) => a.order - b.order);
  if (folded.length) series.push({ ...otherStep, names: folded });
  return series.map(({ order, ...rest }) => rest);
}

function label(name) {
  return name ? name[0].toUpperCase() + name.slice(1) : name;
}

// stepDays turns each day's step counts into the keys of stepSeries.
export function stepDays(daily, series) {
  return daily.map(day => {
    const counts = { day: day.day };
    for (const { key, names } of series) counts[key] = names.reduce((sum, name) => sum + (day.steps?.[name] || 0), 0);
    return counts;
  });
}

// linePoints places a daily series on a 0 to 100 box for a line chart. Each
// day sits at the middle of its column, so the line meets the hover columns.
export function linePoints(values, top) {
  const most = top > 0 ? top : 1;
  return values.map((value, index) => [
    Math.round(((index + 0.5) / values.length) * 10000) / 100,
    Math.round((100 - ((value || 0) / most) * 100) * 100) / 100,
  ]);
}
