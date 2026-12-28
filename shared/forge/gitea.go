package forge

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var giteaDialect = dialect{
	name:       "Gitea",
	tokenEnv:   "GITEA_TOKEN",
	gitUser:    "m-factory",
	pullPath:   "pulls",
	defaultURL: "",
	open:       openGitea,
	mergerCannotMerge: func(branch, login string) string {
		return fmt.Sprintf("branch %s does not let %s merge; add it to the branch's merge allowlist", branch, login)
	},
	runnerProblem: func(access Access, branch, login string) string {
		switch {
		case !access.Protected:
			return unprotected(branch)
		case access.CanPush:
			return fmt.Sprintf("branch %s lets %s push to it; remove it from the branch's push allowlist", branch, login)
		case access.CanMerge:
			return fmt.Sprintf("branch %s lets %s merge; remove it from the branch's merge allowlist", branch, login)
		}
		return ""
	},
	protectAdvice: func(runnerHandle string) string {
		return "Protect each default branch in Gitea, with " + runnerHandle + " out of its push and merge allowlists and the control plane's account in its merge allowlist."
	},
	adminWarning: func(login string) string {
		return login + " is an admin of this repository, so it can get around branch protection. Give it write access and a place in the merge allowlist instead."
	},
}

// giteaHost is a Gitea instance, through its /api/v1.
type giteaHost struct {
	*api
}

func openGitea(base *url.URL, token string, options []Option) Host {
	root := *base
	root.Path += "/api/v1"
	return &giteaHost{api: newAPI(api{
		kind:       Gitea,
		base:       base,
		root:       &root,
		headers:    map[string]string{"Accept": "application/json"},
		authScheme: "token",
		perPage:    "limit",
		token:      token,
	}, options)}
}

// Version is the Gitea server version, such as 1.24.7.
func (h *giteaHost) Version(ctx context.Context) (string, error) {
	var answer struct {
		Version string `json:"version"`
	}
	if _, err := h.do(ctx, "read version", http.MethodGet, "/version", nil, nil, &answer); err != nil {
		return "", err
	}
	return answer.Version, nil
}

func (h *giteaHost) RepositoryAccess(ctx context.Context, repository string) (Access, error) {
	return h.BranchAccess(ctx, repository, "")
}

// BranchAccess takes Gitea's own answer to whether the account may push to
// or merge into the branch.
func (h *giteaHost) BranchAccess(ctx context.Context, repository, branch string) (Access, error) {
	access, _, info, err := h.branchAccess(ctx, repository, branch)
	if err != nil {
		return access, err
	}
	access.Protected, access.CanPush, access.CanMerge = info.Protected, info.UserCanPush, info.UserCanMerge
	return access, nil
}

func (h *giteaHost) FindPR(ctx context.Context, repository, branch string) (*PRRef, error) {
	return h.findPR(ctx, repository, branch, h.listPulls)
}

// listPulls lists pull requests in state. Gitea cannot filter by branch.
func (h *giteaHost) listPulls(ctx context.Context, repository, _, state string, recent bool, page int) ([]pull, bool, error) {
	query := url.Values{"state": {state}}
	if recent {
		query.Set("sort", "recentupdate")
	}
	return h.pulls(ctx, repository, query, page)
}

func (h *giteaHost) OpenPR(ctx context.Context, repository string, pr NewPR) (*PRRef, error) {
	return h.openPR(ctx, repository, pr, h.FindPR)
}

// PullRequest waits while Gitea says the pull request cannot merge, since it
// says so while it is still checking. A branch behind its base is BEHIND
// only when branch protection blocks merging an outdated branch.
func (h *giteaHost) PullRequest(ctx context.Context, repository string, number int) (PullRequest, error) {
	p, err := h.settledPull(ctx, repository, number, func(p pull) bool { return p.Mergeable == nil || !*p.Mergeable })
	if err != nil {
		return PullRequest{}, err
	}
	pr := p.pullRequest()
	if pr.State != StateOpen {
		return pr, nil
	}
	switch {
	case p.Mergeable == nil || !*p.Mergeable:
		pr.MergeStateStatus = "DIRTY"
	case p.MergeBase != "" && p.Base.SHA != "" && p.MergeBase != p.Base.SHA:
		// Reading protection rules needs repository admin. Without it, a
		// behind branch counts as mergeable, and Gitea's own answer to the
		// merge says when it is not.
		protection, err := h.branchProtection(ctx, repository, p.Base.Ref)
		if err != nil && HTTPStatus(err) != http.StatusForbidden && HTTPStatus(err) != http.StatusNotFound {
			return pr, err
		}
		if protection != nil && protection.BlockOnOutdatedBranch {
			pr.MergeStateStatus = "BEHIND"
		} else {
			pr.MergeStateStatus = "CLEAN"
		}
	default:
		pr.MergeStateStatus = "CLEAN"
	}
	return pr, nil
}

func (h *giteaHost) Checks(ctx context.Context, repository string, number int) ([]Check, error) {
	return h.checks(ctx, repository, number, h.CommitChecks)
}

// CommitChecks lists a commit's statuses, the only checks Gitea has.
func (h *giteaHost) CommitChecks(ctx context.Context, repository, sha string) ([]Check, error) {
	if err := validRepository(repository); err != nil {
		return nil, err
	}
	if sha == "" {
		return nil, nil
	}
	return h.commitStatuses(ctx, repository, sha, func(s commitStatus) string { return s.Status })
}

// MergePR merges with POST .../merge, whose head_commit_id makes Gitea refuse
// when the head moved, and has Gitea delete the branch.
func (h *giteaHost) MergePR(ctx context.Context, repository string, number int, head string) (string, error) {
	if err := validRepository(repository); err != nil {
		return "", err
	}
	settings := h.mergeSettings(ctx, repository)
	body := map[string]any{"Do": firstAllowed(settings.AllowMergeCommits, settings.AllowSquashMerge, settings.AllowRebase), "delete_branch_after_merge": true}
	if head != "" {
		body["head_commit_id"] = head
	}
	if _, err := h.do(ctx, "merge pull request", http.MethodPost, fmt.Sprintf("%s/pulls/%d/merge", repoPath(repository), number), nil, body, nil); err != nil {
		return "", err
	}
	p, err := h.pull(ctx, repository, number)
	if err != nil || !p.Merged {
		return "", nil
	}
	return strings.TrimSpace(p.MergeCommitSHA), nil
}

// UpdateBranch merges the base in. Gitea answers a conflict with 409.
func (h *giteaHost) UpdateBranch(ctx context.Context, repository string, number int) error {
	if err := validRepository(repository); err != nil {
		return err
	}
	_, err := h.do(ctx, "update branch", http.MethodPost, fmt.Sprintf("%s/pulls/%d/update", repoPath(repository), number), url.Values{"style": {"merge"}}, nil, nil)
	if HTTPStatus(err) == http.StatusConflict {
		markConflict(err)
	}
	return err
}

// Timeline lists the events as Gitea sends them, which are M-Factory's terms.
func (h *giteaHost) Timeline(ctx context.Context, repository string, number, maxPages int) ([]TimelineEvent, bool, error) {
	return h.timeline(ctx, repository, number, maxPages, func(item timelineItem) TimelineEvent { return item.TimelineEvent })
}

// EnsureLabel creates a missing label with its color after #, as Gitea wants.
func (h *giteaHost) EnsureLabel(ctx context.Context, repository, name, color, description string) (Label, error) {
	return h.ensureLabel(ctx, repository, name, "#"+strings.TrimPrefix(color, "#"), description)
}

// AddLabels adds labels by ID.
func (h *giteaHost) AddLabels(ctx context.Context, repository string, number int, labels ...Label) error {
	if err := validRepository(repository); err != nil {
		return err
	}
	if len(labels) == 0 {
		return nil
	}
	return h.addLabels(ctx, repository, number, map[string][]int64{"labels": labelKeys(labels, func(label Label) int64 { return label.ID })})
}

// RemoveLabel removes a label by ID.
func (h *giteaHost) RemoveLabel(ctx context.Context, repository string, number int, label Label) error {
	return h.removeLabel(ctx, repository, number, strconv.FormatInt(label.ID, 10))
}

// Protection is a Gitea branch protection rule.
type Protection struct {
	RuleName              string   `json:"rule_name"`
	BranchName            string   `json:"branch_name"`
	EnablePush            bool     `json:"enable_push"`
	EnablePushWhitelist   bool     `json:"enable_push_whitelist"`
	PushWhitelistUsers    []string `json:"push_whitelist_usernames"`
	PushWhitelistTeams    []string `json:"push_whitelist_teams"`
	EnableMergeWhitelist  bool     `json:"enable_merge_whitelist"`
	MergeWhitelistUsers   []string `json:"merge_whitelist_usernames"`
	MergeWhitelistTeams   []string `json:"merge_whitelist_teams"`
	EnableStatusCheck     bool     `json:"enable_status_check"`
	StatusCheckContexts   []string `json:"status_check_contexts"`
	BlockOnOutdatedBranch bool     `json:"block_on_outdated_branch"`
}

// branchProtection returns the protection rule that applies to branch, or
// nil when the branch is unprotected.
func (h *giteaHost) branchProtection(ctx context.Context, repository, branch string) (*Protection, error) {
	if err := validRepository(repository); err != nil {
		return nil, err
	}
	var rules []Protection
	if _, err := h.do(ctx, "read branch protection", http.MethodGet, repoPath(repository)+"/branch_protections", nil, nil, &rules); err != nil {
		return nil, err
	}
	var glob *Protection
	for i := range rules {
		name := rules[i].RuleName
		if name == "" {
			name = rules[i].BranchName
		}
		if name == branch {
			return &rules[i], nil
		}
		if glob == nil && strings.ContainsAny(name, "*?[") && globMatch(name, branch) {
			glob = &rules[i]
		}
	}
	return glob, nil
}

// globMatch matches Gitea's protected-branch glob patterns, where * stops at /
// and ** crosses it.
func globMatch(pattern, name string) bool {
	var expression strings.Builder
	expression.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch ch := pattern[i]; ch {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				expression.WriteString(".*")
				i++
			} else {
				expression.WriteString("[^/]*")
			}
		case '?':
			expression.WriteString("[^/]")
		default:
			expression.WriteString(regexp.QuoteMeta(string(ch)))
		}
	}
	expression.WriteString("$")
	matched, err := regexp.MatchString(expression.String(), name)
	return err == nil && matched
}
