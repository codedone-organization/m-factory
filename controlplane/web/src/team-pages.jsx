import React, { useEffect, useRef, useState } from "react";
import { Check, Copy, LoaderCircle, RefreshCw, Shield, Trash2, UserPlus, X } from "lucide-react";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { Select } from "@/components/ui/select";
import { copyText } from "@/lib/clipboard";
import { api, SignedOutError } from "./api.js";
import { relativeTime } from "./display.jsx";
import { t, tx } from "./i18n.js";
import { dayLabel } from "./settings.js";
import { useResource } from "./settings-pages.jsx";
import { SettingsHead } from "./setup-page.jsx";

function roleBadgeClass(role) {
  if (role === "admin") return "pill pill-info";
  if (role === "member") return "pill pill-success";
  return "pill";
}

function displayRole(role) {
  if (role === "admin") return t("Админ");
  if (role === "member") return t("Участник");
  if (role === "viewer") return t("Наблюдатель");
  return role || "";
}

function SessionsSkeleton() {
  return <div className="settings-skeleton" role="status" aria-busy="true">
    <span className="sr-only">{t("Загрузка сеансов")}</span>
    <ul className="list" aria-hidden="true">
      {[["168px", "236px", true], ["144px", "212px", false]].map(([titleWidth, metaWidth, hasBadge], index) => <li key={index} className="skeleton-session-row">
        <div className="skeleton-stack skeleton-grow">
          <div className="session-title">
            <span className="skeleton skeleton-title" style={{ width: titleWidth }} />
            {hasBadge && <span className="skeleton skeleton-pill" style={{ width: "60px" }} />}
          </div>
          <span className="skeleton skeleton-meta" style={{ width: metaWidth }} />
        </div>
        <span className="skeleton skeleton-button-sm" />
      </li>)}
    </ul>
  </div>;
}

function TeamMembersSkeleton() {
  return <div className="settings-skeleton team-skeleton" role="status" aria-busy="true">
    <span className="sr-only">{t("Загрузка участников")}</span>
    <div className="skeleton-team-list" aria-hidden="true">
      {[["118px", "164px"], ["96px", "148px"], ["132px", "156px"]].map(([nameWidth, metaWidth], index) => <div key={index} className="skeleton-team-row">
        <div className="team-member-cell">
          <span className="skeleton skeleton-avatar" />
          <div className="skeleton-stack">
            <span className="skeleton skeleton-title" style={{ width: nameWidth }} />
            <span className="skeleton skeleton-meta" style={{ width: metaWidth }} />
          </div>
        </div>
        <span className="skeleton skeleton-button-sm skeleton-hide-mobile" style={{ width: "108px" }} />
        <span className="skeleton skeleton-pill skeleton-hide-mobile" style={{ width: "62px" }} />
        <span className="skeleton skeleton-meta skeleton-hide-mobile" style={{ width: "74px" }} />
        <span className="skeleton skeleton-button-sm" style={{ width: "72px" }} />
      </div>)}
    </div>
  </div>;
}

function TeamInvitesSkeleton() {
  return <div className="settings-skeleton team-skeleton" role="status" aria-busy="true">
    <span className="sr-only">{t("Загрузка приглашений")}</span>
    <div className="skeleton-team-list" aria-hidden="true">
      {["148px", "176px"].map((targetWidth, index) => <div key={index} className="skeleton-invite-row">
        <span className="skeleton skeleton-title" style={{ width: targetWidth }} />
        <span className="skeleton skeleton-pill skeleton-hide-mobile" style={{ width: "66px" }} />
        <span className="skeleton skeleton-meta skeleton-hide-mobile" style={{ width: "78px" }} />
        <div className="team-actions">
          <span className="skeleton skeleton-button-sm" style={{ width: "104px" }} />
          <span className="skeleton skeleton-button-sm" style={{ width: "68px" }} />
        </div>
      </div>)}
    </div>
  </div>;
}

export function AccountPage({ me, onSignedOut }) {
  const { data, error: loadError, refreshing, retrying, retry, reload } = useResource(["/api/v1/me/sessions"], onSignedOut, { formatError: msg => msg });
  const sessions = data ? (data[0]?.sessions || []) : null;
  const loading = !sessions && !loadError;
  const [actionError, setActionError] = useState("");
  const [busyID, setBusyID] = useState("");

  async function revoke(id, isCurrent) {
    setBusyID(id);
    setActionError("");
    try {
      await api(`/api/v1/me/sessions/${encodeURIComponent(id)}`, { method: "DELETE" });
      if (isCurrent) {
        onSignedOut?.();
        return;
      }
      await reload();
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setActionError(failure.message);
    } finally {
      setBusyID("");
    }
  }

  const user = me?.user;
  const label = user ? (user.name || user.gitea_login) : (me?.token_name || t("Сеанс входа"));

  return <>
    <SettingsHead
      title={t("Мой аккаунт")}
      sub={t("Ваш профиль, роль и активные сеансы в браузере.")}
      refreshing={Boolean(sessions && refreshing)}
    />

    <section className="panel" aria-labelledby="account-profile-heading">
      <h2 id="account-profile-heading" className="label">{t("Профиль")}</h2>
      <div className="account-profile">
        {user?.avatar_url && <img className="account-avatar" src={user.avatar_url} alt="" width="40" height="40" />}
        <div className="account-meta">
          <div className="account-name-row">
            <strong>{label}</strong>
            <span className={roleBadgeClass(me?.role)}>{displayRole(me?.role)}</span>
          </div>
          {user && <p className="ticket-meta">@{user.gitea_login}{user.email ? ` · ${user.email}` : ""}</p>}
          {!user && <p className="ticket-meta">{tx("Вход выполнен по операторскому токену {token}", { token: <code>{me?.token_name}</code> })}</p>}
        </div>
      </div>
    </section>

    <section className="panel" aria-labelledby="account-sessions-heading">
      <h2 id="account-sessions-heading" className="label">{t("Активные сеансы")}</h2>
      {loadError && <ErrorBanner message={loadError} onRetry={retry} retrying={retrying} />}
      {actionError && <ErrorBanner message={actionError} />}
      {loading && <SessionsSkeleton />}
      {sessions && sessions.length === 0 && <p className="page-note">{t("Нет активных сеансов в браузере.")}</p>}
      {sessions && sessions.length > 0 && <ul className="list session-list">
        {sessions.map(sess => {
          const revoking = busyID === sess.id;
          return <li key={sess.id} className="session-item">
            <div className="session-info">
              <div className="session-title">
                <strong>{sess.user_agent || t("Сеанс в браузере")}</strong>
                {sess.current && <span className="pill pill-success">{t("Текущий")}</span>}
              </div>
              <p className="ticket-meta">
                {sess.ip_address ? `${sess.ip_address} · ` : ""}
                {tx("Активен {time}", { time: <time dateTime={sess.last_seen_at}>{relativeTime(sess.last_seen_at)}</time> })}
                {" · "}{t("Создан {day}", { day: dayLabel(sess.created_at) })}
              </p>
            </div>
            <Button variant="outline" size="sm" aria-label={t("Отозвать сеанс {session}", { session: sess.user_agent || t("Сеанс в браузере") })} onClick={() => revoke(sess.id, sess.current)} disabled={Boolean(busyID)} aria-busy={revoking || undefined}>
              {revoking
                ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />
                : <Trash2 className="size-3.5" aria-hidden="true" />}
              {revoking ? t("Отзыв") : t("Отозвать")}
            </Button>
          </li>;
        })}
      </ul>}
    </section>
  </>;
}

export function TeamPage({ onSignedOut }) {
  const { data, error: loadError, refreshing, retrying, retry, reload } = useResource(
    ["/api/v1/team/members", "/api/v1/team/invites"],
    onSignedOut,
    { formatError: msg => msg },
  );
  const members = data ? (data[0]?.members || []) : null;
  const invites = data ? (data[1]?.invites || []) : null;
  const loading = !data && !loadError;
  const [actionError, setActionError] = useState("");
  const [busyAction, setBusyAction] = useState(null);
  const [targetType, setTargetType] = useState("gitea");
  const [targetValue, setTargetValue] = useState("");
  const [inviteRole, setInviteRole] = useState("member");
  const [creating, setCreating] = useState(false);
  const [inviteBanner, setInviteBanner] = useState(null);
  const [copied, setCopied] = useState(false);
  const [copyError, setCopyError] = useState("");
  const copyTimer = useRef(null);

  useEffect(() => () => { window.clearTimeout(copyTimer.current); }, []);

  const activeAdminCount = (members || []).filter(m => m.role === "admin" && !m.disabled_at).length;
  const anyRowBusy = Boolean(busyAction);

  async function updateMember(id, patch, kind) {
    if (busyAction) return;
    setBusyAction({ id, kind });
    setActionError("");
    try {
      await api(`/api/v1/team/members/${encodeURIComponent(id)}`, { method: "PATCH", body: patch });
      await reload();
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setActionError(failure.message);
    } finally {
      setBusyAction(null);
    }
  }

  async function createInvite(event) {
    event.preventDefault();
    const val = targetValue.trim();
    if (!val || creating) return;
    setCreating(true);
    setActionError("");
    window.clearTimeout(copyTimer.current);
    setCopied(false);
    setCopyError("");
    try {
      const body = targetType === "gitea"
        ? { role: inviteRole, gitea_login: val }
        : { role: inviteRole, email: val };
      const created = await api("/api/v1/team/invites", { method: "POST", body });
      setInviteBanner({ url: created.invite_url, invite: created.invite });
      setTargetValue("");
      await reload();
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setActionError(failure.message);
    } finally {
      setCreating(false);
    }
  }

  async function regenerateInvite(id) {
    if (busyAction) return;
    setBusyAction({ id, kind: "regenerate" });
    setActionError("");
    window.clearTimeout(copyTimer.current);
    setCopied(false);
    setCopyError("");
    try {
      const regen = await api(`/api/v1/team/invites/${encodeURIComponent(id)}/regenerate`, { method: "POST" });
      setInviteBanner({ url: regen.invite_url, invite: regen.invite });
      await reload();
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setActionError(failure.message);
    } finally {
      setBusyAction(null);
    }
  }

  async function revokeInvite(id) {
    if (busyAction) return;
    setBusyAction({ id, kind: "revoke" });
    setActionError("");
    try {
      await api(`/api/v1/team/invites/${encodeURIComponent(id)}`, { method: "DELETE" });
      await reload();
    } catch (failure) {
      if (failure instanceof SignedOutError) onSignedOut?.();
      else setActionError(failure.message);
    } finally {
      setBusyAction(null);
    }
  }

  async function copyInviteURL() {
    if (!inviteBanner?.url) return;
    setCopyError("");
    try {
      await copyText(inviteBanner.url);
      setCopied(true);
      window.clearTimeout(copyTimer.current);
      copyTimer.current = window.setTimeout(() => setCopied(false), 2000);
    } catch {
      setCopied(false);
      setCopyError(t("Не удалось скопировать автоматически. Выделите ссылку и скопируйте её."));
    }
  }

  function dismissInviteBanner() {
    window.clearTimeout(copyTimer.current);
    setInviteBanner(null);
    setCopied(false);
    setCopyError("");
  }

  return <>
    <SettingsHead
      title={t("Команда")}
      sub={t("Приглашайте коллег, управляйте ролями и отзывайте доступ без повторного развёртывания.")}
      refreshing={Boolean(data && refreshing)}
    />

    {loadError && <ErrorBanner message={loadError} onRetry={retry} retrying={retrying} />}
    {actionError && <ErrorBanner message={actionError} />}

    <section className="panel" aria-labelledby="team-invite-heading">
      <h2 id="team-invite-heading" className="label"><UserPlus className="size-3.5" aria-hidden="true" /> {t("Пригласить участника")}</h2>
      <form className="team-invite-form" onSubmit={createInvite}>
        <div className="team-invite-fields">
          <label className="sr-only" htmlFor="invite-target-type">{t("Тип адресата")}</label>
          <Select id="invite-target-type" value={targetType} onChange={setTargetType} disabled={creating}>
            <option value="gitea">{t("Имя пользователя Gitea")}</option>
            <option value="email">Email</option>
          </Select>
          <label className="sr-only" htmlFor="invite-target-value">{targetType === "gitea" ? t("Имя пользователя Gitea") : t("Адрес email")}</label>
          <input
            id="invite-target-value"
            className="field-control"
            type={targetType === "email" ? "email" : "text"}
            placeholder={targetType === "gitea" ? "alice" : "alice@company.com"}
            value={targetValue}
            onChange={e => setTargetValue(e.target.value)}
            disabled={creating}
          />
          <label className="sr-only" htmlFor="invite-role">{t("Роль")}</label>
          <Select id="invite-role" value={inviteRole} onChange={setInviteRole} disabled={creating}>
            <option value="member">{t("Участник")}</option>
            <option value="viewer">{t("Наблюдатель")}</option>
            <option value="admin">{t("Админ")}</option>
          </Select>
          <Button type="submit" disabled={creating || !targetValue.trim()} aria-busy={creating || undefined}>
            {creating && <LoaderCircle className="size-4 state-working" aria-hidden="true" />}
            {creating ? t("Создание") : t("Создать приглашение")}
          </Button>
        </div>
      </form>
      {inviteBanner && <div className="team-invite-banner" role="status">
        <p>{tx("{link} — передайте её коллеге напрямую. Повторно она не будет показана.", { link: <strong>{t("Одноразовая ссылка-приглашение")}</strong> })}</p>
        <div className="team-invite-url-row">
          <code className="team-invite-url">{inviteBanner.url}</code>
          <Button type="button" variant="outline" size="sm" onClick={copyInviteURL}>
            {copied ? <Check className="size-3.5" aria-hidden="true" /> : <Copy className="size-3.5" aria-hidden="true" />}
            {copied ? t("Скопировано") : t("Копировать ссылку")}
          </Button>
          <Button type="button" variant="ghost" size="sm" onClick={dismissInviteBanner} aria-label={t("Скрыть ссылку-приглашение")}>
            <X className="size-3.5" aria-hidden="true" />
            {t("Готово")}
          </Button>
        </div>
        {copyError && <p className="form-error" role="alert">{copyError}</p>}
      </div>}
    </section>

    <section className="panel" aria-labelledby="team-members-heading">
      <h2 id="team-members-heading" className="label"><Shield className="size-3.5" aria-hidden="true" /> {t("Участники")}</h2>
      {loading && <TeamMembersSkeleton />}
      {members && members.length === 0 && <p className="page-note">{tx("В команде пока нет участников из Gitea. Создайте приглашение выше или настройте {setting}.", { setting: <code>auth.bootstrap_admin</code> })}</p>}
      {members && members.length > 0 && <div className="table-scroll">
        <table className="data-table">
          <thead>
            <tr><th scope="col">{t("Участник")}</th><th scope="col">{t("Роль")}</th><th scope="col">{t("Статус")}</th><th scope="col">{t("Последний визит")}</th><th scope="col"><span className="sr-only">{t("Действия")}</span></th></tr>
          </thead>
          <tbody>
            {members.map(member => {
              const isDisabled = Boolean(member.disabled_at);
              const isSoleAdmin = member.role === "admin" && !isDisabled && activeAdminCount <= 1;
              const rowBusy = busyAction?.id === member.id;
              const updatingRole = rowBusy && busyAction.kind === "role";
              const togglingStatus = rowBusy && (busyAction.kind === "disable" || busyAction.kind === "enable");
              return <tr key={member.id} data-member={member.gitea_login || member.id}>
                <td>
                  <div className="team-member-cell">
                    {member.avatar_url && <img className="team-avatar" src={member.avatar_url} alt="" width="24" height="24" />}
                    <div>
                      <strong>{member.name || member.gitea_login}</strong>
                      <div className="ticket-meta">@{member.gitea_login}{member.email ? ` · ${member.email}` : ""}</div>
                    </div>
                  </div>
                </td>
                <td>
                  <div className="team-role-cell">
                    <Select
                      aria-label={t("Роль для {member}", { member: member.gitea_login || member.id })}
                      aria-busy={updatingRole || undefined}
                      className="role-select"
                      value={member.role}
                      disabled={anyRowBusy || isSoleAdmin}
                      title={isSoleAdmin ? t("Нужен хотя бы один активный админ") : undefined}
                      onChange={role => updateMember(member.id, { role }, "role")}
                    >
                      <option value="admin">{t("Админ")}</option>
                      <option value="member">{t("Участник")}</option>
                      <option value="viewer">{t("Наблюдатель")}</option>
                    </Select>
                    {updatingRole && <LoaderCircle className="size-3.5 state-working text-muted-foreground" aria-hidden="true" />}
                  </div>
                </td>
                <td><span className={isDisabled ? "pill pill-warning" : "pill pill-success"}>{isDisabled ? t("Отключён") : t("Активен")}</span></td>
                <td className="ticket-meta">{member.last_seen_at ? relativeTime(member.last_seen_at) : t("Никогда")}</td>
                <td className="team-actions-cell">
                  <div className="team-actions">
                    {isDisabled
                      ? <Button variant="outline" size="sm" aria-label={t("Включить снова {member}", { member: member.gitea_login || member.id })} disabled={anyRowBusy} aria-busy={togglingStatus || undefined} onClick={() => updateMember(member.id, { disabled: false }, "enable")}>
                        {togglingStatus && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
                        {togglingStatus ? t("Включение") : t("Включить снова")}
                      </Button>
                      : <Button variant="outline" size="sm" className="text-danger" aria-label={t("Отключить {member}", { member: member.gitea_login || member.id })} disabled={anyRowBusy || isSoleAdmin} aria-busy={togglingStatus || undefined} title={isSoleAdmin ? t("Нужен хотя бы один активный админ") : undefined} onClick={() => updateMember(member.id, { disabled: true }, "disable")}>
                        {togglingStatus && <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />}
                        {togglingStatus ? t("Отключение") : t("Отключить")}
                      </Button>}
                  </div>
                </td>
              </tr>;
            })}
          </tbody>
        </table>
      </div>}
    </section>

    <section className="panel" aria-labelledby="team-invites-heading">
      <h2 id="team-invites-heading" className="label">{t("Ожидающие приглашения")}</h2>
      {loading && <TeamInvitesSkeleton />}
      {invites && invites.length === 0 && <p className="page-note">{t("Нет ожидающих приглашений.")}</p>}
      {invites && invites.length > 0 && <div className="table-scroll">
        <table className="data-table">
          <thead>
            <tr><th scope="col">{t("Адресат")}</th><th scope="col">{t("Роль")}</th><th scope="col">{t("Истекает")}</th><th scope="col"><span className="sr-only">{t("Действия")}</span></th></tr>
          </thead>
          <tbody>
            {invites.map(inv => {
              const target = inv.gitea_login ? `gitea:${inv.gitea_login}` : inv.email;
              const rowBusy = busyAction?.id === inv.id;
              const regenerating = rowBusy && busyAction.kind === "regenerate";
              const revoking = rowBusy && busyAction.kind === "revoke";
              return <tr key={inv.id} data-invite={inv.id}>
                <td><code>{target}</code></td>
                <td><span className={roleBadgeClass(inv.role)}>{displayRole(inv.role)}</span></td>
                <td className="ticket-meta">{dayLabel(inv.expires_at)}</td>
                <td className="team-actions-cell">
                  <div className="team-actions">
                    <Button variant="ghost" size="sm" aria-label={t("Создать новую ссылку-приглашение для {target}", { target })} disabled={anyRowBusy} aria-busy={regenerating || undefined} onClick={() => regenerateInvite(inv.id)}>
                      {regenerating
                        ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />
                        : <RefreshCw className="size-3.5" aria-hidden="true" />}
                      {regenerating ? t("Обновление@regenerate") : t("Новая ссылка")}
                    </Button>
                    <Button variant="ghost" size="sm" className="text-danger" aria-label={t("Отозвать приглашение для {target}", { target })} disabled={anyRowBusy} aria-busy={revoking || undefined} onClick={() => revokeInvite(inv.id)}>
                      {revoking
                        ? <LoaderCircle className="size-3.5 state-working" aria-hidden="true" />
                        : <Trash2 className="size-3.5" aria-hidden="true" />}
                      {revoking ? t("Отзыв") : t("Отозвать")}
                    </Button>
                  </div>
                </td>
              </tr>;
            })}
          </tbody>
        </table>
      </div>}
    </section>
  </>;
}
