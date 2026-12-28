import React, { useEffect, useRef, useState } from "react";
import { LoaderCircle } from "lucide-react";
import { Brand } from "@/components/ui/brand";
import { Button } from "@/components/ui/button";
import { ErrorBanner } from "@/components/ui/error-banner";
import { api, SignedOutError } from "./api.js";
import { t, tx } from "./i18n.js";

const oauthErrorMessages = {
  disabled: t("Ваша учётная запись отключена. Чтобы вернуть доступ, обратитесь к администратору."),
  not_invited: t("Ваша учётная запись Gitea не приглашена в этот экземпляр M-Factory. Попросите у администратора ссылку-приглашение."),
  oauth_denied: t("Вход через Gitea отменён."),
  oauth_failed: t("Не удалось завершить вход через Gitea. Попробуйте ещё раз."),
};

function parseHashError(hash) {
  const queryIndex = hash.indexOf("?");
  if (queryIndex < 0) return "";
  const params = new URLSearchParams(hash.slice(queryIndex + 1));
  const code = params.get("error") || "";
  return oauthErrorMessages[code] || "";
}

function parseInviteSecret(hash) {
  if (!hash.startsWith("#/invite#")) return "";
  return hash.slice("#/invite#".length).trim();
}

function buildOAuthStartURL(startUrl, hash) {
  const base = startUrl || "/auth/gitea/start";
  if (!hash || hash.startsWith("#/sign-in") || hash.startsWith("#/invite")) return base;
  const sep = base.includes("?") ? "&" : "?";
  return `${base}${sep}return_to=${encodeURIComponent("/" + hash)}`;
}

export function SignIn({ authStatus = { methods: [], token_signin_enabled: true }, error: initialError = "", onRetry, onSignedIn }) {
  const [token, setToken] = useState("");
  const [error, setError] = useState(() => parseHashError(window.location.hash) || initialError);
  const [showingBootError, setShowingBootError] = useState(() => !parseHashError(window.location.hash) && Boolean(initialError));
  const [retrying, setRetrying] = useState(false);
  const [invite, setInvite] = useState(null);
  const [preparingInvite, setPreparingInvite] = useState(false);
  const [pending, setPending] = useState(false);

  const giteaEnabled = Array.isArray(authStatus.methods) && authStatus.methods.includes("gitea");
  const tokenEnabled = Boolean(authStatus.token_signin_enabled);

  // Re-sync the banner only when the boot error prop itself changes. Local
  // errors (token or invite failures) clear showingBootError and must not be
  // overwritten by a boot error the user has already moved past.
  const lastInitialError = useRef(initialError);
  useEffect(() => {
    if (lastInitialError.current === initialError) return;
    lastInitialError.current = initialError;
    if (initialError) {
      setError(initialError);
      setShowingBootError(true);
    } else if (showingBootError) {
      setError("");
      setShowingBootError(false);
    }
  }, [initialError]); // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    const secret = parseInviteSecret(window.location.hash);
    if (!secret) return;
    // Strip the secret from browser history immediately so it cannot linger.
    window.history.replaceState(null, "", "#/sign-in");
    let cancelled = false;
    setPreparingInvite(true);
    setShowingBootError(false);
    setError("");
    api("/api/v1/invites/prepare", { method: "POST", body: { token: secret } })
      .then(prepared => {
        if (!cancelled) setInvite(prepared);
      })
      .catch(failure => {
        if (!cancelled) setError(failure.message || t("Ссылка-приглашение недействительна или устарела."));
      })
      .finally(() => {
        if (!cancelled) setPreparingInvite(false);
      });
    return () => { cancelled = true; };
  }, []);

  async function retry() {
    if (!onRetry) return;
    setRetrying(true);
    try {
      await onRetry();
    } finally {
      setRetrying(false);
    }
  }

  async function submit(event) {
    event.preventDefault();
    setPending(true);
    setShowingBootError(false);
    setError("");
    try {
      await api("/api/v1/session", { method: "POST", body: { token: token.trim() } });
      onSignedIn();
    } catch (failure) {
      setError(failure instanceof SignedOutError ? t("Этот токен недействителен. Проверьте его или создайте новый командой m-factory token create <name>.") : failure.message);
    } finally {
      setPending(false);
    }
  }

  const startHref = buildOAuthStartURL(invite?.start_url, window.location.hash);

  return <main className="sign-in">
    <div className="sign-in-card">
      <Brand />
      {preparingInvite && <p className="sign-in-invite">{t("Проверка ссылки-приглашения…")}</p>}
      {invite && <p className="sign-in-invite" role="status">
        {tx("Вас пригласили с ролью {role}. Чтобы принять приглашение, продолжите через Gitea.", { role: <strong>{invite.role}</strong> })}
      </p>}
      {giteaEnabled && <a className="sign-in-oauth-btn" href={startHref}>{t("Продолжить через Gitea")}</a>}
      {giteaEnabled && tokenEnabled && <div className="sign-in-divider"><span>{t("или войдите по токену")}</span></div>}
      {tokenEnabled && <form onSubmit={submit}>
        <label className="field-label" htmlFor="token">{t("Токен")}</label>
        <input id="token" className="field-control" type="password" autoComplete="current-password" autoFocus={!giteaEnabled} aria-describedby="token-hint" value={token} onChange={event => setToken(event.target.value)} disabled={pending} />
        <p id="token-hint" className="field-hint sign-in-hint">{tx("Токен создаётся командой {command}.", { command: <code>m-factory token create &lt;name&gt;</code> })}</p>
        <Button type="submit" disabled={pending || !token.trim()} aria-busy={pending || undefined}>
          {pending && <LoaderCircle className="size-4 state-working" aria-hidden="true" />}
          {pending ? t("Вход") : t("Войти")}
        </Button>
      </form>}
      {error && <ErrorBanner message={error} onRetry={showingBootError && onRetry ? retry : undefined} retrying={retrying} />}
    </div>
  </main>;
}
