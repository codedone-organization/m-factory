package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/sources"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/testkit/fakeforge"
)

// newForgesFixture runs a control plane on a fake Gitea holding owner/repo
// and a fake GitHub holding acme/app, or on GitHub alone when withGitea is
// false. The control plane signs in to both as merger.
func newForgesFixture(t *testing.T, withGitea bool) (*fixture, *fakeforge.Forge) {
	t.Helper()
	github := fakeforge.StartGitHub(t, "merger", "merger-token")
	cfg := config.Config{}
	cfg.Server.Listen = "127.0.0.1:0"
	cfg.Server.DefaultPreset = "default"
	cfg.GitHub = config.GitHub{URL: github.URL(), Handle: "gh-bot", Repositories: []string{"acme/app"}, Token: "merger-token", Kind: forge.GitHub}
	var gitea *fakeforge.Forge
	if withGitea {
		gitea = installGitea(t)
		cfg.Gitea = config.Gitea{URL: gitea.URL(), Handle: "m-factory-bot", Repositories: []string{"owner/repo"}, Token: "merger-token"}
	}
	store := openTestStore(t)
	server, err := New(cfg, store, testFactory(), "v1.2.3", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	token, err := store.CreateToken(t.Context(), "runner-1", tickets.RoleAll)
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(server.Handler())
	t.Cleanup(web.Close)
	return &fixture{server: server, store: store, http: web, token: token, gitea: gitea}, github
}

func TestAControlPlaneStartsWithGitHubAlone(t *testing.T) {
	f, github := newForgesFixture(t, false)
	status, body := f.get(t, "/api/v1/setup")
	setup := decodeAs[Setup](t, status, http.StatusOK, body)
	if check(setup, "Gitea").Name != "" || !check(setup, "GitHub").OK || !strings.Contains(check(setup, "GitHub").Detail, "as merger") {
		t.Fatalf("setup = %+v", setup)
	}
	if len(setup.Projects) != 1 || setup.Projects[0].Repo != "acme/app" || setup.Projects[0].Forge != forge.GitHub || setup.Projects[0].Problem != "" {
		t.Fatalf("projects = %+v", setup.Projects)
	}
	if fix := check(setup, "Runner").Fix; !strings.Contains(fix, "--forge github --url "+github.URL()) {
		t.Fatalf("runner fix = %q", fix)
	}
	// A job on a GitHub repository is created on GitHub.
	ticket, _, err := f.server.intake.Assign(t.Context(), assignRequest("acme/app"), "alice")
	if err != nil || ticket.Forge != tickets.ForgeGitHub {
		t.Fatalf("ticket = %+v, %v", ticket, err)
	}
}

func TestNoCodeHostIsRefused(t *testing.T) {
	cfg := config.Config{}
	cfg.Server.Listen = "127.0.0.1:0"
	if _, err := New(cfg, openTestStore(t), testFactory(), "v", io.Discard); err == nil || !strings.Contains(err.Error(), "gitea.url or github.url is required") {
		t.Fatalf("err = %v", err)
	}
	cfg.GitHub = config.GitHub{URL: "https://github.com", Kind: forge.GitHub}
	if _, err := New(cfg, openTestStore(t), testFactory(), "v", io.Discard); err == nil || !strings.Contains(err.Error(), "github.handle is required") {
		t.Fatalf("err = %v", err)
	}
}

func TestGitHubSettingsShowTheAccountsAndWhatEachBranchAllows(t *testing.T) {
	f, github := newForgesFixture(t, true)
	status, body := f.get(t, "/api/v1/settings/github")
	settings := decodeAs[ForgeSettings](t, status, http.StatusOK, body)
	if settings.Forge != forge.GitHub || !settings.Configured || settings.URL != github.URL() || settings.Handle != "gh-bot" || settings.TokenEnv != "GITHUB_TOKEN" || settings.Merger.Login != "merger" || settings.Version != "" || settings.GiteaIssues != nil || !strings.HasSuffix(settings.Docs, "github.md") {
		t.Fatalf("settings = %+v", settings)
	}
	if len(settings.Repositories) != 1 {
		t.Fatalf("repositories = %+v; want only GitHub's", settings.Repositories)
	}
	if repo := settings.Repositories[0]; repo.Repo != "acme/app" || repo.Forge != forge.GitHub || !repo.Protected || !repo.CanMerge || repo.Problem != "" {
		t.Fatalf("repository = %+v", repo)
	}
	// A ruleset the merger may not bypass is a problem.
	github.ClearProtection()
	github.AddRuleset(fakeforge.Ruleset{Branch: "main", Type: "update", Bypass: []string{"someone-else"}})
	status, body = f.get(t, "/api/v1/settings/github?refresh=1")
	settings = decodeAs[ForgeSettings](t, status, http.StatusOK, body)
	if repo := settings.Repositories[0]; repo.CanMerge || !strings.Contains(repo.Problem, "bypass the ruleset") {
		t.Fatalf("repository = %+v", repo)
	}
	// Protection the token cannot read fails closed, and says so.
	github.FailOn("/rules/branches/", 403, "Resource not accessible by personal access token")
	status, body = f.get(t, "/api/v1/settings/github?refresh=1")
	settings = decodeAs[ForgeSettings](t, status, http.StatusOK, body)
	if repo := settings.Repositories[0]; !strings.Contains(repo.Problem, "cannot read") {
		t.Fatalf("repository = %+v", repo)
	}
	github.Recover()

	// The Gitea page still shows only Gitea, as before.
	status, body = f.get(t, "/api/v1/settings/gitea")
	gitea := decodeAs[GiteaSettings](t, status, http.StatusOK, body)
	if gitea.Forge != forge.Gitea || gitea.GiteaIssues == nil || len(gitea.Repositories) != 1 || gitea.Repositories[0].Repo != "owner/repo" {
		t.Fatalf("gitea = %+v", gitea)
	}

	// Without GITHUB_TOKEN, the GitHub page names it, and Gitea is untouched.
	f.server.config.GitHub.Token = ""
	f.server.forgeCache.clear()
	status, body = f.get(t, "/api/v1/settings/forges")
	all := decodeAs[struct {
		Forges []ForgeSettings `json:"forges"`
	}](t, status, http.StatusOK, body)
	if len(all.Forges) != 2 || all.Forges[0].Merger.Login != "merger" || !strings.Contains(all.Forges[1].Merger.Error, "GITHUB_TOKEN") {
		t.Fatalf("forges = %+v", all.Forges)
	}
	status, body = f.get(t, "/api/v1/setup")
	setup := decodeAs[Setup](t, status, http.StatusOK, body)
	if !check(setup, "Gitea").OK || check(setup, "GitHub").OK || !strings.Contains(check(setup, "GitHub").Fix, "GITHUB_TOKEN") {
		t.Fatalf("setup = %+v", setup)
	}
}

func TestAProjectIsAddedOnItsCodeHost(t *testing.T) {
	f, github := newForgesFixture(t, true)
	github.AddRepository("acme/lib", true)
	if status, setup := f.setup(t, http.MethodPost, "/api/v1/projects", map[string]string{"repo": github.URL() + "/acme/lib.git", "forge": "github"}); status != http.StatusOK || !containsProject(setup.Projects, ProjectView{Repo: "acme/lib", Forge: forge.GitHub, Source: "app", AddedBy: "runner-1"}) {
		t.Fatalf("status = %d, setup = %+v", status, setup)
	}
	// The same name on the other code host is refused.
	if response, body := f.call(t, http.MethodPost, "/api/v1/projects", f.token, map[string]string{"repo": "acme/lib", "forge": "gitea"}); response.StatusCode != http.StatusConflict || !strings.Contains(string(body), "unique across code hosts") {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
	if response, body := f.call(t, http.MethodPost, "/api/v1/projects", f.token, map[string]string{"repo": "owner/repo", "forge": "github"}); response.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
	if response, body := f.call(t, http.MethodPost, "/api/v1/projects", f.token, map[string]string{"repo": "acme/x", "forge": "gitlab"}); response.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
	ticket, _, err := f.server.intake.Assign(t.Context(), assignRequest("acme/lib"), "alice")
	if err != nil || ticket.Forge != tickets.ForgeGitHub {
		t.Fatalf("ticket = %+v, %v", ticket, err)
	}
}

func TestPullRequestsAreWatchedAndMergedOnTheJobsCodeHost(t *testing.T) {
	f, github := newForgesFixture(t, true)
	github.SetPR(fakeforge.PR{Number: 9, Head: "m-factory/x", Mergeable: true, HeadSHA: "h9"})
	f.gitea.SetPR(fakeforge.PR{Number: 9, Head: "m-factory/x", Mergeable: true, HeadSHA: "g9"})
	lookup := clientLookup(f.server.clients)
	pr := pullRequest{lookup: lookup, kind: "github", repository: "acme/app", number: 9}
	if _, err := pr.Merge(context.Background(), "h9"); err != nil {
		t.Fatal(err)
	}
	if merged := github.Merged(); len(merged) != 1 || len(f.gitea.Merged()) != 0 {
		t.Fatalf("merged on GitHub %v, on Gitea %v", merged, f.gitea.Merged())
	}
	found, err := findPR(lookup)(context.Background(), "gitea", "owner/repo", "m-factory/x")
	if err != nil || found == nil || found.Merged {
		t.Fatalf("Gitea PR = %+v, %v", found, err)
	}
	if _, err := lookup("gitlab"); err == nil {
		t.Fatal("an unknown code host was looked up")
	}
}

func containsProject(projects []ProjectView, want ProjectView) bool {
	for _, project := range projects {
		if project == want {
			return true
		}
	}
	return false
}

func assignRequest(repo string) sources.AssignRequest {
	return sources.AssignRequest{RequestID: "assign:" + repo, Repo: repo, Title: "T", Body: "Do it"}
}

func TestReloadReportsGitHubChanges(t *testing.T) {
	prev := config.Config{GitHub: config.GitHub{URL: "https://github.com", Handle: "bot", Repositories: []string{"acme/app"}, Kind: forge.GitHub}}
	next := prev
	next.GitHub.Handle = "new-bot"
	next.GitHub.Repositories = []string{"acme/app", "acme/lib"}
	no := false
	next.GitHub.AutoMerge = &no
	changed := strings.Join(diffReload(prev, nil, next, nil), "; ")
	for _, want := range []string{"github.handle: bot -> new-bot", "github.auto_merge: true -> false", "github.repositories: added acme/lib"} {
		if !strings.Contains(changed, want) {
			t.Fatalf("changed = %q, want %q", changed, want)
		}
	}
	next.GitHub.URL = "https://ghe.example.com"
	if needed := strings.Join(restartSettingsDiff(prev, next), ","); needed != "github.url" {
		t.Fatalf("restart needed = %q", needed)
	}
	if needed := strings.Join(restartSettingsDiff(config.Config{}, prev), ","); needed != "github" {
		t.Fatalf("restart needed for a new host = %q", needed)
	}
}

func TestTheSessionNamesEachCodeHostsAddress(t *testing.T) {
	f, github := newForgesFixture(t, true)
	status, body := f.get(t, "/api/v1/me")
	me := decodeAs[struct {
		GiteaURL  string            `json:"gitea_url"`
		ForgeURLs map[string]string `json:"forge_urls"`
	}](t, status, http.StatusOK, body)
	if me.GiteaURL != f.gitea.URL() || len(me.ForgeURLs) != 2 || me.ForgeURLs["gitea"] != f.gitea.URL() || me.ForgeURLs["github"] != github.URL() {
		t.Fatalf("me = %+v", me)
	}
	response, err := http.Get(f.http.URL + "/api/v1/auth/status")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	raw, _ := io.ReadAll(response.Body)
	authStatus := decodeAs[struct {
		ForgeURLs map[string]string `json:"forge_urls"`
	}](t, response.StatusCode, http.StatusOK, raw)
	if authStatus.ForgeURLs["github"] != github.URL() || authStatus.ForgeURLs["gitea"] != f.gitea.URL() {
		t.Fatalf("auth status = %+v", authStatus)
	}

	// With GitHub alone there is no Gitea address.
	alone, github := newForgesFixture(t, false)
	status, body = alone.get(t, "/api/v1/me")
	me = decodeAs[struct {
		GiteaURL  string            `json:"gitea_url"`
		ForgeURLs map[string]string `json:"forge_urls"`
	}](t, status, http.StatusOK, body)
	if len(me.ForgeURLs) != 1 || me.ForgeURLs["github"] != github.URL() {
		t.Fatalf("me = %+v", me)
	}
}

// With single_account on, an unprotected branch is a warning, not a problem
// that keeps jobs off the repository.
func TestSingleAccountTurnsBoundaryProblemsIntoWarnings(t *testing.T) {
	f, github := newForgesFixture(t, false)
	github.ClearProtection()
	status, body := f.get(t, "/api/v1/settings/github?refresh=1")
	settings := decodeAs[ForgeSettings](t, status, http.StatusOK, body)
	if repo := settings.Repositories[0]; !strings.Contains(repo.Problem, "not protected") || settings.SingleAccount {
		t.Fatalf("without single_account: settings = %+v", settings)
	}

	f.server.config.GitHub.SingleAccount = true
	f.server.forgeCache.clear()
	status, body = f.get(t, "/api/v1/settings/github?refresh=1")
	settings = decodeAs[ForgeSettings](t, status, http.StatusOK, body)
	repo := settings.Repositories[0]
	if !settings.SingleAccount || repo.Problem != "" || len(repo.Warnings) != 1 || !strings.Contains(repo.Warnings[0], "single_account is on") || !strings.Contains(repo.Warnings[0], "not protected") {
		t.Fatalf("with single_account: settings = %+v", settings)
	}
	status, body = f.get(t, "/api/v1/setup?refresh=1")
	setup := decodeAs[Setup](t, status, http.StatusOK, body)
	if len(setup.Projects) != 1 || setup.Projects[0].Problem != "" {
		t.Fatalf("setup projects = %+v", setup.Projects)
	}
}

// server.default_repository is the repository New job starts on, when it is
// connected; otherwise the listing names none.
func TestRepositoriesNameTheDefaultRepository(t *testing.T) {
	f, _ := newForgesFixture(t, true)
	type listing struct {
		Repositories []string          `json:"repositories"`
		Forges       map[string]string `json:"forges"`
		Default      string            `json:"default"`
	}
	status, body := f.get(t, "/api/v1/repositories")
	if got := decodeAs[listing](t, status, http.StatusOK, body); got.Default != "" {
		t.Fatalf("default without setting = %q", got.Default)
	}
	f.server.config.Server.DefaultRepository = "ACME/app"
	status, body = f.get(t, "/api/v1/repositories")
	if got := decodeAs[listing](t, status, http.StatusOK, body); got.Default != "acme/app" || got.Forges["acme/app"] != "github" {
		t.Fatalf("listing = %+v", got)
	}
	f.server.config.Server.DefaultRepository = "acme/gone"
	status, body = f.get(t, "/api/v1/repositories")
	if got := decodeAs[listing](t, status, http.StatusOK, body); got.Default != "" {
		t.Fatalf("default for a repository not connected = %q", got.Default)
	}
}
