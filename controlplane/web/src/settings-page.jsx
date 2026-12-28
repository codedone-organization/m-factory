import React, { useEffect } from "react";
import { cn } from "@/lib/utils";
import { settingsHref } from "./routes.js";
import { defaultSettingsPage, visibleSettingsPages } from "./settings.js";
import { missingSteps } from "./setup.js";
import { OverviewPage, ProjectsPage } from "./setup-page.jsx";
import { FactoryPage, ForgesPage, TokensPage } from "./settings-pages.jsx";
import { AccountPage, TeamPage } from "./team-pages.jsx";
import { InterfacePage } from "./interface-settings.jsx";
import { t } from "./i18n.js";

const pages = {
  overview: OverviewPage,
  projects: ProjectsPage,
  forges: ForgesPage,
  tokens: TokensPage,
  team: TeamPage,
  factory: FactoryPage,
  account: AccountPage,
  interface: InterfacePage,
};

// SettingsPage shows how M-Factory is configured, one topic a page, beside a
// side nav. Non-admins only see Factory and My Account.
export function SettingsPage({ page, setup, me, role = "admin", onSignedOut, onSetupChange }) {
  const allowed = visibleSettingsPages(role);
  const allowedSet = new Set(allowed.map(([name]) => name));
  const resolvedPage = allowedSet.has(page) ? page : defaultSettingsPage(role);
  const Page = pages[resolvedPage] || AccountPage;
  const isAdmin = role === "admin";
  const missing = isAdmin && missingSteps(setup).length > 0;

  useEffect(() => {
    document.querySelector(".settings-nav-item-active")?.scrollIntoView?.({ block: "nearest", inline: "nearest" });
  }, [resolvedPage]);

  return <div className="page settings-page">
    <nav className="settings-nav" aria-label={t("Настройки")}>
      <span className="label settings-nav-title">{t("Настройки")}</span>
      {allowed.map(([name, label]) => <a key={name} href={settingsHref(name)} aria-current={name === resolvedPage ? "page" : undefined} className={cn("settings-nav-item", name === resolvedPage && "settings-nav-item-active")}>
        {label}
        {name === "overview" && missing && <span className="nav-dot" aria-label={t("Настройка требует внимания")} />}
      </a>)}
    </nav>
    <div className={resolvedPage === "overview" ? "settings-body settings-body-wide" : "settings-body"}>
      <Page key={resolvedPage} setup={setup} me={me} role={role} onSignedOut={onSignedOut} onChange={onSetupChange} />
    </div>
  </div>;
}
