package forge_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/testkit/fakeforge"
)

// setupGitHub runs a fake GitHub Enterprise Server, whose API lives under
// /api/v3, and a client for it as merger.
func setupGitHub(t *testing.T) (*fakeforge.Forge, forge.Host) {
	t.Helper()
	forge.SetMergeableWait(t, 3, time.Millisecond)
	fake := fakeforge.StartGitHub(t, "merger", "merger-token")
	client, err := forge.New(forge.GitHub, fake.URL(), "merger-token")
	if err != nil {
		t.Fatal(err)
	}
	return fake, client
}

func TestParseKind(t *testing.T) {
	for value, want := range map[string]forge.Kind{"": forge.Gitea, "gitea": forge.Gitea, " GitHub ": forge.GitHub} {
		if got, err := forge.ParseKind(value); err != nil || got != want {
			t.Errorf("ParseKind(%q) = %q, %v", value, got, err)
		}
	}
	if _, err := forge.ParseKind("gitlab"); err == nil {
		t.Fatal("ParseKind(gitlab) succeeded")
	}
	if _, err := forge.New("gitlab", "https://example.com", ""); err == nil {
		t.Fatal("New(gitlab) succeeded")
	}
}

func TestGitHubURLs(t *testing.T) {
	client, err := forge.New(forge.GitHub, "https://github.com", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := client.PRURL(repo, 4); got != "https://github.com/owner/repo/pull/4" {
		t.Errorf("PRURL = %q", got)
	}
	if got := client.IssueURL(repo, 4); got != "https://github.com/owner/repo/issues/4" {
		t.Errorf("IssueURL = %q", got)
	}
	if got := client.CloneURL(repo); got != "https://github.com/owner/repo.git" {
		t.Errorf("CloneURL = %q", got)
	}
}

// github.com's API is api.github.com; a GitHub Enterprise Server's is
// /api/v3 on the instance. Both get GitHub's headers and a Bearer token.
func TestGitHubAPIRootAndHeaders(t *testing.T) {
	var seen *http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r
		_, _ = w.Write([]byte(`{"login":"bot"}`))
	}))
	defer server.Close()
	client, _ := forge.New(forge.GitHub, server.URL+"/ghe", "secret")
	if _, err := client.CurrentUser(context.Background()); err != nil {
		t.Fatal(err)
	}
	if seen.URL.Path != "/ghe/api/v3/user" || seen.Header.Get("Authorization") != "Bearer secret" || seen.Header.Get("Accept") != "application/vnd.github+json" || seen.Header.Get("X-GitHub-Api-Version") != "2022-11-28" {
		t.Fatalf("request = %s %v", seen.URL.Path, seen.Header)
	}
	dotcom, _ := forge.New(forge.GitHub, "https://github.com", "secret", forge.WithHTTPClient(&http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		seen = r
		return nil, errors.New("offline")
	})}))
	_, _ = dotcom.CurrentUser(context.Background())
	if seen.URL.String() != "https://api.github.com/user" {
		t.Fatalf("github.com URL = %s", seen.URL)
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGitHubRateLimitIsTransient(t *testing.T) {
	for _, headers := range []map[string]string{
		{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "4102444800"},
		{"Retry-After": "30"},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for key, value := range headers {
				w.Header().Set(key, value)
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"message":"You have exceeded a secondary limit"}`))
		}))
		client, _ := forge.New(forge.GitHub, server.URL, "t")
		_, err := client.CurrentUser(context.Background())
		server.Close()
		var failure *forge.Error
		if !forge.IsRateLimit(err) || !forge.IsTransient(err) || !errors.As(err, &failure) || failure.RetryAfter <= 0 || !strings.HasPrefix(err.Error(), "GitHub ") {
			t.Fatalf("%v: err = %v", headers, err)
		}
	}
}

func TestGitHubVersionIsEmpty(t *testing.T) {
	fake, client := setupGitHub(t)
	if version, err := client.Version(context.Background()); err != nil || version != "" {
		t.Fatalf("Version = %q, %v", version, err)
	}
	if len(fake.Calls()) != 0 {
		t.Fatalf("calls = %v", fake.Calls())
	}
}

func TestGitHubFindPR(t *testing.T) {
	fake, client := setupGitHub(t)
	ctx := context.Background()
	fake.SetPR(fakeforge.PR{Number: 5, Head: "m-factory/t_1", State: "closed"})
	fake.SetPR(fakeforge.PR{Number: 9, Head: "m-factory/t_1", Fork: true, Mergeable: true})
	fake.SetPR(fakeforge.PR{Number: 6, Head: "other", Mergeable: true})
	found, err := client.FindPR(ctx, repo, "m-factory/t_1")
	if err != nil || found == nil || found.Number != 5 || found.State != forge.StateClosed {
		t.Fatalf("FindPR = %+v, %v; want the closed one, not the fork", found, err)
	}
	fake.SetPR(fakeforge.PR{Number: 11, Head: "m-factory/t_1", State: "closed", Merged: true, MergeSHA: "sha11"})
	found, _ = client.FindPR(ctx, repo, "m-factory/t_1")
	if found.Number != 11 || found.State != forge.StateMerged || found.MergeSHA != "sha11" || found.URL != fake.PRURL(11) || !strings.Contains(found.URL, "/pull/11") {
		t.Fatalf("FindPR = %+v; want merged from merged_at alone", found)
	}
	if !slices.ContainsFunc(fake.Calls(), func(call string) bool {
		return strings.Contains(call, "head=owner%3Am-factory%2Ft_1") && strings.Contains(call, "per_page=")
	}) {
		t.Fatalf("calls = %v; want a head filter and per_page", fake.Calls())
	}
}

func TestGitHubPullRequestMergeStates(t *testing.T) {
	fake, client := setupGitHub(t)
	ctx := context.Background()
	fake.SetPR(fakeforge.PR{Number: 7, Head: "b", Mergeable: true, HeadSHA: "h1"})
	for _, c := range []struct {
		change func(*fakeforge.PR)
		want   string
	}{
		{func(*fakeforge.PR) {}, "CLEAN"},
		{func(pr *fakeforge.PR) { pr.Behind = true }, "BEHIND"},
		{func(pr *fakeforge.PR) { pr.Mergeable = false }, "DIRTY"},
		{func(pr *fakeforge.PR) { pr.Mergeable, pr.MergeableUnknown = true, true }, "UNKNOWN"},
	} {
		fake.UpdatePR(7, c.change)
		pr, err := client.PullRequest(ctx, repo, 7)
		if err != nil || pr.MergeStateStatus != c.want || pr.URL != fake.PRURL(7) {
			t.Fatalf("PullRequest = %+v, %v; want %s", pr, err, c.want)
		}
	}
}

func TestGitHubPullRequestWaitsForMergeableToSettle(t *testing.T) {
	fake, client := setupGitHub(t)
	fake.SetPR(fakeforge.PR{Number: 7, Head: "b", Mergeable: true, MergeableUnknown: true})
	reads := 0
	forge.OnPullRead(t, func() {
		reads++
		if reads == 2 {
			fake.UpdatePR(7, func(pr *fakeforge.PR) { pr.MergeableUnknown = false })
		}
	})
	pr, err := client.PullRequest(context.Background(), repo, 7)
	if err != nil || pr.MergeStateStatus != "CLEAN" {
		t.Fatalf("PullRequest = %+v, %v; want CLEAN once GitHub finished checking", pr, err)
	}
}

// GitHub's checks are commit statuses and check runs, in one list.
func TestGitHubChecksIncludeCheckRuns(t *testing.T) {
	fake, client := setupGitHub(t)
	fake.SetPR(fakeforge.PR{Number: 7, Head: "b", Mergeable: true})
	fake.SetChecks(
		fakeforge.Check{Name: "status-pass", Bucket: "pass"},
		fakeforge.Check{Name: "status-error", Bucket: "error"},
		fakeforge.Check{Name: "run-pending", Run: true, Bucket: "pending"},
		fakeforge.Check{Name: "run-success", Run: true, Bucket: "pass", Link: "https://ci/run"},
		fakeforge.Check{Name: "run-neutral", Run: true, Status: "completed", Conclusion: "neutral"},
		fakeforge.Check{Name: "run-skipped", Run: true, Status: "completed", Conclusion: "skipped"},
		fakeforge.Check{Name: "run-failure", Run: true, Status: "completed", Conclusion: "failure"},
		fakeforge.Check{Name: "run-cancelled", Run: true, Status: "completed", Conclusion: "cancelled"},
		fakeforge.Check{Name: "run-timed-out", Run: true, Status: "completed", Conclusion: "timed_out"},
		fakeforge.Check{Name: "run-action", Run: true, Status: "completed", Conclusion: "action_required"},
		fakeforge.Check{Name: "run-startup", Run: true, Status: "completed", Conclusion: "startup_failure"},
		fakeforge.Check{Name: "run-stale", Run: true, Status: "completed", Conclusion: "stale"},
		fakeforge.Check{Name: "run-queued", Run: true, Status: "queued"},
	)
	checks, err := client.Checks(context.Background(), repo, 7)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, check := range checks {
		got[check.Name] = check.Bucket
	}
	want := map[string]string{
		"status-pass": "pass", "status-error": "fail", "run-pending": "pending", "run-success": "pass",
		"run-neutral": "pass", "run-skipped": "pass", "run-failure": "fail", "run-cancelled": "fail",
		"run-timed-out": "fail", "run-action": "fail", "run-startup": "fail", "run-stale": "fail", "run-queued": "pending",
	}
	if len(got) != len(want) {
		t.Fatalf("checks = %+v", checks)
	}
	for name, bucket := range want {
		if got[name] != bucket {
			t.Errorf("check %s = %q, want %q", name, got[name], bucket)
		}
	}
	if !slices.IsSortedFunc(checks, func(a, b forge.Check) int { return strings.Compare(a.Name, b.Name) }) {
		t.Fatalf("checks not sorted: %+v", checks)
	}
}

func TestGitHubMergePR(t *testing.T) {
	fake, client := setupGitHub(t)
	ctx := context.Background()
	fake.SetPR(fakeforge.PR{Number: 7, Head: "m-factory/t_1", Mergeable: true, HeadSHA: "h1"})
	if _, err := client.MergePR(ctx, repo, 7, "other"); forge.HTTPStatus(err) != http.StatusConflict || forge.IsTransient(err) {
		t.Fatalf("merge at a moved head = %v, want a 409 refusal", err)
	}
	fake.SetMergeSHA(7, "landed")
	fake.SetRepository(map[string]any{"allow_merge_commit": false, "allow_squash_merge": false, "allow_rebase_merge": true})
	sha, err := client.MergePR(ctx, repo, 7, "h1")
	if err != nil || sha != "landed" {
		t.Fatalf("MergePR = %q, %v", sha, err)
	}
	if deleted := fake.DeletedRefs(); len(deleted) != 1 || deleted[0] != "m-factory/t_1" {
		t.Fatalf("deleted = %v", deleted)
	}
	if !slices.ContainsFunc(fake.Calls(), func(call string) bool { return call == "PUT /repos/owner/repo/pulls/7/merge" }) {
		t.Fatalf("calls = %v", fake.Calls())
	}
	found, err := client.FindPR(ctx, repo, "m-factory/t_1")
	if err != nil || found == nil || found.State != forge.StateMerged || found.MergeSHA != "landed" {
		t.Fatalf("FindPR after the merge = %+v, %v", found, err)
	}
}

func TestGitHubMergeMethodFollowsGitHubSettings(t *testing.T) {
	var method string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pulls/7"):
			_, _ = w.Write([]byte(`{"number":7,"state":"open","head":{"ref":"b","sha":"h1","repo":{"full_name":"owner/repo"}}}`))
		case r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"allow_merge_commit":false,"allow_squash_merge":true,"allow_rebase_merge":true,"allow_merge_commits":true}`))
		case r.Method == http.MethodPut:
			body := make([]byte, 200)
			n, _ := r.Body.Read(body)
			method = string(body[:n])
			_, _ = w.Write([]byte(`{"sha":"s","merged":true}`))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer server.Close()
	client, _ := forge.New(forge.GitHub, server.URL, "t")
	if _, err := client.MergePR(context.Background(), repo, 7, "h1"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(method, `"merge_method":"squash"`) || !strings.Contains(method, `"sha":"h1"`) {
		t.Fatalf("merge body = %s; want squash, the first GitHub allows", method)
	}
}

func TestGitHubUpdateBranch(t *testing.T) {
	fake, client := setupGitHub(t)
	ctx := context.Background()
	fake.SetPR(fakeforge.PR{Number: 7, Head: "b", Mergeable: true, Behind: true, HeadSHA: "h1"})
	if err := client.UpdateBranch(ctx, repo, 7); err != nil {
		t.Fatal(err)
	}
	if pr, _ := fake.PR(7); pr.Behind {
		t.Fatal("branch still behind")
	}
	fake.UpdatePR(7, func(pr *fakeforge.PR) { pr.Mergeable = false })
	err := client.UpdateBranch(ctx, repo, 7)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "conflict") {
		t.Fatalf("UpdateBranch on a conflict = %v", err)
	}
}

func TestGitHubReviews(t *testing.T) {
	fake, client := setupGitHub(t)
	fake.SetReviews(7,
		map[string]any{"user": map[string]any{"login": "bob", "type": "User"}, "state": "CHANGES_REQUESTED", "submitted_at": "2026-01-02T00:00:00Z"},
		map[string]any{"user": map[string]any{"login": "renovate", "type": "Bot"}, "state": "APPROVED", "submitted_at": "2026-01-01T00:00:00Z"},
	)
	reviews, err := client.Reviews(context.Background(), repo, 7)
	if err != nil || len(reviews) != 2 || !reviews[0].Bot || reviews[1].Bot || reviews[1].State != forge.ReviewChangesRequested {
		t.Fatalf("Reviews = %+v, %v", reviews, err)
	}
}

func TestGitHubLabelsByName(t *testing.T) {
	fake, client := setupGitHub(t)
	ctx := context.Background()
	fake.SetIssue(3, "Title", "Body")
	label, err := client.EnsureLabel(ctx, repo, "needs review", "#0e8a16", "")
	if err != nil {
		t.Fatalf("EnsureLabel = %+v, %v", label, err)
	}
	if err := client.AddLabels(ctx, repo, 3, label); err != nil {
		t.Fatal(err)
	}
	if labels := fake.IssueLabels(3); len(labels) != 1 || labels[0] != "needs review" {
		t.Fatalf("labels = %v", labels)
	}
	if err := client.RemoveLabel(ctx, repo, 3, label); err != nil {
		t.Fatal(err)
	}
	if labels := fake.IssueLabels(3); len(labels) != 0 {
		t.Fatalf("labels = %v", labels)
	}
	if !slices.Contains(fake.Calls(), "DELETE /repos/owner/repo/issues/3/labels/needs review") {
		t.Fatalf("calls = %v", fake.Calls())
	}
}

func TestGitHubTimeline(t *testing.T) {
	fake, client := setupGitHub(t)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fake.PutIssue(fakeforge.Issue{Number: 3, Timeline: []fakeforge.LabelEvent{
		{Label: "m-factory", Actor: "alice", At: at},
		{Label: "m-factory", Actor: "bob", Removed: true, At: at.Add(time.Minute)},
	}})
	events, _, err := client.Timeline(context.Background(), repo, 3, 2)
	if err != nil || len(events) != 2 {
		t.Fatalf("Timeline = %+v, %v", events, err)
	}
	if events[0].Type != "label" || events[0].Body != "1" || events[0].User.Login != "alice" || events[0].Label.Name != "m-factory" {
		t.Fatalf("added = %+v", events[0])
	}
	if events[1].Type != "label" || events[1].Body != "" || events[1].User.Login != "bob" {
		t.Fatalf("removed = %+v", events[1])
	}
}

func TestGitHubBranchAccess(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name    string
		setup   func(*fakeforge.Forge)
		login   string
		want    forge.Access
		problem string // RunnerProblem for the runner, MergerProblem for merger
	}{
		{"unprotected", func(f *fakeforge.Forge) { f.ClearProtection() }, "bot",
			forge.Access{CanPush: true, CanMerge: true}, "is not protected"},
		{"update ruleset, runner", func(*fakeforge.Forge) {}, "bot",
			forge.Access{Protected: true}, ""},
		{"update ruleset, merger", func(*fakeforge.Forge) {}, "merger",
			forge.Access{Protected: true, CanPush: true, CanMerge: true}, ""},
		{"pull request ruleset only", func(f *fakeforge.Forge) {
			f.ClearProtection()
			f.AddRuleset(fakeforge.Ruleset{Branch: "main", Type: "pull_request"})
		}, "bot", forge.Access{Protected: true, CanMerge: true}, "lets bot merge pull requests"},
		{"ruleset the runner bypasses", func(f *fakeforge.Forge) {
			f.ClearProtection()
			f.AddRuleset(fakeforge.Ruleset{Branch: "main", Type: "update", Bypass: []string{"bot"}})
		}, "bot", forge.Access{Protected: true, CanPush: true, CanMerge: true}, "lets bot push"},
		{"ruleset without a bypass answer", func(f *fakeforge.Forge) {
			f.ClearProtection()
			f.AddRuleset(fakeforge.Ruleset{Branch: "main", Type: "update", NoBypassField: true})
		}, "bot", forge.Access{Protected: true, CanPush: true, CanMerge: true}, "lets bot push"},
		{"evaluate-only ruleset", func(f *fakeforge.Forge) {
			f.ClearProtection()
			f.AddRuleset(fakeforge.Ruleset{Branch: "main", Type: "update", Evaluate: true})
		}, "bot", forge.Access{CanPush: true, CanMerge: true}, "is not protected"},
		{"ruleset on another branch", func(f *fakeforge.Forge) {
			f.ClearProtection()
			f.AddRuleset(fakeforge.Ruleset{Branch: "dev", Type: "update"})
		}, "bot", forge.Access{CanPush: true, CanMerge: true}, "is not protected"},
		{"classic push restrictions", func(f *fakeforge.Forge) {
			f.ClearProtection()
			f.SetClassicProtection("main", "merger")
		}, "bot", forge.Access{Protected: true}, ""},
		{"classic push restrictions, merger", func(f *fakeforge.Forge) {
			f.ClearProtection()
			f.SetClassicProtection("main", "merger")
		}, "merger", forge.Access{Protected: true, CanPush: true, CanMerge: true}, ""},
		{"classic without restrictions", func(f *fakeforge.Forge) {
			f.ClearProtection()
			f.SetClassicProtection("main")
		}, "bot", forge.Access{Protected: true, CanPush: true, CanMerge: true}, "lets bot push"},
		{"admin runner", func(f *fakeforge.Forge) { f.SetAccess(true, true) }, "bot",
			forge.Access{Protected: true, Admin: true}, "is an admin"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake, _ := setupGitHub(t)
			fake.AddUser("bot", "bot-token")
			c.setup(fake)
			client, _ := forge.New(forge.GitHub, fake.URL(), map[string]string{"bot": "bot-token", "merger": "merger-token"}[c.login])
			access, err := client.RepositoryAccess(ctx, repo)
			if err != nil {
				t.Fatal(err)
			}
			c.want.Forge, c.want.DefaultBranch, c.want.Branch = forge.GitHub, "main", "main"
			if access != c.want {
				t.Fatalf("access = %+v, want %+v", access, c.want)
			}
			problem := forge.RunnerProblem(access, c.login)
			if c.login == "merger" {
				problem = forge.MergerProblem(access, c.login)
			}
			if (c.problem == "") != (problem == "") || !strings.Contains(problem, c.problem) {
				t.Fatalf("problem = %q, want %q", problem, c.problem)
			}
		})
	}
}

// A protection setting the token cannot read is an error, so the boundary
// check fails closed and says what is missing.
func TestGitHubBranchAccessFailsClosed(t *testing.T) {
	for _, pattern := range []string{"/rules/branches/", "/rulesets/", "POST /graphql"} {
		fake, client := setupGitHub(t)
		fake.SetClassicProtection("main", "merger")
		fake.FailOn(pattern, http.StatusForbidden, "Resource not accessible by personal access token")
		_, err := client.RepositoryAccess(context.Background(), repo)
		if err == nil || !strings.Contains(err.Error(), "cannot read") {
			t.Fatalf("%s: err = %v", pattern, err)
		}
	}
}

// A private repository on a free plan has no rulesets: GitHub answers 403
// "Upgrade to GitHub Pro". That is "no rules", not a failure to read, so the
// branch reads as unprotected instead of failing.
func TestGitHubBranchAccessOnAPlanWithoutRulesets(t *testing.T) {
	fake, client := setupGitHub(t)
	fake.ClearProtection()
	fake.FailOn("/rules/branches/", http.StatusForbidden, "Upgrade to GitHub Pro or make this repository public to enable this feature.")
	access, err := client.RepositoryAccess(context.Background(), repo)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if access.Protected || !access.CanMerge {
		t.Fatalf("access = %+v; want unprotected and mergeable", access)
	}
}

// A fine-grained token cannot list check runs on a private repository. The
// GitHub Actions results then come from workflow runs; when those cannot be
// read either, the error stands and nothing counts as passed.
func TestGitHubChecksFallBackToWorkflowRuns(t *testing.T) {
	fake, client := setupGitHub(t)
	fake.SetPR(fakeforge.PR{Number: 7, Head: "b", Mergeable: true})
	fake.SetChecks(
		fakeforge.Check{Name: "status-pass", Bucket: "pass"},
		fakeforge.Check{Name: "tests", Run: true, Status: "completed", Conclusion: "failure"},
		fakeforge.Check{Name: "lint", Run: true, Bucket: "pending"},
	)
	fake.FailOn("/check-runs", http.StatusForbidden, "Resource not accessible by personal access token")
	checks, err := client.Checks(context.Background(), repo, 7)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, check := range checks {
		got[check.Name] = check.Bucket
	}
	if len(got) != 3 || got["status-pass"] != "pass" || got["tests"] != "fail" || got["lint"] != "pending" {
		t.Fatalf("checks = %+v", checks)
	}
	// FailOn holds one pattern: "runs" matches both check-runs and
	// actions/runs, so neither is readable.
	fake.FailOn("runs", http.StatusForbidden, "Resource not accessible by personal access token")
	if _, err := client.CommitChecks(context.Background(), repo, "abc"); err == nil || !strings.Contains(err.Error(), "workflow runs") {
		t.Fatalf("checks with neither check runs nor workflow runs readable: err = %v", err)
	}
}
