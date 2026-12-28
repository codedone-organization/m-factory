import assert from "node:assert/strict";
import test from "node:test";
import {
  boundary, checkForge, configuredForges, forgeFromText, forgeName, forgeOfURL, forgesLine, forgeURL, forgeWarnings, isForge,
  projectConflict, repositoryAdvice, repositoryForge, repositoryGroups, repositoryWarnings, setForgeURLs, stewardLabel, tokenStatus,
} from "./forges.js";
import { prLink, setGiteaURL, sourceLinkText } from "./jobs.js";

const gitea = {
  forge: "gitea", name: "Gitea", configured: true, url: "https://gitea.test", handle: "m-factory-bot", token_env: "GITEA_TOKEN",
  merger: { login: "merger" }, version: "1.24.7", auto_merge: true, steward_retries: 2, repositories: [],
};
const github = {
  forge: "github", name: "GitHub", configured: true, url: "https://github.com", handle: "gh-bot", token_env: "GITHUB_TOKEN",
  merger: { login: "gh-merger" }, auto_merge: false, steward_retries: 0, repositories: [],
};

test("code hosts have names, and unknown ones keep theirs", () => {
  assert.equal(forgeName("gitea"), "Gitea");
  assert.equal(forgeName("github"), "GitHub");
  assert.equal(forgeName("gitlab"), "gitlab");
  assert.equal(forgeName(""), "");
  assert.equal(isForge("github"), true);
  assert.equal(isForge("gitlab"), false);
  assert.equal(isForge(undefined), false);
});

test("pull request links go to the job's own code host", () => {
  setGiteaURL("https://gitea.test");
  setForgeURLs({ gitea: "https://gitea.test/", github: "https://github.example.com", gitlab: "https://gitlab.test", bogus: 1 });
  assert.equal(forgeURL("gitea"), "https://gitea.test");
  assert.equal(forgeURL("github"), "https://github.example.com");
  assert.equal(forgeURL("gitlab"), "");
  assert.equal(prLink({ forge: "github", repo: "acme/app", pr_number: 7 }), "https://github.example.com/acme/app/pull/7");
  assert.equal(prLink({ forge: "gitea", repo: "owner/web", pr_number: 12 }), "https://gitea.test/owner/web/pulls/12");
  assert.equal(prLink({ repo: "owner/web", pr_number: 12 }), "https://gitea.test/owner/web/pulls/12", "a job from before forges is on Gitea");
  assert.equal(prLink({ forge: "github", repo: "acme/app" }), "", "no pull request, no link");
  assert.equal(forgeOfURL("https://github.example.com/acme/app/issues/3"), "github");
  assert.equal(forgeOfURL("https://github.example.community/x"), "", "a longer host is not the same host");
  assert.equal(sourceLinkText("https://github.example.com/acme/app/issues/3"), "Открыть в GitHub");
  assert.equal(sourceLinkText("https://gitea.test/owner/web/issues/3"), "Открыть в Gitea");
  // An answer without addresses keeps what was known.
  setForgeURLs(undefined);
  setForgeURLs({});
  assert.equal(forgeURL("github"), "https://github.example.com");
});

test("a pasted link says which code host the repository is on", () => {
  setForgeURLs({ gitea: "https://gitea.test", github: "https://github.com" });
  assert.equal(forgeFromText("https://github.com/acme/app"), "github");
  assert.equal(forgeFromText("  https://GITEA.test/owner/web.git "), "gitea");
  assert.equal(forgeFromText("https://www.github.com/acme/app"), "github");
  assert.equal(forgeFromText("acme/app"), "");
  assert.equal(forgeFromText("https://elsewhere.test/a/b"), "");
  assert.equal(forgeFromText("https://"), "");
});

test("pickers group repositories by host only when there is more than one", () => {
  const forges = { "owner/web": "gitea", "acme/app": "github", "owner/api": "gitea" };
  assert.equal(repositoryForge(forges, "acme/app"), "github");
  assert.equal(repositoryForge(forges, "nope/x"), "");
  assert.equal(repositoryForge(undefined, "acme/app"), "");
  assert.deepEqual(repositoryGroups(["owner/web", "acme/app", "owner/api"], forges), [
    { forge: "gitea", label: "Gitea", repositories: ["owner/web", "owner/api"] },
    { forge: "github", label: "GitHub", repositories: ["acme/app"] },
  ]);
  assert.deepEqual(repositoryGroups(["owner/web", "owner/api"], forges), [{ forge: "", label: "", repositories: ["owner/web", "owner/api"] }]);
  assert.deepEqual(repositoryGroups(["owner/web"], undefined), [{ forge: "", label: "", repositories: ["owner/web"] }]);
});

test("the setup checklist names the hosts config.yaml sets up", () => {
  const setup = { checks: [{ name: "GitHub" }, { name: "Runner" }, { name: "Gitea issues" }] };
  assert.deepEqual(configuredForges(setup), ["github"]);
  assert.deepEqual(configuredForges({ checks: [{ name: "Gitea" }, { name: "GitHub" }] }), ["gitea", "github"]);
  assert.deepEqual(configuredForges(null), []);
  assert.equal(checkForge("GitHub"), "github");
  assert.equal(checkForge("Gitea issues"), "");
});

test("the Хостинги page says which hosts are set up and how many repositories need a look", () => {
  assert.equal(forgeWarnings({ repositories: [{ warnings: [] }, { warnings: ["a", "b"] }, { warnings: [], problem: "x" }, { warnings: [], admin: true }] }), 3);
  assert.equal(forgeWarnings(null), 0);
  assert.equal(forgesLine([gitea, { forge: "github", name: "GitHub", configured: false }]), "Настроен Gitea.");
  assert.equal(forgesLine([gitea, github]), "Настроены Gitea и GitHub.");
  assert.equal(forgesLine([{ ...gitea, repositories: [{ warnings: ["x"] }] }, github]), "Настроены Gitea и GitHub. Требует внимания: 1 репозиторий.");
  assert.equal(forgesLine([gitea, { ...github, merger: { error: "no token" }, repositories: [{ problem: "a", warnings: [] }, { problem: "b", warnings: [] }] }]), "Настроены Gitea и GitHub. M-Factory не может войти в GitHub. Требуют внимания: 2 репозитория.");
  assert.equal(forgesLine([{ forge: "gitea", configured: false }]), "Ни один хостинг не настроен.");
  assert.equal(forgesLine(), "Ни один хостинг не настроен.");
});

test("a host's token is working, missing, or refused, with the fix in plain words", () => {
  assert.deepEqual(tokenStatus(gitea), {
    state: "ok",
    label: "Работает",
    detail: "С ним control plane входит в Gitea как merger. У раннеров свой GITEA_TOKEN, от аккаунта m-factory-bot.",
    fix: "",
  });
  const missing = tokenStatus({ ...github, merger: { error: "github: set GITHUB_TOKEN to a token for the account that merges into protected branches" } });
  assert.equal(missing.state, "missing");
  assert.equal(missing.label, "Не задан");
  assert.equal(missing.detail, "У control plane нет GITHUB_TOKEN.");
  assert.match(missing.fix, /^Задайте GITHUB_TOKEN на control plane: токен аккаунта, который мержит в защищённые ветки\. Затем перезапустите control plane\.$/);
  const refused = tokenStatus({ ...github, merger: { error: "M-Factory cannot sign in to GitHub: 401 Bad credentials." } });
  assert.deepEqual(refused, {
    state: "failed",
    label: "Не работает",
    detail: "M-Factory не может войти в GitHub: 401 Bad credentials.",
    fix: "Проверьте github.url в config.yaml и GITHUB_TOKEN на control plane.",
  });
  assert.equal(tokenStatus({ ...gitea, merger: { error: "something else" } }).detail, "M-Factory не может войти в Gitea.");
});

test("PR Steward retries read as words", () => {
  assert.equal(stewardLabel(0), "Выключен");
  assert.equal(stewardLabel(undefined), "Выключен");
  assert.equal(stewardLabel(1), "До 1 повторной попытки");
  assert.equal(stewardLabel(2), "До 2 повторных попыток");
  assert.equal(stewardLabel(5), "До 5 повторных попыток");
});

test("a repository's boundary is protected branch, merger can merge, runner cannot update", () => {
  const ok = { repo: "owner/web", forge: "gitea", default_branch: "main", protected: true, can_merge: true, admin: false, warnings: [] };
  assert.deepEqual(boundary(ok, gitea).map(({ key, tone, label }) => [key, tone, label]), [
    ["protected", "ok", "Ветка защищена"],
    ["merge", "ok", "merger может мержить"],
    ["runner", "pending", "Раннер: проверка перед прогоном"],
  ]);
  assert.match(boundary(ok, gitea)[2].title, /m-factory-bot не может пушить в main.*m-runner check --repo owner\/web/);
  const open = { ...ok, protected: false, can_merge: true };
  assert.deepEqual(boundary(open, gitea).map(({ tone, label }) => [tone, label]), [
    ["bad", "Ветка не защищена"],
    ["ok", "merger может мержить"],
    ["bad", "Раннер может обновить ветку"],
  ]);
  assert.deepEqual(boundary({ repo: "x/y", problem: "could not read", warnings: [] }, gitea), [], "an unread repository has no boundary to show");
  assert.equal(repositoryAdvice(ok, gitea), null);
});

test("what is wrong with a repository reads in plain words, with the fix for its host", () => {
  const unprotectedGitea = { repo: "owner/api", forge: "gitea", default_branch: "trunk", protected: false, can_merge: true, warnings: [], problem: "branch trunk is not protected, so an agent could push to it." };
  assert.deepEqual(repositoryAdvice(unprotectedGitea, gitea), {
    problem: "Ветка trunk не защищена: агент может пушить в неё напрямую.",
    fix: "Включите защиту ветки trunk в Gitea: уберите m-factory-bot из списков разрешённых для push и merge и добавьте merger в список разрешённых для merge.",
    detail: "",
  });
  const unprotectedGitHub = { ...unprotectedGitea, repo: "acme/app", forge: "github", default_branch: "main" };
  assert.equal(repositoryAdvice(unprotectedGitHub, github).fix, "Создайте для main ruleset, который ограничивает обновления (Restrict updates); обходить его может только gh-merger. gh-bot не должен быть админом репозитория.");
  const noMergeGitHub = { repo: "acme/app", forge: "github", default_branch: "main", protected: true, can_merge: false, warnings: [], problem: "branch main does not let gh-merger merge; let it bypass the ruleset that restricts updates" };
  assert.deepEqual(repositoryAdvice(noMergeGitHub, github), {
    problem: "gh-merger не может мержить в main.",
    fix: "Разрешите gh-merger обходить ruleset, который ограничивает обновления main, или добавьте его в push restrictions классической защиты ветки.",
    detail: "",
  });
  assert.equal(repositoryAdvice({ ...noMergeGitHub, forge: "gitea" }, gitea).fix, "Добавьте merger в список разрешённых для merge у ветки main.");
  const unread = { repo: "acme/app", forge: "github", protected: false, can_merge: false, warnings: [], problem: "M-Factory could not read this repository from GitHub: 403 Resource not accessible by personal access token" };
  const advice = repositoryAdvice(unread, github);
  assert.equal(advice.problem, "M-Factory не может прочитать этот репозиторий в GitHub.");
  assert.match(advice.fix, /Administration: read/);
  assert.equal(advice.detail, unread.problem, "the host's own words stay as detail");
  const signedOut = repositoryAdvice({ repo: "acme/app", forge: "github", warnings: [], problem: "M-Factory cannot sign in to GitHub, so it cannot check this repository." }, { ...github, merger: { error: "x" } });
  assert.deepEqual(signedOut, { problem: "M-Factory не может войти в GitHub, поэтому не может проверить этот репозиторий.", fix: "Сначала исправьте токен выше.", detail: "" });
  assert.equal(repositoryAdvice({ repo: "x/y", forge: "gitea", default_branch: "main", protected: true, can_merge: true, warnings: [], problem: "something new" }, gitea).problem, "Something new.");
});

test("an admin merging account is a warning, said for its host", () => {
  const admin = { repo: "acme/app", forge: "github", default_branch: "main", protected: true, can_merge: true, admin: true, warnings: ["gh-merger is an admin of this repository, so it can get around branch protection. Give it write access and let it bypass the ruleset that restricts updates instead."] };
  assert.deepEqual(repositoryWarnings(admin, github), ["gh-merger — админ этого репозитория и может обойти защиту ветки. Дайте ему права на запись и разрешите обходить ruleset, который ограничивает обновления."]);
  assert.deepEqual(repositoryWarnings({ ...admin, forge: "gitea", warnings: [] }, gitea), ["merger — админ этого репозитория и может обойти защиту ветки. Дайте ему права на запись и место в списке разрешённых для merge."]);
  assert.deepEqual(repositoryWarnings({ repo: "a/b", warnings: ["Other risk."] }, gitea), ["Other risk."]);
});

test("single_account warnings read in Russian and name the branch", () => {
  const repo = { repo: "acme/app", forge: "github", default_branch: "main", protected: false, can_merge: true, admin: false,
    warnings: ["single_account is on, so this is allowed: branch main is not protected, so an agent could push to it. An agent can change this branch without the merge gate."] };
  assert.deepEqual(repositoryWarnings(repo, github), ["Включён single_account: ветка main не защищена, и это разрешено. Агент может менять её в обход merge gate."]);
  const other = { ...repo, protected: true, warnings: ["single_account is on, so this is allowed: branch main lets bot push to it. An agent can change this branch without the merge gate."] };
  assert.deepEqual(repositoryWarnings(other, github), ["Включён single_account, поэтому это разрешено: branch main lets bot push to it. Агент может менять ветку main в обход merge gate."]);
});

test("a name taken on the other host reads as a plain conflict", () => {
  const message = "acme/lib is already connected on GitHub; a repository name must be unique across code hosts";
  assert.equal(projectConflict(message, "acme/lib", "gitea"), "Репозиторий acme/lib уже подключён на GitHub. Добавить его на Gitea нельзя: имя owner/name должно быть уникальным среди всех хостингов.");
  assert.equal(projectConflict(message, "", ""), "Репозиторий acme/lib уже подключён на GitHub. Имя owner/name должно быть уникальным среди всех хостингов.");
  assert.equal(projectConflict("conflict", "", ""), "Этот репозиторий уже подключён на другом хостинге. Имя owner/name должно быть уникальным среди всех хостингов.");
  assert.equal(projectConflict("conflict", "acme/lib", ""), "Репозиторий acme/lib уже подключён на другом хостинге. Имя owner/name должно быть уникальным среди всех хостингов.");
});
