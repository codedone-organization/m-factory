import React, { useCallback, useEffect, useRef, useState } from "react";
import { ArrowLeft, FolderGit2, LoaderCircle, Play, Plus } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { Select } from "@/components/ui/select";
import { api, SignedOutError } from "./api.js";
import { onlineHarnessSet } from "./automations.js";
import { t, tx } from "./i18n.js";
import { canStart, harnessOptionLabel, hasOnlineRunner, initialInputValues, initialPipeline, keyFor, modelPlaceholder, pipelineInputs, runRequest, supportedHarnesses, titleOf } from "./new-job.js";
import { jobHref } from "./routes.js";
import { RepositoryOptions, repositoryLead } from "./forge-mark.jsx";
import { pipelinesFor } from "./pipeline-usage.js";
import { TagPicker } from "./tags.jsx";

function NewJobSkeleton() {
  return <div className="new-job page-skeleton new-job-skeleton" role="status" aria-busy="true">
    <span className="sr-only">{t("Загрузка пайплайнов")}</span>
    <div aria-hidden="true">
      <span className="skeleton skeleton-label skeleton-field-label" style={{ width: "76px" }} />
      <span className="skeleton skeleton-control" />
    </div>
    <div aria-hidden="true">
      <span className="skeleton skeleton-label skeleton-field-label" style={{ width: "48px" }} />
      <span className="skeleton skeleton-control" />
      <div className="preset-about">
        <span className="skeleton skeleton-text" style={{ width: "62%" }} />
        <div className="preset-steps">
          <span className="skeleton skeleton-pill" style={{ width: "74px" }} />
          <span className="skeleton skeleton-pill" style={{ width: "88px" }} />
          <span className="skeleton skeleton-pill" style={{ width: "68px" }} />
        </div>
      </div>
    </div>
    <div className="new-job-fields-row" aria-hidden="true">
      <div>
        <span className="skeleton skeleton-label skeleton-field-label" style={{ width: "110px" }} />
        <span className="skeleton skeleton-control" />
      </div>
      <div>
        <span className="skeleton skeleton-label skeleton-field-label" style={{ width: "96px" }} />
        <span className="skeleton skeleton-control" />
      </div>
    </div>
    <div aria-hidden="true">
      <span className="skeleton skeleton-label skeleton-field-label" style={{ width: "54px" }} />
      <span className="skeleton skeleton-textarea" />
      <span className="skeleton skeleton-meta" style={{ width: "210px", marginTop: "6px" }} />
    </div>
    <div className="new-job-actions" aria-hidden="true">
      <span className="skeleton skeleton-button" style={{ width: "108px", height: "36px" }} />
      <span className="skeleton skeleton-meta" style={{ width: "96px" }} />
    </div>
  </div>;
}

function NewJobNoRepos({ isAdmin }) {
  return <section className="panel empty-panel new-job-empty" aria-labelledby="new-job-empty-title">
    <div className="empty-panel-head">
      <FolderGit2 className="size-5" aria-hidden="true" />
      <h2 id="new-job-empty-title" className="chart-title">{t("Нет подключённых репозиториев")}</h2>
    </div>
    <p className="page-note">
      {isAdmin
        ? t("Чтобы запустить задачу, подключите хотя бы один репозиторий Gitea или GitHub.")
        : t("Репозитории пока не подключены. Попросите администратора подключить репозиторий, чтобы запускать задачи.")}
    </p>
    <div className="empty-panel-actions">
      {isAdmin && <Button asChild>
        <a href="#/settings/projects">
          <Plus className="size-4" aria-hidden="true" />
          {t("Подключить репозиторий")}
        </a>
      </Button>}
      <Button asChild variant="outline">
        <a href="#/jobs">{t("Назад к задачам")}</a>
      </Button>
    </div>
  </section>;
}

// NewJobPage starts a job through the run API, like curl or a tracker would.
export function NewJobPage({ role = "admin", onSignedOut }) {
  const [options, setOptions] = useState(null);
  const [pipeline, setPipeline] = useState("");
  const [repo, setRepo] = useState("");
  const [baseBranch, setBaseBranch] = useState("");
  const [inputs, setInputs] = useState({});
  const [harness, setHarness] = useState("");
  const [model, setModel] = useState("");
  const [prompt, setPrompt] = useState("");
  const [tags, setTags] = useState([]);
  const [loadError, setLoadError] = useState("");
  const [retrying, setRetrying] = useState(false);
  const [error, setError] = useState("");
  const [pending, setPending] = useState(false);
  const [starting, setStarting] = useState(false);
  const lastKey = useRef(null);
  const loadSeq = useRef(0);
  const mounted = useRef(true);
  useEffect(() => () => { mounted.current = false; }, []);

  const loadOptions = useCallback(async () => {
    const seq = ++loadSeq.current;
    const loadRunners = api("/api/v1/runners")
      .then(reply => ({ loaded: true, runners: Array.isArray(reply?.runners) ? reply.runners : [] }))
      .catch(failure => {
        if (failure instanceof SignedOutError) throw failure;
        return { loaded: false, runners: [] };
      });
    try {
      const [pipelinesRes, repositories, runners] = await Promise.all([api("/api/v1/pipelines"), api("/api/v1/repositories"), loadRunners]);
      if (!mounted.current || seq !== loadSeq.current) return;
      const pipelineList = pipelinesFor(pipelinesRes.pipelines || pipelinesRes.presets || [], "job");
      const firstPipeline = initialPipeline(pipelineList, pipelinesRes.default);
      const firstPipelineObj = pipelineList.find(item => item.name === firstPipeline);
      setOptions({
        pipelines: pipelineList,
        repositories: repositories.repositories,
        forges: repositories.forges || {},
        runners: runners.runners,
        runnersLoaded: runners.loaded,
      });
      setPipeline(firstPipeline);
      setInputs(initialInputValues(firstPipelineObj));
      setRepo(repositories.default || repositories.repositories[0] || "");
      setLoadError("");
    } catch (failure) {
      if (!mounted.current || seq !== loadSeq.current) return;
      if (failure instanceof SignedOutError) onSignedOut();
      else setLoadError(failure.message);
    }
  }, [onSignedOut]);

  useEffect(() => {
    loadOptions();
    return () => { loadSeq.current += 1; };
  }, [loadOptions]);

  const retryLoad = useCallback(async () => {
    setRetrying(true);
    try {
      await loadOptions();
    } finally {
      if (mounted.current) setRetrying(false);
    }
  }, [loadOptions]);

  const chosen = options?.pipelines.find(item => item.name === pipeline);
  const declaredInputs = pipelineInputs(chosen);
  const onlineHarnesses = onlineHarnessSet(options?.runners);

  function changeHarness(next) {
    setHarness(next);
    if (next !== harness) setModel("");
  }

  const ready = canStart({ pipeline, repo, prompt, inputs, pipelineInputs: declaredInputs }) && !pending;
  // submit creates the job, and with start also queues it for a runner.
  async function submit(event, start = false) {
    event?.preventDefault();
    if (!ready) return;
    setPending(true);
    setStarting(start);
    setError("");
    const fields = declaredInputs.length > 0 ? { pipeline, repo, prompt, inputs } : { pipeline, repo, prompt };
    if (baseBranch.trim()) fields.base_branch = baseBranch.trim();
    if (harness.trim()) fields.harness = harness.trim();
    if (model.trim()) fields.model = model.trim();
    if (tags.length) fields.tags = tags;
    if (start) fields.start = true;
    lastKey.current = keyFor(lastKey.current, fields);
    try {
      const job = await api("/m-factory/run", {
        method: "POST",
        body: runRequest({ key: lastKey.current.key, pipeline, repo, baseBranch, prompt, inputs, pipelineInputs: declaredInputs, harness, model, tags, start }),
      });
      if (mounted.current) window.location.hash = jobHref(job.id);
    } catch (failure) {
      if (!mounted.current) return;
      if (failure instanceof SignedOutError) onSignedOut();
      else setError(failure.message);
      setPending(false);
    }
  }
  function submitOnShortcut(event) {
    if (event.key === "Enter" && (event.metaKey || event.ctrlKey)) submit(event);
  }

  const title = titleOf(prompt);
  return <div className="page new-job-page">
    <a className="back-link" href="#/jobs"><ArrowLeft className="size-3.5" aria-hidden="true" />{t("Задачи")}</a>
    <header className="page-head"><h1>{t("Новая задача")}</h1></header>
    {!options && !loadError && <NewJobSkeleton />}
    {!options && loadError && <ErrorBanner message={loadError} onRetry={retryLoad} retrying={retrying} />}
    {options && !options.repositories.length && <NewJobNoRepos isAdmin={role === "admin"} />}
    {options && options.repositories.length > 0 && options.runnersLoaded && !hasOnlineRunner(options.runners) && (
      <p className="page-warning" role="status">
        {t("Нет раннеров онлайн. Задачу можно создать и запустить: она подождёт в очереди, пока не подключится раннер.")}{" "}
        <a href="#/runners">{t("Открыть раннеры")}</a>
      </p>
    )}
    {options && options.repositories.length > 0 && <form className="new-job" onSubmit={submit}>
      <div className="new-job-fields-row">
        <div>
          <label className="field-label" htmlFor="new-job-repo">{t("Репозиторий")}</label>
          <Select id="new-job-repo" value={repo} onChange={setRepo} disabled={pending || !options.repositories.length} leading={repositoryLead(options.forges, repo)}>
            <RepositoryOptions repositories={options.repositories} forges={options.forges} />
          </Select>
        </div>
        <div>
          <label className="field-label" htmlFor="new-job-base-branch">{t("Базовая ветка")} <span className="field-optional">{t("(необязательно)")}</span></label>
          <input
            id="new-job-base-branch"
            className="field-control"
            value={baseBranch}
            onChange={event => setBaseBranch(event.target.value)}
            onKeyDown={submitOnShortcut}
            placeholder={t("Ветка по умолчанию в репозитории")}
            disabled={pending}
          />
        </div>
      </div>
      {declaredInputs.length > 0 && <fieldset className="preset-inputs">
        <legend className="field-label">{t("Входные параметры пайплайна")}</legend>
        <div className="preset-inputs-grid">
          {declaredInputs.map(item => <div key={item.name} className="preset-input-field">
            <label className="field-label" htmlFor={`new-job-input-${item.name}`}>
              <code>{item.name}</code>
              {item.required ? <span className="field-required" aria-label={t("обязательно")}>*</span> : <span className="field-optional">{t("(необязательно)")}</span>}
            </label>
            <input
              id={`new-job-input-${item.name}`}
              className="field-control"
              value={inputs[item.name] ?? ""}
              onChange={event => setInputs(current => ({ ...current, [item.name]: event.target.value }))}
              onKeyDown={submitOnShortcut}
              placeholder={item.default !== undefined ? item.default : ""}
              required={item.required}
              disabled={pending}
            />
            {item.description && <p className="field-hint">{item.description}</p>}
          </div>)}
        </div>
      </fieldset>}
      <div className="new-job-fields-row">
        <div>
          <label className="field-label" htmlFor="new-job-harness">Harness <span className="field-optional">{t("(необязательно)")}</span></label>
          <Select id="new-job-harness" value={harness} onChange={changeHarness} disabled={pending}>
            <option value="">{t("По умолчанию пайплайна")}</option>
            {supportedHarnesses.map(item => <option key={item} value={item}>{harnessOptionLabel(item, onlineHarnesses)}</option>)}
          </Select>
        </div>
        <div>
          <label className="field-label" htmlFor="new-job-model">{t("Модель")} <span className="field-optional">{t("(необязательно)")}</span></label>
          <input
            id="new-job-model"
            className="field-control"
            value={model}
            onChange={event => setModel(event.target.value)}
            placeholder={modelPlaceholder(harness)}
            disabled={pending}
          />
        </div>
      </div>
      <div>
        <label className="field-label" htmlFor="new-job-tags">{t("Метки")} <span className="field-optional">{t("(необязательно)")}</span></label>
        <TagPicker id="new-job-tags" value={tags} onChange={setTags} disabled={pending} />
        <p className="field-hint">{t("Введите имя и нажмите Enter. Новая метка создастся со своим цветом.")}</p>
      </div>
      <div>
        <label className="field-label" htmlFor="new-job-prompt">{t("Промпт")}</label>
        <textarea id="new-job-prompt" className="field-control new-job-prompt" rows={8} value={prompt} onChange={event => setPrompt(event.target.value)} onKeyDown={submitOnShortcut} placeholder={t("Что должен сделать агент? Вставьте спецификацию или опишите изменение.")} disabled={pending} />
        <p className="field-hint">{title ? tx("Заголовок: {title}", { title: <strong>{title}</strong> }) : t("Первая строка станет заголовком задачи.")}</p>
      </div>
      {error && <ErrorBanner message={error} />}
      <div className="new-job-actions">
        <Button type="submit" disabled={!ready} aria-busy={(pending && !starting) || undefined}>
          {pending && !starting ? <LoaderCircle className="size-4 state-working" aria-hidden="true" /> : <Plus className="size-4" aria-hidden="true" />}
          {pending && !starting ? t("Создание") : t("Создать задачу")}
        </Button>
        <Button type="button" variant="success" disabled={!ready} onClick={() => submit(null, true)} aria-busy={(pending && starting) || undefined}>
          {pending && starting ? <LoaderCircle className="size-4 state-working" aria-hidden="true" /> : <Play className="size-4" aria-hidden="true" />}
          {pending && starting ? t("Запуск") : t("Создать и запустить")}
        </Button>
        <span className="field-hint new-job-shortcut">{t("Ctrl или ⌘ + Enter")}</span>
      </div>
    </form>}
  </div>;
}
