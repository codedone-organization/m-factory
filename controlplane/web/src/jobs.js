import { forgeName, forgeOfURL, forgeURL } from "./forges.js";
import { t } from "./i18n.js";
import { countOf } from "./lib/plural.js";

// The UI speaks in job states, distinguishing waiting gates and pr_ready ("Needs you" or "Waiting for CI") from green Done.
export const stateLabels = {
  new: t("Новая"),
  queued: t("В очереди"),
  running: t("Выполняется"),
  waiting: t("Ожидает"),
  waiting_for_ci: t("Ожидает CI"),
  needs_review: t("Нужны вы"),
  done: t("Готово"),
  failed: t("Ошибка"),
  cancelled: t("Отменена"),
};

// isWaitingForCI reports whether a pr_ready ticket is waiting on CI checks to
// auto-merge rather than held for human review. A JSON-encoded ship.Watch with
// an empty or absent hold means M-Factory will merge once checks pass.
export function isWaitingForCI(ticket) {
  if (ticket?.state !== "pr_ready" || typeof ticket.shipping !== "string" || !ticket.shipping) return false;
  try {
    const parsed = JSON.parse(ticket.shipping);
    if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) return false;
    return !parsed.hold;
  } catch {
    return false;
  }
}

// jobState maps a ticket to its UI state. A working job is running once a
// runner holds it, and queued until then. A waiting job is paused at a human
// approval gate. A pr_ready job waiting on CI checks to auto-merge shows as
// waiting_for_ci; one waiting on a person shows as needs_review rather than green done.
export function jobState(ticket, running = false) {
  switch (ticket?.state) {
    case "new": return "new";
    case "working": return running ? "running" : "queued";
    case "waiting": return "waiting";
    case "pr_ready": return isWaitingForCI(ticket) ? "waiting_for_ci" : "needs_review";
    case "done": return "done";
    case "cancelled": return "cancelled";
    default: return "failed";
  }
}

export function isFinished(state) {
  return ["needs_review", "done", "failed", "cancelled"].includes(state);
}

const prStateLabels = { open: t("Открыт"), merged: t("Смержен"), closed: t("Закрыт") };

// prState is what M-Factory last read about the job's pull request on Gitea:
// Open, Merged or Closed. A job from before M-Factory tracked it says nothing.
export function prState(ticket) {
  return ticket?.pr_number ? prStateLabels[ticket.pr_state] || "" : "";
}

// prSummary is the pull request's number and state, such as "#12 · Смержен".
export function prSummary(ticket) {
  if (!ticket?.pr_number) return "";
  const state = prState(ticket);
  return state ? `#${ticket.pr_number} · ${state}` : `#${ticket.pr_number}`;
}

// noPullRequest is what a job without a pull request shows in its place. One
// still going may open one yet; one that ended never will.
export function noPullRequest(state) {
  return isFinished(state) ? t("Нет") : t("Пока нет");
}

// The Gitea instance's web address, from the signed-in session. It is kept on
// globalThis so every copy of this module (as a dev server or test may load)
// sees the same one.
const giteaKey = Symbol.for("m-factory.giteaURL");
function giteaBaseURL() {
  return globalThis[giteaKey] || "";
}

// setGiteaURL records the Gitea instance pull request links point at. An
// answer without one keeps what was known.
export function setGiteaURL(url) {
  if (typeof url === "string" && /^https?:\/\//i.test(url)) globalThis[giteaKey] = url.replace(/\/+$/, "");
}

// forgeBase is the web address of a job's code host. A job from before
// M-Factory knew more than one host is on Gitea.
function forgeBase(forge) {
  return forge === "github" ? forgeURL("github") : forgeURL("gitea") || giteaBaseURL();
}

// prLink is the job's pull request on its code host, or "" when it has none
// or the host's address is not known yet. GitHub says pull, Gitea pulls.
export function prLink(ticket) {
  const forge = ticket?.forge === "github" ? "github" : "gitea";
  const base = forgeBase(forge);
  if (!ticket?.pr_number || !base) return "";
  return `${base}/${ticket.repo}/${forge === "github" ? "pull" : "pulls"}/${ticket.pr_number}`;
}

// The jobs a runner holds now.
export function runningTickets(runners = []) {
  return new Set(runningJobs(runners).keys());
}

// What each running job is doing, by its job ID: the step it is on, when that
// step started, and the last action its agent named.
export function runningJobs(runners = []) {
  return new Map(runners.flatMap(runner => (runner.jobs || []).map(job => [job.ticket_id, job])));
}

// The newest job first, as the run API lists them.
export function newestFirst(tickets = []) {
  return [...tickets].sort((a, b) => Date.parse(b.created_at) - Date.parse(a.created_at) || (a.id < b.id ? 1 : -1));
}

export function formatDuration(milliseconds) {
  if (!Number.isFinite(milliseconds) || milliseconds < 0) return "";
  const seconds = Math.floor(milliseconds / 1000);
  if (seconds < 60) return t("{seconds} с", { seconds });
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return t("{minutes} мин {seconds} с", { minutes, seconds: seconds % 60 });
  return t("{hours} ч {minutes} мин", { hours: Math.floor(minutes / 60), minutes: minutes % 60 });
}

// The board's columns. New jobs wait for a person to start them, the newest
// on top. Queued jobs run oldest first, so the next to run is on
// top. Running and ended jobs show the latest first. Done holds at most
// boardDoneLimit ended jobs so long history stays in the paginated List view.
export const boardDoneLimit = 20;
export const listPageSize = 50;

export const boardColumns = [
  { key: "new", label: t("Новые") },
  { key: "queued", label: t("В очереди") },
  { key: "running", label: t("Выполняется") },
  { key: "needs_review", label: t("Ревью") },
  { key: "done", label: t("Готово") },
];

export function boardOf(tickets = [], running = new Set(), { doneLimit = boardDoneLimit } = {}) {
  const columns = Object.fromEntries(boardColumns.map(column => [column.key, []]));
  for (const ticket of tickets) {
    const state = jobState(ticket, running.has(ticket.id));
    // A failed job stays in Running, marked as failed, until it is run again or deleted.
    const bucket = state === "waiting_for_ci" || state === "failed"
      ? "running"
      : state === "waiting" || state === "needs_review"
        ? "needs_review"
        : state === "new" || state === "queued" || state === "running"
          ? state
          : "done";
    columns[bucket].push({ ticket, state });
  }
  const at = (job, field) => Date.parse(job.ticket[field]) || 0;
  columns.new.sort((a, b) => at(b, "created_at") - at(a, "created_at"));
  columns.queued.sort((a, b) => at(a, "created_at") - at(b, "created_at"));
  columns.running.sort((a, b) => at(b, "updated_at") - at(a, "updated_at"));
  columns.needs_review.sort((a, b) => at(b, "updated_at") - at(a, "updated_at"));
  columns.done.sort((a, b) => at(b, "updated_at") - at(a, "updated_at"));
  const doneTotal = columns.done.length;
  if (doneLimit > 0 && columns.done.length > doneLimit) {
    columns.done = columns.done.slice(0, doneLimit);
  }
  return { ...columns, doneTotal };
}

// failureReason is why a failed job stopped: the last thing M-Factory said on it.
export function failureReason(entries = []) {
  return entries.findLast(entry => entry.kind === "message")?.body || "";
}

// linkParts splits text into plain runs and web links, so the links can be
// clicked. A full stop, comma or bracket at a link's end is left as text.
const linkPattern = /https?:\/\/[^\s<>"]+/g;
export function linkParts(text = "") {
  const parts = [];
  let at = 0;
  for (const match of text.matchAll(linkPattern)) {
    const href = match[0].replace(/[.,;:!?)\]}'"]+$/, "");
    if (match.index > at) parts.push({ text: text.slice(at, match.index) });
    parts.push({ href });
    at = match.index + href.length;
  }
  if (at < text.length) parts.push({ text: text.slice(at) });
  return parts;
}

// Where a job came from, as the API names it: the web app, the run API, a
// schedule, or a tracker such as Gitea issues. A tracker added later shows its own
// name until it gets a label here.
export const sourceLabels = {
  web: t("Веб"),
  api: "API",
  schedule: t("Расписание"),
  trigger: t("Триггер"),
  jira: "Jira",
  gitea: "Gitea",
  slack: "Slack",
};

const sourceOrder = Object.keys(sourceLabels);

export function sourceLabel(source) {
  if (!source) return t("Неизвестно");
  return sourceLabels[source] || source.charAt(0).toUpperCase() + source.slice(1);
}

// sourceLink is the original issue or message, if the job has one. Only a web
// link is followed, so stored text can never become script.
export function sourceLink(ticket) {
  const link = ticket?.source_url || "";
  return /^https?:\/\//i.test(link) ? link : "";
}

// sourceLinkText names where a job's original lives, for its link: "Open in
// Jira", "Open in Gitea", "Open in GitHub", or the site's own name.
const siteNames = { "atlassian.net": "Jira", "slack.com": "Slack", "github.com": "GitHub" };
export function sourceLinkText(link) {
  let url;
  try { url = new URL(link); } catch { return t("Открыть оригинал"); }
  const forge = forgeOfURL(link);
  if (forge) return t("Открыть в {site}", { site: forgeName(forge) });
  const base = giteaBaseURL();
  if (base && link.startsWith(`${base}/`)) return t("Открыть в {site}", { site: "Gitea" });
  const host = url.hostname.replace(/^www\./, "");
  const site = Object.keys(siteNames).find(name => host === name || host.endsWith(`.${name}`));
  return t("Открыть в {site}", { site: site ? siteNames[site] : host });
}

// orderSources deduplicates source names and keeps known ones first in a fixed
// order, so the filter's options do not move about as jobs arrive.
export function orderSources(sources = []) {
  const found = new Set(sources.filter(Boolean));
  const rank = source => sourceOrder.includes(source) ? sourceOrder.indexOf(source) : sourceOrder.length;
  return [...found].sort((a, b) => rank(a) - rank(b) || a.localeCompare(b));
}

// sourcesOf lists the sources the jobs came from, known ones first in a fixed
// order, so the filter's options do not move about as jobs arrive.
export function sourcesOf(tickets = []) {
  return orderSources(tickets.map(ticket => ticket.source));
}

// The quick filters above the jobs. "Needs a person" covers jobs waiting at a
// human approval gate as well as jobs whose pull request waits for review.
export const quickFilters = [
  { key: "new", label: t("Новые") },
  { key: "running", label: t("Выполняется") },
  { key: "done", label: t("Готово") },
  { key: "failed", label: t("Ошибка") },
  { key: "needs_person", label: t("Нужен человек") },
  { key: "cancelled", label: t("Отменена") },
];

const quickFilterStates = {
  new: "new",
  running: "running",
  done: "done,pr_ready",
  failed: "failed",
  needs_person: "pr_ready,waiting",
  cancelled: "cancelled",
};

// ticketsPath builds the /api/v1/tickets query for either the capped Board
// view or a paginated List page.
export function ticketsPath({ view = "board", source = "", tag = "", repo = "", quick = "", page = 0, pageSize = listPageSize, doneLimit = boardDoneLimit } = {}) {
  const params = new URLSearchParams();
  if (source) params.set("source", source);
  if (repo) params.set("repo", repo);
  if (tag) params.set("tag", tag);
  if (quick && quickFilterStates[quick]) params.set("state", quickFilterStates[quick]);
  if (view === "board") {
    params.set("view", "board");
    params.set("done_limit", String(doneLimit));
  } else {
    params.set("limit", String(pageSize));
    params.set("offset", String(Math.max(0, page) * pageSize));
  }
  return `/api/v1/tickets?${params.toString()}`;
}

// archivePath builds the /api/v1/tickets query for one page of the archive:
// finished jobs older than server.archive_after_days, the latest first.
// A search text narrows it to the jobs whose title, ID, repository, tags or
// pull request number contain that text.
export function archivePath({ page = 0, pageSize = listPageSize, search = "" } = {}) {
  const params = new URLSearchParams({ archive: "only", sort: "updated", limit: String(pageSize), offset: String(Math.max(0, page) * pageSize) });
  const text = search.trim();
  if (text) params.set("q", text);
  return `/api/v1/tickets?${params.toString()}`;
}

// archiveNote says what lands in the archive and when, for the page's head.
export function archiveNote(days) {
  const count = Number.isInteger(days) && days > 0 ? days : 0;
  if (!count) return t("Завершённые и отменённые задачи, которые ушли с доски.");
  return t("Завершённые и отменённые задачи уходят с доски сюда через {days} после последнего изменения.", { days: countOf(count, "день", "дня", "дней") });
}

// paginationOf computes 1-based page numbers, item bounds, and button states
// for a paginated list response.
export function paginationOf({ total = 0, offset = 0, count = 0, pageSize = listPageSize, hasMore } = {}) {
  const safeSize = Math.max(1, pageSize);
  const safeOffset = Math.max(0, offset);
  const totalPages = Math.max(1, Math.ceil(total / safeSize));
  const page = Math.min(totalPages, Math.floor(safeOffset / safeSize) + 1);
  const start = count === 0 ? 0 : safeOffset + 1;
  const end = safeOffset + count;
  const hasPrev = safeOffset > 0;
  const hasNext = typeof hasMore === "boolean" ? hasMore : end < total;
  return { page, totalPages, start, end, total, hasPrev, hasNext };
}

export function matchesQuick(ticket, running, quick) {
  if (!quick) return true;
  if (quick === "needs_person") return ticket.state === "pr_ready" || ticket.state === "waiting";
  if (quick === "done") return ticket.state === "done" || ticket.state === "pr_ready";
  return jobState(ticket, running) === quick;
}

// filterJobs keeps the jobs from one source, in one quick filter. Either may be
// empty, which keeps every job.
export function filterJobs(tickets = [], { source = "", quick = "", tag = "", repo = "" } = {}, running = new Set()) {
  return tickets.filter(ticket => (!repo || ticket.repo === repo) && (!source || ticket.source === source) && (!tag || (ticket.tags || []).some(item => item.name === tag)) && matchesQuick(ticket, running.has(ticket.id), quick));
}

// quickCounts counts the jobs in each quick filter, within a source.
export function quickCounts(tickets = [], source = "", running = new Set()) {
  const counts = Object.fromEntries(quickFilters.map(({ key }) => [key, 0]));
  for (const ticket of filterJobs(tickets, { source }, running)) {
    for (const { key } of quickFilters) if (matchesQuick(ticket, running.has(ticket.id), key)) counts[key]++;
  }
  return counts;
}

// prChip is what a job's pull request chip shows: its number, its state on
// Gitea, and where it links. A job without a pull request has none.
export function prChip(ticket) {
  if (!ticket?.pr_number) return null;
  const state = prStateLabels[ticket.pr_state] ? ticket.pr_state : "";
  return { number: ticket.pr_number, state, label: prState(ticket), href: prLink(ticket) };
}

const mergeGateRiskLabels = {
  low: t("Низкий"),
  medium: t("Средний"),
  high: t("Высокий"),
};

const mergeGateDecisionLabels = {
  approve: t("Утверждён"),
  human_review: t("Ревью человеком"),
};

// mergeGateRisk returns the normalized risk level and display label when the
// ticket carries a known merge-gate risk ("low", "medium", or "high").
export function mergeGateRisk(ticket) {
  const level = typeof ticket?.merge_gate_risk === "string" ? ticket.merge_gate_risk.trim().toLowerCase() : "";
  if (!mergeGateRiskLabels[level]) return null;
  return { level, label: mergeGateRiskLabels[level] };
}

// mergeGateDecision returns the normalized decision value and display label
// when the ticket carries a known merge-gate decision ("approve" or "human_review").
export function mergeGateDecision(ticket) {
  const value = typeof ticket?.merge_gate_decision === "string" ? ticket.merge_gate_decision.trim().toLowerCase() : "";
  if (!mergeGateDecisionLabels[value]) return null;
  return { value, label: mergeGateDecisionLabels[value] };
}

// mergeGate returns the structured merge-gate verdict on a ticket, or null when
// no merge-gate fields are present.
export function mergeGate(ticket) {
  const decision = mergeGateDecision(ticket);
  const risk = mergeGateRisk(ticket);
  const reason = typeof ticket?.merge_gate_reason === "string" ? ticket.merge_gate_reason.trim() : "";
  if (!decision && !risk && !reason) return null;
  return { decision, risk, reason };
}

// gateQuestions returns the questions a waiting gate asks, each with an id,
// question text and suggested options, skipping any without an id or text.
export function gateQuestions(gate) {
  if (!Array.isArray(gate?.questions)) return [];
  return gate.questions
    .filter(item => typeof item?.id === "string" && item.id.trim() && typeof item.question === "string" && item.question.trim())
    .map(item => ({
      id: item.id.trim(),
      question: item.question.trim(),
      options: Array.isArray(item.options) ? item.options.filter(option => typeof option === "string" && option.trim()).map(option => option.trim()) : [],
    }));
}

// gateAnswers is the body of an answer to a gate's questions, or null while
// any question has no answer.
export function gateAnswers(questions, answers) {
  const list = questions.map(item => ({ id: item.id, answer: (answers?.[item.id] || "").trim() }));
  if (!list.length || list.some(item => !item.answer)) return null;
  return { answers: list };
}
