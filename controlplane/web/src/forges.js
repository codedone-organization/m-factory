import { t } from "./i18n.js";
import { countOf, plural } from "./lib/plural.js";

// The code hosts M-Factory works with, and the words the pages use for them,
// kept apart from the pages so they can be tested.

// forgeKinds lists the code hosts in the order pages show them: Gitea first,
// as the API does.
export const forgeKinds = ["gitea", "github"];

const forgeNames = { gitea: "Gitea", github: "GitHub" };

// forgeName is how a page names a code host. An unknown one keeps its own name.
export function forgeName(kind) {
  return forgeNames[kind] || kind || "";
}

// isForge is true for a code host the pages know.
export function isForge(kind) {
  return Object.hasOwn(forgeNames, kind || "");
}

// The web address of each code host, from the signed-in session. It is kept
// on globalThis so every copy of this module (as a dev server or test may load)
// sees the same one.
const forgeURLsKey = Symbol.for("m-factory.forgeURLs");

function knownURLs() {
  return globalThis[forgeURLsKey] || {};
}

// setForgeURLs records the web address of each code host the session names,
// such as { gitea: "https://gitea.example.com", github: "https://github.com" }.
// An answer without them keeps what was known.
export function setForgeURLs(urls) {
  if (!urls || typeof urls !== "object") return;
  const next = {};
  for (const kind of forgeKinds) {
    const url = urls[kind];
    if (typeof url === "string" && /^https?:\/\//i.test(url)) next[kind] = url.replace(/\/+$/, "");
  }
  if (Object.keys(next).length) globalThis[forgeURLsKey] = next;
}

// forgeURL is a code host's web address, or "" when it is not known.
export function forgeURL(kind) {
  return knownURLs()[kind] || "";
}

// forgeOfURL is the code host a web address is on, or "" when none matches.
export function forgeOfURL(link) {
  const urls = knownURLs();
  return forgeKinds.find(kind => urls[kind] && (link === urls[kind] || link.startsWith(`${urls[kind]}/`))) || "";
}

// forgeFromText is the code host of a repository link someone pasted, such as
// https://github.com/acme/app, or "" when the text is not a link to one.
export function forgeFromText(text) {
  const value = (text || "").trim();
  if (!/^https?:\/\//i.test(value)) return "";
  let url;
  try { url = new URL(value); } catch { return ""; }
  const urls = knownURLs();
  const found = forgeKinds.find(kind => {
    if (!urls[kind]) return false;
    try { return new URL(urls[kind]).host.toLowerCase() === url.host.toLowerCase(); } catch { return false; }
  });
  if (found) return found;
  return url.hostname.toLowerCase() === "github.com" || url.hostname.toLowerCase() === "www.github.com" ? "github" : "";
}

// repositoryForge is the code host a repository is on, from the forges map of
// /api/v1/repositories, or "" when it is not known.
export function repositoryForge(forges, repo) {
  const kind = forges?.[repo];
  return isForge(kind) ? kind : "";
}

// repositoryGroups splits repositories by code host for a picker. It is one
// group without a name while every repository is on the same host (or none is
// known), so a picker only groups when there is something to tell apart.
export function repositoryGroups(repositories = [], forges = {}) {
  const byForge = new Map();
  for (const repo of repositories) {
    const kind = repositoryForge(forges, repo);
    if (!byForge.has(kind)) byForge.set(kind, []);
    byForge.get(kind).push(repo);
  }
  if (byForge.size <= 1) return [{ forge: "", label: "", repositories: [...repositories] }];
  const order = [...forgeKinds, ""];
  return [...byForge.entries()]
    .sort(([a], [b]) => order.indexOf(a) - order.indexOf(b))
    .map(([kind, repos]) => ({ forge: kind, label: kind ? forgeName(kind) : t("Другие"), repositories: repos }));
}

// configuredForges lists the code hosts the setup checklist has a check for,
// which are the ones config.yaml sets up.
export function configuredForges(setup) {
  const names = new Set((setup?.checks || []).map(check => check.name));
  return forgeKinds.filter(kind => names.has(forgeName(kind)));
}

// checkForge is the code host a setup check is about, or "".
export function checkForge(name) {
  return forgeKinds.find(kind => forgeName(kind) === name) || "";
}

// forgeWarnings counts a host's repositories with a warning or a problem.
export function forgeWarnings(settings) {
  return (settings?.repositories || []).filter(repo => repo.problem || repo.admin || repo.warnings?.length).length;
}

// joinAnd lists names as "A и B".
function joinAnd(names) {
  return names.join(t(" и "));
}

// forgesLine says which code hosts are set up, which cannot be reached, and
// how many repositories need a look, in a sentence or two.
export function forgesLine(forges = []) {
  const configured = forges.filter(settings => settings.configured);
  if (!configured.length) return t("Ни один хостинг не настроен.");
  const names = configured.map(settings => settings.name || forgeName(settings.forge));
  const parts = [configured.length === 1 ? t("Настроен {name}.", { name: names[0] }) : t("Настроены {names}.", { names: joinAnd(names) })];
  const broken = configured.filter(settings => settings.merger?.error);
  if (broken.length) parts.push(t("M-Factory не может войти в {names}.", { names: joinAnd(broken.map(settings => settings.name || forgeName(settings.forge))) }));
  const count = configured.reduce((total, settings) => total + forgeWarnings(settings), 0);
  if (count) parts.push(t("{needs} внимания: {repositories}.", { needs: plural(count, "Требует", "Требуют", "Требуют"), repositories: countOf(count, "репозиторий", "репозитория", "репозиториев") }));
  return parts.join(" ");
}

// tokenStatus says whether the control plane's token for a code host works:
// ok, missing (the variable is not set) or failed (the host refused it), with
// the reason and the fix in plain words.
export function tokenStatus(settings) {
  const env = settings.token_env || `${(settings.forge || "").toUpperCase()}_TOKEN`;
  const name = settings.name || forgeName(settings.forge);
  const error = settings.merger?.error || "";
  if (!error) {
    return {
      state: "ok",
      label: t("Работает"),
      detail: t("С ним control plane входит в {name} как {login}. У раннеров свой {env}, от аккаунта {handle}.", { name, login: settings.merger?.login || t("аккаунт для merge"), env, handle: settings.handle }),
      fix: "",
    };
  }
  if (error.includes(`set ${env}`) || / is not set up/.test(error)) {
    return {
      state: "missing",
      label: t("Не задан"),
      detail: t("У control plane нет {env}.", { env }),
      fix: t("Задайте {env} на control plane: токен аккаунта, который мержит в защищённые ветки. Затем перезапустите control plane.", { env }),
    };
  }
  const reason = error.replace(/^M-Factory cannot sign in to [^:]+:\s*/, "");
  return {
    state: "failed",
    label: t("Не работает"),
    detail: reason && reason !== error ? t("M-Factory не может войти в {name}: {reason}.", { name, reason: reason.replace(/\.$/, "") }) : t("M-Factory не может войти в {name}.", { name }),
    fix: t("Проверьте {forge}.url в config.yaml и {env} на control plane.", { forge: settings.forge, env }),
  };
}

// stewardLabel says how many times PR Steward retries a job on a code host.
export function stewardLabel(retries) {
  if (!retries || retries <= 0) return t("Выключен");
  return t("До {retries}", { retries: countOf(retries, "повторной попытки", "повторных попыток", "повторных попыток") });
}

// repositoryAdvice turns what a code host said about one repository into
// plain words: what is wrong and how to fix it. It returns null when nothing
// is wrong. A problem the page does not recognise keeps the server's words.
export function repositoryAdvice(repo, settings) {
  if (!repo?.problem) return null;
  const forge = repo.forge || settings?.forge || "gitea";
  const name = forgeName(forge);
  const merger = settings?.merger?.login || "";
  const handle = settings?.handle || "";
  const branch = repo.default_branch || "";
  const mergerName = merger || t("аккаунт для merge");
  if (!merger) {
    return {
      problem: t("M-Factory не может войти в {name}, поэтому не может проверить этот репозиторий.", { name }),
      fix: t("Сначала исправьте токен выше."),
      detail: "",
    };
  }
  if (!branch) {
    return {
      problem: t("M-Factory не может прочитать этот репозиторий в {name}.", { name }),
      fix: forge === "github"
        ? t("Проверьте, что репозиторий существует, у {merger} есть к нему доступ, а токен может читать правила веток (Administration: read и Metadata: read).", { merger })
        : t("Проверьте, что репозиторий существует и у {merger} есть к нему доступ.", { merger }),
      detail: repo.problem,
    };
  }
  if (!repo.protected) {
    return {
      problem: t("Ветка {branch} не защищена: агент может пушить в неё напрямую.", { branch }),
      fix: forge === "github"
        ? (handle
          ? t("Создайте для {branch} ruleset, который ограничивает обновления (Restrict updates); обходить его может только {merger}. {handle} не должен быть админом репозитория.", { branch, merger: mergerName, handle })
          : t("Создайте для {branch} ruleset, который ограничивает обновления (Restrict updates); обходить его может только {merger}.", { branch, merger: mergerName }))
        : (handle
          ? t("Включите защиту ветки {branch} в Gitea: уберите {handle} из списков разрешённых для push и merge и добавьте {merger} в список разрешённых для merge.", { branch, handle, merger: mergerName })
          : t("Включите защиту ветки {branch} в Gitea и добавьте {merger} в список разрешённых для merge.", { branch, merger: mergerName })),
      detail: "",
    };
  }
  if (!repo.can_merge) {
    return {
      problem: t("{merger} не может мержить в {branch}.", { merger: mergerName, branch }),
      fix: forge === "github"
        ? t("Разрешите {merger} обходить ruleset, который ограничивает обновления {branch}, или добавьте его в push restrictions классической защиты ветки.", { merger: mergerName, branch })
        : t("Добавьте {merger} в список разрешённых для merge у ветки {branch}.", { merger: mergerName, branch }),
      detail: "",
    };
  }
  return { problem: sentenceOf(repo.problem), fix: "", detail: "" };
}

// repositoryWarnings are the risks on a repository that work today but
// weaken the boundary, such as the merging account being an admin.
export function repositoryWarnings(repo, settings) {
  const forge = repo?.forge || settings?.forge || "gitea";
  const merger = settings?.merger?.login || t("аккаунт для merge");
  const warnings = [];
  if (repo?.admin) {
    warnings.push(forge === "github"
      ? t("{merger} — админ этого репозитория и может обойти защиту ветки. Дайте ему права на запись и разрешите обходить ruleset, который ограничивает обновления.", { merger })
      : t("{merger} — админ этого репозитория и может обойти защиту ветки. Дайте ему права на запись и место в списке разрешённых для merge.", { merger }));
  }
  for (const warning of repo?.warnings || []) {
    if (repo?.admin && / is an admin of this repository/.test(warning)) continue;
    const single = /^single_account is on, so this is allowed: (.*)\. An agent can change this branch without the merge gate\.$/.exec(warning);
    if (single) {
      const branch = repo?.default_branch || t("по умолчанию");
      warnings.push(/ is not protected/.test(single[1])
        ? t("Включён single_account: ветка {branch} не защищена, и это разрешено. Агент может менять её в обход merge gate.", { branch })
        : t("Включён single_account, поэтому это разрешено: {reason}. Агент может менять ветку {branch} в обход merge gate.", { reason: single[1], branch }));
      continue;
    }
    warnings.push(warning);
  }
  return warnings;
}

// boundary is the security boundary on one repository as three checks: the
// default branch is protected, the merging account can merge into it, and
// the runner's account cannot update it. The control plane cannot see the
// runner's token, so the last one is only known to fail while the branch is
// unprotected; otherwise the runner checks it before every run.
export function boundary(repo, settings) {
  if (!repo?.default_branch) return [];
  const merger = settings?.merger?.login || t("Аккаунт для merge");
  const handle = settings?.handle || t("раннер");
  const env = settings?.token_env || "";
  return [
    {
      key: "protected",
      tone: repo.protected ? "ok" : "bad",
      label: repo.protected ? t("Ветка защищена") : t("Ветка не защищена"),
      title: repo.protected ? t("Ветка {branch} защищена.", { branch: repo.default_branch }) : t("Ветка {branch} не защищена.", { branch: repo.default_branch }),
    },
    {
      key: "merge",
      tone: repo.can_merge ? "ok" : "bad",
      label: repo.can_merge ? t("{merger} может мержить", { merger }) : t("{merger} не может мержить", { merger }),
      title: repo.can_merge ? t("{merger} мержит pull request в {branch}.", { merger, branch: repo.default_branch }) : t("{merger} не может мержить в {branch}.", { merger, branch: repo.default_branch }),
    },
    repo.protected
      ? {
        key: "runner",
        tone: "pending",
        label: t("Раннер: проверка перед прогоном"),
        title: t("Раннер своим {token} проверяет перед каждым прогоном, что {handle} не может пушить в {branch} и мержить в неё. Проверить вручную: m-runner check --repo {repo}.", { token: env || t("токеном"), handle, branch: repo.default_branch, repo: repo.repo }),
      }
      : {
        key: "runner",
        tone: "bad",
        label: t("Раннер может обновить ветку"),
        title: t("Пока {branch} не защищена, {handle} может пушить в неё напрямую.", { branch: repo.default_branch, handle }),
      },
  ];
}

// projectConflict says, in plain words, why a repository could not be added
// on one code host: the same owner/name is already connected on the other.
export function projectConflict(message, repo, forge) {
  const match = /already connected on (\w+)/i.exec(message || "");
  const other = match ? match[1] : "";
  const where = other ? t("на {forge}", { forge: other }) : t("на другом хостинге");
  const named = repo || (/^(\S+) is already connected/i.exec(message || "") || [])[1] || "";
  const name = named ? t("Репозиторий {repo}", { repo: named }) : t("Этот репозиторий");
  return forge
    ? t("{name} уже подключён {where}. Добавить его на {forge} нельзя: имя owner/name должно быть уникальным среди всех хостингов.", { name, where, forge: forgeName(forge) })
    : t("{name} уже подключён {where}. Имя owner/name должно быть уникальным среди всех хостингов.", { name, where });
}

function sentenceOf(text) {
  const value = (text || "").trim();
  if (!value) return "";
  return value.charAt(0).toUpperCase() + value.slice(1).replace(/([^.])$/, "$1.");
}
