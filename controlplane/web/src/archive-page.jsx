import React, { useCallback, useEffect, useRef, useState } from "react";
import { Archive, RefreshCw, Search, X } from "lucide-react";
import { ErrorBanner } from "@/components/ui/error-banner";
import { api, SignedOutError } from "./api.js";
import { t, tx } from "./i18n.js";
import { archiveNote, archivePath, listPageSize, paginationOf } from "./jobs.js";
import { JobList } from "./jobs-page.jsx";

const noJobsRunning = new Set();
const searchDelayMillis = 300;

// ArchivePage lists the finished jobs that have left the board: done or
// cancelled and not touched for server.archive_after_days. A job is still
// there to open, and is never deleted by moving to the archive. The search box
// narrows the list by title, ID, repository, tag or pull request number.
export function ArchivePage({ onSignedOut, pageSize = listPageSize, searchDelay = searchDelayMillis }) {
  const [page, setPage] = useState(0);
  const [text, setText] = useState("");
  const [search, setSearch] = useState("");
  const [data, setData] = useState(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(true);
  const onSignedOutRef = useRef(onSignedOut);
  onSignedOutRef.current = onSignedOut;
  const latest = useRef(0);

  // The search runs once typing pauses, from the first page.
  useEffect(() => {
    const trimmed = text.trim();
    if (trimmed === search) return undefined;
    const timer = window.setTimeout(() => { setSearch(trimmed); setPage(0); }, trimmed ? searchDelay : 0);
    return () => window.clearTimeout(timer);
  }, [text, search, searchDelay]);

  const load = useCallback(async () => {
    const request = ++latest.current;
    setLoading(true);
    try {
      const result = await api(archivePath({ page, pageSize, search }));
      if (request !== latest.current) return;
      const total = typeof result.total === "number" ? result.total : 0;
      const jobs = Array.isArray(result.tickets) ? result.tickets : [];
      if (page > 0 && jobs.length === 0 && total > 0) {
        setPage(Math.max(0, Math.ceil(total / pageSize) - 1));
        return;
      }
      setData({ jobs, total, offset: typeof result.offset === "number" ? result.offset : page * pageSize, hasMore: Boolean(result.has_more), days: result.archive_after_days, search });
      setError("");
    } catch (failure) {
      if (request !== latest.current) return;
      if (failure instanceof SignedOutError) onSignedOutRef.current?.();
      else setError(failure.message || t("Не удалось загрузить архив"));
    } finally {
      if (request === latest.current) setLoading(false);
    }
  }, [page, pageSize, search]);

  useEffect(() => { load(); }, [load]);

  const pagination = data && paginationOf({ total: data.total, offset: data.offset, count: data.jobs.length, pageSize, hasMore: data.hasMore });
  function goToPage(next) {
    setPage(Math.max(0, Math.min(next, pagination ? pagination.totalPages - 1 : 0)));
    if (typeof document !== "undefined") document.documentElement.scrollTop = 0;
  }
  function clearSearch() {
    setText("");
    setSearch("");
    setPage(0);
  }

  const searching = Boolean(data?.search);
  return <div className="page jobs-page archive-page">
    <header className="page-head">
      <div className="page-head-title">
        <h1>{t("Архив")}</h1>
        {loading && data && <span className="page-refresh" role="status" aria-label={t("Обновление архива")} title={t("Обновление")}><RefreshCw className="size-3.5 state-working" aria-hidden="true" /></span>}
      </div>
    </header>
    <p className="page-note">{archiveNote(data?.days)}</p>
    <div className="archive-search" role="search">
      <Search className="archive-search-icon size-4" aria-hidden="true" />
      <input
        type="search"
        className="field-control"
        value={text}
        onChange={event => setText(event.target.value)}
        onKeyDown={event => { if (event.key === "Escape") clearSearch(); }}
        placeholder={t("Поиск по названию, репозиторию, метке или номеру PR")}
        aria-label={t("Поиск по архиву")}
        autoComplete="off"
        maxLength={200}
      />
      {text && <button type="button" className="archive-search-clear" onClick={clearSearch} aria-label={t("Очистить поиск")}><X className="size-3.5" aria-hidden="true" /></button>}
    </div>
    {error && <ErrorBanner message={error} onRetry={load} retrying={loading} />}
    {!data && loading && !error && <div className="page-skeleton" role="status" aria-busy="true"><span className="sr-only">{t("Загрузка архива")}</span></div>}
    {data && data.jobs.length === 0 && !error && (searching
      ? <p className="empty">{tx("Ничего не найдено по запросу «{search}». {reset}", { search: data.search, reset: <button type="button" className="link-button" onClick={clearSearch}>{t("Сбросить поиск")}</button> })}</p>
      : <section className="panel empty-panel" aria-labelledby="archive-empty-title">
        <div className="empty-panel-head">
          <Archive className="size-5" aria-hidden="true" />
          <h2 id="archive-empty-title" className="chart-title">{t("В архиве пока пусто")}</h2>
        </div>
        <p className="page-note">{t("Когда завершённая задача пролежит на доске в колонке «Готово» дольше положенного срока, она появится здесь.")}</p>
      </section>)}
    {data && data.jobs.length > 0 && <div className="page-updating" data-refreshing={loading || undefined}>
      {searching && <p className="archive-found" role="status">{t("Найдено: {total}", { total: data.total })}</p>}
      <JobList jobs={data.jobs} running={noJobsRunning} pagination={pagination} onPrev={() => goToPage(page - 1)} onNext={() => goToPage(page + 1)} />
    </div>}
  </div>;
}
