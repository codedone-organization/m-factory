import React, { Fragment, useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { Archive, ArrowLeft, ArrowUpRight, Ban, Check, ChevronRight, CircleAlert, CircleDashed, CirclePause, Copy, Download, FileText, LoaderCircle, MessageCircleQuestionMark, Minus, Play, Reply, RotateCcw, ShieldAlert, ShieldCheck, Trash2, X, Zap } from "lucide-react";
import { copyText } from "@/lib/clipboard";
import { api, SignedOutError } from "./api.js";
import { AgentBadges } from "./agent-badge.jsx";
import { ArchiveJobButton, canArchive } from "./archive-job.jsx";
import { harnessList, labelList, waitingForRunner } from "./agents.js";
import { State, relativeTime, useNow } from "./display.jsx";
import { failureReason, formatDuration, gateAnswers, gateQuestions, isFinished, jobState, linkParts, mergeGate, noPullRequest, prLink, prState, sourceLink, sourceLinkText, stateLabels } from "./jobs.js";
import { ForgeBadge, ForgeRepo } from "./forge-mark.jsx";
import { RiskBadge } from "./risk-badge.jsx";
import { jobHref } from "./routes.js";
import { Source } from "./source-mark.jsx";
import { TagEditor, TagList } from "./tags.jsx";
import { executionDuration, gateDecisionNote, groupExecutions, latestAction, noStepsNote, pipeline, pollEvents, runSpend, spend, spendTitle, stepTime, steps, stitchExecution } from "./step-log.js";
import { Button } from "@/components/ui/button";
import { t, tx } from "./i18n.js";
import { ErrorBanner } from "@/components/ui/error-banner";

const pollMillis = 2000;
const eventPage = 128;

// PullRequest links the job's pull request and says whether it is open,
// merged or closed, and since when.
function PullRequest({ ticket, link }) {
  const state = prState(ticket);
  return <span className="job-pr-value">
    <ForgeBadge forge={ticket.forge} />
    <a href={link} target="_blank" rel="noreferrer">#{ticket.pr_number}</a>
    {state && <> · {state}{ticket.pr_state_at && <> <time dateTime={ticket.pr_state_at}>{relativeTime(ticket.pr_state_at)}</time></>}</>}
  </span>;
}

// useRunsEvents reads events for every run in one logical execution, preserving
// already-loaded pre-gate logs when a continuation run starts and doing one
// final fetch when a live run finishes.
export function useRunsEvents(runs = [], onSignedOut) {
  const [byRun, setByRun] = useState({});
  const stateRef = useRef(new Map());
  const cursorsRef = useRef(new Map());
  const onSignedOutRef = useRef(onSignedOut);
  onSignedOutRef.current = onSignedOut;
  const runsKey = runs.map(run => `${run.id}:${pollEvents(run) ? 1 : 0}`).join("|");

  useEffect(() => {
    const active = new Map(runs.map(run => [run.id, pollEvents(run)]));
    for (const [id, entry] of stateRef.current.entries()) {
      if (!active.has(id) || entry.live !== active.get(id)) {
        entry.stop();
        stateRef.current.delete(id);
      }
      if (!active.has(id)) {
        cursorsRef.current.delete(id);
      }
    }

    for (const run of runs) {
      if (stateRef.current.has(run.id)) continue;
      const runID = run.id;
      const live = pollEvents(run);
      let stopped = false;
      let cursor = cursorsRef.current.get(runID) || 0;
      let timer;
      const controller = new AbortController();
      const entry = {
        live,
        stop: () => { stopped = true; window.clearTimeout(timer); controller.abort(); },
      };
      stateRef.current.set(runID, entry);

      async function poll() {
        let retry = false;
        try {
          let more = true;
          while (more && !stopped) {
            const page = await api(`/api/v1/runs/${encodeURIComponent(runID)}/events?after=${cursor}`, { signal: controller.signal });
            if (stopped) return;
            cursor = page.cursor;
            cursorsRef.current.set(runID, cursor);
            setByRun(previous => {
              const prior = previous[runID] || { events: [], error: "", loaded: false };
              return {
                ...previous,
                [runID]: { events: [...prior.events, ...page.events], error: "", loaded: true },
              };
            });
            more = page.events.length === eventPage;
          }
        } catch (failure) {
          if (stopped || failure?.name === "AbortError") return;
          if (failure instanceof SignedOutError) {
            onSignedOutRef.current?.();
            return;
          }
          retry = true;
          setByRun(previous => {
            const prior = previous[runID] || { events: [], error: "", loaded: false };
            return { ...previous, [runID]: { ...prior, error: failure.message } };
          });
        }
        if (!stopped && (retry || live)) timer = window.setTimeout(poll, pollMillis);
      }
      poll();
    }
  }, [runsKey]);

  useEffect(() => () => {
    for (const entry of stateRef.current.values()) entry.stop();
    stateRef.current.clear();
  }, []);

  const eventsByRun = {};
  let error = "";
  let loaded = runs.length > 0;
  for (const run of runs) {
    const snap = byRun[run.id];
    eventsByRun[run.id] = snap?.events || [];
    if (snap?.error) error = snap.error;
    if (!snap?.loaded) loaded = false;
  }
  return { eventsByRun, error, loaded };
}

const stepIcons = {
  succeeded: [Check, "text-success"],
  approved: [Check, "text-success"],
  answered: [Reply, "text-info"],
  revised: [RotateCcw, "text-warning"],
  held: [CircleAlert, "text-warning"],
  waiting: [CirclePause, "text-warning"],
  running: [LoaderCircle, "text-info state-working"],
  failed: [CircleAlert, "text-danger"],
  denied: [X, "text-danger"],
  timed_out: [CircleAlert, "text-danger"],
  cancelled: [Minus, "text-muted-foreground"],
  skipped: [Minus, "text-faint"],
  pending: [CircleDashed, "text-faint"],
  unknown: [Minus, "text-faint"],
};

const stateWords = { succeeded: t("Успешно"), approved: t("Утверждён"), answered: t("Отвечено"), revised: t("На доработку"), held: t("Удержан"), waiting: t("Ожидает"), running: t("Выполняется"), failed: t("Ошибка"), denied: t("Отклонён"), timed_out: t("Истекло время"), cancelled: t("Отменён"), skipped: t("Пропущен"), pending: t("Ожидание"), unknown: "" };

const runStatusWords = { running: t("выполняется"), succeeded: t("успешно"), failed: t("ошибка"), waiting: t("ожидает"), held: t("удержан"), approved: t("утверждён"), answered: t("отвечено"), revised: t("на доработку"), pending: t("ожидание"), skipped: t("пропущен") };

function stepStatusText(step, now, fallbackToWord = false) {
  if (step.state === "approved") return t("Утверждён");
  if (step.state === "answered") return t("Отвечено");
  if (step.state === "denied") return t("Отклонён");
  if (step.state === "held") return t("Удержан");
  if (step.state === "waiting") return t("Ожидает");
  if (step.state === "pending") return t("Ожидание");
  if (step.state === "skipped") return step.outcome === "resumed" ? t("Возобновлён") : t("Пропущен");
  if (step.state === "timed_out") return stepTime(step, now) || t("Истекло время");
  if (step.state === "cancelled") return stepTime(step, now) || t("Отменён");
  const timed = stepTime(step, now);
  return timed || (fallbackToWord ? stateWords[step.state] || "" : "");
}

// Pipeline draws the pipeline's steps left to right, joined in the order they
// run. Each node shows how far the latest attempt got. Choosing one opens its
// output below.
function Pipeline({ nodes, onChoose, now = Date.now(), compact = false, ariaLabel = t("Пайплайн") }) {
  return <section className={compact ? "pipeline pipeline-compact" : "pipeline"} aria-label={ariaLabel}>
    <ol>{nodes.map((step, index) => {
      const [Icon, tone] = stepIcons[step.state] || stepIcons.unknown;
      const empty = !onChoose || (!step.output && !step.error);
      const meta = stepStatusText(step, now, true);
      return <li key={step.name} data-state={step.state}>
        {index > 0 && <span className="pipeline-edge" aria-hidden="true" />}
        <button type="button" className="pipeline-node" disabled={empty} onClick={onChoose ? () => onChoose(step.name) : undefined} aria-label={`${step.name}: ${stateWords[step.state] || step.state}`}>
          <Icon className={`size-4 shrink-0 ${tone}`} aria-hidden="true" />
          <span className="pipeline-name">{step.name}</span>
          <span className="pipeline-meta">{meta}</span>
          {!compact && <AgentBadges agents={step.agents} step={step.name} compact className="pipeline-agents" />}
        </button>
      </li>;
    })}</ol>
  </section>;
}

// The output pane follows new lines while the reader is at its end.
function StepOutput({ text }) {
  const pane = useRef(null);
  const following = useRef(true);
  useLayoutEffect(() => {
    if (pane.current && following.current) pane.current.scrollTop = pane.current.scrollHeight;
  }, [text]);
  const scrolled = () => {
    const node = pane.current;
    following.current = node.scrollHeight - node.scrollTop - node.clientHeight < 24;
  };
  return <pre ref={pane} className="step-output" onScroll={scrolled}>{text}</pre>;
}

// WorkspaceRestore tucks behind-the-scenes checkpoint restore (resumed checkout)
// output into a collapsed detail/note below the approved gate, only
// auto-expanding if the restore itself fails.
function WorkspaceRestore({ restore, now }) {
  const failed = restore.state === "failed" || restore.state === "timed_out";
  const running = restore.state === "running";
  const [open, setOpen] = useState(failed);
  useEffect(() => { if (failed) setOpen(true); }, [failed]);
  const hasOutput = Boolean(restore.output || restore.error);
  const duration = stepTime(restore, now);
  const label = failed
    ? (restore.runner ? t("Не удалось восстановить рабочую копию на {runner}", { runner: restore.runner }) : t("Не удалось восстановить рабочую копию"))
    : running
      ? (restore.runner ? t("Восстановление рабочей копии на {runner}", { runner: restore.runner }) : t("Восстановление рабочей копии"))
      : (restore.runner ? t("Рабочая копия восстановлена на {runner}", { runner: restore.runner }) : t("Рабочая копия восстановлена"));
  const [Icon, tone] = failed
    ? [CircleAlert, "text-danger"]
    : running
      ? [LoaderCircle, "text-info state-working"]
      : [Check, "text-muted-foreground"];

  if (!hasOutput) {
    return <div className="step-restore step-restore-note" data-state={restore.state}>
      <Icon className={`size-3.5 shrink-0 ${tone}`} aria-hidden="true" />
      <span className="step-restore-label">{label}</span>
      {duration && <span className="step-restore-time">{duration}</span>}
    </div>;
  }

  return <details className="step-restore" data-state={restore.state} open={open}>
    <summary className="step-restore-summary" onClick={event => { event.preventDefault(); setOpen(value => !value); }}>
      <ChevronRight className="step-restore-chevron size-3.5 shrink-0" aria-hidden="true" />
      <Icon className={`size-3.5 shrink-0 ${tone}`} aria-hidden="true" />
      <span className="step-restore-label">{label}</span>
      {restore.error && <span className="step-restore-error">{restore.error}</span>}
      {duration && <span className="step-restore-time">{duration}</span>}
    </summary>
    {open && <StepOutput text={restore.output || restore.error} />}
  </details>;
}

function StepOutputSkeleton() {
  return <div className="step-output-skeleton" role="status" aria-busy="true">
    <span className="sr-only">{t("Загрузка вывода шага")}</span>
    <span className="skeleton skeleton-code-line" style={{ width: "68%" }} aria-hidden="true" />
    <span className="skeleton skeleton-code-line" style={{ width: "84%" }} aria-hidden="true" />
    <span className="skeleton skeleton-code-line" style={{ width: "52%" }} aria-hidden="true" />
  </div>;
}

const stepSkeletonWidths = ["78px", "96px", "68px", "88px", "74px"];

function StepListSkeleton({ count = 3, standalone = true }) {
  const rows = Array.from({ length: count }, (_, index) => (
    <div key={index} className="skeleton-step-row" aria-hidden="true">
      <span className="skeleton skeleton-dot" />
      <span className="skeleton skeleton-title" style={{ width: stepSkeletonWidths[index % stepSkeletonWidths.length] }} />
      <span />
      <span className="skeleton skeleton-meta" style={{ width: "44px" }} />
      <span className="skeleton skeleton-dot" />
    </div>
  ));
  if (!standalone) return <div className="steps" aria-hidden="true">{rows}</div>;
  return <div className="steps steps-skeleton" role="status" aria-busy="true">
    <span className="sr-only">{t("Загрузка шагов")}</span>
    {rows}
  </div>;
}

function JobDetailSkeleton() {
  return <div className="page-skeleton job-skeleton" role="status" aria-busy="true">
    <span className="sr-only">{t("Загрузка задачи")}</span>
    <div className="job-head" aria-hidden="true">
      <div className="job-head-title">
        <span className="skeleton skeleton-page-title" style={{ width: "320px", maxWidth: "70%" }} />
        <span className="skeleton skeleton-meta" style={{ width: "160px" }} />
      </div>
      <div className="job-actions">
        <span className="skeleton skeleton-pill" style={{ width: "78px" }} />
        <span className="skeleton skeleton-button-sm" style={{ width: "84px" }} />
      </div>
    </div>
    <dl className="job-facts" aria-hidden="true">
      {[["48px", "88px"], ["68px", "124px"], ["44px", "72px"], ["72px", "96px"], ["64px", "76px"], ["52px", "82px"]].map(([dtWidth, ddWidth], index) => (
        <div key={index}>
          <dt><span className="skeleton skeleton-meta" style={{ width: dtWidth }} /></dt>
          <dd><span className="skeleton skeleton-title" style={{ width: ddWidth }} /></dd>
        </div>
      ))}
    </dl>
    <div className="run" aria-hidden="true">
      <div className="run-head">
        <span className="skeleton skeleton-heading" style={{ width: "84px" }} />
        <span className="skeleton skeleton-meta" style={{ width: "128px" }} />
        <span className="skeleton skeleton-meta" style={{ width: "54px" }} />
      </div>
      <div className="pipeline">
        <div className="skeleton-pipeline-nodes">
          {[0, 1, 2, 3].map(stepIndex => <Fragment key={stepIndex}>
            {stepIndex > 0 && <span className="pipeline-edge" />}
            <div className="skeleton-pipeline-node">
              <span className="skeleton skeleton-title" style={{ width: stepIndex % 2 === 0 ? "68px" : "84px" }} />
              <span className="skeleton skeleton-meta" style={{ width: "52px" }} />
            </div>
          </Fragment>)}
        </div>
      </div>
      <StepListSkeleton count={4} standalone={false} />
    </div>
  </div>;
}

function Step({ step, chosen, now, eventsLoaded = true }) {
  const [Icon, tone] = stepIcons[step.state] || stepIcons.unknown;
  const empty = !step.output && !step.error;
  const [open, setOpen] = useState(step.state === "failed" || step.state === "running");
  const item = useRef(null);
  useEffect(() => { if (step.state === "failed" || step.state === "running") setOpen(true); }, [step.state]);
  useEffect(() => {
    if (!chosen) return;
    setOpen(true);
    item.current?.scrollIntoView?.({ block: "nearest", behavior: "smooth" });
  }, [chosen]);
  const gateNote = gateDecisionNote(step);
  const loadingOutput = open && empty && !eventsLoaded && (step.state === "running" || step.state === "failed");
  return <li ref={item} className="step" data-state={step.state}>
    <button type="button" className="step-row" aria-expanded={open} disabled={empty} onClick={() => setOpen(value => !value)}>
      <Icon className={`size-4 shrink-0 ${tone}`} aria-hidden="true" />
      <span className="step-name">{step.name}</span>
      {step.error
        ? <span className="step-error">{step.error}</span>
        : gateNote
          ? <span className="step-note" title={gateNote}>{gateNote}</span>
          : <span className="step-error" />}
      <span className="step-spend" title={spendTitle(step.cost_unknown)}>{spend(step)}</span>
      <span className="step-time">{stepStatusText(step, now, false)}</span>
      <ChevronRight className="step-chevron size-4" aria-hidden="true" />
    </button>
    {open && !empty && <StepOutput text={step.output || step.error} />}
    {loadingOutput && <StepOutputSkeleton />}
    {step.restore && <WorkspaceRestore restore={step.restore} now={now} />}
  </li>;
}

// When the merge gate holds a pull request for human review (needs_review), the
// merge step exited 0 by leaving the PR open rather than merging it. Marking
// that step as held avoids showing a misleading green checkmark on merge while
// keeping auto-merging PRs waiting on CI (waiting_for_ci) unheld.
function markHeldMerge(list, held) {
  if (!held) return list;
  return list.map(step => step.name === "merge" && step.state === "succeeded" ? { ...step, state: "held" } : step);
}

function Run({ runs, number, presetSteps, waitingFor, waitingForLabels = [], held = false, ticket = null, entries = [], isLatest = false, nextExecutionStartedAt = "", onSignedOut }) {
  const { eventsByRun, error, loaded } = useRunsEvents(runs, onSignedOut);
  const stitched = stitchExecution(runs, eventsByRun, { ticket, entries, isLatest, nextExecutionStartedAt });
  const list = markHeldMerge(stitched.list, held);
  const firstRun = runs[0];
  const lastRun = runs[runs.length - 1];
  const now = useNow(stitched.status === "running");
  const current = stitched.status === "running" ? list.find(step => step.state === "running") : null;
  const action = current ? latestAction(current.output) : "";
  const nodes = presetSteps ? markHeldMerge(pipeline(presetSteps, list, stitched.status), held) : [];
  const allStages = runs.flatMap(run => run.stages || []);
  const duration = executionDuration(runs, now);
  const patchRun = [...runs].reverse().find(run => run.patch);
  const statusText = stitched.status === "queued"
    ? waitingForRunner(waitingFor, waitingForLabels)
    : stitched.status === "denied"
      ? t("отклонён")
      : stitched.status === "timed_out"
        ? t("истекло время")
        : stitched.status === "cancelled"
          ? t("отменён")
          : lastRun.runner
            ? t("{status} на {runner}", { status: runStatusWords[stitched.status] || stitched.status.replaceAll("_", " "), runner: lastRun.runner })
            : t("{status} на раннере", { status: runStatusWords[stitched.status] || stitched.status.replaceAll("_", " ") });
  // chosen counts each choice, so choosing the same step twice still opens it.
  const [chosen, setChosen] = useState({ name: "", times: 0 });
  const choose = name => setChosen(previous => ({ name, times: previous.times + 1 }));
  return <section className="run" aria-label={t("Попытка {number}", { number })}>
    <div className="run-head">
      <h2>{t("Попытка {number}", { number })}</h2>
      <span>{statusText}</span>
      {firstRun.resume_from_step && <span>{t("возобновлена с {step}", { step: firstRun.resume_from_step })}</span>}
      {duration && <span>{duration}</span>}
      {runSpend(allStages) && <span title={spendTitle(allStages.some(stage => stage.cost_unknown))}>{runSpend(allStages)}</span>}
    </div>
    {patchRun && <p className="run-patch">
      <a href={`/api/v1/runs/${encodeURIComponent(patchRun.id)}/patch`} download><Download className="size-3.5" aria-hidden="true" />{t("Скачать изменения как патч")}</a>
      <span>{tx("Эта попытка не смогла отправить изменения. Примените их командой {command}.", { command: <code>git am</code> })}</span>
    </p>}
    {current
      ? <p className="run-now" aria-live="polite"><span className="run-now-step">{current.name}</span>{action || t("Работает")}</p>
      : stitched.activeRestore && <p className="run-now" aria-live="polite"><span className="run-now-step">restore</span>{t("Восстановление рабочей копии")}</p>}
    {error && <ErrorBanner message={error} />}
    {nodes.length > 0 && <Pipeline nodes={nodes} onChoose={choose} now={now} />}
    {stitched.orphanRestores?.map(restore => <WorkspaceRestore key={restore.run_id} restore={restore} now={now} />)}
    {list.length > 0
      ? <ol className="steps">{list.map(step => <Step key={step.name} step={step} chosen={chosen.name === step.name ? chosen.times : 0} now={now} eventsLoaded={loaded} />)}</ol>
      : (!loaded && stitched.status !== "queued")
        ? (!error && <StepListSkeleton count={Math.max(2, Math.min(presetSteps?.length || 3, 5))} />)
        : <p className="page-note">{noStepsNote(stitched.status, loaded)}</p>}
  </section>;
}

// Linked shows text with its web links made into links.
function Linked({ text }) {
  return linkParts(text).map((part, index) => part.href
    ? <a key={index} href={part.href} target="_blank" rel="noreferrer">{part.href}</a>
    : <Fragment key={index}>{part.text}</Fragment>);
}

function History({ entries }) {
  const shown = entries.filter(entry => entry.kind !== "request");
  if (!shown.length) return null;
  return <section className="panel history" aria-labelledby="job-history">
    <h2 id="job-history" className="label">{t("История")}</h2>
    <ol>{shown.map(entry => <li key={entry.id}>
      <div className="history-meta"><strong>{entry.author}</strong><time dateTime={entry.created_at}>{relativeTime(entry.created_at)}</time></div>
      <p>{entry.body}</p>
    </li>)}</ol>
  </section>;
}

// resumableStep returns the failed step name when a failed job's latest run
// failed past checkout and persisted a workspace checkpoint.
export function resumableStep(state, latestRun, presetSteps = []) {
  if (state !== "failed" || !latestRun || !latestRun.checkpoint) return "";
  const stages = latestRun.stages || [];
  const step = latestRun.failed_step || stages.find(stage => stage.state === "failed" || stage.state === "timed_out")?.name || "";
  if (!step || step === "checkout") return "";
  const ordered = presetSteps.length
    ? presetSteps.map(entry => typeof entry === "string" ? entry : entry.name)
    : stages.map(stage => stage.name);
  if (ordered.length > 0) {
    const index = ordered.indexOf(step);
    const checkoutIndex = ordered.indexOf("checkout");
    if (index <= 0) return "";
    if (checkoutIndex >= 0 && index <= checkoutIndex) return "";
  }
  return step;
}

// specificationStep returns "spec" when a resumable failed job ran its spec
// step (requirements and BDD scenarios) before the step that failed, so the
// person can regenerate both instead of retrying the failed step.
export const SPEC_STEP = "spec";
export function specificationStep(state, latestRun, presetSteps = []) {
  const failed = resumableStep(state, latestRun, presetSteps);
  if (!failed || failed === SPEC_STEP) return "";
  const ordered = presetSteps.map(entry => typeof entry === "string" ? entry : entry.name);
  const specIndex = ordered.indexOf(SPEC_STEP);
  const failedIndex = ordered.indexOf(failed);
  const checkoutIndex = ordered.indexOf("checkout");
  if (specIndex < 0 || failedIndex < 0 || specIndex >= failedIndex || specIndex <= checkoutIndex) return "";
  return SPEC_STEP;
}

// RunAgain starts the pipeline again from its first step, or resumes from a
// failed step (or from the spec step) when a saved checkpoint is available.
function RunAgain({ ticketID, fromStep = "", specStep = "", onDone, onSignedOut }) {
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  async function rerun(step = "", kind = step ? "resume" : "full") {
    setBusy(kind);
    setError("");
    try {
      const options = step ? { method: "POST", body: { from_step: step } } : { method: "POST" };
      await api(`/api/v1/tickets/${encodeURIComponent(ticketID)}/rerun`, options);
      await onDone?.();
    } catch (failure) {
      if (failure instanceof SignedOutError) {
        onSignedOut?.();
        return;
      }
      setError(failure.message);
    } finally {
      setBusy("");
    }
  }
  return <div className="run-again">
    <div className="run-again-buttons">
      {fromStep && <Button variant="default" size="sm" onClick={() => rerun(fromStep)} disabled={Boolean(busy)} aria-busy={busy === "resume" || undefined}>
        {busy === "resume" ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Play className="size-3.5" aria-hidden="true" />}
        {busy === "resume" ? t("Запуск") : t("Повторить с {step}", { step: fromStep })}
      </Button>}
      {specStep && <Button variant="outline" size="sm" onClick={() => rerun(specStep, "spec")} disabled={Boolean(busy)} aria-busy={busy === "spec" || undefined}>
        {busy === "spec" ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <FileText className="size-3.5" aria-hidden="true" />}
        {busy === "spec" ? t("Запуск") : t("Сформировать требования и BDD заново")}
      </Button>}
      <Button variant="outline" size="sm" onClick={() => rerun("")} disabled={Boolean(busy)} aria-busy={busy === "full" || undefined}>
        {busy === "full" ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <RotateCcw className="size-3.5" aria-hidden="true" />}
        {busy === "full" ? t("Запуск") : t("Запустить снова")}
      </Button>
    </div>
    {error && <p className="form-error" role="alert">{error}</p>}
  </div>;
}

// StartJob starts a new job, so a runner takes it.
function StartJob({ ticketID, onDone, onSignedOut }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function start() {
    setBusy(true);
    setError("");
    try {
      await api(`/api/v1/tickets/${encodeURIComponent(ticketID)}/start`, { method: "POST" });
      await onDone?.();
    } catch (failure) {
      if (failure instanceof SignedOutError) {
        onSignedOut?.();
        return;
      }
      setError(failure.message);
    } finally {
      setBusy(false);
    }
  }
  return <div className="start-job">
    <Button size="sm" onClick={start} disabled={busy} aria-busy={busy || undefined}>
      {busy ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Play className="size-3.5" aria-hidden="true" />}
      {busy ? t("Запуск") : t("Запустить")}
    </Button>
    {error && <p className="form-error" role="alert">{error}</p>}
  </div>;
}

// PromptEditor edits a new job's prompt. The first line is the job's title.
function PromptEditor({ ticketID, prompt, onDone, onSignedOut }) {
  const [text, setText] = useState(prompt);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [saved, setSaved] = useState(false);
  useEffect(() => { setText(prompt); }, [prompt]);
  const changed = text.trim() !== prompt.trim();
  async function save(event) {
    event.preventDefault();
    if (!changed || !text.trim()) return;
    setBusy(true);
    setError("");
    setSaved(false);
    try {
      await api(`/api/v1/tickets/${encodeURIComponent(ticketID)}`, { method: "PATCH", body: { prompt: text } });
      setSaved(true);
      await onDone?.();
    } catch (failure) {
      if (failure instanceof SignedOutError) {
        onSignedOut?.();
        return;
      }
      setError(failure.message);
    } finally {
      setBusy(false);
    }
  }
  return <form className="panel prompt-editor" onSubmit={save} aria-labelledby="job-prompt-edit">
    <label id="job-prompt-edit" className="label" htmlFor="job-prompt-text">{t("Промпт")}</label>
    <textarea
      id="job-prompt-text"
      className="field-control new-job-prompt"
      rows={8}
      value={text}
      onChange={event => { setText(event.target.value); setSaved(false); }}
      onKeyDown={event => { if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) save(event); }}
      disabled={busy}
    />
    <div className="prompt-editor-actions">
      <Button type="submit" variant="outline" size="sm" disabled={busy || !changed || !text.trim()} aria-busy={busy || undefined}>
        {busy ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Check className="size-3.5" aria-hidden="true" />}
        {busy ? t("Сохранение") : t("Сохранить")}
      </Button>
      <span className="field-hint" role="status">{saved && !changed ? t("Сохранено") : t("Промпт можно менять, пока задача не запущена. Первая строка — заголовок.")}</span>
    </div>
    {error && <p className="form-error" role="alert">{error}</p>}
  </form>;
}

// CancelJob stops an active or needs_review job.
function CancelJob({ ticketID, onDone, onSignedOut }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function cancel() {
    setBusy(true);
    setError("");
    try {
      await api(`/api/v1/tickets/${encodeURIComponent(ticketID)}/cancel`, { method: "POST" });
      await onDone?.();
    } catch (failure) {
      if (failure instanceof SignedOutError) {
        onSignedOut?.();
        return;
      }
      setError(failure.message);
    } finally {
      setBusy(false);
    }
  }
  return <div className="cancel-job">
    <Button variant="outline" size="sm" className="text-danger" onClick={cancel} disabled={busy} aria-busy={busy || undefined}>
      {busy ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Ban className="size-3.5" aria-hidden="true" />}
      {busy ? t("Отмена@progress") : t("Отменить")}
    </Button>
    {error && <p className="form-error" role="alert">{error}</p>}
  </div>;
}

// DeleteJob permanently removes an ended or needs_review job after inline
// confirmation, then returns to the jobs list.
function DeleteJob({ ticketID, onSignedOut }) {
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  async function remove() {
    setBusy(true);
    setError("");
    try {
      await api(`/api/v1/tickets/${encodeURIComponent(ticketID)}`, { method: "DELETE" });
      window.location.hash = "#/jobs";
    } catch (failure) {
      if (failure instanceof SignedOutError) {
        onSignedOut?.();
        return;
      }
      setError(failure.message);
      setConfirming(false);
    } finally {
      setBusy(false);
    }
  }
  return <div className="delete-job">
    {confirming
      ? <div className="delete-job-confirm">
        <Button type="button" variant="destructive" size="sm" onClick={remove} disabled={busy} aria-busy={busy || undefined}>
          {busy && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
          {busy ? t("Удаление") : t("Подтвердить удаление")}
        </Button>
        <Button type="button" variant="outline" size="sm" onClick={() => setConfirming(false)} disabled={busy}>{t("Отмена")}</Button>
      </div>
      : <Button type="button" variant="outline" size="sm" className="text-danger" onClick={() => { setError(""); setConfirming(true); }}><Trash2 className="size-3.5" aria-hidden="true" />{t("Удалить")}</Button>}
    {error && <p className="form-error" role="alert">{error}</p>}
  </div>;
}

const timedOut = t("Истекло время");

// formatCountdown formats the remaining time until a gate timeout expires.
export function formatCountdown(value, now = Date.now()) {
  const time = Date.parse(value);
  if (!Number.isFinite(time)) return "";
  const remaining = time - now;
  if (remaining <= 0) return timedOut;
  const seconds = Math.ceil(remaining / 1000);
  if (seconds < 60) return t("{seconds} с", { seconds });
  const minutes = Math.floor(seconds / 60);
  if (minutes < 60) return t("{minutes} мин {seconds} с", { minutes, seconds: seconds % 60 });
  const hours = Math.floor(minutes / 60);
  if (hours < 24) return t("{hours} ч {minutes} мин", { hours, minutes: minutes % 60 });
  const days = Math.floor(hours / 24);
  const remHours = hours % 24;
  return remHours ? t("{days} д {hours} ч", { days, hours: remHours }) : t("{days} д", { days });
}

// GatePanel shows a waiting job's approval gate, its details in a safe
// scrollable <pre> block, wait/timeout timing, and Approve/Deny controls. A
// gate that asks questions takes a required answer to each and sends them
// back with Answer.
function GatePanel({ ticket, canRun, reviseStep = "", onDone, onSignedOut }) {
  const gate = ticket.gate || {};
  const questions = gateQuestions(gate);
  const now = useNow(Boolean(gate.waiting_since || gate.timeout_at));
  const [answers, setAnswers] = useState({});
  const [touched, setTouched] = useState({});
  const [busy, setBusy] = useState("");
  const [error, setError] = useState("");
  const [comment, setComment] = useState("");
  const commented = comment.trim() !== "";
  const body = gateAnswers(questions, answers);
  const unanswered = questions.filter(item => !(answers[item.id] || "").trim()).length;

  async function send(action, options) {
    setBusy(action);
    setError("");
    try {
      await api(`/api/v1/tickets/${encodeURIComponent(ticket.id)}/${action}`, options);
      await onDone?.();
    } catch (failure) {
      if (failure instanceof SignedOutError) {
        onSignedOut?.();
        return;
      }
      setError(failure.message);
    } finally {
      setBusy("");
    }
  }

  function answer(event) {
    event.preventDefault();
    if (!body) {
      setTouched(Object.fromEntries(questions.map(item => [item.id, true])));
      return;
    }
    send("answer", { method: "POST", body: commented ? { ...body, comment } : body });
  }

  function revise(event) {
    event.preventDefault();
    if (!commented) return;
    send("revise", { method: "POST", body: { notes: comment } });
  }

  const setAnswer = (id, value) => setAnswers(current => ({ ...current, [id]: value }));
  const countdown = gate.timeout_at ? formatCountdown(gate.timeout_at, now) : "";
  const asking = canRun && questions.length > 0;
  return <section className="panel gate-panel" aria-labelledby="job-gate">
    <div className="gate-panel-head">
      <div className="gate-panel-title">
        <h2 id="job-gate" className="label"><CirclePause className="size-3.5" aria-hidden="true" />Gate</h2>
        {gate.step && <code className="gate-panel-step">{gate.step}</code>}
      </div>
      {(gate.waiting_since || countdown) && <div className="gate-panel-timing">
        {gate.waiting_since && <span>{tx("На паузе с {time}", { time: <time dateTime={gate.waiting_since}>{relativeTime(gate.waiting_since, now)}</time> })}</span>}
        {countdown && <span className="gate-panel-timeout">{countdown === timedOut ? timedOut : tx("Истечёт через {time}", { time: <time dateTime={gate.timeout_at}>{countdown}</time> })}</span>}
      </div>}
    </div>
    {gate.message && <p className="prose gate-panel-message">{gate.message}</p>}
    {gate.details && <pre className="gate-details">{gate.details}</pre>}
    {questions.length > 0 && <form id="gate-answers" className="gate-questions" aria-labelledby="gate-questions-title" onSubmit={answer} noValidate>
      <div className="gate-questions-head">
        <h3 id="gate-questions-title" className="gate-questions-title"><MessageCircleQuestionMark className="size-3.5" aria-hidden="true" />{t("Вопросы")} <span className="gate-questions-count">{questions.length}</span></h3>
        {canRun && <p className="gate-questions-note">{t("Ответы вернутся на шаг, который задал вопросы, вместе с промптом задачи и прежними ответами. Затем задача снова дойдёт до этого gate с обновлёнными требованиями.")}</p>}
      </div>
      <ol className="gate-question-list">
        {questions.map((item, index) => {
          const field = `gate-answer-${index}`;
          const value = answers[item.id] || "";
          const missing = canRun && touched[item.id] && !value.trim();
          return <li key={item.id} className="gate-question">
            <p id={`${field}-question`} className="gate-question-text"><code className="gate-question-id">{item.id}</code><span>{item.question}</span></p>
            {item.options.length > 0 && <div className="gate-question-options" role="group" aria-label={t("Варианты ответа на {id}", { id: item.id })}>
              {item.options.map(option => <button
                key={option}
                type="button"
                className="gate-option"
                aria-pressed={value.trim() === option}
                onClick={() => setAnswer(item.id, option)}
                disabled={!canRun || Boolean(busy)}
              >{option}</button>)}
            </div>}
            {canRun && <div className="gate-answer">
              <label className="field-label" htmlFor={field}>{t("Ответ")}<span className="sr-only"> {t("на {id}", { id: item.id })}</span></label>
              <textarea
                id={field}
                className="field-control gate-answer-input"
                rows={2}
                value={value}
                onChange={event => setAnswer(item.id, event.target.value)}
                onBlur={() => setTouched(current => ({ ...current, [item.id]: true }))}
                required
                aria-required="true"
                aria-invalid={missing || undefined}
                aria-describedby={missing ? `${field}-question ${field}-error` : `${field}-question`}
                disabled={Boolean(busy)}
              />
              {missing && <p id={`${field}-error`} className="form-error gate-answer-error">{t("Напишите ответ на {id}.", { id: item.id })}</p>}
            </div>}
          </li>;
        })}
      </ol>
    </form>}
    {canRun && <div className="gate-comment">
      <label className="field-label" htmlFor="gate-comment">{t("Комментарий")}</label>
      <textarea
        id="gate-comment"
        className="field-control gate-answer-input"
        rows={3}
        value={comment}
        onChange={event => setComment(event.target.value)}
        aria-describedby="gate-comment-hint"
        placeholder={t("Например: в сценарии ошибки нужен код 400; добавьте сценарий для пустого запроса.")}
        disabled={Boolean(busy)}
      />
      <p id="gate-comment-hint" className="field-hint">
        {reviseStep
          ? tx("Сохраняется в журнале задачи при любом решении. Обязателен, чтобы отклонить или вернуть на доработку: замечания уйдут на шаг {step} вместе с промптом и всей перепиской, затем задача снова дойдёт до этого gate.", { step: <code>{reviseStep}</code> })
          : t("Сохраняется в журнале задачи при любом решении. Обязателен, чтобы отклонить.")}
      </p>
    </div>}
    {canRun && <div className="gate-panel-controls">
      <div className="gate-panel-buttons">
        {asking && <Button type="button" variant="default" size="sm" onClick={answer} disabled={Boolean(busy) || !body} aria-busy={busy === "answer" || undefined} aria-describedby="gate-answers-status">
          {busy === "answer" ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Reply className="size-3.5" aria-hidden="true" />}
          {busy === "answer" ? t("Отправка") : t("Ответить")}
        </Button>}
        <Button type="button" variant={asking ? "outline" : "default"} size="sm" onClick={() => send("approve", commented ? { method: "POST", body: { reason: comment } } : { method: "POST" })} disabled={Boolean(busy)} aria-busy={busy === "approve" || undefined}>
          {busy === "approve" ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <Check className="size-3.5" aria-hidden="true" />}
          {busy === "approve" ? t("Утверждение") : t("Утвердить")}
        </Button>
        {reviseStep && <Button type="button" variant="outline" size="sm" onClick={revise} disabled={Boolean(busy) || !commented} aria-busy={busy === "revise" || undefined} title={commented ? undefined : t("Сначала напишите комментарий")}>
          {busy === "revise" ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <RotateCcw className="size-3.5" aria-hidden="true" />}
          {busy === "revise" ? t("Отправка") : t("Вернуть на доработку")}
        </Button>}
        <Button type="button" variant="destructive" size="sm" onClick={() => send("deny", { method: "POST", body: { reason: comment } })} disabled={Boolean(busy) || !commented} aria-busy={busy === "deny" || undefined} title={commented ? undefined : t("Сначала напишите комментарий")}>
          {busy === "deny" ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <X className="size-3.5" aria-hidden="true" />}
          {busy === "deny" ? t("Отклонение") : t("Отклонить")}
        </Button>
      </div>
      {asking && <p id="gate-answers-status" className="field-hint gate-panel-hint" aria-live="polite">
        {unanswered > 0
          ? t("Осталось ответить: {count} из {total}. «Утвердить» продолжит задачу без ответов, с допущениями, которые сделал агент.", { count: unanswered, total: questions.length })
          : t("«Утвердить» продолжит задачу без ответов, с допущениями, которые сделал агент.")}
      </p>}
    </div>}
    {error && <p className="form-error" role="alert">{error}</p>}
  </section>;
}

// MergeGatePanel shows the merge gate's decision, risk badge, and explanation
// when the ticket carries a persisted merge-gate verdict.
function MergeGatePanel({ ticket }) {
  const gate = mergeGate(ticket);
  if (!gate) return null;
  const approved = gate.decision?.value === "approve";
  const DecisionIcon = approved ? ShieldCheck : ShieldAlert;
  return <section className="panel merge-gate" data-decision={gate.decision?.value || undefined} data-risk={gate.risk?.level || undefined} aria-labelledby="job-merge-gate">
    <div className="merge-gate-head">
      <h2 id="job-merge-gate" className="label">Merge gate</h2>
      <div className="merge-gate-verdict">
        {gate.decision && <span className={`merge-gate-decision${approved ? " merge-gate-decision-approved" : " merge-gate-decision-review"}`}>
          <DecisionIcon className="size-3.5" aria-hidden="true" />
          <span>{gate.decision.label}</span>
        </span>}
        <RiskBadge ticket={ticket} />
      </div>
    </div>
    {gate.reason && <p className="prose merge-gate-reason"><Linked text={gate.reason} /></p>}
  </section>;
}

// ChainedPipelines renders direct downstream child jobs connected directly
// below the parent pipeline, showing each child's pipeline, live state, runner,
// inline step pipeline nodes, concise summary or gate prompt, and a link to
// open the full child job page.
function ChainedPipelines({ children = [], parentTitle = "" }) {
  if (!children.length) return null;
  return <section className="chained-pipelines" aria-labelledby="job-chained">
    <div className="chained-connector" aria-hidden="true" />
    <h2 id="job-chained" className="label chained-heading"><Zap className="size-3.5" aria-hidden="true" />{t("Связанные пайплайны")}</h2>
    <ol className="chained-list">{children.map(child => {
      const childState = stateLabels[child.state] ? child.state : jobState(child);
      const childPipeline = child.pipeline || child.preset;
      const childSteps = Array.isArray(child.steps) ? child.steps : [];
      const originLabel = child.trigger_origin === "on_merge"
        ? t("после merge")
        : child.trigger_origin
          ? tx("из {origin}", { origin: <code>{child.trigger_origin}</code> })
          : null;
      const waitingAtGate = childState === "waiting";
      const distinctTitle = child.title && child.title !== parentTitle ? child.title : "";
      return <li key={child.id} className="chained-card" data-state={childState}>
        <div className="chained-card-head">
          <div className="chained-card-meta">
            {childPipeline && <span className="preset-badge">{childPipeline}</span>}
            <State value={childState} />
            {originLabel && <span className="chained-origin">{originLabel}</span>}
            {child.runner && <span className="chained-runner">{t("на {runner}", { runner: child.runner })}</span>}
          </div>
          <a className="chained-job-link" href={jobHref(child.id)} title={child.title || child.id}>
            <span>{t("Открыть задачу")}</span>
            <ArrowUpRight className="size-3.5" aria-hidden="true" />
          </a>
        </div>
        {distinctTitle && <p className="chained-title">{distinctTitle}</p>}
        {childSteps.length > 0 && <Pipeline nodes={childSteps} compact ariaLabel={t("Пайплайн {name}", { name: childPipeline || child.id })} />}
        {waitingAtGate && <div className="chained-gate">
          <CirclePause className="size-3.5 shrink-0 text-warning" aria-hidden="true" />
          <span className="chained-gate-text">
            {child.gate_step && <>{tx("Ожидает на {step}", { step: <code>{child.gate_step}</code> })}{child.gate_message ? " — " : ""}</>}
            {child.gate_message || (!child.gate_step ? t("Ожидает утверждения") : "")}
          </span>
          <a className="chained-gate-link" href={jobHref(child.id)}>{t("Перейти к gate")}</a>
        </div>}
        {!waitingAtGate && child.summary && <p className={`chained-summary${childState === "failed" ? " chained-summary-failed" : ""}`}>{child.summary}</p>}
      </li>;
    })}</ol>
  </section>;
}

// CopyJobID shows the raw job ID beside a compact button that copies it to the
// clipboard and confirms with brief "Copied" feedback.
function CopyJobID({ jobID }) {
  const [copied, setCopied] = useState(false);
  const [copyError, setCopyError] = useState("");
  const timerRef = useRef(null);

  useEffect(() => {
    window.clearTimeout(timerRef.current);
    setCopied(false);
    setCopyError("");
  }, [jobID]);

  useEffect(() => () => { window.clearTimeout(timerRef.current); }, []);

  async function handleCopy() {
    setCopyError("");
    try {
      await copyText(jobID);
      setCopied(true);
      window.clearTimeout(timerRef.current);
      timerRef.current = window.setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
      setCopyError(t("Не удалось скопировать ID задачи"));
    }
  }

  return <div className="job-id-row">
    <code className="job-id-value">{jobID}</code>
    <button
      type="button"
      className={`job-id-copy${copied ? " job-id-copy-copied" : ""}`}
      onClick={handleCopy}
      aria-label={copied ? t("ID задачи {id} скопирован", { id: jobID }) : t("Скопировать ID задачи {id}", { id: jobID })}
      title={copied ? t("Скопировано") : t("Скопировать ID задачи")}
    >
      {copied ? <Check className="size-3" aria-hidden="true" /> : <Copy className="size-3" aria-hidden="true" />}
      <span>{copied ? t("Скопировано") : t("Копировать")}</span>
    </button>
    <span className="sr-only" role="status" aria-live="polite">{copied ? t("ID задачи скопирован") : ""}</span>
    {copyError && <span className="job-id-copy-error" role="alert">{copyError}</span>}
  </div>;
}

export function JobView({ detail, role = "admin", error = "", onRetry, retrying = false, onChange, onSignedOut }) {
  const canRun = role !== "viewer";
  const isAdmin = role === "admin";
  const { ticket, entries = [], runs = [], figures = null, steps: presetSteps = [], waiting_for: waitingFor = [], waiting_for_labels: waitingForLabels = [], runs_on: detailRunsOn = [], parent_id: detailParentID = "", children = [] } = detail;
  const parentID = ticket.parent_ticket_id || detailParentID || "";
  const runsOn = detailRunsOn.length ? detailRunsOn : (ticket.runs_on || []);
  const jobInputs = Object.entries(ticket.vars || {})
    .filter(([name, value]) => name !== "repo" && value !== "" && value != null)
    .sort(([a], [b]) => a.localeCompare(b));
  const state = jobState(ticket, runs.some(run => run.status === "running"));
  const finished = isFinished(state);
  const canCancel = !finished || state === "needs_review";
  const pr = prLink(ticket);
  const original = sourceLink(ticket);
  const prompt = entries.find(entry => entry.kind === "request")?.body || "";
  const result = [...runs].reverse().find(run => run.report?.summary)?.report.summary || "";
  const failure = state === "failed" ? failureReason(entries) : "";
  const specification = Object.entries(detail.specification || {});
  const grouped = groupExecutions(runs);
  const executions = grouped
    .map((group, idx) => ({
      ...group,
      nextExecutionStartedAt: grouped[idx + 1]?.runs[0]?.started_at || "",
    }))
    .reverse();
  const retryStep = resumableStep(state, runs[runs.length - 1], presetSteps);
  const regenerateStep = specificationStep(state, runs[runs.length - 1], presetSteps);
  const elapsedMillis = typeof figures?.elapsed === "number" && figures.elapsed > 0 ? figures.elapsed / 1e6 : 0;
  const totalElapsed = elapsedMillis > 0 ? formatDuration(elapsedMillis) : "";
  const totalCostUnknown = runs.some(run => (run.stages || []).some(stage => stage.cost_unknown));
  const totalSpend = figures ? spend({ tokens: figures.tokens, cost: figures.cost, cost_unknown: totalCostUnknown }) : "";
  const waitingWarning = waitingFor.length > 0 && waitingForLabels.length > 0
    ? t("Задача не может начаться: ей нужны {harnesses} и раннер с {labels}, а такого раннера в сети нет. Настройте раннер и перезапустите его.", { harnesses: harnessList(waitingFor), labels: labelList(waitingForLabels) })
    : waitingFor.length > 0
      ? waitingFor.length === 1
        ? t("Задача не может начаться: её агентам нужен {harnesses}, а ни на одном раннере в сети его нет. Установите его на раннер и перезапустите раннер.", { harnesses: harnessList(waitingFor) })
        : t("Задача не может начаться: её агентам нужен {harnesses}, а ни на одном раннере в сети их нет. Установите их на раннер и перезапустите раннер.", { harnesses: harnessList(waitingFor) })
      : waitingForLabels.length > 0
        ? waitingForLabels.length === 1
          ? t("Задача не может начаться: она требует раннер с {labels}, а такого раннера в сети нет. Добавьте метку раннеру в runner.yaml и перезапустите его.", { labels: labelList(waitingForLabels) })
          : t("Задача не может начаться: она требует раннер с {labels}, а такого раннера в сети нет. Добавьте метки раннеру в runner.yaml и перезапустите его.", { labels: labelList(waitingForLabels) })
        : "";
  return <div className="page job-page">
    <a className="back-link" href="#/jobs"><ArrowLeft className="size-3.5" aria-hidden="true" />{t("Задачи")}</a>
    {error && <ErrorBanner message={error} onRetry={onRetry} retrying={retrying} />}
    <header className="job-head">
      <div className="job-head-title">
        <h1>{ticket.title || ticket.id}</h1>
        {ticket.id && <CopyJobID jobID={ticket.id} />}
      </div>
      <div className="job-actions">
        <State value={state} />
        {detail.archived && <span className="pill" title={t("Задача ушла с доски в раздел «Архив»")}><Archive className="size-3" aria-hidden="true" />{t("В архиве")}</span>}
        {canRun && state === "new" && <StartJob ticketID={ticket.id} onDone={onChange} onSignedOut={onSignedOut} />}
        {canRun && finished && <RunAgain ticketID={ticket.id} fromStep={retryStep} specStep={regenerateStep} onDone={onChange} onSignedOut={onSignedOut} />}
        {canRun && canArchive(ticket, detail.archived) && <ArchiveJobButton ticketID={ticket.id} onDone={onChange} onSignedOut={onSignedOut} />}
        {canRun && canCancel && <CancelJob ticketID={ticket.id} onDone={onChange} onSignedOut={onSignedOut} />}
        {isAdmin && (finished || state === "new") && <DeleteJob ticketID={ticket.id} onSignedOut={onSignedOut} />}
      </div>
    </header>
    <dl className="job-facts">
      <div><dt>{t("Источник")}</dt><dd className="job-source"><Source source={ticket.source} />{original && <a href={original} target="_blank" rel="noreferrer">{sourceLinkText(original)}<ArrowUpRight className="size-3.5" aria-hidden="true" /></a>}</dd></div>
      {parentID && <div><dt>{t("Родительская задача")}</dt><dd><a className="job-parent-link" href={jobHref(parentID)}>{parentID}</a></dd></div>}
      <div><dt>{t("Репозиторий")}</dt><dd><ForgeRepo forge={ticket.forge} repo={ticket.repo} /></dd></div>
      {(canRun || (ticket.tags || []).length > 0) && <div className="job-tags"><dt>{t("Метки")}</dt><dd>{canRun
        ? <TagEditor ticketID={ticket.id} tags={ticket.tags || []} onDone={onChange} onSignedOut={onSignedOut} />
        : <TagList tags={ticket.tags} />}</dd></div>}
      {ticket.base_branch && <div><dt>{t("Базовая ветка")}</dt><dd><code>{ticket.base_branch}</code></dd></div>}
      <div><dt>{t("Пайплайн")}</dt><dd>{ticket.pipeline || ticket.preset || ticket.agent}</dd></div>
      {runsOn.length > 0 && <div><dt>{t("Раннеры")}</dt><dd><span className="runner-labels">{runsOn.map(label => <span key={label} className="runner-label">{label}</span>)}</span></dd></div>}
      {jobInputs.length > 0 && <div><dt>{t("Входные параметры")}</dt><dd><span className="job-inputs">{jobInputs.map(([name, value]) => <span key={name} className="job-input"><code>{name}</code><span>{value}</span></span>)}</span></dd></div>}
      <div><dt>Pull request</dt><dd>{pr ? <PullRequest ticket={ticket} link={pr} /> : noPullRequest(state)}</dd></div>
      {totalElapsed && <div><dt>{t("Время работы")}</dt><dd title={t("Суммарное время работы всех попыток без учёта ожидания")}>{totalElapsed}</dd></div>}
      {totalSpend && <div><dt>{t("Расходы")}</dt><dd title={spendTitle(totalCostUnknown)}>{totalSpend}</dd></div>}
      <div><dt>{t("Запустил")}</dt><dd>{ticket.created_by}</dd></div>
      <div><dt>{t("Создана")}</dt><dd><time dateTime={ticket.created_at}>{relativeTime(ticket.created_at)}</time></dd></div>
    </dl>
    {waitingWarning && <p className="page-warning" role="status">{waitingWarning}</p>}
    {state === "waiting" && <GatePanel key={`${ticket.id}:${ticket.gate?.step || ""}:${ticket.gate?.waiting_since || ""}`} ticket={ticket} canRun={canRun} reviseStep={detail.gate_answer_step || ""} onDone={onChange} onSignedOut={onSignedOut} />}
    {failure && <section className="panel job-failure" aria-labelledby="job-failure">
      <h2 id="job-failure" className="label"><CircleAlert className="size-3.5" aria-hidden="true" />{t("Причина ошибки")}</h2>
      <p className="prose"><Linked text={failure} /></p>
    </section>}
    {specification.length > 0 && <details className="panel prompt">
      <summary className="label">{t("Открыть спецификацию")}</summary>
      {specification.map(([name, content]) => <section key={name}>
        <h3>{name}</h3>
        <pre className="gate-details">{content}</pre>
      </section>)}
    </details>}
    <MergeGatePanel ticket={ticket} />
    {result && !failure && isFinished(state) && <section className="panel" aria-labelledby="job-result"><h2 id="job-result" className="label">{t("Результат")}</h2><p className="prose"><Linked text={result} /></p></section>}
    {state === "new" && canRun
      ? <PromptEditor ticketID={ticket.id} prompt={prompt} onDone={onChange} onSignedOut={onSignedOut} />
      : prompt && <details className="panel prompt" open={state === "new" || undefined}><summary className="label">{t("Промпт")}</summary><p className="prose">{prompt}</p></details>}
    {executions.length ? executions.map(({ runs: execRuns, number, nextExecutionStartedAt }, index) => (
      <Fragment key={execRuns[0].id}>
        <Run
          runs={execRuns}
          number={number}
          presetSteps={index === 0 ? presetSteps : null}
          waitingFor={index === 0 ? waitingFor : []}
          waitingForLabels={index === 0 ? waitingForLabels : []}
          held={index === 0 && state === "needs_review"}
          ticket={ticket}
          entries={entries}
          isLatest={index === 0}
          nextExecutionStartedAt={nextExecutionStartedAt}
          onSignedOut={onSignedOut}
        />
        {index === 0 && <ChainedPipelines children={children} parentTitle={ticket.title} />}
      </Fragment>
    )) : <>
      {presetSteps.length > 0 && <Pipeline nodes={pipeline(presetSteps, [], "")} onChoose={() => {}} />}
      <p className="page-note">{state === "new" ? t("Задача ещё не запущена. Проверьте промпт и нажмите «Запустить».") : t("Ожидает раннер.")}</p>
      <ChainedPipelines children={children} parentTitle={ticket.title} />
    </>}
    <History entries={entries} />
  </div>;
}

// pollJob says whether a job can still change on its own, so JobPage should
// keep polling its detail. A job in done, failed or cancelled with no active
// run and no open or shipping pull request has reached a terminal state.
export function pollJob(detail) {
  if (!detail?.ticket) return true;
  const { ticket, runs = [], children = [] } = detail;
  if (!["done", "failed", "cancelled"].includes(ticket.state)) return true;
  if (runs.some(run => pollEvents(run))) return true;
  if (ticket.pr_state === "open" || Boolean(ticket.shipping)) return true;
  if (children.some(child => !isFinished(stateLabels[child.state] ? child.state : jobState(child)))) return true;
  return false;
}

// The app keys this by job, so a reply for a job someone has left never shows under another.
export function JobPage({ jobID, role = "admin", onSignedOut }) {
  const [detail, setDetail] = useState(null);
  const [error, setError] = useState("");
  const [retrying, setRetrying] = useState(false);
  const loop = useRef(null);

  useEffect(() => {
    let stopped = false;
    let timer;
    let requestID = 0;
    let controller;

    const load = async () => {
      window.clearTimeout(timer);
      timer = undefined;
      controller?.abort();
      const currentController = new AbortController();
      controller = currentController;
      const currentID = ++requestID;
      let keepPolling = false;
      try {
        const next = await api(`/api/v1/tickets/${encodeURIComponent(jobID)}`, { signal: currentController.signal });
        if (stopped || currentID !== requestID) return;
        setDetail(next);
        setError("");
        keepPolling = pollJob(next);
      } catch (failure) {
        if (stopped || currentID !== requestID || failure?.name === "AbortError") return;
        if (failure instanceof SignedOutError) {
          onSignedOut?.();
          return;
        }
        setError(failure.message);
        keepPolling = true;
      }
      if (!stopped && currentID === requestID && keepPolling) {
        timer = window.setTimeout(load, pollMillis);
      }
    };

    loop.current = load;
    load();
    return () => {
      stopped = true;
      loop.current = null;
      window.clearTimeout(timer);
      controller?.abort();
    };
  }, [jobID, onSignedOut]);

  const refresh = useCallback(() => loop.current?.(), []);
  const retry = useCallback(async () => {
    if (!loop.current) return;
    setRetrying(true);
    try {
      await loop.current();
    } finally {
      setRetrying(false);
    }
  }, []);
  if (!detail) return <div className="page job-page">
    <a className="back-link" href="#/jobs"><ArrowLeft className="size-3.5" aria-hidden="true" />{t("Задачи")}</a>
    {error ? <ErrorBanner message={error} onRetry={retry} retrying={retrying} /> : <JobDetailSkeleton />}
  </div>;
  return <JobView detail={detail} role={role} error={error} onRetry={retry} retrying={retrying} onChange={refresh} onSignedOut={onSignedOut} />;
}
