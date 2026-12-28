import React, { useCallback, useEffect, useRef, useState, useSyncExternalStore } from "react";
import { ArrowUp, FolderGit2, LoaderCircle, RefreshCw, Sparkles, Square, SquarePen } from "lucide-react";
import { api, SignedOutError } from "./api.js";
import { harnessLabel } from "./agents.js";
import { canSend, reloadSummary } from "./ai.js";
import { chat } from "./ai-chat.js";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { cn } from "@/lib/utils";
import { t, tx } from "./i18n.js";

const suggestions = [
  t("Какие пайплайны и агенты сейчас настроены?"),
  t("Добавь автоматизацию, которая раз в неделю обновляет зависимости"),
  t("Объясни, как устроен пайплайн по умолчанию"),
];

function Message({ message, working }) {
  const isUser = message.role === "user";
  const empty = !message.content && !message.error;
  return <article className={cn("ai-message", isUser ? "ai-message-user" : "ai-message-agent")} aria-label={isUser ? t("Вы") : "AI"}>
    <span className="ai-who">{isUser ? t("Вы") : "AI"}</span>
    <div className="ai-body">
      {!isUser && message.actions.length > 0 && <ul className="ai-actions" aria-label={t("Действия агента")}>{message.actions.map((action, index) => <li key={index}><code>{action}</code></li>)}</ul>}
      {message.content && <p className="ai-text">{message.content}</p>}
      {empty && working && <p className="ai-text ai-thinking"><LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> {t("Думает…")}</p>}
      {message.error && <p className="ai-error" role="alert">{message.error}</p>}
    </div>
  </article>;
}

export function AIPage({ onSignedOut }) {
  const [info, setInfo] = useState(null);
  const [loadError, setLoadError] = useState("");
  const { messages, draft, working } = useSyncExternalStore(chat.subscribe, chat.getState);
  const [applying, setApplying] = useState(false);
  const [applied, setApplied] = useState(null);
  const endRef = useRef(null);
  const inputRef = useRef(null);

  const load = useCallback(async () => {
    try {
      setInfo(await api("/api/v1/ai"));
      setLoadError("");
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setLoadError(failure.message);
    }
  }, [onSignedOut]);
  useEffect(() => { load(); }, [load]);
  useEffect(() => { endRef.current?.scrollIntoView?.({ block: "end" }); }, [messages]);

  // The chat outlives this page, so an answer keeps arriving while another page is open.
  async function send(text) {
    if (!canSend(text, working)) return;
    setApplied(null);
    await chat.ask(text, onSignedOut);
    inputRef.current?.focus();
  }

  function reset() {
    chat.clear();
    setApplied(null);
  }

  async function apply() {
    setApplying(true);
    setApplied(null);
    try {
      setApplied({ ok: true, text: reloadSummary(await api("/api/v1/reload", { method: "POST" })) });
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setApplied({ ok: false, text: failure.message });
    } finally {
      setApplying(false);
    }
  }

  function onKeyDown(event) {
    if (event.key === "Enter" && !event.shiftKey && !event.nativeEvent?.isComposing) {
      event.preventDefault();
      send(draft);
    }
  }

  const repositories = info?.repositories || [];
  const unavailable = info && !info.available;
  return <div className="page ai-page">
    <header className="page-head">
      <div className="page-head-main">
        <h1>AI</h1>
        <p className="page-sub">
          {info
            ? (info.model
              ? t("Агент {harness}, модель {model}. Меняет конфигурацию фабрики, репозитории только читает{count}.", { harness: harnessLabel(info.harness), model: info.model, count: repositories.length > 0 ? ` (${repositories.length})` : "" })
              : t("Агент {harness}. Меняет конфигурацию фабрики, репозитории только читает{count}.", { harness: harnessLabel(info.harness), count: repositories.length > 0 ? ` (${repositories.length})` : "" }))
            : <span className="skeleton skeleton-sub" aria-hidden="true" />}
        </p>
      </div>
      <div className="ai-head-actions">
        <Button variant="outline" size="sm" onClick={apply} disabled={applying} aria-busy={applying || undefined}>
          {applying ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" /> : <RefreshCw className="size-3.5" aria-hidden="true" />}
          {t("Применить конфигурацию")}
        </Button>
        <Button variant="outline" size="sm" onClick={reset} disabled={!messages.length && !draft}>
          <SquarePen className="size-3.5" aria-hidden="true" /> {t("Новый чат")}
        </Button>
      </div>
    </header>
    {loadError && <ErrorBanner message={loadError} onRetry={load} />}
    {unavailable && <p className="page-warning" role="status">{tx("{problem}. Установите программу или выберите другой harness в разделе {section} файла {file} и выполните {command}.", { problem: info.problem, section: <code>ai</code>, file: <code>config.yaml</code>, command: <code>m-factory reload</code> })}</p>}
    {applied && <p className={applied.ok ? "ai-applied" : "form-error"} role="status">{applied.text}</p>}

    <section className="ai-chat" aria-label={t("Чат с AI")}>
      <div className="ai-thread" aria-live="polite">
        {messages.length === 0
          ? <div className="ai-empty">
              <Sparkles aria-hidden="true" />
              <h2>{t("Спросите о фабрике или попросите её изменить")}</h2>
              <p>{tx("Агент работает в папке с конфигурацией и может править {config}, {runner} и {factory}. Подключённые репозитории ({icon} ветка по умолчанию) он только читает.", { config: <code>config.yaml</code>, runner: <code>runner.yaml</code>, factory: <code>factory/</code>, icon: <FolderGit2 className="ai-inline-icon" aria-hidden="true" /> })}</p>
              <div className="ai-suggestions">
                {suggestions.map(text => <button key={text} type="button" className="ai-suggestion" onClick={() => send(text)} disabled={working || unavailable}>{text}</button>)}
              </div>
            </div>
          : messages.map((message, index) => <Message key={index} message={message} working={working && index === messages.length - 1} />)}
        <div ref={endRef} />
      </div>
      <form className="ai-composer" onSubmit={event => { event.preventDefault(); send(draft); }}>
        <label className="sr-only" htmlFor="ai-message">{t("Сообщение для AI")}</label>
        <textarea id="ai-message" ref={inputRef} className="field-control ai-input" rows={2} value={draft} onChange={event => chat.setDraft(event.target.value)} onKeyDown={onKeyDown} placeholder={t("Напишите сообщение. Enter отправляет, Shift+Enter переносит строку.")} disabled={unavailable} />
        {working
          ? <Button type="button" variant="outline" onClick={chat.stop} aria-label={t("Остановить ответ")}><Square className="size-3.5" aria-hidden="true" /> {t("Стоп")}</Button>
          : <Button type="submit" disabled={unavailable || !canSend(draft, working)} aria-label={t("Отправить")}><ArrowUp className="size-4" aria-hidden="true" /> {t("Отправить")}</Button>}
      </form>
    </section>
  </div>;
}
