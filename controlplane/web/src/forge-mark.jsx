import React, { useEffect, useState } from "react";
import { cn } from "@/lib/utils";
import { api } from "./api.js";
import { t } from "./i18n.js";
import { forgeName, isForge, repositoryForge, repositoryGroups } from "./forges.js";

// The marks of the code hosts M-Factory works with, drawn in the text colour
// so they follow the theme. GitHub's is its own mark; Gitea's is a teacup
// drawn in the same stroke as the app's icons.
const marks = {
  github: {
    fill: "currentColor",
    body: <path fillRule="evenodd" d="M12 .297c-6.63 0-12 5.373-12 12 0 5.303 3.438 9.8 8.205 11.385.6.113.82-.258.82-.577 0-.285-.01-1.04-.015-2.04-3.338.724-4.042-1.61-4.042-1.61C4.422 18.07 3.633 17.7 3.633 17.7c-1.087-.744.084-.729.084-.729 1.205.084 1.838 1.236 1.838 1.236 1.07 1.835 2.809 1.305 3.495.998.108-.776.417-1.305.76-1.605-2.665-.3-5.466-1.332-5.466-5.93 0-1.31.465-2.38 1.235-3.22-.135-.303-.54-1.523.105-3.176 0 0 1.005-.322 3.3 1.23.96-.267 1.98-.399 3-.405 1.02.006 2.04.138 3 .405 2.28-1.552 3.285-1.23 3.285-1.23.645 1.653.24 2.873.12 3.176.765.84 1.23 1.91 1.23 3.22 0 4.61-2.805 5.625-5.475 5.92.42.36.81 1.096.81 2.22 0 1.606-.015 2.896-.015 3.286 0 .315.21.69.825.57C20.565 22.092 24 17.592 24 12.297c0-6.627-5.373-12-12-12" />,
  },
  gitea: {
    stroke: true,
    body: <>
      <path d="M3 8h14v4a6 6 0 0 1-6 6H9a6 6 0 0 1-6-6Z" />
      <path d="M17 9.5h1.5a2.5 2.5 0 0 1 0 5h-2" />
      <path d="M5 21.5h10" />
      <path d="M8 2.5v2.5M12 2.5v2.5" />
    </>,
  },
};

// ForgeMark is a code host's mark alone, hidden from screen readers. Pair it
// with words that name the host, or use ForgeBadge.
export function ForgeMark({ forge, className = "size-3.5" }) {
  const mark = marks[forge];
  if (!mark) return null;
  return mark.stroke
    ? <svg className={className} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">{mark.body}</svg>
    : <svg className={className} viewBox="0 0 24 24" fill={mark.fill} aria-hidden="true" focusable="false">{mark.body}</svg>;
}

// ForgeBadge is the code host a repository lives on, shown next to it: the
// host's mark, named for screen readers and on hover. With label it also
// shows the name. A repository on an unknown host shows nothing.
export function ForgeBadge({ forge, label = false, className }) {
  if (!isForge(forge)) return null;
  const name = forgeName(forge);
  if (label) {
    return <span className={cn("forge-badge forge-badge-labelled", className)} data-forge={forge} title={t("Хостинг: {name}", { name })}>
      <ForgeMark forge={forge} className="forge-badge-mark" />
      <span>{name}</span>
    </span>;
  }
  return <span className={cn("forge-badge", className)} data-forge={forge} role="img" aria-label={name} title={t("Хостинг: {name}", { name })}>
    <ForgeMark forge={forge} className="forge-badge-mark" />
  </span>;
}

// ForgeRepo is a repository's name after its host's badge.
export function ForgeRepo({ forge, repo, className }) {
  return <span className={cn("forge-repo", className)}>
    <ForgeBadge forge={forge} />
    <span className="forge-repo-name">{repo}</span>
  </span>;
}

// RepositoryOptions are a repository picker's options. While repositories
// are on more than one code host, they are grouped under each host's name.
export function RepositoryOptions({ repositories = [], forges = {} }) {
  const groups = repositoryGroups(repositories, forges);
  const options = names => names.map(name => <option key={name} value={name}>{name}</option>);
  if (groups.length === 1) return options(groups[0].repositories);
  return groups.map(group => <optgroup key={group.forge || "other"} label={group.label}>{options(group.repositories)}</optgroup>);
}

// repositoryLead is the leading mark of a repository picker: the selected
// repository's code host, or null when it is not known.
export function repositoryLead(forges, repo) {
  const forge = repositoryForge(forges, repo);
  return forge ? <ForgeBadge forge={forge} /> : null;
}

// useRepositoryForges is the code host of each connected repository, for a
// page whose own data does not carry it. It asks once when the page opens. A
// failure shows no marks rather than an error: the marks only add to the page.
export function useRepositoryForges() {
  const [forges, setForges] = useState({});
  useEffect(() => {
    let cancelled = false;
    api("/api/v1/repositories")
      .then(reply => { if (!cancelled && reply?.forges && typeof reply.forges === "object") setForges(reply.forges); })
      .catch(() => {});
    return () => { cancelled = true; };
  }, []);
  return forges;
}
