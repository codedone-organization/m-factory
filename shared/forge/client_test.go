package forge_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/metrics"
	"github.com/codedone-organization/m-factory/testkit/fakeforge"
)

const repo = fakeforge.Repository

func setup(t *testing.T) (*fakeforge.Forge, forge.Host) {
	t.Helper()
	forge.SetMergeableWait(t, 3, time.Millisecond)
	fake := fakeforge.Start(t, "merger", "merger-token")
	client, err := forge.New(forge.Gitea, fake.URL(), "merger-token")
	if err != nil {
		t.Fatal(err)
	}
	return fake, client
}

func TestParseURL(t *testing.T) {
	for _, bad := range []string{"", "gitea.example.com", "ftp://gitea", "https://", "https://gitea/?x=1", "https://user:pw@gitea"} {
		if _, err := forge.ParseURL(bad); err == nil {
			t.Errorf("ParseURL(%q) succeeded", bad)
		}
	}
	parsed, err := forge.ParseURL(" https://gitea.example.com/sub/ ")
	if err != nil || parsed.String() != "https://gitea.example.com/sub" {
		t.Fatalf("ParseURL = %v, %v", parsed, err)
	}
}

func TestValidRepositoryName(t *testing.T) {
	for name, want := range map[string]bool{"owner/repo": true, "o-1/r.x_y": true, "owner": false, "owner/../x": false, "owner/re po": false, "gitea:owner/repo": false, "/repo": false} {
		if got := forge.ValidRepositoryName(name); got != want {
			t.Errorf("ValidRepositoryName(%q) = %v", name, got)
		}
	}
}

func TestURLs(t *testing.T) {
	client, err := forge.New(forge.Gitea, "https://gitea.example.com/", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := client.PRURL(repo, 4); got != "https://gitea.example.com/owner/repo/pulls/4" {
		t.Errorf("PRURL = %q", got)
	}
	if got := client.IssueURL(repo, 4); got != "https://gitea.example.com/owner/repo/issues/4" {
		t.Errorf("IssueURL = %q", got)
	}
	if got := client.CloneURL(repo); got != "https://gitea.example.com/owner/repo.git" {
		t.Errorf("CloneURL = %q", got)
	}
}

func TestCurrentUserAndVersion(t *testing.T) {
	_, client := setup(t)
	user, err := client.CurrentUser(context.Background())
	if err != nil || user.Login != "merger" {
		t.Fatalf("CurrentUser = %+v, %v", user, err)
	}
	version, err := client.Version(context.Background())
	if err != nil || version != "1.24.7" {
		t.Fatalf("Version = %q, %v", version, err)
	}
}

func TestBadTokenIsAuthenticationErrorThatIsNotRetriedSoon(t *testing.T) {
	fake, _ := setup(t)
	client, _ := forge.New(forge.Gitea, fake.URL(), "wrong-token")
	_, err := client.CurrentUser(context.Background())
	var failure *forge.Error
	if !errors.As(err, &failure) || failure.Kind != forge.ErrorAuth || !forge.IsAuth(err) {
		t.Fatalf("err = %v", err)
	}
	// A rejected token fails every call until an operator replaces it, so it
	// is not transient; nor is it a refusal that drops the work.
	if forge.IsTransient(err) || forge.IsPermanentClientError(err) || forge.IsRateLimit(err) {
		t.Fatalf("auth error: transient=%v permanent=%v", forge.IsTransient(err), forge.IsPermanentClientError(err))
	}
	if strings.Contains(err.Error(), "wrong-token") {
		t.Fatalf("error leaks the token: %v", err)
	}
	if !strings.Contains(err.Error(), "GITEA_TOKEN") || !strings.Contains(err.Error(), failure.Host) || failure.Host == "" {
		t.Fatalf("error does not name the token and host: %v", err)
	}
}

func TestAuthErrorSaysWhichTokenToReplace(t *testing.T) {
	fake, _ := setup(t)
	for account, want := range map[forge.Account][]string{
		forge.MergingAccount: {"The control plane's GITEA_TOKEN", "merging account", "restart it"},
		forge.RunnerAccount:  {"This runner's GITEA_TOKEN", "runner account", "m-runner check --repo"},
	} {
		client, _ := forge.New(forge.Gitea, fake.URL(), "wrong-token", forge.WithAccount(account))
		_, err := client.CurrentUser(context.Background())
		for _, text := range want {
			if err == nil || !strings.Contains(err.Error(), text) {
				t.Errorf("%s token error lacks %q: %v", account, text, err)
			}
		}
	}
	github := &forge.Error{Forge: forge.GitHub, Host: "github.com", Account: forge.MergingAccount, Kind: forge.ErrorAuth, Operation: "read user", Status: 401, Detail: "Bad credentials"}
	if text := github.Error(); !strings.Contains(text, "GITHUB_TOKEN for github.com") {
		t.Fatalf("GitHub auth error = %q", text)
	}
	refusal := &forge.Error{Kind: forge.ErrorRequest, Operation: "merge", Status: 405, Detail: "not allowed"}
	if strings.Contains(refusal.Error(), "TOKEN") {
		t.Fatalf("a refusal names a token: %q", refusal.Error())
	}
}

func TestRequestsAndFailuresAreCountedForMetrics(t *testing.T) {
	fake, client := setup(t)
	requests := metrics.ForgeRequests.Value("gitea")
	auth := metrics.ForgeErrors.Value("gitea", metrics.ForgeErrorAuth)
	rateLimit := metrics.ForgeErrors.Value("gitea", metrics.ForgeErrorRateLimit)
	other := metrics.ForgeErrors.Value("gitea", metrics.ForgeErrorOther)
	if _, err := client.CurrentUser(context.Background()); err != nil {
		t.Fatal(err)
	}
	wrong, _ := forge.New(forge.Gitea, fake.URL(), "wrong-token")
	_, _ = wrong.CurrentUser(context.Background())
	fake.Fail(429, "slow down")
	_, _ = client.Repository(context.Background(), repo)
	fake.Fail(502, "bad gateway")
	_, _ = client.Repository(context.Background(), repo)
	if got := metrics.ForgeRequests.Value("gitea") - requests; got != 4 {
		t.Errorf("requests counted = %d, want 4", got)
	}
	for name, got := range map[string]uint64{
		"auth":       metrics.ForgeErrors.Value("gitea", metrics.ForgeErrorAuth) - auth,
		"rate_limit": metrics.ForgeErrors.Value("gitea", metrics.ForgeErrorRateLimit) - rateLimit,
		"other":      metrics.ForgeErrors.Value("gitea", metrics.ForgeErrorOther) - other,
	} {
		if got != 1 {
			t.Errorf("%s errors counted = %d, want 1", name, got)
		}
	}
}

func TestErrorsLeaveTheTokenOut(t *testing.T) {
	fake, client := setup(t)
	fake.Fail(500, "boom merger-token boom")
	_, err := client.CurrentUser(context.Background())
	if err == nil || strings.Contains(err.Error(), "merger-token") || !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("err = %v", err)
	}
}

func TestErrorClassification(t *testing.T) {
	fake, client := setup(t)
	cases := []struct {
		status             int
		transient, refusal bool
	}{
		{500, true, false},
		{502, true, false},
		{429, true, false},
		{408, true, false},
		{404, false, true},
		{409, false, true},
		{405, false, true},
		{422, false, true},
	}
	for _, c := range cases {
		fake.Fail(c.status, "nope")
		_, err := client.Repository(context.Background(), repo)
		if forge.IsTransient(err) != c.transient || forge.IsPermanentClientError(err) != c.refusal {
			t.Errorf("status %d: transient=%v permanent=%v", c.status, forge.IsTransient(err), forge.IsPermanentClientError(err))
		}
		if forge.HTTPStatus(err) != c.status {
			t.Errorf("status %d: HTTPStatus = %d", c.status, forge.HTTPStatus(err))
		}
	}
	fake.Fail(404, "nope")
	if _, err := client.Repository(context.Background(), repo); !forge.IsNotFound(err) {
		t.Errorf("404 is not IsNotFound: %v", err)
	}
	fake.Fail(429, "slow down")
	if _, err := client.Repository(context.Background(), repo); !forge.IsRateLimit(err) {
		t.Errorf("429 is not IsRateLimit: %v", err)
	}
}

func TestConnectionFailureIsTransient(t *testing.T) {
	client, _ := forge.New(forge.Gitea, "http://127.0.0.1:1", "x")
	_, err := client.CurrentUser(context.Background())
	if !forge.IsTransient(err) {
		t.Fatalf("err = %v is not transient", err)
	}
}

func TestInvalidRepositoryIsRefusedBeforeAnyRequest(t *testing.T) {
	fake, client := setup(t)
	if _, err := client.FindPR(context.Background(), "../etc", "x"); err == nil {
		t.Fatal("FindPR accepted an invalid repository")
	}
	if calls := fake.Calls(); len(calls) != 0 {
		t.Fatalf("calls = %v", calls)
	}
}

func TestFindPR(t *testing.T) {
	fake, client := setup(t)
	ctx := context.Background()
	if found, err := client.FindPR(ctx, repo, "m-factory/t_1"); err != nil || found != nil {
		t.Fatalf("FindPR with none = %+v, %v", found, err)
	}
	fake.SetBranchPR("m-factory/t_1", 3, "MERGED", false)
	fake.SetPR(fakeforge.PR{Number: 5, Head: "m-factory/t_1", State: "closed"})
	fake.SetPR(fakeforge.PR{Number: 9, Head: "m-factory/t_1", Fork: true, Mergeable: true})
	found, err := client.FindPR(ctx, repo, "m-factory/t_1")
	if err != nil || found == nil || found.Number != 5 || found.State != forge.StateClosed {
		t.Fatalf("FindPR = %+v, %v; want the newest closed, not the fork", found, err)
	}
	fake.SetPR(fakeforge.PR{Number: 4, Head: "m-factory/t_1", Mergeable: true})
	found, err = client.FindPR(ctx, repo, "m-factory/t_1")
	if err != nil || found.Number != 4 || found.State != forge.StateOpen || found.URL != fake.PRURL(4) {
		t.Fatalf("FindPR = %+v, %v; want the open one", found, err)
	}
	fake.UpdatePR(4, func(pr *fakeforge.PR) { pr.State = "closed" })
	found, _ = client.FindPR(ctx, repo, "m-factory/t_1")
	if found.Number != 5 {
		t.Fatalf("FindPR = %+v", found)
	}
	fake.SetPR(fakeforge.PR{Number: 11, Head: "m-factory/t_1", State: "closed", Merged: true, MergeSHA: "sha11"})
	found, _ = client.FindPR(ctx, repo, "m-factory/t_1")
	if found.Number != 11 || found.State != forge.StateMerged || found.MergeSHA != "sha11" || found.MergedAt.IsZero() {
		t.Fatalf("FindPR = %+v", found)
	}
}

// TestReadPR reads a pull request by its number on both code hosts, whatever
// its branch is called, so a job finds a pull request it recorded earlier.
func TestReadPR(t *testing.T) {
	for name, start := range map[string]func(*testing.T) (*fakeforge.Forge, forge.Host){"gitea": setup, "github": setupGitHub} {
		t.Run(name, func(t *testing.T) {
			fake, client := start(t)
			ctx := context.Background()
			if found, err := client.ReadPR(ctx, repo, 3); err != nil || found != nil {
				t.Fatalf("ReadPR of a missing pull request = %+v, %v; want nil", found, err)
			}
			fake.SetPR(fakeforge.PR{Number: 3, Head: "earlier/t_1", Mergeable: true, HeadSHA: "h3"})
			found, err := client.ReadPR(ctx, repo, 3)
			if err != nil || found == nil || found.Number != 3 || found.State != forge.StateOpen || found.Branch != "earlier/t_1" || found.Head != "h3" || found.URL != fake.PRURL(3) {
				t.Fatalf("ReadPR = %+v, %v; want the open pull request on earlier/t_1", found, err)
			}
			fake.UpdatePR(3, func(pr *fakeforge.PR) {
				pr.State, pr.Merged, pr.MergeSHA, pr.BranchDeleted = "closed", true, "sha3", true
			})
			found, err = client.ReadPR(ctx, repo, 3)
			if err != nil || found.State != forge.StateMerged || found.MergeSHA != "sha3" || found.Branch != "earlier/t_1" {
				t.Fatalf("ReadPR after merge = %+v, %v", found, err)
			}
			fake.SetPR(fakeforge.PR{Number: 9, Head: "earlier/t_1", Fork: true, Mergeable: true})
			if found, err = client.ReadPR(ctx, repo, 9); err != nil || found == nil || found.Branch != "" {
				t.Fatalf("ReadPR of a fork's pull request = %+v, %v; want no branch", found, err)
			}
			if _, err := client.ReadPR(ctx, repo, 0); err == nil {
				t.Fatal("ReadPR(0) succeeded")
			}
		})
	}
}

func TestPullRequestMergeStates(t *testing.T) {
	fake, client := setup(t)
	ctx := context.Background()
	fake.SetPR(fakeforge.PR{Number: 7, Head: "b", Mergeable: true, HeadSHA: "h1"})
	pr, err := client.PullRequest(ctx, repo, 7)
	if err != nil || pr.State != forge.StateOpen || pr.MergeStateStatus != "CLEAN" || pr.HeadRefOid != "h1" || pr.URL != fake.PRURL(7) {
		t.Fatalf("PullRequest = %+v, %v", pr, err)
	}
	fake.UpdatePR(7, func(pr *fakeforge.PR) { pr.Behind = true })
	if pr, _ = client.PullRequest(ctx, repo, 7); pr.MergeStateStatus != "CLEAN" {
		t.Fatalf("behind without block_on_outdated_branch = %q, want CLEAN", pr.MergeStateStatus)
	}
	fake.SetProtectionRule(map[string]any{"rule_name": "main", "enable_merge_whitelist": true, "merge_whitelist_usernames": []string{"merger"}, "block_on_outdated_branch": true})
	if pr, _ = client.PullRequest(ctx, repo, 7); pr.MergeStateStatus != "BEHIND" {
		t.Fatalf("behind with block_on_outdated_branch = %q, want BEHIND", pr.MergeStateStatus)
	}
	fake.UpdatePR(7, func(pr *fakeforge.PR) { pr.Mergeable = false })
	if pr, _ = client.PullRequest(ctx, repo, 7); pr.MergeStateStatus != "DIRTY" {
		t.Fatalf("not mergeable = %q, want DIRTY", pr.MergeStateStatus)
	}
	fake.UpdatePR(7, func(pr *fakeforge.PR) { pr.State, pr.Merged = "closed", true })
	if pr, _ = client.PullRequest(ctx, repo, 7); pr.State != forge.StateMerged || pr.MergeStateStatus != "" {
		t.Fatalf("merged = %+v", pr)
	}
}

func TestPullRequestWaitsForMergeableToSettle(t *testing.T) {
	fake, client := setup(t)
	fake.SetPR(fakeforge.PR{Number: 7, Head: "b", Mergeable: false})
	reads := 0
	forge.OnPullRead(t, func() {
		reads++
		if reads == 2 {
			fake.UpdatePR(7, func(pr *fakeforge.PR) { pr.Mergeable = true })
		}
	})
	pr, err := client.PullRequest(context.Background(), repo, 7)
	if err != nil || pr.MergeStateStatus != "CLEAN" {
		t.Fatalf("PullRequest = %+v, %v; want CLEAN once Gitea finished checking", pr, err)
	}
}

func TestChecks(t *testing.T) {
	fake, client := setup(t)
	ctx := context.Background()
	fake.SetPR(fakeforge.PR{Number: 7, Head: "b", Mergeable: true})
	fake.SetChecks(
		fakeforge.Check{Name: "lint", Bucket: "pending"},
		fakeforge.Check{Name: "test", Bucket: "fail", Link: "https://ci/1"},
		fakeforge.Check{Name: "build", Bucket: "pass"},
		fakeforge.Check{Name: "warn", Bucket: "warning"},
		fakeforge.Check{Name: "err", Bucket: "error"},
	)
	checks, err := client.Checks(ctx, repo, 7)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, check := range checks {
		got[check.Name] = check.Bucket
	}
	want := map[string]string{"lint": "pending", "test": "fail", "build": "pass", "warn": "pass", "err": "fail"}
	for name, bucket := range want {
		if got[name] != bucket {
			t.Errorf("check %s = %q, want %q", name, got[name], bucket)
		}
	}
	fake.SetNoChecks()
	if checks, err = client.Checks(ctx, repo, 7); err != nil || len(checks) != 0 {
		t.Fatalf("no checks = %v, %v", checks, err)
	}
}

func TestMergePR(t *testing.T) {
	fake, client := setup(t)
	ctx := context.Background()
	fake.SetPR(fakeforge.PR{Number: 7, Head: "b", Mergeable: true, HeadSHA: "h1"})
	if _, err := client.MergePR(ctx, repo, 7, "other"); forge.HTTPStatus(err) != http.StatusConflict || forge.IsTransient(err) {
		t.Fatalf("merge at a moved head = %v, want a 409 refusal", err)
	}
	fake.RefuseMerge(7, "Not all required status checks passed")
	if _, err := client.MergePR(ctx, repo, 7, "h1"); err == nil || !strings.Contains(err.Error(), "required status checks") || forge.IsTransient(err) {
		t.Fatalf("refused merge = %v", err)
	}
	fake = fakeforge.Start(t, "merger", "merger-token")
	client, _ = forge.New(forge.Gitea, fake.URL(), "merger-token")
	fake.SetPR(fakeforge.PR{Number: 7, Head: "b", Mergeable: true, HeadSHA: "h1"})
	fake.SetMergeSHA(7, "landed")
	fake.SetRepository(map[string]any{"allow_merge_commits": false, "allow_squash_merge": true})
	sha, err := client.MergePR(ctx, repo, 7, "h1")
	if err != nil || sha != "landed" {
		t.Fatalf("MergePR = %q, %v", sha, err)
	}
	if merged := fake.Merged(); len(merged) != 1 || merged[0] != 7 {
		t.Fatalf("merged = %v", merged)
	}
	found, err := client.FindPR(ctx, repo, "b")
	if err != nil || found == nil || found.State != forge.StateMerged || found.MergeSHA != "landed" {
		t.Fatalf("FindPR after a merge that deleted the branch = %+v, %v", found, err)
	}
}

func TestUpdateBranch(t *testing.T) {
	fake, client := setup(t)
	ctx := context.Background()
	fake.SetPR(fakeforge.PR{Number: 7, Head: "b", Mergeable: true, Behind: true})
	if err := client.UpdateBranch(ctx, repo, 7); err != nil {
		t.Fatal(err)
	}
	fake.UpdatePR(7, func(pr *fakeforge.PR) { pr.Mergeable = false })
	err := client.UpdateBranch(ctx, repo, 7)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "conflict") {
		t.Fatalf("UpdateBranch on a conflict = %v", err)
	}
}

func TestOpenPR(t *testing.T) {
	fake, client := setup(t)
	ctx := context.Background()
	created, err := client.OpenPR(ctx, repo, forge.NewPR{Head: "m-factory/t_1", Title: "Add a thing", Body: "Summary"})
	if err != nil || created.Number != 7 || created.State != forge.StateOpen {
		t.Fatalf("OpenPR = %+v, %v", created, err)
	}
	pr, _ := fake.PR(7)
	if pr.Base != "main" || pr.Body != "Summary" {
		t.Fatalf("pr = %+v", pr)
	}
	updated, err := client.OpenPR(ctx, repo, forge.NewPR{Head: "m-factory/t_1", Base: "dev", Title: "Better title", Body: "New body"})
	if err != nil || updated.Number != 7 {
		t.Fatalf("OpenPR again = %+v, %v", updated, err)
	}
	if pr, _ = fake.PR(7); pr.Title != "Better title" || pr.Body != "New body" {
		t.Fatalf("pr = %+v", pr)
	}
	if _, err := client.OpenPR(ctx, repo, forge.NewPR{Head: "x"}); err == nil {
		t.Fatal("OpenPR without a title succeeded")
	}
	if _, err := client.OpenPR(ctx, repo, forge.NewPR{Head: "m-factory/t_2", Base: "dev", Title: "t"}); err != nil {
		t.Fatal(err)
	}
	if pr, _ = fake.PR(8); pr.Base != "dev" {
		t.Fatalf("pr = %+v", pr)
	}
}

func TestReviews(t *testing.T) {
	fake, client := setup(t)
	fake.SetReviews(7,
		map[string]any{"user": map[string]any{"login": "bob"}, "state": "APPROVED", "submitted_at": "2026-01-02T00:00:00Z"},
		map[string]any{"user": map[string]any{"login": "ci[bot]"}, "state": "COMMENT", "submitted_at": "2026-01-01T00:00:00Z"},
		map[string]any{"user": map[string]any{"login": "eve"}, "state": "PENDING"},
	)
	reviews, err := client.Reviews(context.Background(), repo, 7)
	if err != nil || len(reviews) != 2 || reviews[0].Login != "ci[bot]" || !reviews[0].Bot || reviews[1].Login != "bob" || reviews[1].Bot {
		t.Fatalf("Reviews = %+v, %v", reviews, err)
	}
}

func TestLabelsAndComments(t *testing.T) {
	fake, client := setup(t)
	ctx := context.Background()
	fake.SetIssue(3, "Title", "Body")
	label, err := client.EnsureLabel(ctx, repo, "m-factory", "0e8a16", "M-Factory works on this")
	if err != nil || label.ID == 0 {
		t.Fatalf("EnsureLabel = %+v, %v", label, err)
	}
	again, err := client.EnsureLabel(ctx, repo, "M-Factory", "000000", "")
	if err != nil || again.ID != label.ID {
		t.Fatalf("EnsureLabel again = %+v, %v; want the existing label", again, err)
	}
	if err := client.AddLabels(ctx, repo, 3, label); err != nil {
		t.Fatal(err)
	}
	if labels := fake.IssueLabels(3); len(labels) != 1 || labels[0] != "m-factory" {
		t.Fatalf("labels = %v", labels)
	}
	if err := client.RemoveLabel(ctx, repo, 3, label); err != nil {
		t.Fatal(err)
	}
	if err := client.RemoveLabel(ctx, repo, 3, label); err != nil {
		t.Fatalf("removing a missing label = %v", err)
	}
	if err := client.PostComment(ctx, repo, 3, "Hello"); err != nil {
		t.Fatal(err)
	}
	posted := fake.Posted()
	if len(posted) != 1 || posted[0].Number != 3 || posted[0].Body != "Hello" || posted[0].Author != "merger" {
		t.Fatalf("posted = %+v", posted)
	}
	comments, err := client.Comments(ctx, repo, 3, time.Time{})
	if err != nil || len(comments) != 1 || comments[0].User.Login != "merger" {
		t.Fatalf("Comments = %+v, %v", comments, err)
	}
}

func TestIssue(t *testing.T) {
	fake, client := setup(t)
	ctx := context.Background()
	fake.SetIssue(3, "Fix it", "Details")
	issue, err := client.Issue(ctx, repo, 3)
	if err != nil || issue.Title != "Fix it" || issue.IsPR() {
		t.Fatalf("Issue = %+v, %v", issue, err)
	}
	fake.SetIssuePR(4)
	if issue, _ = client.Issue(ctx, repo, 4); !issue.IsPR() {
		t.Fatalf("Issue 4 = %+v, want a pull request", issue)
	}
	fake.RemoveIssue(5)
	if _, err = client.Issue(ctx, repo, 5); !forge.IsNotFound(err) {
		t.Fatalf("missing issue = %v", err)
	}
}

func TestRepositoryAccess(t *testing.T) {
	fake, client := setup(t)
	ctx := context.Background()
	access, err := client.RepositoryAccess(ctx, repo)
	if err != nil || access.DefaultBranch != "main" || !access.Protected || access.Admin || access.CanPush || !access.CanMerge {
		t.Fatalf("RepositoryAccess = %+v, %v", access, err)
	}
	fake.SetAccess(false, true)
	access, _ = client.RepositoryAccess(ctx, repo)
	if access.Protected || !access.Admin || !access.CanPush {
		t.Fatalf("RepositoryAccess = %+v", access)
	}
}

func TestBranchProtectionGlobs(t *testing.T) {
	fake, client := setup(t)
	ctx := context.Background()
	fake.SetProtectionRule(map[string]any{"rule_name": "release/*", "enable_merge_whitelist": true, "merge_whitelist_usernames": []string{"merger"}})
	if rule, err := forge.GiteaBranchProtection(ctx, client, repo, "release/1.0"); err != nil || rule == nil {
		t.Fatalf("glob rule = %+v, %v", rule, err)
	}
	if rule, _ := forge.GiteaBranchProtection(ctx, client, repo, "release/1.0/x"); rule != nil {
		t.Fatalf("* crossed a slash: %+v", rule)
	}
	fake.SetProtectionRule(map[string]any{"rule_name": "release/**"})
	if rule, _ := forge.GiteaBranchProtection(ctx, client, repo, "release/1.0/x"); rule == nil {
		t.Fatal("** did not cross a slash")
	}
}

func TestBehindWithoutAdminCountsAsClean(t *testing.T) {
	fake, client := setup(t)
	fake.SetPR(fakeforge.PR{Number: 7, Head: "b", Mergeable: true, Behind: true})
	fake.FailOn("/branch_protections", 403, "user should be an owner or a collaborator with admin write of a repository")
	pr, err := client.PullRequest(context.Background(), repo, 7)
	if err != nil || pr.MergeStateStatus != "CLEAN" {
		t.Fatalf("PullRequest = %+v, %v", pr, err)
	}
}

// A branch name with a slash reaches Gitea escaped once.
func TestBranchWithASlash(t *testing.T) {
	fake, client := setup(t)
	fake.AddProtection("feature/batch", "merger")
	branch, err := client.Branch(context.Background(), repo, "feature/batch")
	if err != nil || branch.Name != "feature/batch" || !branch.Protected || !branch.UserCanMerge {
		t.Fatalf("Branch = %+v, %v; calls = %v", branch, err, fake.Calls())
	}
}

func TestMergerAndRunnerProblems(t *testing.T) {
	cases := []struct {
		name           string
		access         forge.Access
		merger, runner string
	}{
		{"unprotected", forge.Access{}, "is not protected", "is not protected"},
		{"good", forge.Access{Protected: true, CanMerge: true}, "", "lets bot merge"},
		{"runner view", forge.Access{Protected: true}, "does not let merger merge", ""},
		{"runner may push", forge.Access{Protected: true, CanPush: true}, "does not let merger merge", "lets bot push"},
		{"github admin", forge.Access{Forge: forge.GitHub, Protected: true, Admin: true}, "does not let merger merge", "is an admin"},
		{"github good", forge.Access{Forge: forge.GitHub, Protected: true, CanMerge: true}, "", "lets bot merge pull requests"},
		{"github runner view", forge.Access{Forge: forge.GitHub, Protected: true}, "bypass the ruleset", ""},
		{"github runner may push", forge.Access{Forge: forge.GitHub, Protected: true, CanPush: true, CanMerge: true}, "", "lets bot push"},
	}
	for _, c := range cases {
		c.access.Branch = "main"
		merger := forge.MergerProblem(c.access, "merger")
		runner := forge.RunnerProblem(c.access, "bot")
		if (c.merger == "") != (merger == "") || !strings.Contains(merger, c.merger) {
			t.Errorf("%s: MergerProblem = %q, want %q", c.name, merger, c.merger)
		}
		if (c.runner == "") != (runner == "") || !strings.Contains(runner, c.runner) {
			t.Errorf("%s: RunnerProblem = %q, want %q", c.name, runner, c.runner)
		}
	}
}

func TestFakeServesGitWithAuth(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	fake, _ := setup(t)
	root := t.TempDir()
	bare := filepath.Join(root, "repo.git")
	run(t, root, "git", "init", "--bare", "--initial-branch=main", bare)
	fake.SetRemote(bare)
	fake.RequireGitAuth()
	work := filepath.Join(root, "work")
	clone := exec.Command("git", "clone", fake.URL()+"/"+repo+".git", work)
	clone.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_ASKPASS=")
	if output, err := clone.CombinedOutput(); err == nil {
		t.Fatalf("clone without credentials succeeded: %s", output)
	}
	url := strings.Replace(fake.URL(), "http://", "http://x:merger-token@", 1) + "/" + repo + ".git"
	run(t, root, "git", "clone", url, work)
	run(t, work, "git", "-c", "user.name=t", "-c", "user.email=t@t", "commit", "--allow-empty", "-m", "first")
	run(t, work, "git", "push", "origin", "HEAD:main")
	output, err := exec.Command("git", "--git-dir", bare, "log", "--format=%s", "main").Output()
	if err != nil || strings.TrimSpace(string(output)) != "first" {
		t.Fatalf("pushed log = %q, %v", output, err)
	}
}

func run(t *testing.T, dir string, name string, args ...string) {
	t.Helper()
	command := exec.Command(name, args...)
	command.Dir = dir
	command.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, output)
	}
}
