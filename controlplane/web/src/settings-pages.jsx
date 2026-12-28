import React, { Fragment, useCallback, useEffect, useRef, useState } from "react";
import { Check, ChevronRight, CircleAlert, CirclePause, Copy, ExternalLink, FileCode2, GitBranch, GitFork, GitMerge, LoaderCircle, Lock, LockOpen, Plus, RefreshCw, ShieldCheck, ShieldOff, Terminal, Trash2, Wrench, X, Zap } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { Select } from "@/components/ui/select";
import { copyText } from "@/lib/clipboard";
import { cn } from "@/lib/utils";
import { api, SignedOutError } from "./api.js";
import { AgentBadge, AgentBadges } from "./agent-badge.jsx";
import { agentSummary, harnessLabel } from "./agents.js";
import { relativeTime } from "./display.jsx";
import { ForgeMark } from "./forge-mark.jsx";
import { boundary, forgeName, forgesLine, repositoryAdvice, repositoryWarnings, stewardLabel, tokenStatus } from "./forges.js";
import { HarnessMark } from "./harness-mark.jsx";
import { pipelineInputs } from "./new-job.js";
import { agentFrontMatter, agentOverridden, automationsByPipeline, clearSettingsCache, dayLabel, durationShort, factoryEditLocations, factoryLayoutLabel, factorySummaryLine, groupAgents, pollLabel, roleLabel, scopeLabel, settingsCacheGeneration, settingsResourceCache, sortedEntries, stepKind, stepKindLabel, stepNodePreview, tokenKind, tokenKinds, tokenLine, tokenPrefixLabel, validateTokenName } from "./settings.js";
import { sentence, SettingsHead } from "./setup-page.jsx";
import { countOf } from "./lib/plural.js";
import { t, tx } from "./i18n.js";

export { clearSettingsCache };

// useResource loads what a page shows from one or more API routes.
export function useResource(paths, onSignedOut, { formatError = sentence } = {}) {
  const key = paths.join(" ");
  const [data, setDataState] = useState(() => settingsResourceCache.get(key) ?? null);
  const [error, setError] = useState("");
  const [refreshing, setRefreshing] = useState(false);
  const [retrying, setRetrying] = useState(false);
  const version = useRef(0);
  const mounted = useRef(true);
  const onSignedOutRef = useRef(onSignedOut);
  onSignedOutRef.current = onSignedOut;
  const formatErrorRef = useRef(formatError);
  formatErrorRef.current = formatError;

  useEffect(() => {
    mounted.current = true;
    return () => { mounted.current = false; };
  }, []);

  const setData = useCallback(next => {
    version.current += 1;
    setDataState(prev => {
      const value = typeof next === "function" ? next(prev) : next;
      if (value === null || value === undefined) settingsResourceCache.delete(key);
      else settingsResourceCache.set(key, value);
      return value;
    });
    setRefreshing(false);
  }, [key]);

  const fetchAll = useCallback(async ({ manual = false, bumpVersion = false } = {}) => {
    const generation = settingsCacheGeneration();
    if (bumpVersion) version.current += 1;
    const requestVersion = version.current;
    if (manual) setRetrying(true);
    else setRefreshing(true);
    try {
      const found = await Promise.all(key.split(" ").map(path => api(path)));
      if (!mounted.current || generation !== settingsCacheGeneration() || requestVersion !== version.current) return;
      settingsResourceCache.set(key, found);
      setDataState(found);
      setError("");
    } catch (failure) {
      if (!mounted.current || generation !== settingsCacheGeneration() || requestVersion !== version.current) return;
      if (failure instanceof SignedOutError) onSignedOutRef.current?.();
      else setError(formatErrorRef.current(failure.message));
    } finally {
      if (manual && mounted.current) setRetrying(false);
      else if (mounted.current && generation === settingsCacheGeneration() && requestVersion === version.current) setRefreshing(false);
    }
  }, [key]);

  useEffect(() => {
    fetchAll();
  }, [fetchAll]);

  const retry = useCallback(() => fetchAll({ manual: true }), [fetchAll]);
  const reload = useCallback(() => fetchAll({ manual: false, bumpVersion: true }), [fetchAll]);

  return { data, error, refreshing, retrying, retry, reload, setData };
}

function FactsSkeleton({ rows }) {
  return <dl className="list settings-facts" aria-hidden="true">
    {rows.map(([labelWidth, valueWidth, hintWidth], index) => <div key={index} className="settings-fact">
      <dt><span className="skeleton skeleton-label" style={{ width: labelWidth }} /></dt>
      <dd className="skeleton-stack">
        <span className="skeleton skeleton-title" style={{ width: valueWidth }} />
        {hintWidth && <span className="skeleton skeleton-text" style={{ width: hintWidth }} />}
      </dd>
    </div>)}
  </dl>;
}

function ForgesSkeleton() {
  return <div className="settings-skeleton" role="status" aria-busy="true">
    <span className="sr-only">{t("Запрос к хостингам")}</span>
    <div className="forge-card-head" aria-hidden="true">
      <span className="skeleton skeleton-icon" />
      <span className="skeleton skeleton-heading" style={{ width: "72px" }} />
      <span className="skeleton skeleton-pill" />
    </div>
    <FactsSkeleton rows={[
      ["64px", "124px", "72%"],
      ["88px", "184px", "60%"],
      ["82px", "54px", "68%"],
    ]} />
    <section className="settings-section" aria-hidden="true">
      <span className="skeleton skeleton-heading" />
      <span className="skeleton skeleton-text" style={{ width: "68%" }} />
      <ul className="list">
        {[["152px", "48px"], ["132px", "56px"]].map(([repoWidth, branchWidth], index) => <li key={index} className="settings-row">
          <div className="settings-row-main">
            <span className="skeleton skeleton-title" style={{ width: repoWidth }} />
            <span className="skeleton skeleton-label" style={{ width: branchWidth }} />
          </div>
          <span className="skeleton skeleton-pill" />
        </li>)}
      </ul>
    </section>
  </div>;
}

function TokensSkeleton() {
  return <div className="settings-skeleton" role="status" aria-busy="true">
    <span className="sr-only">{t("Загрузка токенов")}</span>
    <ul className="list" aria-hidden="true">
      {[["92px", "64px"], ["116px", "72px"], ["84px", "68px"]].map(([nameWidth, pillWidth], index) => <li key={index} className="settings-row token-row">
        <div className="settings-row-main">
          <span className="skeleton skeleton-title" style={{ width: nameWidth }} />
          <span className="skeleton skeleton-pill" style={{ width: pillWidth }} />
        </div>
        <div className="token-actions">
          <span className="skeleton skeleton-button-sm" />
          <span className="skeleton skeleton-button-sm" style={{ width: "64px" }} />
        </div>
        <div className="token-times">
          <span className="skeleton skeleton-meta" style={{ width: "104px" }} />
          <span className="skeleton skeleton-meta" style={{ width: "124px" }} />
          <span className="skeleton skeleton-meta" style={{ width: "112px" }} />
        </div>
      </li>)}
    </ul>
  </div>;
}

function FactorySkeleton() {
  return <div className="settings-skeleton" role="status" aria-busy="true">
    <span className="sr-only">{t("Загрузка фабрики")}</span>
    <FactsSkeleton rows={[
      ["72px", "168px", ""],
      ["96px", "112px", ""],
      ["84px", "220px", ""],
    ]} />
    <section className="settings-section" aria-hidden="true">
      <span className="skeleton skeleton-heading" style={{ width: "76px" }} />
      <ul className="preset-cards">
        {[["88px", "58%"], ["108px", "48%"]].map(([nameWidth, descWidth], cardIndex) => <li key={cardIndex} className="panel preset-card">
          <div className="preset-card-head">
            <div className="settings-row-main">
              <span className="skeleton skeleton-title" style={{ width: nameWidth }} />
              <span className="skeleton skeleton-pill" style={{ width: "62px" }} />
            </div>
            <span className="skeleton skeleton-text" style={{ width: descWidth }} />
          </div>
          <div className="pipeline preset-pipeline">
            <div className="skeleton-pipeline-nodes">
              {[0, 1, 2].map(stepIndex => <Fragment key={stepIndex}>
                {stepIndex > 0 && <span className="pipeline-edge" />}
                <div className="skeleton-pipeline-node">
                  <span className="skeleton skeleton-title" style={{ width: stepIndex === 1 ? "78px" : "64px" }} />
                  <span className="skeleton skeleton-meta" style={{ width: "56px" }} />
                </div>
              </Fragment>)}
            </div>
          </div>
        </li>)}
      </ul>
    </section>
    <section className="settings-section" aria-hidden="true">
      <span className="skeleton skeleton-heading" style={{ width: "68px" }} />
      <ul className="list">
        {[["96px", "148px"], ["84px", "132px"], ["112px", "120px"]].map(([nameWidth, summaryWidth], index) => <li key={index} className="skeleton-agent-row">
          <span className="skeleton skeleton-dot" />
          <span className="skeleton skeleton-dot" />
          <span className="skeleton skeleton-title" style={{ width: nameWidth }} />
          <span className="skeleton skeleton-meta" style={{ width: summaryWidth }} />
        </li>)}
      </ul>
    </section>
  </div>;
}

function OnOff({ on, labels = [t("Вкл."), t("Выкл.")] }) {
  return <span className={`pill ${on ? "pill-success" : ""}`}>{on ? labels[0] : labels[1]}</span>;
}

// Facts is a list of settings, a name beside each value.
function Facts({ label, children }) {
  return <dl className="list settings-facts" aria-label={label}>{children}</dl>;
}

function Fact({ name, children, hint }) {
  return <div className="settings-fact">
    <dt>{name}</dt>
    <dd>{children}{hint && <p className="ticket-meta">{hint}</p>}</dd>
  </div>;
}

function DocsLink({ href, children }) {
  return <a className="settings-link" href={href} target="_blank" rel="noreferrer">{children}<ExternalLink className="size-3" aria-hidden="true" /></a>;
}

const docs = "https://github.com/codedone-organization/m-factory/blob/main/docs/";

// ForgesPage is every code host M-Factory works with: one block for each that
// config.yaml sets up, with its accounts, its token, how it merges, and the
// security boundary on each of its repositories. Hosts that are not set up
// get a line on how to set them up.
export function ForgesPage({ onSignedOut }) {
  const { data, error, refreshing, retrying, retry } = useResource(["/api/v1/settings/forges"], onSignedOut);
  const forges = data?.[0]?.forges;
  const loading = !forges && !error;
  const configured = (forges || []).filter(settings => settings.configured);
  const off = (forges || []).filter(settings => !settings.configured);
  return <>
    <SettingsHead title={t("Хостинги")} sub={forges && forgesLine(forges)} loading={loading} refreshing={Boolean(forges && refreshing)} />
    {error && <ErrorBanner message={error} onRetry={retry} retrying={retrying} />}
    {loading && <ForgesSkeleton />}
    {forges && <>
      {configured.map(settings => <ForgeCard key={settings.forge} settings={settings} />)}
      {off.length > 0 && <section className="forge-off" aria-label={t("Не настроены")}>
        {off.map(settings => <ForgeOff key={settings.forge} settings={settings} />)}
      </section>}
    </>}
  </>;
}

function ForgeCard({ settings }) {
  const kind = settings.forge;
  const name = settings.name || forgeName(kind);
  const env = settings.token_env;
  const token = tokenStatus(settings);
  const issues = settings.gitea_issues;
  const connected = token.state === "ok";
  const login = settings.merger?.login;
  const titleID = `forge-${kind}-title`;
  return <section className="forge-card" data-forge={kind} aria-labelledby={titleID}>
    <header className="forge-card-head">
      <span className="forge-card-mark"><ForgeMark forge={kind} className="size-4" /></span>
      <h2 id={titleID} className="chart-title">{name}</h2>
      {settings.version && <span className="pill" title={t("Версия {name}", { name })}>{settings.version}</span>}
      <span className={`pill ${connected ? "pill-success" : "pill-danger"}`}>
        {connected ? <Check className="size-3.5" aria-hidden="true" /> : <CircleAlert className="size-3.5" aria-hidden="true" />}
        {connected ? t("Подключён") : t("Нет доступа")}
      </span>
    </header>
    {settings.single_account && <div className="page-warning forge-single-account" role="status">
      <p><strong>{t("Один аккаунт для раннеров и merge")}</strong> (<code>{kind}.single_account: true</code>).</p>
      <p>{tx("Аккаунт {handle} и открывает, и мержит pull request, а прогоны не проверяют защиту веток. Агент технически может пушить в защищённые ветки и мержить сам, в обход merge gate, проверок CI и утверждений. Подходит только для песочницы. {more}", {
        handle: <code>{settings.handle}</code>,
        more: <DocsLink href={`${settings.docs || `${docs}${kind}.md`}#single-account`}>{t("Подробнее")}</DocsLink>,
      })}</p>
    </div>}
    <Facts label={t("Настройки {name}", { name })}>
      <Fact name={t("Адрес")} hint={kind === "github" ? t("{kind}.url: GitHub или GitHub Enterprise Server, с которым работают задачи.", { kind }) : t("{kind}.url: инстанс Gitea, с которым работают задачи.", { kind })}>
        <span className="settings-inline"><code>{settings.url}</code><DocsLink href={settings.url}>{t("Открыть")}</DocsLink></span>
      </Fact>
      <Fact name={t("Аккаунт раннеров")} hint={t("{kind}.handle: от имени этого аккаунта раннеры пушат ветки и открывают pull request, со своим {env}. Он не должен иметь права пушить в защищённые ветки или мержить в них.", { kind, env })}><code>{settings.handle}</code></Fact>
      <Fact name={t("Аккаунт для merge")} hint={kind === "github"
        ? t("Аккаунт, которому принадлежит {env} control plane. Он мержит pull request, поэтому должен уметь обходить ruleset, который ограничивает обновления ветки по умолчанию.", { env })
        : t("Аккаунт, которому принадлежит {env} control plane. Он мержит pull request, поэтому должен быть в списке разрешённых для merge у каждой защищённой ветки.", { env })}>
        {login ? <code>{login}</code> : <span className="ticket-meta">{t("Неизвестен: M-Factory не может войти в {name}.", { name })}</span>}
      </Fact>
      <Fact name={t("Токен")} hint={connected ? token.detail : ""}>
        <span className="settings-inline">
          <code>{env}</code>
          <span className={`pill ${connected ? "pill-success" : "pill-danger"}`}>{token.label}</span>
        </span>
        {!connected && <p className="form-error forge-token-error">{token.detail}</p>}
        {!connected && <p className="setup-fix">{token.fix}</p>}
      </Fact>
      <Fact name={t("Автоматический merge")} hint={settings.auto_merge
        ? t("{kind}.auto_merge: pull request с низким риском мержатся, когда пройдены проверки, ревью и merge gate.", { kind })
        : t("{kind}.auto_merge выключен (режим наблюдения): merge gate по-прежнему оценивает и комментирует каждый pull request, но ничего не мержится автоматически.", { kind })}>
        <OnOff on={settings.auto_merge} labels={[t("Вкл."), t("Режим наблюдения")]} />
      </Fact>
      <Fact name="PR Steward" hint={t("{kind}.steward_retries: сколько раз PR Steward сам перезапускает задачу, если проверки pull request упали или появился конфликт.", { kind })}>
        {stewardLabel(settings.steward_retries)}
      </Fact>
    </Facts>
    {kind === "gitea" && <GiteaIssues issues={issues} />}
    <section className="settings-section" aria-labelledby={`forge-${kind}-repos-title`}>
      <h3 id={`forge-${kind}-repos-title`} className="forge-subtitle">{t("Репозитории и защита веток")}</h3>
      <p className="page-note">
        {kind === "github"
          ? t("Ветку по умолчанию закрывает ruleset, который ограничивает обновления: обходить его может только аккаунт для merge, а аккаунт раннеров не должен быть админом репозитория.")
          : t("Защита веток не пускает агентов: аккаунт раннеров не должен пушить в ветку по умолчанию или мержить в неё, мержить может только аккаунт для merge.")}
        {" "}{t("M-Factory проверяет защиту, но не меняет её.")} <DocsLink href={`${settings.docs || `${docs}${kind}.md`}#protect-the-branches`}>{t("Как это настроить")}</DocsLink>
      </p>
      {settings.repositories.length
        ? <ul className="list" aria-label={t("Репозитории {name}", { name })}>{settings.repositories.map(repo => <BranchRow key={repo.repo} repo={repo} settings={settings} />)}</ul>
        : <p className="empty">{tx("На {name} пока нет проектов. Добавьте проект на странице {link}.", { name, link: <a href="#/settings/projects">{t("Проекты")}</a> })}</p>}
    </section>
  </section>;
}

function GiteaIssues({ issues }) {
  return <section className="settings-section" aria-labelledby="gitea-issues-title">
    <div className="section-head">
      <h3 id="gitea-issues-title" className="forge-subtitle">{t("Issue в Gitea")}</h3>
      <OnOff on={Boolean(issues?.enabled)} />
    </div>
    {issues?.enabled
      ? <>
        <p className="page-note">{t("Открытые issue в Gitea с лейблом-триггером запускают задачи, если лейбл поставил разрешённый пользователь.")}</p>
        <Facts label={t("Настройки issue в Gitea")}>
          <Fact name={t("Лейбл-триггер")} hint={t("gitea_issues.label: этот лейбл на открытом issue ставит задачу в очередь.")}><code>{issues.label}</code></Fact>
          {issues.in_progress_label && <Fact name={t("Лейбл «в работе»")} hint={t("gitea_issues.in_progress_label: ставится, пока задача выполняется.")}><code>{issues.in_progress_label}</code></Fact>}
          <Fact name={t("Отслеживаемые репозитории")} hint={t("Открытые issue в этих репозиториях опрашиваются.")}>
            <ul className="settings-values">{(issues.repositories || []).map(repo => <li key={repo}><code>{repo}</code></li>)}</ul>
          </Fact>
          <Fact name={t("Разрешённые пользователи")} hint={t("Задачи запускают только их лейблы и последующие комментарии.")}>
            <ul className="settings-values">{(issues.allowed_users || []).map(user => <li key={user}><code>{user}</code></li>)}</ul>
          </Fact>
          {(issues.pipeline || issues.preset) && <Fact name={t("Пайплайн")}><code>{issues.pipeline || issues.preset}</code></Fact>}
          {issues.poll_seconds > 0 && <Fact name={t("Интервал опроса")}>{pollLabel(issues.poll_seconds)}</Fact>}
          {issues.max_jobs_per_hour > 0 && <Fact name={t("Лимит")}>{t("{count} в час", { count: countOf(issues.max_jobs_per_hour, "задача", "задачи", "задач") })}</Fact>}
        </Facts>
      </>
      : <p className="page-note">
        {tx("Выключено. Чтобы запускать задачи из issue в Gitea по лейблу, добавьте в config.yaml раздел {section} с {users} и выполните {reload}.", { section: <code>gitea_issues</code>, users: <code>allowed_users</code>, reload: <code>m-factory reload</code> })}{" "}
        <DocsLink href={issues?.docs || `${docs}gitea-issues.md#set-it-up`}>{t("Руководство по настройке")}</DocsLink>
      </p>}
  </section>;
}

// ForgeOff is a code host config.yaml does not set up, and how to set it up.
function ForgeOff({ settings }) {
  const kind = settings.forge;
  const name = settings.name || forgeName(kind);
  return <div className="forge-off-row" data-forge={kind}>
    <span className="forge-card-mark"><ForgeMark forge={kind} className="size-4" /></span>
    <p className="page-note">
      <strong>{t("{name} не настроен.", { name })}</strong> {tx("Чтобы работать с репозиториями на {name}, добавьте в config.yaml раздел {section} с {url} и {handle}, задайте {env} на control plane и раннерах и перезапустите control plane.", {
        name,
        section: <code>{kind}:</code>,
        url: <code>url</code>,
        handle: <code>handle</code>,
        env: <code>{settings.token_env}</code>,
      })}{" "}
      <DocsLink href={settings.docs || `${docs}${kind}.md`}>{t("Руководство по {name}", { name })}</DocsLink>
    </p>
  </div>;
}

const boundaryIcons = {
  protected: [ShieldCheck, ShieldOff],
  merge: [GitMerge, GitMerge],
  runner: [Lock, LockOpen],
};
const boundaryTones = { ok: "pill-success", bad: "pill-warning", pending: "" };

// BranchRow is one repository on a code host: its default branch, the three
// parts of the security boundary, and, when something is wrong, what and how
// to fix it.
function BranchRow({ repo, settings }) {
  const advice = repositoryAdvice(repo, settings);
  const warnings = repositoryWarnings(repo, settings);
  const checks = boundary(repo, settings);
  return <li className="settings-row forge-repo-row" data-repo={repo.repo}>
    <div className="settings-row-main">
      <strong>{repo.repo}</strong>
      {repo.default_branch && <span className="ticket-meta forge-branch"><GitBranch className="size-3.5" aria-hidden="true" /><code>{repo.default_branch}</code></span>}
    </div>
    {checks.length > 0 && <ul className="forge-boundary" aria-label={t("Граница безопасности: {repo}", { repo: repo.repo })}>
      {checks.map(item => {
        const [okIcon, badIcon] = boundaryIcons[item.key];
        const Icon = item.tone === "bad" ? badIcon : okIcon;
        return <li key={item.key} className={`pill ${boundaryTones[item.tone]}`} data-check={item.key} title={item.title}>
          <Icon className="size-3.5" aria-hidden="true" />{item.label}
        </li>;
      })}
    </ul>}
    {advice && <div className="forge-problem">
      <CircleAlert className="size-4" aria-hidden="true" />
      <div>
        <p className="forge-problem-text">{advice.problem}</p>
        {advice.detail && <p className="ticket-meta">{sentence(advice.detail)}</p>}
        {advice.fix && <p className="forge-problem-fix"><Wrench className="size-3.5" aria-hidden="true" />{advice.fix}</p>}
      </div>
    </div>}
    {warnings.length > 0 && <ul className="settings-warnings">
      {warnings.map(warning => <li key={warning}><CircleAlert className="size-3.5" aria-hidden="true" />{warning}</li>)}
    </ul>}
  </li>;
}

export function TokensPage({ onSignedOut }) {
  const { data, error, refreshing, retrying, retry, setData } = useResource(["/api/v1/tokens"], onSignedOut);
  const [creating, setCreating] = useState(false);
  const [name, setName] = useState("");
  const [kind, setKind] = useState("operator");
  const [revealed, setRevealed] = useState(null);
  const [copied, setCopied] = useState(false);
  const [copyError, setCopyError] = useState("");
  const [confirming, setConfirming] = useState(null);
  const [showRevoked, setShowRevoked] = useState(false);
  const [busyAction, setBusyAction] = useState(null);
  const [failure, setFailure] = useState("");
  const copyTimer = useRef(null);
  const busy = Boolean(busyAction);
  const creatingBusy = busyAction?.kind === "create";
  const tokens = data?.[0].tokens;
  const activeTokens = tokens ? tokens.filter(token => !token.revoked_at) : null;
  const revokedTokens = tokens ? tokens.filter(token => Boolean(token.revoked_at)) : [];
  const nameCheck = validateTokenName(name);
  const selectedKind = tokenKind(kind);

  useEffect(() => () => { window.clearTimeout(copyTimer.current); }, []);

  function openCreate() {
    setCreating(true);
    setConfirming(null);
    setFailure("");
  }

  function closeCreate() {
    setCreating(false);
    setName("");
    setKind("operator");
    setFailure("");
  }

  function dismissRevealed() {
    window.clearTimeout(copyTimer.current);
    setRevealed(null);
    setCopied(false);
    setCopyError("");
  }

  async function copyToken() {
    if (!revealed) return;
    setCopyError("");
    try {
      await copyText(revealed.token);
      setCopied(true);
      window.clearTimeout(copyTimer.current);
      copyTimer.current = window.setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
      setCopyError(t("Не удалось скопировать автоматически. Выделите токен и скопируйте его."));
    }
  }

  async function create(event) {
    event.preventDefault();
    if (!nameCheck.name || nameCheck.error || busy) return;
    setBusyAction({ kind: "create" });
    setFailure("");
    try {
      const body = { name: nameCheck.name, role: selectedKind.role };
      if (selectedKind.scope) body.scope = selectedKind.scope;
      const created = await api("/api/v1/tokens", { method: "POST", body });
      setData([{ tokens: created.tokens }]);
      window.clearTimeout(copyTimer.current);
      setRevealed({ token: created.token, name: created.name, role: created.role, scope: created.scope, action: "created" });
      setCopied(false);
      setCopyError("");
      setCreating(false);
      setName("");
      setKind("operator");
      setConfirming(null);
      setFailure("");
    } catch (problem) {
      if (problem instanceof SignedOutError) onSignedOut();
      else setFailure(sentence(problem.message));
    } finally {
      setBusyAction(null);
    }
  }

  async function regenerate(token) {
    setBusyAction({ kind: "regenerate", name: token.name });
    setFailure("");
    try {
      const next = await api(`/api/v1/tokens/${encodeURIComponent(token.name)}/regenerate`, { method: "POST" });
      setData([{ tokens: next.tokens }]);
      window.clearTimeout(copyTimer.current);
      setRevealed({ token: next.token, name: next.name, role: next.role, scope: next.scope, action: "regenerated" });
      setCopied(false);
      setCopyError("");
      setConfirming(null);
      setFailure("");
    } catch (problem) {
      if (problem instanceof SignedOutError) onSignedOut();
      else setFailure(sentence(problem.message));
    } finally {
      setBusyAction(null);
    }
  }

  async function revoke(token) {
    setBusyAction({ kind: "revoke", name: token.name });
    setFailure("");
    try {
      const next = await api(`/api/v1/tokens/${encodeURIComponent(token.name)}`, { method: "DELETE" });
      if (!next) { onSignedOut(); return; }
      setData([next]);
      if (revealed?.name === token.name) dismissRevealed();
      setFailure("");
      setConfirming(null);
    } catch (problem) {
      if (problem instanceof SignedOutError) onSignedOut();
      else setFailure(sentence(problem.message));
    } finally {
      setBusyAction(null);
    }
  }

  const loading = !tokens && !error;
  return <>
    <SettingsHead
      title={t("Токены")}
      sub={tokens && tokenLine(tokens)}
      loading={loading}
      refreshing={Boolean(tokens && refreshing)}
      actionPlaceholder={<span className="skeleton skeleton-button" aria-hidden="true" />}
    >
      {tokens && !creating && <Button size="sm" onClick={openCreate} disabled={busy}><Plus className="size-4" aria-hidden="true" />{t("Новый токен")}</Button>}
    </SettingsHead>
    <p className="page-note">{t("Люди, боты и раннеры входят по токенам. Хранятся только хеш токена и короткий префикс, поэтому полный токен показывается один раз — при создании.")}</p>
    {creating && <form className="panel token-form" aria-label={t("Новый токен")} onSubmit={create}>
      <div className="token-form-fields">
        <div>
          <label className="field-label" htmlFor="token-name">{t("Имя")}</label>
          <input id="token-name" className="field-control" value={name} onChange={event => setName(event.target.value)} placeholder={t("например, ada, grokbot или mac-mini")} autoComplete="off" autoFocus disabled={busy} aria-invalid={Boolean(nameCheck.error) || undefined} aria-describedby={nameCheck.error ? "token-name-error" : undefined} />
          {nameCheck.error && <p id="token-name-error" className="form-error" role="alert">{nameCheck.error}</p>}
        </div>
        <div>
          <label className="field-label" htmlFor="token-role">{t("Роль")}</label>
          <Select id="token-role" value={kind} onChange={setKind} disabled={busy}>
            {tokenKinds.map(option => <option key={option.value} value={option.value}>{option.label}</option>)}
          </Select>
          <p className="ticket-meta token-role-hint">{selectedKind.hint}</p>
        </div>
      </div>
      <div className="token-form-actions">
        <Button type="submit" size="sm" disabled={!nameCheck.name || Boolean(nameCheck.error) || busy} aria-busy={creatingBusy || undefined}>
          {creatingBusy && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
          {creatingBusy ? t("Создание") : t("Создать токен")}
        </Button>
        <Button type="button" variant="ghost" size="sm" onClick={closeCreate} disabled={busy}>{t("Отмена")}</Button>
      </div>
    </form>}
    {revealed && <section className="panel token-reveal" aria-label={t("Значение нового токена")}>
      <div className="token-reveal-head">
        <div>
          <strong>{revealed.action === "regenerated" ? t("Токен для {name} перевыпущен", { name: revealed.name }) : t("Токен для {name} создан", { name: revealed.name })}</strong>
          <p className="ticket-meta">{t("Скопируйте токен сейчас. Повторно он не будет показан.")}</p>
        </div>
        <Button type="button" variant="ghost" size="sm" onClick={dismissRevealed} aria-label={t("Скрыть токен")}><X className="size-3.5" aria-hidden="true" />{t("Готово")}</Button>
      </div>
      <div className="token-reveal-value">
        <code className="token-secret">{revealed.token}</code>
        <Button type="button" variant="outline" size="sm" onClick={copyToken}>
          {copied ? <><Check className="size-3.5" aria-hidden="true" />{t("Скопировано")}</> : <><Copy className="size-3.5" aria-hidden="true" />{t("Копировать")}</>}
        </Button>
      </div>
      {copyError && <p className="form-error" role="alert">{copyError}</p>}
    </section>}
    {error && <ErrorBanner message={error} onRetry={retry} retrying={retrying} />}
    {failure && <ErrorBanner message={failure} />}
    {loading && <TokensSkeleton />}
    {activeTokens && (activeTokens.length
      ? <ul className="list" aria-label={t("Токены")}>{activeTokens.map(token => <TokenRow key={`${token.name}-${token.created_at}`} token={token} busy={busy} activeAction={busyAction?.name === token.name ? busyAction.kind : ""} confirming={confirming?.name === token.name ? confirming.kind : ""} onAskRegenerate={() => setConfirming({ kind: "regenerate", name: token.name })} onAskRevoke={() => setConfirming({ kind: "revoke", name: token.name })} onCancel={() => setConfirming(null)} onRegenerate={() => regenerate(token)} onRevoke={() => revoke(token)} />)}</ul>
      : <p className="empty">{t("Нет активных токенов.")}</p>)}
    {revokedTokens.length > 0 && <div className="token-revoked-section">
      <Button type="button" variant="ghost" size="sm" className="token-revoked-toggle" aria-expanded={showRevoked} onClick={() => setShowRevoked(open => !open)}>
        <ChevronRight className={cn("size-3.5 token-revoked-chevron", showRevoked && "token-revoked-chevron-open")} aria-hidden="true" />
        {showRevoked ? t("Скрыть отозванные ({count})", { count: revokedTokens.length }) : t("Показать отозванные ({count})", { count: revokedTokens.length })}
      </Button>
      {showRevoked && <ul className="list" aria-label={t("Отозванные токены")}>{revokedTokens.map((token, index) => <TokenRow key={`${token.name}-${token.created_at}-${index}`} token={token} />)}</ul>}
    </div>}
  </>;
}

function TokenRow({ token, busy, activeAction = "", confirming, onAskRegenerate, onAskRevoke, onCancel, onRegenerate, onRevoke }) {
  const [role, about] = roleLabel(token.role, token.scope);
  const scope = scopeLabel(token.scope);
  const revoked = Boolean(token.revoked_at);
  const regenerating = activeAction === "regenerate";
  const revoking = activeAction === "revoke";
  return <li className="settings-row token-row" data-revoked={revoked || undefined}>
    <div className="settings-row-main">
      <strong>{token.name}</strong>
      {token.current && <span className="pill pill-info">{t("Вы")}</span>}
      <span className="pill" title={about}>{role}</span>
      {scope && <span className="pill" title={scope[1]}>{scope[0]}</span>}
    </div>
    <div className="token-actions">
      {revoked && <span className="pill pill-danger">{t("Отозван")}</span>}
      {!revoked && !confirming && <>
        <Button variant="ghost" size="sm" onClick={onAskRegenerate} disabled={busy} aria-label={t("Перевыпустить {name}", { name: token.name })}><RefreshCw className="size-3.5" aria-hidden="true" />{t("Перевыпустить")}</Button>
        <Button variant="ghost" size="sm" onClick={onAskRevoke} disabled={busy} aria-label={t("Отозвать {name}", { name: token.name })}><Trash2 className="size-3.5" aria-hidden="true" />{t("Отозвать")}</Button>
      </>}
      {confirming === "regenerate" && <span className="token-confirm" role="group" aria-label={t("Перевыпустить {name}?", { name: token.name })}>
        <span className="ticket-meta">{token.current ? t("Старый токен перестанет работать. Этот браузер останется в системе.") : token.role === "runner" ? t("Старый токен перестанет работать; обновите раннер.") : t("Старый токен перестанет работать.")}</span>
        <Button variant="ghost" size="sm" onClick={onCancel} disabled={busy}>{t("Отмена")}</Button>
        <Button variant="outline" size="sm" onClick={onRegenerate} disabled={busy} aria-busy={regenerating || undefined}>
          {regenerating && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
          {regenerating ? t("Перевыпуск") : t("Перевыпустить")}
        </Button>
      </span>}
      {confirming === "revoke" && <span className="token-confirm" role="group" aria-label={t("Отозвать {name}?", { name: token.name })}>
        <span className="ticket-meta">{token.current ? t("Вы выйдете из системы.") : token.role === "runner" ? t("Его раннер остановится.") : token.scope ? t("Доступ к API и MCP прекратится.") : t("Его сеансы входа завершатся.")}</span>
        <Button variant="ghost" size="sm" onClick={onCancel} disabled={busy}>{t("Оставить")}</Button>
        <Button variant="outline" size="sm" className="text-danger" onClick={onRevoke} disabled={busy} aria-busy={revoking || undefined}>
          {revoking && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
          {revoking ? t("Отзыв") : t("Отозвать")}
        </Button>
      </span>}
    </div>
    <dl className="token-times">
      <div><dt>{t("Префикс")}</dt><dd>{token.prefix ? <code className="token-prefix">{tokenPrefixLabel(token.prefix)}</code> : <span className="token-no-prefix">{t("Без префикса")}</span>}</dd></div>
      <div><dt>{t("Создан")}</dt><dd><time dateTime={token.created_at}>{dayLabel(token.created_at)}</time></dd></div>
      <div><dt>{t("Использован")}</dt><dd>{token.last_used_at ? <time dateTime={token.last_used_at}>{relativeTime(token.last_used_at)}</time> : t("Никогда")}</dd></div>
      {revoked && <div><dt>{t("Отозван")}</dt><dd><time dateTime={token.revoked_at}>{dayLabel(token.revoked_at)}</time></dd></div>}
    </dl>
  </li>;
}

function PipelineCard({ pipeline, isDefault, agentsByName, linkedAutomations = [] }) {
  const [selectedIndex, setSelectedIndex] = useState(null);
  const selectedStep = selectedIndex !== null ? pipeline.steps[selectedIndex] : null;
  const timeout = durationShort(pipeline.timeout_millis);
  const runsOn = pipeline.runs_on || [];
  const inputs = pipelineInputs(pipeline);
  const onMerge = pipeline.on_merge || [];
  const toggleStep = index => setSelectedIndex(current => (current === index ? null : index));

  return <li className="panel preset-card">
    <div className="preset-card-head">
      <div className="preset-card-top">
        <div className="settings-row-main">
          <strong>{pipeline.name}</strong>
          {isDefault && <span className="pill pill-info">{t("По умолчанию")}</span>}
          {pipeline.extends && <span className="pill preset-extends"><GitFork className="size-3" aria-hidden="true" />{tx("расширяет {name}", { name: <code>{pipeline.extends}</code> })}</span>}
          {(pipeline.harness || pipeline.model) && <span className="agent-badge preset-override-badge" data-harness={pipeline.harness || undefined}>
            {pipeline.harness && <HarnessMark harness={pipeline.harness} className="agent-badge-mark" />}
            <span>{pipeline.harness ? harnessLabel(pipeline.harness) : t("Своя модель")}</span>
            {pipeline.model && <span className="agent-badge-model">{pipeline.model}</span>}
          </span>}
          {timeout && <span className="pill">{timeout}</span>}
          {runsOn.length > 0 && <span className="preset-runs-on" aria-label={t("Выполняется на {labels}", { labels: runsOn.join(", ") })}>
            <span className="ticket-meta">{t("Выполняется на")}</span>
            {runsOn.map(label => <span key={label} className="runner-label">{label}</span>)}
          </span>}
        </div>
        {pipeline.source && <span className="preset-source"><FileCode2 className="size-3" aria-hidden="true" /><code>{pipeline.source}</code></span>}
      </div>
      {pipeline.description && <p className="ticket-meta">{pipeline.description}</p>}
    </div>
    <section className="pipeline preset-pipeline" aria-label={t("Пайплайн {name}", { name: pipeline.name })}>
      <ol className="preset-step-list" aria-label={t("Шаги {name}", { name: pipeline.name })}>{pipeline.steps.map((step, index) => {
        const kind = stepKind(step);
        const kindText = stepKindLabel(step);
        const stepTimeout = durationShort(step.timeout_millis || step.gate?.timeout_millis);
        const preview = stepNodePreview(step);
        const selected = selectedIndex === index;
        const overridden = (step.agents || []).some(agent => agentOverridden(agent, agentsByName.get(agent.name)));
        return <li key={`${step.name}-${index}`} data-kind={kind} data-selected={selected || undefined}>
          {index > 0 && <span className="pipeline-edge" aria-hidden="true" />}
          <button type="button" className="pipeline-node preset-pipeline-node" aria-expanded={selected} onClick={() => toggleStep(index)} aria-label={t("Открыть шаг {number}, {name} ({kind})", { number: index + 1, name: step.name, kind: kindText })}>
            <span className="preset-step-number" aria-hidden="true">{index + 1}</span>
            <span className="pipeline-name step-name">{step.name}</span>
            <span className="pipeline-meta">
              {kind === "shell" && <Terminal className="size-3 inline-icon" aria-hidden="true" />}
              {kind === "gate" && <CirclePause className="size-3 inline-icon" aria-hidden="true" />}
              {kind === "trigger" && <Zap className="size-3 inline-icon" aria-hidden="true" />}
              {kindText}
              {stepTimeout ? ` · ${stepTimeout}` : ""}
              {overridden ? ` · ${t("переопределён")}` : ""}
            </span>
            {step.agents?.length > 0
              ? <AgentBadges agents={step.agents} step={step.name} compact className="pipeline-agents" />
              : preview && <span className="pipeline-shell-cmd" title={preview}>{preview}</span>}
          </button>
        </li>;
      })}</ol>
    </section>
    {(inputs.length > 0 || onMerge.length > 0 || linkedAutomations.length > 0) && <dl className="preset-meta" aria-label={t("Метаданные {name}", { name: pipeline.name })}>
      {inputs.length > 0 && <div className="preset-meta-row">
        <dt>{t("Входные параметры")}</dt>
        <dd>
          <ul className="preset-meta-list">{inputs.map(input => <li key={input.name} className="preset-meta-item">
            <code>{input.name}</code>
            {input.required
              ? <span className="pill pill-warning">{t("Обязательный")}</span>
              : input.default !== ""
                ? <span className="ticket-meta">{tx("по умолчанию {value}", { value: <code>{input.default}</code> })}</span>
                : <span className="ticket-meta">{t("необязательный")}</span>}
            {input.description && <span className="ticket-meta">{input.description}</span>}
          </li>)}</ul>
        </dd>
      </div>}
      {onMerge.length > 0 && <div className="preset-meta-row">
        <dt>{t("После merge")}</dt>
        <dd>
          <ul className="preset-meta-list">{onMerge.map((spec, index) => {
            const target = spec.pipeline || spec.preset;
            const vars = sortedEntries(spec.vars);
            return <li key={`${target}-${index}`} className="preset-meta-item">
              <Zap className="size-3" aria-hidden="true" />
              <code>{target}</code>
              {vars.length > 0 && <span className="preset-meta-vars">{vars.map(([name, value]) => <code key={name}>{name}={value}</code>)}</span>}
            </li>;
          })}</ul>
        </dd>
      </div>}
      {linkedAutomations.length > 0 && <div className="preset-meta-row">
        <dt>{t("Автоматизации")}</dt>
        <dd>
          <ul className="preset-meta-list">{linkedAutomations.map(automation => <li key={automation.name} className="preset-meta-item">
            <a className="settings-link" href="#/automations">{automation.name}</a>
            <span className="pill">{automation.source === "file" ? t("Файл") : t("Приложение")}</span>
            {automation.schedule
              ? <span className="ticket-meta"><code>{automation.schedule}</code>{automation.timezone ? ` ${automation.timezone}` : ""}</span>
              : <span className="ticket-meta">{t("Вручную")}</span>}
            {automation.repo && <span className="ticket-meta">{automation.repo}{automation.base_branch ? <> · <code>{automation.base_branch}</code></> : null}</span>}
          </li>)}</ul>
        </dd>
      </div>}
    </dl>}
    {selectedStep && <StepInspector step={selectedStep} index={selectedIndex} agentsByName={agentsByName} onClose={() => setSelectedIndex(null)} />}
  </li>;
}

function StepInspector({ step, index, agentsByName, onClose }) {
  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  useEffect(() => {
    const onKeyDown = event => {
      if (event.key === "Escape") onCloseRef.current?.();
    };
    window.addEventListener("keydown", onKeyDown);
    return () => window.removeEventListener("keydown", onKeyDown);
  }, []);
  const kind = stepKind(step);
  const timeout = durationShort(step.timeout_millis || step.gate?.timeout_millis);
  const idleTimeout = durationShort(step.idle_timeout_millis);
  const scripts = step.scripts || [];
  const triggerVars = sortedEntries(step.trigger?.vars);
  const uniqueAgents = [];
  const seen = new Set();
  for (const agent of step.agents || []) {
    const key = `${agent.name}\u0000${agent.harness}\u0000${agent.model || ""}`;
    if (!seen.has(key)) {
      seen.add(key);
      uniqueAgents.push(agent);
    }
  }
  const kindPillClass = kind === "gate" ? "pill pill-warning" : kind === "trigger" ? "pill pill-info" : "pill";
  return <section className="inspector step-inspector" aria-label={t("Подробности шага {name}", { name: step.name })}>
    <div className="inspector-head">
      <div className="settings-row-main">
        <span className="preset-step-number" aria-hidden="true">{index + 1}</span>
        <strong className="step-name">{step.name}</strong>
        <span className={kindPillClass}>
          {kind === "gate" && <CirclePause className="size-3" aria-hidden="true" />}
          {kind === "trigger" && <Zap className="size-3" aria-hidden="true" />}
          {stepKindLabel(step)}
        </span>
        {timeout && <span className="ticket-meta">{t("Тайм-аут {timeout}", { timeout })}</span>}
        {idleTimeout && <span className="ticket-meta">{t("Тайм-аут бездействия {timeout}", { timeout: idleTimeout })}</span>}
      </div>
      <Button type="button" variant="ghost" size="sm" onClick={onClose} aria-label={t("Закрыть подробности шага")}><X className="size-3.5" aria-hidden="true" />{t("Закрыть")}</Button>
    </div>
    {step.gate && <>
      {step.gate.message && <div className="inspector-block">
        <h3 className="label">{t("Сообщение gate")}</h3>
        <pre className="inspector-prompt">{step.gate.message}</pre>
      </div>}
      {step.gate.details && <div className="inspector-block">
        <h3 className="label">{t("Файл с подробностями")}</h3>
        <span className="inspector-file-label"><FileCode2 className="size-3.5" aria-hidden="true" /><code>{step.gate.details}</code></span>
      </div>}
      {step.gate.questions && <div className="inspector-block">
        <h3 className="label">{t("Файл с вопросами")}</h3>
        <span className="inspector-file-label"><FileCode2 className="size-3.5" aria-hidden="true" /><code>{step.gate.questions}</code></span>
        {step.gate.answer_step && <p className="field-hint">{tx("Ответы возвращают задачу на шаг {step}.", { step: <code>{step.gate.answer_step}</code> })}</p>}
      </div>}
    </>}
    {step.trigger && <>
      <div className="inspector-block">
        <h3 className="label">{t("Целевой пайплайн")}</h3>
        <span className="inspector-file-label"><Zap className="size-3.5" aria-hidden="true" /><code>{step.trigger.pipeline || step.trigger.preset}</code></span>
      </div>
      {triggerVars.length > 0 && <div className="inspector-block">
        <h3 className="label">{t("Переменные")}</h3>
        <dl className="inspector-vars">
          {triggerVars.map(([name, value]) => <div key={name} className="inspector-var">
            <dt><code>{name}</code></dt>
            <dd><code>{value}</code></dd>
          </div>)}
        </dl>
      </div>}
    </>}
    {step.run && <div className="inspector-block">
      <h3 className="label">{kind === "agent" ? t("Вызов") : t("Команда@step")}</h3>
      <pre className="inspector-code">{step.run}</pre>
    </div>}
    {scripts.map(script => <div key={script.path} className="inspector-block">
      <h3 className="inspector-file-label"><FileCode2 className="size-3.5" aria-hidden="true" /><code>factory/{script.path}</code></h3>
      <pre className="inspector-code">{script.content.replace(/\n$/, "")}</pre>
    </div>)}
    {uniqueAgents.map((stepAgent, agentIndex) => {
      const fileAgent = agentsByName.get(stepAgent.name);
      const overridden = agentOverridden(stepAgent, fileAgent);
      const frontMatter = agentFrontMatter(fileAgent);
      return <div key={`${stepAgent.name}-${agentIndex}`} className="inspector-agent">
        <div className="inspector-agent-head">
          <span className="inspector-file-label"><code>{fileAgent?.source || `factory/agents/${stepAgent.name}.md`}</code></span>
          <AgentBadge agent={stepAgent} />
          {overridden && <span className="pill pill-info">{t("Переопределён")}</span>}
          {overridden && fileAgent && <span className="ticket-meta">{t("В файле: {harness}", { harness: harnessLabel(fileAgent.harness) })}{fileAgent.model ? ` · ${fileAgent.model}` : ` ${t("по умолчанию")}`}</span>}
        </div>
        {frontMatter && <div className="inspector-block">
          <h4 className="label">Front matter</h4>
          <pre className="inspector-code">{`---\n${frontMatter}\n---`}</pre>
        </div>}
        <div className="inspector-block">
          <h4 className="label">{t("Промпт")}</h4>
          {fileAgent?.prompt
            ? <pre className="inspector-prompt">{fileAgent.prompt}</pre>
            : <p className="ticket-meta">{t("Промпт недоступен.")}</p>}
        </div>
      </div>;
    })}
    {!step.run && !step.gate && !step.trigger && !scripts.length && !uniqueAgents.length && <p className="ticket-meta">{t("Нет сведений о команде или скрипте.")}</p>}
  </section>;
}

function AgentGroupRow({ group, fileAgentsByName }) {
  const [open, setOpen] = useState(false);
  const { primary, variants, pipelines, uses, harnesses, prompt } = group;
  const multi = variants.length > 1;
  const usageLabel = !pipelines.length
    ? t("Без пайплайна")
    : pipelines.length <= 3
      ? pipelines.join(", ")
      : countOf(pipelines.length, "пайплайн", "пайплайна", "пайплайнов");

  return <li className="agent-row" data-expanded={open || undefined}>
    <button type="button" className="agent-row-toggle" aria-expanded={open} onClick={() => setOpen(value => !value)}>
      <ChevronRight className="size-4 step-chevron" aria-hidden="true" />
      <span className="agent-row-marks">
        {harnesses.map(harness => <HarnessMark key={harness} harness={harness} className="size-4" />)}
      </span>
      <span className="agent-row-name">
        <strong>{primary.name}</strong>
        {multi && <span className="pill">{t("{count} · один промпт", { count: countOf(variants.length, "вариант", "варианта", "вариантов") })}</span>}
      </span>
      <span className="agent-row-summary">
        {multi
          ? <span className="ticket-meta">{variants.map(v => v.name).join(", ")}</span>
          : primary.model
            ? <span className="ticket-meta">{harnessLabel(primary.harness)} · <code>{primary.model}</code></span>
            : <span className="ticket-meta">{agentSummary(primary)}</span>}
        <span className="ticket-meta agent-row-usage">{usageLabel}</span>
      </span>
    </button>
    {open && <div className="inspector agent-inspector">
      {multi
        ? <div className="inspector-block">
          <h3 className="label">{t("Варианты с этим промптом")}</h3>
          <ul className="inspector-variants">{variants.map(variant => {
            const frontMatter = agentFrontMatter(variant);
            const variantPipelines = variant.pipelines || variant.presets || [];
            const variantUses = variant.uses?.length
              ? variant.uses.map(use => ({ ...use, pipeline: use.pipeline || use.preset || "" }))
              : variantPipelines.map(pipeline => ({ pipeline, step: "", harness: variant.harness, model: variant.model || "" }));
            return <li key={variant.name} className="inspector-variant">
              <div className="inspector-agent-head">
                <HarnessMark harness={variant.harness} className="size-4" />
                <code>{variant.source || `factory/agents/${variant.name}.md`}</code>
                <span className="ticket-meta">{variant.model ? `${harnessLabel(variant.harness)} · ${variant.model}` : agentSummary(variant)}</span>
              </div>
              {frontMatter && <pre className="inspector-code">{`---\n${frontMatter}\n---`}</pre>}
              {variantUses.length > 0 && <ul className="inspector-uses">{variantUses.map((use, idx) => <li key={`${use.pipeline}-${use.step}-${idx}`}>
                <span className="inspector-use-target"><code>{use.pipeline}</code>{use.step && <><span>→</span><code>{use.step}</code></>}</span>
                <AgentBadge agent={{ name: variant.name, harness: use.harness, model: use.model }} step={use.step || variant.name} />
                {agentOverridden(use, variant) && <span className="pill pill-info">{t("Переопределён")}</span>}
              </li>)}</ul>}
            </li>;
          })}</ul>
        </div>
        : <>
          <div className="inspector-agent-head">
            <span className="inspector-file-label"><code>{primary.source || `factory/agents/${primary.name}.md`}</code></span>
            <span className="ticket-meta">{harnessLabel(primary.harness)}{primary.model ? ` · ${primary.model}` : ` ${t("по умолчанию")}`}</span>
          </div>
          {agentFrontMatter(primary) && <div className="inspector-block">
            <h3 className="label">Front matter</h3>
            <pre className="inspector-code">{`---\n${agentFrontMatter(primary)}\n---`}</pre>
          </div>}
          {uses.length > 0 && <div className="inspector-block">
            <h3 className="label">{t("Где используется")}</h3>
            <ul className="inspector-uses">{uses.map((use, idx) => {
              const fileAgent = fileAgentsByName.get(use.agent) || primary;
              const usePipeline = use.pipeline || use.preset || "";
              return <li key={`${usePipeline}-${use.step}-${idx}`}>
                <span className="inspector-use-target"><code>{usePipeline}</code>{use.step && <><span>→</span><code>{use.step}</code></>}</span>
                <AgentBadge agent={{ name: fileAgent.name, harness: use.harness, model: use.model }} step={use.step || fileAgent.name} />
                {agentOverridden(use, fileAgent) && <span className="pill pill-info">{t("Переопределён")}</span>}
              </li>;
            })}</ul>
          </div>}
        </>}
      <div className="inspector-block">
        <h3 className="label">{multi ? t("Общий промпт") : t("Промпт")}</h3>
        {prompt
          ? <pre className="inspector-prompt">{prompt}</pre>
          : <p className="ticket-meta">{t("Текста промпта нет.")}</p>}
      </div>
    </div>}
  </li>;
}

function FactoryAutomationRow({ automation }) {
  const pipeline = automation.pipeline || automation.preset || "";
  const runsOn = automation.runs_on || [];
  const vars = sortedEntries(automation.vars);
  return <li className="settings-row factory-automation-row">
    <div className="settings-row-main">
      <strong>{automation.name}</strong>
      <span className="pill">{automation.source === "file" ? t("Файл") : t("Приложение")}</span>
      {pipeline && <span className="ticket-meta">{tx("Пайплайн {name}", { name: <code>{pipeline}</code> })}</span>}
      {(automation.harness || automation.model) && <span className="agent-badge preset-override-badge" data-harness={automation.harness || undefined}>
        {automation.harness && <HarnessMark harness={automation.harness} className="agent-badge-mark" />}
        <span>{automation.harness ? harnessLabel(automation.harness) : t("Своя модель")}</span>
        {automation.model && <span className="agent-badge-model">{automation.model}</span>}
      </span>}
      {runsOn.length > 0 && <span className="preset-runs-on" aria-label={t("Выполняется на {labels}", { labels: runsOn.join(", ") })}>
        <span className="ticket-meta">{t("Выполняется на")}</span>
        {runsOn.map(label => <span key={label} className="runner-label">{label}</span>)}
      </span>}
    </div>
    <span className="preset-source">
      {automation.source === "file"
        ? <><FileCode2 className="size-3" aria-hidden="true" /><code>{automation.location || `factory/automations/${automation.name}.md`}</code></>
        : <a className="settings-link" href="#/automations">{t("Управляется в автоматизациях")}</a>}
    </span>
    <div className="factory-automation-meta ticket-meta">
      {automation.schedule
        ? <span>{tx("Расписание {schedule}", { schedule: <code>{automation.schedule}</code> })}{automation.timezone ? ` ${automation.timezone}` : ""}</span>
        : <span>{t("Вручную")}</span>}
      {automation.repo && <span>{automation.repo}{automation.base_branch ? <> · <code>{automation.base_branch}</code></> : null}</span>}
      {vars.length > 0 && <span className="preset-meta-vars">{vars.map(([name, value]) => <code key={name}>{name}={value}</code>)}</span>}
    </div>
  </li>;
}

export function FactoryPage({ role = "admin", onSignedOut }) {
  const { data, error, refreshing, retrying, retry } = useResource(["/api/v1/factory"], onSignedOut);
  const [factoryRes] = data || [];
  const [showPipelineSpecific, setShowPipelineSpecific] = useState(false);
  const [showUnused, setShowUnused] = useState(false);
  const pipelineList = factoryRes?.pipelines || factoryRes?.presets || [];
  const agentList = factoryRes?.agents || [];
  const automationList = factoryRes?.automations || [];
  const defaultPipeline = factoryRes?.default_pipeline || factoryRes?.default || "";
  const locations = factoryEditLocations(factoryRes);
  const layoutLabel = factoryLayoutLabel(factoryRes?.layout);
  const isConsolidated = factoryRes?.layout === "consolidated";
  const agentsByName = new Map(agentList.map(agent => [agent.name, agent]));
  const linkedByPipeline = automationsByPipeline(automationList);
  const grouped = groupAgents(agentList);
  const pipelineSpecificCount = grouped.pipelineGroups.reduce((sum, entry) => sum + entry.groups.length, 0);
  const hasActiveAgents = grouped.primary.length > 0 || pipelineSpecificCount > 0;
  const loading = !data && !error;

  return <>
    <SettingsHead
      title={t("Фабрика")}
      sub={data && factorySummaryLine(pipelineList, agentList, automationList)}
      loading={loading}
      refreshing={Boolean(data && refreshing)}
    />
    {data && <p className="page-note">{tx("Просмотр загруженной фабрики из {pipelines}, {agents}, {scripts} и {automations} (только чтение). Нажмите на шаг или агента, чтобы увидеть скрипт, front matter или промпт. Меняйте файлы в git и выполняйте {reload}.", {
      pipelines: <code>{locations.pipelines}</code>,
      agents: <code>{locations.agents}</code>,
      scripts: <code>{locations.scripts}</code>,
      automations: <code>{locations.automations}</code>,
      reload: <code>m-factory reload</code>,
    })}</p>}
    {error && <ErrorBanner message={error} onRetry={retry} retrying={retrying} />}
    {loading && <FactorySkeleton />}
    {data && <>
      <Facts label={t("Сведения о фабрике")}>
        {(factoryRes.name || factoryRes.description) && <Fact name={t("Название")} hint={factoryRes.description || undefined}>
          <strong>{factoryRes.name || t("Фабрика без названия")}</strong>
        </Fact>}
        <Fact name={t("Структура")}>
          <div className="settings-inline">
            {layoutLabel && <span className={cn("pill", isConsolidated && "pill-info")}>{layoutLabel}</span>}
            <code>{locations.pipelines}</code>
            {factoryRes.schema_version && <span className="ticket-meta">{t("Схема v{version}", { version: factoryRes.schema_version })}</span>}
          </div>
        </Fact>
        <Fact name={t("Пайплайн по умолчанию")} hint={tx("Задаётся в {file}.", { file: <code>{locations.default_pipeline}</code> })}>
          {defaultPipeline ? <code>{defaultPipeline}</code> : <span className="ticket-meta">{t("Не задан")}</span>}
        </Fact>
        <Fact name={t("Где редактировать")}>
          <ul className="factory-locations">
            <li><span className="ticket-meta">{t("Пайплайны")}</span> <code>{locations.pipelines}</code></li>
            <li><span className="ticket-meta">{t("Агенты")}</span> <code>{locations.agents}</code></li>
            <li><span className="ticket-meta">{t("Скрипты")}</span> <code>{locations.scripts}</code></li>
            <li><span className="ticket-meta">{t("Автоматизации из файлов")}</span> <code>{locations.automations}</code></li>
          </ul>
        </Fact>
      </Facts>
      <section className="settings-section" aria-labelledby="pipelines-title">
        <h2 id="pipelines-title" className="chart-title">{t("Пайплайны")}</h2>
        {pipelineList.length
          ? <ul className="preset-cards">{pipelineList.map(pipeline => <PipelineCard key={pipeline.name} pipeline={pipeline} isDefault={pipeline.name === defaultPipeline} agentsByName={agentsByName} linkedAutomations={linkedByPipeline.get(pipeline.name) || []} />)}</ul>
          : <p className="empty">{isConsolidated
            ? tx("Пайплайнов пока нет. Добавьте пайплайн в {section} файла {file} и выполните {reload}.", { section: <code>pipelines:</code>, file: <code>{locations.pipelines}</code>, reload: <code>m-factory reload</code> })
            : tx("Пайплайнов пока нет. Добавьте YAML-файл в {dir} и выполните {reload}.", { dir: <code>{locations.pipelines}</code>, reload: <code>m-factory reload</code> })}</p>}
      </section>
      <section className="settings-section" aria-labelledby="agents-title">
        <h2 id="agents-title" className="chart-title">{t("Агенты")}</h2>
        {agentList.length
          ? <>
            {grouped.primary.length > 0 && <div className="agent-section-group">
              {grouped.hasShared && <h3 className="label">{t("Переиспользуемые роли")}</h3>}
              <ul className="list" aria-label={grouped.hasShared ? t("Переиспользуемые агенты") : t("Агенты")}>
                {grouped.primary.map(group => <AgentGroupRow key={group.key} group={group} fileAgentsByName={agentsByName} />)}
              </ul>
            </div>}
            {grouped.pipelineGroups.length > 0 && (grouped.hasShared
              ? <div className="token-revoked-section">
                <Button type="button" variant="ghost" size="sm" className="token-revoked-toggle" aria-expanded={showPipelineSpecific} onClick={() => setShowPipelineSpecific(open => !open)}>
                  <ChevronRight className={cn("size-3.5 token-revoked-chevron", showPipelineSpecific && "token-revoked-chevron-open")} aria-hidden="true" />
                  {showPipelineSpecific ? t("Скрыть агентов отдельных пайплайнов ({count})", { count: pipelineSpecificCount }) : t("Показать агентов отдельных пайплайнов ({count})", { count: pipelineSpecificCount })}
                </Button>
                {showPipelineSpecific && <div className="agent-preset-groups">{grouped.pipelineGroups.map(({ pipeline, groups }) => <div key={pipeline} className="agent-section-group">
                  <h3 className="label">{t("Только в {pipeline}", { pipeline })}</h3>
                  <ul className="list" aria-label={t("Агенты только в {pipeline}", { pipeline })}>
                    {groups.map(group => <AgentGroupRow key={group.key} group={group} fileAgentsByName={agentsByName} />)}
                  </ul>
                </div>)}</div>}
              </div>
              : <div className="agent-preset-groups">{grouped.pipelineGroups.map(({ pipeline, groups }) => <div key={pipeline} className="agent-section-group">
                <h3 className="label">{pipeline}</h3>
                <ul className="list" aria-label={t("Агенты в {pipeline}", { pipeline })}>
                  {groups.map(group => <AgentGroupRow key={group.key} group={group} fileAgentsByName={agentsByName} />)}
                </ul>
              </div>)}</div>)}
            {grouped.unused.length > 0 && (hasActiveAgents
              ? <div className="token-revoked-section">
                <Button type="button" variant="ghost" size="sm" className="token-revoked-toggle" aria-expanded={showUnused} onClick={() => setShowUnused(open => !open)}>
                  <ChevronRight className={cn("size-3.5 token-revoked-chevron", showUnused && "token-revoked-chevron-open")} aria-hidden="true" />
                  {showUnused ? t("Скрыть неиспользуемые ({count})", { count: grouped.unused.length }) : t("Показать неиспользуемые ({count})", { count: grouped.unused.length })}
                </Button>
                {showUnused && <ul className="list" aria-label={t("Неиспользуемые агенты")}>
                  {grouped.unused.map(group => <AgentGroupRow key={group.key} group={group} fileAgentsByName={agentsByName} />)}
                </ul>}
              </div>
              : <ul className="list" aria-label={t("Неиспользуемые агенты")}>
                {grouped.unused.map(group => <AgentGroupRow key={group.key} group={group} fileAgentsByName={agentsByName} />)}
              </ul>)}
          </>
          : <p className="empty">{tx("Агентов нет. Добавьте Markdown-файл в {dir} и вызовите его из шага через {call}.", { dir: <code>{locations.agents}</code>, call: <code>agent: &lt;name&gt;</code> })}</p>}
      </section>
      <section className="settings-section" aria-labelledby="automations-title">
        <div className="section-head">
          <h2 id="automations-title" className="chart-title">{t("Связанные автоматизации")}</h2>
          <a className="settings-link" href="#/automations">{t("Открыть автоматизации")}</a>
        </div>
        {automationList.length
          ? <ul className="list" aria-label={t("Связанные автоматизации")}>{automationList.map(automation => <FactoryAutomationRow key={automation.name} automation={automation} />)}</ul>
          : <p className="empty">{role === "viewer"
            ? t("С этой фабрикой пока не связано ни одной автоматизации.")
            : tx("С этой фабрикой пока не связано ни одной автоматизации. Добавьте Markdown-файл в {dir} и выполните {reload} или создайте автоматизацию в разделе {link}.", { dir: <code>{locations.automations}</code>, reload: <code>m-factory reload</code>, link: <a className="settings-link" href="#/automations">{t("Автоматизации")}</a> })}</p>}
      </section>
    </>}
  </>;
}

export { FactoryPage as PipelinesPage };
