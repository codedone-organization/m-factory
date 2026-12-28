package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/sources"
	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/harness"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

func (f *fixture) setup(t *testing.T, method, path string, body any) (int, Setup) {
	t.Helper()
	response, raw := f.call(t, method, path, f.token, body)
	var setup Setup
	if response.StatusCode == http.StatusOK {
		if err := json.Unmarshal(raw, &setup); err != nil {
			t.Fatalf("%v: %s", err, raw)
		}
	} else if !strings.Contains(string(raw), "error") {
		t.Fatalf("status = %d with no error: %s", response.StatusCode, raw)
	}
	return response.StatusCode, setup
}

func check(setup Setup, name string) SetupCheck {
	for _, check := range setup.Checks {
		if check.Name == name {
			return check
		}
	}
	return SetupCheck{}
}

func TestSetupListsWhatIsMissingUntilEveryRequiredCheckPasses(t *testing.T) {
	f := newFixture(t)
	_, setup := f.setup(t, http.MethodGet, "/api/v1/setup", nil)
	if setup.Ready || !check(setup, "Gitea").OK || check(setup, "Runner").OK || check(setup, "Projects").OK {
		t.Fatalf("setup = %+v", setup)
	}
	if detail := check(setup, "Gitea").Detail; !strings.Contains(detail, "as merger") || !strings.Contains(detail, "m-factory-bot") {
		t.Fatalf("Gitea detail = %q", detail)
	}
	if err := f.store.RecordRunner(t.Context(), "vm", "local", []string{"steps"}, nil, 1, false); err != nil {
		t.Fatal(err)
	}
	// A repository can be added by its web address on the Gitea instance.
	if status, setup := f.setup(t, http.MethodPost, "/api/v1/projects", map[string]string{"repo": f.gitea.URL() + "/owner/repo/"}); status != http.StatusOK || !setup.Ready || len(setup.Projects) != 1 || setup.Projects[0] != (ProjectView{Repo: "owner/repo", Forge: forge.Gitea, Source: "app", AddedBy: "runner-1"}) {
		t.Fatalf("status = %d, setup = %+v", status, setup)
	}
	if _, body := f.call(t, http.MethodGet, "/api/v1/repositories", f.token, nil); !strings.Contains(string(body), "owner/repo") {
		t.Fatalf("repositories = %s", body)
	}
	if status, setup := f.setup(t, http.MethodDelete, "/api/v1/projects/owner/repo", nil); status != http.StatusOK || setup.Ready || len(setup.Projects) != 0 {
		t.Fatalf("status = %d, setup = %+v", status, setup)
	}
}

func TestAddingAProjectNeedsARealNameGiteaCanRead(t *testing.T) {
	f := newFixture(t)
	f.gitea.RemoveRepository("owner/missing")
	for _, repo := range []string{"not a repo", "owner/", "owner/missing", "https://elsewhere.example/owner/repo"} {
		if status, _ := f.setup(t, http.MethodPost, "/api/v1/projects", map[string]string{"repo": repo}); status != http.StatusBadRequest {
			t.Fatalf("%q: status = %d", repo, status)
		}
	}
	if projects, _ := f.store.Projects(t.Context()); len(projects) != 0 {
		t.Fatalf("projects = %+v", projects)
	}
	if status, setup := f.setup(t, http.MethodPost, "/api/v1/projects", map[string]string{"repo": f.gitea.URL() + "/owner/repo.git"}); status != http.StatusOK || len(setup.Projects) != 1 {
		t.Fatalf("clone URL: status = %d, setup = %+v", status, setup)
	}
}

func TestSetupFlagsRepositoriesWhoseBranchIsNotProtected(t *testing.T) {
	f := newFixture(t)
	f.connect(t)
	f.gitea.SetAccess(false, false)
	_, setup := f.setup(t, http.MethodGet, "/api/v1/setup", nil)
	projects := check(setup, "Projects")
	if projects.OK || setup.Projects[0].Source != "config" || !strings.Contains(setup.Projects[0].Problem, "not protected") || !strings.Contains(projects.Link, "protect-the-branches") || !strings.Contains(projects.Fix, "m-factory-bot") {
		t.Fatalf("setup = %+v", setup)
	}
	f.gitea.SetProtection("main", "someone-else")
	_, setup = f.setup(t, http.MethodGet, "/api/v1/setup?refresh=1", nil)
	if !strings.Contains(setup.Projects[0].Problem, "does not let merger merge") {
		t.Fatalf("setup = %+v", setup)
	}
	if status, _ := f.setup(t, http.MethodDelete, "/api/v1/projects/owner/repo", nil); status != http.StatusConflict {
		t.Fatalf("removing a config repo: status = %d", status)
	}
	if status, _ := f.setup(t, http.MethodDelete, "/api/v1/projects/owner/other", nil); status != http.StatusNotFound {
		t.Fatalf("removing an unknown repo: status = %d", status)
	}
}

func TestSetupSaysWhenGiteaCannotBeReachedOrHasNoToken(t *testing.T) {
	f := newFixture(t)
	f.connect(t)
	if err := f.store.RecordRunner(t.Context(), "vm", "local", []string{"steps"}, nil, 1, false); err != nil {
		t.Fatal(err)
	}
	if _, setup := f.setup(t, http.MethodGet, "/api/v1/setup", nil); !setup.Ready {
		t.Fatalf("setup = %+v", setup)
	}
	f.gitea.Fail(401, "invalid token")
	_, setup := f.setup(t, http.MethodGet, "/api/v1/setup?refresh=1", nil)
	if gitea := check(setup, "Gitea"); setup.Ready || gitea.OK || !strings.Contains(gitea.Detail, "invalid token") || !strings.Contains(gitea.Fix, "GITEA_TOKEN") {
		t.Fatalf("Gitea refused the token: setup = %+v", setup)
	}
	f.gitea.Recover()

	f.server.config.Gitea.Token = ""
	_, setup = f.setup(t, http.MethodGet, "/api/v1/setup?refresh=1", nil)
	gitea := check(setup, "Gitea")
	if setup.Ready || gitea.OK || !gitea.Required || !strings.Contains(gitea.Detail, "GITEA_TOKEN") || gitea.Link == "" {
		t.Fatalf("no token: setup = %+v, gitea = %+v", setup, gitea)
	}
}

func TestSetupRunnerCheckIncludesRepoFlagHint(t *testing.T) {
	f := newFixture(t)
	now := time.Now().UTC()
	f.server.now = func() time.Time { return now }

	// No runner connected yet.
	_, setup := f.setup(t, http.MethodGet, "/api/v1/setup", nil)
	rc := check(setup, "Runner")
	if rc.OK || !strings.Contains(rc.Fix, "m-runner check --repo <owner/name> --gitea-url ") {
		t.Fatalf("no runners: runner check = %+v", rc)
	}

	// Stale/offline runner.
	if err := f.store.RecordRunner(t.Context(), "vm", "local", []string{"steps"}, nil, 1, false); err != nil {
		t.Fatal(err)
	}
	now = time.Now().UTC().Add(2 * runnerWindow)
	_, setup = f.setup(t, http.MethodGet, "/api/v1/setup", nil)
	rc = check(setup, "Runner")
	if rc.OK || !strings.Contains(rc.Fix, "m-runner check --repo <owner/name> --gitea-url ") {
		t.Fatalf("offline runner: runner check = %+v", rc)
	}
}

func TestSetupFlagsAPresetNoOnlineRunnerCanRun(t *testing.T) {
	f := newFixture(t)
	f.server.factory = &factory.Factory{
		Presets: map[string]factory.Preset{"default": {Name: "default", Steps: []protocol.Step{{Name: "implement", Run: "m-runner agent implement"}, {Name: "review", Run: "m-runner agent review"}}}},
		Agents:  map[string]harness.Agent{"implement": {Name: "implement", Harness: "claude"}, "review": {Name: "review", Harness: "agy"}},
	}
	if _, setup := f.setup(t, http.MethodGet, "/api/v1/setup", nil); check(setup, "Agents").Name != "" {
		t.Fatalf("an agents check with no runner online: %+v", check(setup, "Agents"))
	}
	if err := f.store.RecordRunner(t.Context(), "vm", "local", []string{"steps", "claude"}, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	_, setup := f.setup(t, http.MethodGet, "/api/v1/setup", nil)
	if agents := check(setup, "Agents"); agents.OK || agents.Required || !strings.Contains(agents.Detail, "default needs agy and claude") || !strings.Contains(agents.Fix, "Install the missing harness") || strings.Contains(agents.Fix, "runner.yaml") {
		t.Fatalf("agents = %+v", agents)
	}
	if err := f.store.RecordRunner(t.Context(), "vm", "local", []string{"steps", "agy", "claude"}, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	if _, setup := f.setup(t, http.MethodGet, "/api/v1/setup", nil); !check(setup, "Agents").OK {
		t.Fatalf("agents = %+v", check(setup, "Agents"))
	}
	// A runner that looked and found no agents can run none of them.
	if err := f.store.RecordRunner(t.Context(), "vm", "local", []string{"steps"}, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	if _, setup := f.setup(t, http.MethodGet, "/api/v1/setup", nil); check(setup, "Agents").OK {
		t.Fatalf("a probed runner with no agents passed: %+v", check(setup, "Agents"))
	}
	// One that never looked, from an older M-Factory, is taken to run anything.
	if err := f.store.RecordRunner(t.Context(), "vm", "local", []string{"steps"}, nil, 1, false); err != nil {
		t.Fatal(err)
	}
	if _, setup := f.setup(t, http.MethodGet, "/api/v1/setup", nil); !check(setup, "Agents").OK {
		t.Fatalf("agents = %+v", check(setup, "Agents"))
	}
	// A preset with runs_on fails the check until an online runner advertises its labels,
	// with a fix tailored to missing labels rather than missing harnesses.
	f.server.factory.Presets["ios"] = factory.Preset{Name: "ios", RunsOn: []string{"macos"}, Steps: []protocol.Step{{Name: "build", Run: "xcodebuild"}}}
	_, setup = f.setup(t, http.MethodGet, "/api/v1/setup", nil)
	if agents := check(setup, "Agents"); agents.OK || !strings.Contains(agents.Detail, "ios needs label macos") || !strings.Contains(agents.Fix, "runner.yaml") || !strings.Contains(agents.Fix, "runs_on") || strings.Contains(agents.Fix, "harness") {
		t.Fatalf("agents (missing label only) = %+v", agents)
	}
	// When both a harness and a label are missing across presets, Fix mentions both.
	if err := f.store.RecordRunner(t.Context(), "vm", "local", []string{"steps", "claude"}, nil, 1, true); err != nil {
		t.Fatal(err)
	}
	_, setup = f.setup(t, http.MethodGet, "/api/v1/setup", nil)
	if agents := check(setup, "Agents"); agents.OK || !strings.Contains(agents.Fix, "harness") || !strings.Contains(agents.Fix, "runner.yaml") || !strings.Contains(agents.Fix, "runs_on") {
		t.Fatalf("agents (missing harness and label) = %+v", agents)
	}
	if err := f.store.RecordRunner(t.Context(), "mac-mini", "local", []string{"steps", "agy", "claude"}, []string{"macos"}, 1, true); err != nil {
		t.Fatal(err)
	}
	if _, setup := f.setup(t, http.MethodGet, "/api/v1/setup", nil); !check(setup, "Agents").OK {
		t.Fatalf("agents = %+v", check(setup, "Agents"))
	}
}

func TestSetupIncludesGiteaIssuesCheck(t *testing.T) {
	t.Setenv("GITEA_TOKEN", "ghp_testtoken")
	f := newFixture(t)
	f.connect(t)
	if err := f.store.RecordRunner(t.Context(), "vm", "local", []string{"steps"}, nil, 1, false); err != nil {
		t.Fatal(err)
	}

	// Off: Gitea issues appears as an optional check without marking setup unready.
	_, setup := f.setup(t, http.MethodGet, "/api/v1/setup", nil)
	if !setup.Ready {
		t.Fatalf("setup = %+v", setup)
	}
	giteaIssues := check(setup, "Gitea issues")
	if giteaIssues.OK || giteaIssues.Required || !strings.Contains(giteaIssues.Detail, "Off") || !strings.Contains(giteaIssues.Fix, "gitea_issues") || !strings.HasSuffix(giteaIssues.Link, "gitea-issues.md#set-it-up") {
		t.Fatalf("gitea issues off check = %+v", giteaIssues)
	}

	// On with inherited gitea.repositories (single repo).
	f.server.config.Gitea.Repositories = []string{"owner/repo"}
	f.server.config.GiteaIssues = config.GiteaIssues{AllowedUsers: []string{"alice"}}
	f.server.giteaIssues = &sources.Poller{}
	_, setup = f.setup(t, http.MethodGet, "/api/v1/setup", nil)
	giteaIssues = check(setup, "Gitea issues")
	if !giteaIssues.OK || giteaIssues.Required || !strings.Contains(giteaIssues.Detail, `"m-factory"`) || !strings.Contains(giteaIssues.Detail, "1 watched repository") {
		t.Fatalf("gitea issues on (1 repo) = %+v", giteaIssues)
	}

	// On with custom label and multiple watched repos.
	f.server.config.Gitea.Repositories = []string{"owner/repo", "owner/docs"}
	f.server.config.GiteaIssues = config.GiteaIssues{
		Label:        "agent-work",
		AllowedUsers: []string{"alice"},
		Repositories: []string{"owner/repo", "owner/docs"},
	}
	_, setup = f.setup(t, http.MethodGet, "/api/v1/setup", nil)
	giteaIssues = check(setup, "Gitea issues")
	if !giteaIssues.OK || giteaIssues.Required || !strings.Contains(giteaIssues.Detail, `"agent-work"`) || !strings.Contains(giteaIssues.Detail, "2 watched repositories") {
		t.Fatalf("gitea issues on (2 repos) = %+v", giteaIssues)
	}
}

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func newTestClock() *testClock {
	return &testClock{now: time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC)}
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

func parallelBarrier(n int, timeout time.Duration) (func(call string), func() bool) {
	var mu sync.Mutex
	arrived := 0
	allArrived := make(chan struct{})
	timedOut := false
	hook := func(string) {
		mu.Lock()
		arrived++
		if arrived == n {
			close(allArrived)
		}
		mu.Unlock()
		select {
		case <-allArrived:
		case <-time.After(timeout):
			mu.Lock()
			timedOut = true
			mu.Unlock()
		}
	}
	ok := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return arrived == n && !timedOut
	}
	return hook, ok
}

// repoReads counts reads of a repository's own record, one per access check.
func repoReads(calls []string, repository string) int {
	count := 0
	for _, call := range calls {
		if call == "GET /repos/"+repository {
			count++
		}
	}
	return count
}

func userReads(calls []string) int {
	count := 0
	for _, call := range calls {
		if call == "GET /user" {
			count++
		}
	}
	return count
}

func TestSetupChecksRepositoriesInParallel(t *testing.T) {
	f := newFixture(t)
	repos := []string{"owner/one", "owner/two", "owner/three"}
	f.gitea.AddRepository("owner/one", true)
	f.gitea.AddRepository("owner/two", false)
	f.gitea.AddRepository("owner/three", true)
	f.server.intake.Repositories = repos
	if _, setup := f.setup(t, http.MethodGet, "/api/v1/setup", nil); !check(setup, "Gitea").OK {
		t.Fatalf("setup = %+v", setup)
	}
	f.server.forgeCache.clear()
	hook, allConcurrent := parallelBarrier(len(repos), 2*time.Second)
	f.gitea.SetHook(func(call string) {
		for _, repo := range repos {
			if call == "GET /repos/"+repo {
				hook(call)
			}
		}
	})

	status, setup := f.setup(t, http.MethodGet, "/api/v1/setup", nil)
	if status != http.StatusOK || !allConcurrent() {
		t.Fatalf("status = %d, concurrent = %v", status, allConcurrent())
	}
	if len(setup.Projects) != 3 || setup.Projects[0].Problem != "" || !strings.Contains(setup.Projects[1].Problem, "not protected") || setup.Projects[2].Problem != "" {
		t.Fatalf("projects = %+v", setup.Projects)
	}
}

func TestSetupCachesTheAccountAndAccessUntilTTLAndRefresh(t *testing.T) {
	f := newFixture(t)
	clock := newTestClock()
	f.server.now = clock.Now
	f.gitea.AddRepository("owner/ok", true)
	f.gitea.RemoveRepository("owner/missing")
	f.server.intake.Repositories = []string{"owner/ok", "owner/missing"}

	// The first request caches the account and the readable repository, but
	// not the failure.
	_, setup := f.setup(t, http.MethodGet, "/api/v1/setup", nil)
	if !check(setup, "Gitea").OK || setup.Projects[0].Problem != "" || setup.Projects[1].Problem == "" {
		t.Fatalf("setup = %+v", setup)
	}
	calls := f.gitea.Calls()
	if userReads(calls) != 1 || repoReads(calls, "owner/ok") != 1 || repoReads(calls, "owner/missing") != 1 {
		t.Fatalf("after the first request: %v", calls)
	}

	// Within the TTL, the account and the readable repository come from the
	// cache; the failing one is asked again, so fixing it shows at once.
	clock.Advance(forgeCacheTTL / 2)
	f.gitea.AddRepository("owner/missing", true)
	_, setup = f.setup(t, http.MethodGet, "/api/v1/setup", nil)
	if setup.Projects[1].Problem != "" {
		t.Fatalf("expected immediate recovery: %+v", setup.Projects[1])
	}
	calls = f.gitea.Calls()
	if userReads(calls) != 1 || repoReads(calls, "owner/ok") != 1 || repoReads(calls, "owner/missing") != 2 {
		t.Fatalf("within the TTL: %v", calls)
	}

	// ?refresh=1 bypasses the cache.
	_, _ = f.setup(t, http.MethodGet, "/api/v1/setup?refresh=1", nil)
	calls = f.gitea.Calls()
	if userReads(calls) != 2 || repoReads(calls, "owner/ok") != 2 || repoReads(calls, "owner/missing") != 3 {
		t.Fatalf("after refresh: %v", calls)
	}

	// Past the TTL, entries expire.
	clock.Advance(forgeCacheTTL)
	_, _ = f.setup(t, http.MethodGet, "/api/v1/setup", nil)
	calls = f.gitea.Calls()
	if userReads(calls) != 3 || repoReads(calls, "owner/ok") != 3 {
		t.Fatalf("after the TTL: %v", calls)
	}

	// A failed sign-in is never cached and evicts the cached account.
	f.gitea.FailOn("GET /user", 502, "bad gateway")
	if _, setup = f.setup(t, http.MethodGet, "/api/v1/setup?refresh=1", nil); check(setup, "Gitea").OK {
		t.Fatalf("expected a failed Gitea check: %+v", setup)
	}
	f.gitea.Recover()
	if _, setup = f.setup(t, http.MethodGet, "/api/v1/setup", nil); !check(setup, "Gitea").OK {
		t.Fatalf("expected immediate recovery: %+v", setup)
	}
}

func TestProjectAddAndRemoveInvalidateGiteaCache(t *testing.T) {
	f := newFixture(t)
	clock := newTestClock()
	f.server.now = clock.Now
	f.gitea.AddRepository("owner/keep", true)
	f.gitea.AddRepository("owner/temp", true)
	f.server.intake.Repositories = []string{"owner/keep"}

	_, _ = f.setup(t, http.MethodGet, "/api/v1/setup", nil)
	if status, setup := f.setup(t, http.MethodPost, "/api/v1/projects", map[string]string{"repo": "owner/temp"}); status != http.StatusOK || len(setup.Projects) != 2 {
		t.Fatalf("add status = %d, setup = %+v", status, setup)
	}
	if calls := f.gitea.Calls(); repoReads(calls, "owner/keep") != 1 {
		t.Fatalf("adding a project re-read another: %v", calls)
	}
	if status, setup := f.setup(t, http.MethodDelete, "/api/v1/projects/owner/temp", nil); status != http.StatusOK || len(setup.Projects) != 1 {
		t.Fatalf("remove status = %d, setup = %+v", status, setup)
	}
	// A repository Gitea no longer has cannot be added again, even within the TTL.
	f.gitea.RemoveRepository("owner/temp")
	if status, _ := f.setup(t, http.MethodPost, "/api/v1/projects", map[string]string{"repo": "owner/temp"}); status != http.StatusBadRequest {
		t.Fatalf("re-adding a missing repository status = %d, want 400", status)
	}
	f.gitea.AddRepository("owner/temp", true)
	if status, setup := f.setup(t, http.MethodPost, "/api/v1/projects", map[string]string{"repo": "owner/temp"}); status != http.StatusOK || len(setup.Projects) != 2 {
		t.Fatalf("re-add status = %d, setup = %+v", status, setup)
	}
}

func TestSetupAndSettingsCacheRaceFree(t *testing.T) {
	f := newFixture(t)
	clock := newTestClock()
	f.server.now = clock.Now
	for _, repo := range []string{"owner/one", "owner/two", "owner/extra"} {
		f.gitea.AddRepository(repo, true)
	}
	f.server.intake.Repositories = []string{"owner/one", "owner/two"}

	var wait sync.WaitGroup
	for i := range 8 {
		wait.Go(func() {
			for j := range 5 {
				switch (i + j) % 4 {
				case 0:
					f.call(t, http.MethodGet, "/api/v1/setup", f.token, nil)
				case 1:
					f.call(t, http.MethodGet, "/api/v1/setup?refresh=1", f.token, nil)
				case 2:
					f.call(t, http.MethodGet, "/api/v1/settings/gitea", f.token, nil)
				case 3:
					f.call(t, http.MethodPost, "/api/v1/projects", f.token, map[string]string{"repo": "owner/extra"})
					f.call(t, http.MethodDelete, "/api/v1/projects/owner/extra", f.token, nil)
				}
			}
		})
	}
	wait.Wait()
}
