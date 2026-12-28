package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

var githubDialect = dialect{
	name:       "GitHub",
	tokenEnv:   "GITHUB_TOKEN",
	gitUser:    "x-access-token",
	pullPath:   "pull",
	defaultURL: DefaultGitHubURL,
	open:       openGitHub,
	mergerCannotMerge: func(branch, login string) string {
		return fmt.Sprintf("branch %s does not let %s merge; let it bypass the ruleset that restricts updates, or add it to the branch's push restrictions", branch, login)
	},
	// An admin can change the protection itself, so a runner's account must
	// not be one.
	runnerProblem: func(access Access, branch, login string) string {
		switch {
		case access.Admin:
			return fmt.Sprintf("%s is an admin of the repository, so it could change or get around the protection of %s; give it write access only", login, branch)
		case !access.Protected:
			return unprotected(branch)
		case access.CanPush:
			return fmt.Sprintf("branch %s lets %s push to it; add a ruleset that restricts updates to %s with %s not allowed to bypass it, or classic branch protection whose push restrictions leave %s out", branch, login, branch, login, login)
		case access.CanMerge:
			return fmt.Sprintf("branch %s lets %s merge pull requests into it; restrict updates to %s with a ruleset that only the merging account may bypass, or with classic push restrictions that leave %s out", branch, login, branch, login)
		}
		return ""
	},
	protectAdvice: func(runnerHandle string) string {
		return "Protect each default branch on GitHub with a ruleset that restricts updates, which only the control plane's account may bypass, and keep " + runnerHandle + " from being a repository admin."
	},
	adminWarning: func(login string) string {
		return login + " is an admin of this repository, so it can get around branch protection. Give it write access and let it bypass the ruleset that restricts updates instead."
	},
}

// githubHost is github.com, through api.github.com, or a GitHub Enterprise
// Server, through /api/v3 on the instance. graphql is its GraphQL endpoint.
type githubHost struct {
	*api
	graphql string
}

func openGitHub(base *url.URL, token string, options []Option) Host {
	root := *base
	graphql := base.String() + "/api/graphql"
	if strings.EqualFold(base.Hostname(), "github.com") {
		root = url.URL{Scheme: "https", Host: "api.github.com"}
		graphql = "https://api.github.com/graphql"
	} else {
		// GitHub Enterprise Server serves its API under the instance.
		root.Path += "/api/v3"
	}
	return &githubHost{graphql: graphql, api: newAPI(api{
		kind:       GitHub,
		base:       base,
		root:       &root,
		headers:    map[string]string{"Accept": "application/vnd.github+json", "X-GitHub-Api-Version": "2022-11-28"},
		authScheme: "Bearer",
		perPage:    "per_page",
		token:      token,
	}, options)}
}

// Version is empty: GitHub reports none.
func (h *githubHost) Version(context.Context) (string, error) { return "", nil }

func (h *githubHost) RepositoryAccess(ctx context.Context, repository string) (Access, error) {
	return h.BranchAccess(ctx, repository, "")
}

// BranchAccess reads the branch's classic protection and rulesets; see
// github_protection.go.
func (h *githubHost) BranchAccess(ctx context.Context, repository, branch string) (Access, error) {
	access, found, info, err := h.branchAccess(ctx, repository, branch)
	if err != nil {
		return access, err
	}
	return h.githubAccess(ctx, repository, access, found, info)
}

func (h *githubHost) FindPR(ctx context.Context, repository, branch string) (*PRRef, error) {
	return h.findPR(ctx, repository, branch, h.listPulls)
}

// listPulls lists pull requests in state, filtered by the head branch itself.
func (h *githubHost) listPulls(ctx context.Context, repository, branch, state string, recent bool, page int) ([]pull, bool, error) {
	owner, _, _ := strings.Cut(repository, "/")
	query := url.Values{"state": {state}, "head": {owner + ":" + branch}}
	if recent {
		query.Set("sort", "updated")
		query.Set("direction", "desc")
	}
	return h.pulls(ctx, repository, query, page)
}

func (h *githubHost) OpenPR(ctx context.Context, repository string, pr NewPR) (*PRRef, error) {
	return h.openPR(ctx, repository, pr, h.FindPR)
}

// PullRequest waits while GitHub says null for mergeable, as it does while it
// computes it.
func (h *githubHost) PullRequest(ctx context.Context, repository string, number int) (PullRequest, error) {
	p, err := h.settledPull(ctx, repository, number, func(p pull) bool { return p.Mergeable == nil })
	if err != nil {
		return PullRequest{}, err
	}
	pr := p.pullRequest()
	if pr.State == StateOpen {
		pr.MergeStateStatus = githubMergeState(p)
	}
	return pr, nil
}

// githubMergeState maps GitHub's mergeable and mergeable_state to the merge
// watch's terms. GitHub says behind only when branch protection requires an
// up-to-date branch. Blocked, unstable and the rest count as clean: the merge
// itself then says what stops it.
func githubMergeState(p pull) string {
	switch {
	case p.Mergeable == nil:
		return "UNKNOWN"
	case !*p.Mergeable || p.MergeableState == "dirty":
		return "DIRTY"
	case p.MergeableState == "behind":
		return "BEHIND"
	}
	return "CLEAN"
}

func (h *githubHost) Checks(ctx context.Context, repository string, number int) ([]Check, error) {
	return h.checks(ctx, repository, number, h.CommitChecks)
}

// CommitChecks lists a commit's statuses and its check runs (such as GitHub
// Actions), in one list.
func (h *githubHost) CommitChecks(ctx context.Context, repository, sha string) ([]Check, error) {
	if err := validRepository(repository); err != nil {
		return nil, err
	}
	if sha == "" {
		return nil, nil
	}
	checks, err := h.commitStatuses(ctx, repository, sha, func(s commitStatus) string { return s.State })
	if err != nil {
		return checks, err
	}
	runs, err := h.checkRuns(ctx, repository, sha)
	if tokenCannotReadChecks(err) {
		// A fine-grained token has no Checks permission, so on a private
		// repository it cannot list check runs. GitHub Actions results are
		// still readable with Actions: read, as workflow runs. If that fails
		// too, the error stands and nothing merges.
		runs, err = h.workflowRuns(ctx, repository, sha)
	}
	if err != nil {
		return nil, err
	}
	checks = append(checks, runs...)
	slices.SortStableFunc(checks, func(a, b Check) int { return strings.Compare(a.Name, b.Name) })
	return checks, nil
}

// checkRuns lists the latest check run of each name on a commit.
func (h *githubHost) checkRuns(ctx context.Context, repository, sha string) ([]Check, error) {
	type run struct {
		ID         int64  `json:"id"`
		Name       string `json:"name"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		HTMLURL    string `json:"html_url"`
		DetailsURL string `json:"details_url"`
	}
	latest := map[string]run{}
	for page := 1; ; page++ {
		var answer struct {
			CheckRuns []run `json:"check_runs"`
		}
		header, err := h.do(ctx, "read check runs", http.MethodGet, repoPath(repository)+"/commits/"+url.PathEscape(sha)+"/check-runs", h.paged(url.Values{}, page), nil, &answer)
		if err != nil {
			return nil, err
		}
		for _, r := range answer.CheckRuns {
			if previous, ok := latest[r.Name]; !ok || r.ID > previous.ID {
				latest[r.Name] = r
			}
		}
		if !hasNextPage(header) {
			break
		}
	}
	checks := make([]Check, 0, len(latest))
	for _, name := range slices.Sorted(mapsKeys(latest)) {
		r := latest[name]
		link := r.HTMLURL
		if link == "" {
			link = r.DetailsURL
		}
		checks = append(checks, Check{Name: name, Bucket: checkRunBucket(r.Status, r.Conclusion), Link: link})
	}
	return checks, nil
}

// tokenCannotReadChecks is GitHub's 403 for a token that may not list check
// runs, such as a fine-grained personal access token on a private repository.
func tokenCannotReadChecks(err error) bool {
	var failure *Error
	return errors.As(err, &failure) && failure.Status == http.StatusForbidden &&
		strings.Contains(failure.Detail, "Resource not accessible by personal access token")
}

// workflowRuns lists the latest GitHub Actions run of each workflow for a
// commit, as checks: the fallback when check runs cannot be read.
func (h *githubHost) workflowRuns(ctx context.Context, repository, sha string) ([]Check, error) {
	type workflowRun struct {
		ID         int64  `json:"id"`
		Name       string `json:"name"`
		WorkflowID int64  `json:"workflow_id"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
		HTMLURL    string `json:"html_url"`
	}
	latest := map[int64]workflowRun{}
	for page := 1; ; page++ {
		var answer struct {
			WorkflowRuns []workflowRun `json:"workflow_runs"`
		}
		header, err := h.do(ctx, "read workflow runs", http.MethodGet, repoPath(repository)+"/actions/runs", h.paged(url.Values{"head_sha": {sha}}, page), nil, &answer)
		if err != nil {
			return nil, err
		}
		for _, r := range answer.WorkflowRuns {
			if previous, ok := latest[r.WorkflowID]; !ok || r.ID > previous.ID {
				latest[r.WorkflowID] = r
			}
		}
		if !hasNextPage(header) {
			break
		}
	}
	checks := make([]Check, 0, len(latest))
	for _, r := range latest {
		checks = append(checks, Check{Name: r.Name, Bucket: checkRunBucket(r.Status, r.Conclusion), Link: r.HTMLURL})
	}
	slices.SortFunc(checks, func(a, b Check) int { return strings.Compare(a.Name, b.Name) })
	return checks, nil
}

// checkRunBucket sorts a GitHub check run: one that has not completed is
// pending; success, neutral and skipped pass; every other conclusion fails.
func checkRunBucket(status, conclusion string) string {
	if status != "completed" {
		return "pending"
	}
	switch conclusion {
	case "success", "neutral", "skipped":
		return "pass"
	case "failure", "cancelled", "timed_out", "action_required", "startup_failure", "stale":
		return "fail"
	}
	// An unknown conclusion cannot be called a pass.
	return "fail"
}

// MergePR merges with PUT .../merge, whose sha makes GitHub refuse with 409
// when the head moved, then deletes the branch when it lives in the same
// repository. A branch GitHub already deleted on merge is not an error.
func (h *githubHost) MergePR(ctx context.Context, repository string, number int, head string) (string, error) {
	if err := validRepository(repository); err != nil {
		return "", err
	}
	before, err := h.pull(ctx, repository, number)
	if err != nil {
		return "", err
	}
	settings := h.mergeSettings(ctx, repository)
	body := map[string]any{"merge_method": firstAllowed(settings.AllowMergeCommit, settings.AllowSquashMerge, settings.AllowRebaseMerge)}
	if head != "" {
		body["sha"] = head
	}
	var answer struct {
		SHA    string `json:"sha"`
		Merged bool   `json:"merged"`
	}
	if _, err := h.do(ctx, "merge pull request", http.MethodPut, fmt.Sprintf("%s/pulls/%d/merge", repoPath(repository), number), nil, body, &answer); err != nil {
		return "", err
	}
	if branch := before.Head.Ref; branch != "" && before.fromRepository(repository) {
		_, _ = h.do(ctx, "delete branch", http.MethodDelete, repoPath(repository)+"/git/refs/heads/"+escapeRef(branch), nil, nil, nil)
	}
	if !answer.Merged {
		return "", nil
	}
	return strings.TrimSpace(answer.SHA), nil
}

// escapeRef escapes each segment of a branch name for a git/refs path, where
// GitHub wants feature/x as two segments.
func escapeRef(branch string) string {
	parts := strings.Split(branch, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

// UpdateBranch merges the base in with PUT .../update-branch, whose
// expected_head_sha makes GitHub refuse when the branch moved since. GitHub
// answers a conflict with 422 "merge conflict between base and head".
func (h *githubHost) UpdateBranch(ctx context.Context, repository string, number int) error {
	if err := validRepository(repository); err != nil {
		return err
	}
	p, err := h.pull(ctx, repository, number)
	if err != nil {
		return err
	}
	_, err = h.do(ctx, "update branch", http.MethodPut, fmt.Sprintf("%s/pulls/%d/update-branch", repoPath(repository), number), nil, map[string]string{"expected_head_sha": p.Head.SHA}, nil)
	if status := HTTPStatus(err); status == http.StatusConflict || (status == http.StatusUnprocessableEntity && strings.Contains(strings.ToLower(err.Error()), "conflict")) {
		markConflict(err)
	}
	return err
}

// Timeline turns GitHub's labeled and unlabeled events, and their actor, into
// Gitea's label events.
func (h *githubHost) Timeline(ctx context.Context, repository string, number, maxPages int) ([]TimelineEvent, bool, error) {
	return h.timeline(ctx, repository, number, maxPages, func(item timelineItem) TimelineEvent {
		event := item.TimelineEvent
		event.Type, event.Body, event.User = item.Event, "", item.Actor
		switch item.Event {
		case "labeled":
			event.Type, event.Body = "label", "1"
		case "unlabeled":
			event.Type = "label"
		}
		return event
	})
}

// EnsureLabel creates a missing label with its color without #, as GitHub
// wants.
func (h *githubHost) EnsureLabel(ctx context.Context, repository, name, color, description string) (Label, error) {
	return h.ensureLabel(ctx, repository, name, strings.TrimPrefix(color, "#"), description)
}

// AddLabels adds labels by name.
func (h *githubHost) AddLabels(ctx context.Context, repository string, number int, labels ...Label) error {
	if err := validRepository(repository); err != nil {
		return err
	}
	if len(labels) == 0 {
		return nil
	}
	return h.addLabels(ctx, repository, number, map[string][]string{"labels": labelKeys(labels, func(label Label) string { return label.Name })})
}

// RemoveLabel removes a label by name.
func (h *githubHost) RemoveLabel(ctx context.Context, repository string, number int, label Label) error {
	return h.removeLabel(ctx, repository, number, url.PathEscape(label.Name))
}
