package forge

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// The calls in this file are the ones Gitea and GitHub answer alike. Both
// hosts embed api, so these are part of each; where a call differs only in
// one step, the host passes that step in.

const (
	// maxClosedPages caps how far back FindPR looks through closed pull
	// requests for a branch, newest updated first.
	maxClosedPages = 5
)

// mergeableRetries and mergeableDelay bound how long PullRequest waits for
// the code host to finish computing whether a pull request can merge. Gitea
// reports mergeable false while it is still checking, so false is only taken
// as a conflict once it holds across these reads.
var (
	mergeableRetries = 3
	mergeableDelay   = 2 * time.Second
	// onPullRead runs after each read of a pull request, for tests.
	onPullRead func()
)

// PRURL is the web address of a pull request.
func (a *api) PRURL(repository string, number int) string {
	return PRURL(a.kind, a.baseURL(), repository, number)
}

// IssueURL is the web address of an issue.
func (a *api) IssueURL(repository string, number int) string {
	return fmt.Sprintf("%s/%s/issues/%d", a.baseURL(), repository, number)
}

// CloneURL is the HTTPS (or HTTP) clone address of a repository.
func (a *api) CloneURL(repository string) string {
	return a.baseURL() + "/" + repository + ".git"
}

// CurrentUser is the account the token belongs to.
func (a *api) CurrentUser(ctx context.Context) (User, error) {
	var user User
	_, err := a.do(ctx, "read user", http.MethodGet, "/user", nil, nil, &user)
	return user, err
}

// Repository reads a repository as the token's account sees it.
func (a *api) Repository(ctx context.Context, repository string) (Repository, error) {
	var found Repository
	if err := validRepository(repository); err != nil {
		return found, err
	}
	_, err := a.do(ctx, "read repository", http.MethodGet, repoPath(repository), nil, nil, &found)
	return found, err
}

// Branch reads a branch.
func (a *api) Branch(ctx context.Context, repository, branch string) (Branch, error) {
	var found Branch
	if err := validRepository(repository); err != nil {
		return found, err
	}
	_, err := a.do(ctx, "read branch", http.MethodGet, repoPath(repository)+"/branches/"+url.PathEscape(branch), nil, nil, &found)
	return found, err
}

// branchAccess reads the repository and the branch BranchAccess describes,
// and fills in what both hosts say alike.
func (a *api) branchAccess(ctx context.Context, repository, branch string) (Access, Repository, Branch, error) {
	access := Access{Forge: a.kind}
	found, err := a.Repository(ctx, repository)
	if err != nil {
		return access, found, Branch{}, err
	}
	access.DefaultBranch, access.Admin = found.DefaultBranch, found.Permissions.Admin
	if access.DefaultBranch == "" {
		return access, found, Branch{}, &Error{Forge: a.kind, Kind: ErrorMalformed, Operation: "read repository", Detail: "no default branch"}
	}
	access.Branch = branch
	if branch == "" {
		access.Branch = access.DefaultBranch
	}
	info, err := a.Branch(ctx, repository, access.Branch)
	return access, found, info, err
}

// listPulls lists a page of a repository's pull requests in state on branch,
// newest updated first when recent is set, and reports whether more remain.
type listPulls func(ctx context.Context, repository, branch, state string, recent bool, page int) ([]pull, bool, error)

// pulls reads one page of pull requests matching query.
func (a *api) pulls(ctx context.Context, repository string, query url.Values, page int) ([]pull, bool, error) {
	var pulls []pull
	header, err := a.do(ctx, "list pull requests", http.MethodGet, repoPath(repository)+"/pulls", a.paged(query, page), nil, &pulls)
	return pulls, hasNextPage(header), err
}

// findPR is FindPR, listing pull requests with list.
func (a *api) findPR(ctx context.Context, repository, branch string, list listPulls) (*PRRef, error) {
	if err := validRepository(repository); err != nil {
		return nil, err
	}
	sameRepository := func(p pull) bool {
		return (p.Head.Ref == branch || p.Head.Label == branch) && p.fromRepository(repository)
	}
	for page := 1; ; page++ {
		pulls, more, err := list(ctx, repository, branch, "open", false, page)
		if err != nil {
			return nil, err
		}
		for _, p := range pulls {
			if sameRepository(p) {
				return p.ref(), nil
			}
		}
		if !more {
			break
		}
	}
	var found *PRRef
	for page := 1; page <= maxClosedPages; page++ {
		pulls, more, err := list(ctx, repository, branch, "closed", true, page)
		if err != nil {
			return nil, err
		}
		for _, p := range pulls {
			if sameRepository(p) && (found == nil || p.Number > found.Number) {
				found = p.ref()
			}
		}
		if !more {
			break
		}
	}
	return found, nil
}

// ReadPR is Host.ReadPR, the same on Gitea and GitHub.
func (a *api) ReadPR(ctx context.Context, repository string, number int) (*PRRef, error) {
	if err := validRepository(repository); err != nil {
		return nil, err
	}
	if number <= 0 {
		return nil, fmt.Errorf("pull request number %d is not valid", number)
	}
	p, err := a.pull(ctx, repository, number)
	if IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	reference := p.ref()
	if p.fromRepository(repository) {
		reference.Branch = p.branch()
	}
	return reference, nil
}

// openPR is OpenPR, finding the branch's pull request with find.
func (a *api) openPR(ctx context.Context, repository string, pr NewPR, find func(context.Context, string, string) (*PRRef, error)) (*PRRef, error) {
	if err := validRepository(repository); err != nil {
		return nil, err
	}
	if strings.TrimSpace(pr.Title) == "" {
		return nil, errors.New("a pull request needs a title")
	}
	existing, err := find(ctx, repository, pr.Head)
	if err != nil {
		return nil, err
	}
	if existing != nil && existing.State == StateOpen {
		var updated pull
		if _, err := a.do(ctx, "update pull request", http.MethodPatch, fmt.Sprintf("%s/pulls/%d", repoPath(repository), existing.Number), nil, map[string]string{"title": pr.Title, "body": pr.Body}, &updated); err != nil {
			return nil, err
		}
		return updated.ref(), nil
	}
	base := pr.Base
	if base == "" {
		found, err := a.Repository(ctx, repository)
		if err != nil {
			return nil, err
		}
		base = found.DefaultBranch
	}
	var created pull
	if _, err := a.do(ctx, "open pull request", http.MethodPost, repoPath(repository)+"/pulls", nil, map[string]string{"head": pr.Head, "base": base, "title": pr.Title, "body": pr.Body}, &created); err != nil {
		return nil, err
	}
	return created.ref(), nil
}

func (a *api) pull(ctx context.Context, repository string, number int) (pull, error) {
	var p pull
	_, err := a.do(ctx, "read pull request", http.MethodGet, fmt.Sprintf("%s/pulls/%d", repoPath(repository), number), nil, nil, &p)
	if onPullRead != nil {
		onPullRead()
	}
	return p, err
}

// settledPull reads an open pull request again, a few times, while unsettled
// says the host may still be computing whether it can merge.
func (a *api) settledPull(ctx context.Context, repository string, number int, unsettled func(pull) bool) (pull, error) {
	if err := validRepository(repository); err != nil {
		return pull{}, err
	}
	p, err := a.pull(ctx, repository, number)
	if err != nil {
		return p, err
	}
	for attempt := 1; p.state() == StateOpen && unsettled(p) && attempt < mergeableRetries; attempt++ {
		select {
		case <-ctx.Done():
			return p, ctx.Err()
		case <-time.After(mergeableDelay):
		}
		if p, err = a.pull(ctx, repository, number); err != nil {
			return p, err
		}
	}
	return p, nil
}

// checks is Checks, reading the head commit's checks with commitChecks.
func (a *api) checks(ctx context.Context, repository string, number int, commitChecks func(context.Context, string, string) ([]Check, error)) ([]Check, error) {
	if err := validRepository(repository); err != nil {
		return nil, err
	}
	p, err := a.pull(ctx, repository, number)
	if err != nil {
		return nil, err
	}
	return commitChecks(ctx, repository, p.Head.SHA)
}

// commitStatus is one commit status. Gitea names the result status, GitHub
// state.
type commitStatus struct {
	ID        int64  `json:"id"`
	Context   string `json:"context"`
	Status    string `json:"status"`
	State     string `json:"state"`
	TargetURL string `json:"target_url"`
}

// commitStatuses lists the latest commit status of each context on a commit,
// as checks, reading each one's result with result.
func (a *api) commitStatuses(ctx context.Context, repository, sha string, result func(commitStatus) string) ([]Check, error) {
	latest := map[string]commitStatus{}
	for page := 1; ; page++ {
		var statuses []commitStatus
		header, err := a.do(ctx, "read statuses", http.MethodGet, repoPath(repository)+"/commits/"+url.PathEscape(sha)+"/statuses", a.paged(url.Values{}, page), nil, &statuses)
		if err != nil {
			return nil, err
		}
		for _, s := range statuses {
			if previous, ok := latest[s.Context]; !ok || s.ID > previous.ID {
				latest[s.Context] = s
			}
		}
		if !hasNextPage(header) {
			break
		}
	}
	checks := make([]Check, 0, len(latest))
	for _, name := range slices.Sorted(mapsKeys(latest)) {
		s := latest[name]
		bucket := "pending"
		switch result(s) {
		case "success", "warning":
			bucket = "pass"
		case "failure", "error":
			bucket = "fail"
		}
		checks = append(checks, Check{Name: name, Bucket: bucket, Link: s.TargetURL})
	}
	return checks, nil
}

// mergeSettings are the merge methods a repository allows. Gitea and GitHub
// name the same settings differently.
type mergeSettings struct {
	AllowMergeCommits *bool `json:"allow_merge_commits"`
	AllowMergeCommit  *bool `json:"allow_merge_commit"`
	AllowSquashMerge  *bool `json:"allow_squash_merge"`
	AllowRebase       *bool `json:"allow_rebase"`
	AllowRebaseMerge  *bool `json:"allow_rebase_merge"`
}

// mergeSettings reads the repository's merge settings, or none when they
// cannot be read.
func (a *api) mergeSettings(ctx context.Context, repository string) mergeSettings {
	var settings mergeSettings
	if _, err := a.do(ctx, "read merge settings", http.MethodGet, repoPath(repository), nil, nil, &settings); err != nil {
		return mergeSettings{}
	}
	return settings
}

// firstAllowed is the first of a merge commit, a squash and a rebase that is
// allowed, or a merge commit when none is known to be.
func firstAllowed(merge, squash, rebase *bool) string {
	for _, method := range []struct {
		name    string
		allowed *bool
	}{
		{"merge", merge},
		{"squash", squash},
		{"rebase", rebase},
	} {
		if method.allowed != nil && *method.allowed {
			return method.name
		}
	}
	return "merge"
}

// markConflict makes a refused branch update say "merge conflict", so its
// text says conflict whichever words the host used.
func markConflict(err error) {
	var failure *Error
	if errors.As(err, &failure) && !strings.Contains(strings.ToLower(failure.Detail), "conflict") {
		failure.Detail = "merge conflict: " + failure.Detail
	}
}

// Reviews lists a pull request's submitted reviews, oldest first.
func (a *api) Reviews(ctx context.Context, repository string, number int) ([]Review, error) {
	if err := validRepository(repository); err != nil {
		return nil, err
	}
	reviews := []Review{}
	for page := 1; ; page++ {
		var found []struct {
			User        *User      `json:"user"`
			State       string     `json:"state"`
			SubmittedAt *time.Time `json:"submitted_at"`
		}
		header, err := a.do(ctx, "list reviews", http.MethodGet, fmt.Sprintf("%s/pulls/%d/reviews", repoPath(repository), number), a.paged(url.Values{}, page), nil, &found)
		if err != nil {
			return nil, err
		}
		for _, review := range found {
			if review.State == "PENDING" || review.SubmittedAt == nil || review.SubmittedAt.IsZero() {
				continue
			}
			state := review.State
			if state == "CHANGES_REQUESTED" {
				// GitHub's name for Gitea's REQUEST_CHANGES.
				state = ReviewChangesRequested
			}
			item := Review{State: state, SubmittedAt: *review.SubmittedAt}
			if review.User != nil {
				item.Login = review.User.Login
				item.Bot = strings.HasSuffix(review.User.Login, "[bot]") || review.User.Type == "Bot"
			}
			reviews = append(reviews, item)
		}
		if !hasNextPage(header) {
			break
		}
	}
	slices.SortStableFunc(reviews, func(a, b Review) int { return a.SubmittedAt.Compare(b.SubmittedAt) })
	return reviews, nil
}

// Issue reads an issue.
func (a *api) Issue(ctx context.Context, repository string, number int) (Issue, error) {
	var issue Issue
	if err := validRepository(repository); err != nil {
		return issue, err
	}
	_, err := a.do(ctx, "read issue", http.MethodGet, fmt.Sprintf("%s/issues/%d", repoPath(repository), number), nil, nil, &issue)
	return issue, err
}

// ListIssues lists a repository's issues, leaving out pull requests.
func (a *api) ListIssues(ctx context.Context, repository string, query IssueQuery) ([]Issue, bool, error) {
	if err := validRepository(repository); err != nil {
		return nil, false, err
	}
	state := query.State
	if state == "" {
		state = "open"
	}
	maxPages := query.MaxPages
	if maxPages <= 0 {
		maxPages = 8
	}
	values := url.Values{"state": {state}, "type": {"issues"}}
	if query.Label != "" {
		values.Set("labels", query.Label)
	}
	if !query.Since.IsZero() {
		values.Set("since", query.Since.UTC().Format(time.RFC3339))
	}
	var issues []Issue
	for page := 1; page <= maxPages; page++ {
		var found []Issue
		header, err := a.do(ctx, "list issues", http.MethodGet, repoPath(repository)+"/issues", a.paged(values, page), nil, &found)
		if err != nil {
			return nil, false, err
		}
		for _, issue := range found {
			if !issue.IsPR() {
				issues = append(issues, issue)
			}
		}
		if !hasNextPage(header) {
			return issues, false, nil
		}
	}
	return issues, true, nil
}

// timelineItem is one timeline event as either host sends it. GitHub says
// event labeled or unlabeled, and who did it in actor.
type timelineItem struct {
	TimelineEvent
	Event string `json:"event"`
	Actor *User  `json:"actor"`
}

// timeline is Timeline, turning each event into Gitea's terms with convert.
func (a *api) timeline(ctx context.Context, repository string, number, maxPages int, convert func(timelineItem) TimelineEvent) ([]TimelineEvent, bool, error) {
	if err := validRepository(repository); err != nil {
		return nil, false, err
	}
	var events []TimelineEvent
	for page := 1; page <= maxPages; page++ {
		var found []timelineItem
		header, err := a.do(ctx, "read timeline", http.MethodGet, fmt.Sprintf("%s/issues/%d/timeline", repoPath(repository), number), a.paged(url.Values{}, page), nil, &found)
		if err != nil {
			return nil, false, err
		}
		for _, item := range found {
			events = append(events, convert(item))
		}
		if !hasNextPage(header) {
			return events, false, nil
		}
	}
	return events, true, nil
}

// SetIssueState opens or closes an issue: state is open or closed.
func (a *api) SetIssueState(ctx context.Context, repository string, number int, state string) error {
	if err := validRepository(repository); err != nil {
		return err
	}
	_, err := a.do(ctx, "edit issue", http.MethodPatch, fmt.Sprintf("%s/issues/%d", repoPath(repository), number), nil, map[string]string{"state": state}, nil)
	return err
}

// Comments lists the comments on an issue or pull request, oldest first.
func (a *api) Comments(ctx context.Context, repository string, number int, since time.Time) ([]Comment, error) {
	if err := validRepository(repository); err != nil {
		return nil, err
	}
	query := url.Values{}
	if !since.IsZero() {
		query.Set("since", since.UTC().Format(time.RFC3339))
	}
	var comments []Comment
	for page := 1; ; page++ {
		var found []Comment
		header, err := a.do(ctx, "list comments", http.MethodGet, fmt.Sprintf("%s/issues/%d/comments", repoPath(repository), number), a.paged(query, page), nil, &found)
		if err != nil {
			return nil, err
		}
		comments = append(comments, found...)
		if !hasNextPage(header) {
			return comments, nil
		}
	}
}

// RepoComments lists the comments on all of a repository's issues and pull
// requests updated since since.
func (a *api) RepoComments(ctx context.Context, repository string, since time.Time, maxPages int) ([]RepoComment, bool, error) {
	if err := validRepository(repository); err != nil {
		return nil, false, err
	}
	var comments []RepoComment
	for page := 1; page <= maxPages; page++ {
		var found []RepoComment
		query := url.Values{"since": {since.UTC().Format(time.RFC3339)}}
		header, err := a.do(ctx, "list comments", http.MethodGet, repoPath(repository)+"/issues/comments", a.paged(query, page), nil, &found)
		if err != nil {
			return nil, false, err
		}
		comments = append(comments, found...)
		if !hasNextPage(header) {
			return comments, false, nil
		}
	}
	return comments, true, nil
}

// PostComment adds a comment to an issue or pull request.
func (a *api) PostComment(ctx context.Context, repository string, number int, body string) error {
	if err := validRepository(repository); err != nil {
		return err
	}
	_, err := a.do(ctx, "post comment", http.MethodPost, fmt.Sprintf("%s/issues/%d/comments", repoPath(repository), number), nil, map[string]string{"body": body}, nil)
	return err
}

// ensureLabel is EnsureLabel, with color as the host wants it.
func (a *api) ensureLabel(ctx context.Context, repository, name, color, description string) (Label, error) {
	if err := validRepository(repository); err != nil {
		return Label{}, err
	}
	for page := 1; ; page++ {
		var labels []Label
		header, err := a.do(ctx, "list labels", http.MethodGet, repoPath(repository)+"/labels", a.paged(url.Values{}, page), nil, &labels)
		if err != nil {
			return Label{}, err
		}
		for _, label := range labels {
			if strings.EqualFold(label.Name, name) {
				return label, nil
			}
		}
		if !hasNextPage(header) {
			break
		}
	}
	var created Label
	_, err := a.do(ctx, "create label", http.MethodPost, repoPath(repository)+"/labels", nil, map[string]string{"name": name, "color": color, "description": description}, &created)
	return created, err
}

// addLabels is AddLabels, with the labels in body as the host wants them.
func (a *api) addLabels(ctx context.Context, repository string, number int, body any) error {
	_, err := a.do(ctx, "add labels", http.MethodPost, fmt.Sprintf("%s/issues/%d/labels", repoPath(repository), number), nil, body, nil)
	return err
}

// removeLabel is RemoveLabel, with the label named by key as the host wants
// it.
func (a *api) removeLabel(ctx context.Context, repository string, number int, key string) error {
	if err := validRepository(repository); err != nil {
		return err
	}
	_, err := a.do(ctx, "remove label", http.MethodDelete, fmt.Sprintf("%s/issues/%d/labels/%s", repoPath(repository), number, key), nil, nil, nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// labelKeys turns labels into what a host names them by.
func labelKeys[T any](labels []Label, key func(Label) T) []T {
	keys := make([]T, len(labels))
	for i, label := range labels {
		keys[i] = key(label)
	}
	return keys
}
