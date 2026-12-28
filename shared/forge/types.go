package forge

import (
	"encoding/json"
	"strings"
	"time"
)

const (
	StateOpen   = "OPEN"
	StateClosed = "CLOSED"
	StateMerged = "MERGED"

	ReviewChangesRequested = "REQUEST_CHANGES"
)

// User is an account on the code host.
type User struct {
	ID    int64  `json:"id"`
	Login string `json:"login"`
	// Type is GitHub's account type: User, Bot or Organization.
	Type      string `json:"type"`
	FullName  string `json:"full_name"`
	Email     string `json:"email"`
	AvatarURL string `json:"avatar_url"`
	IsAdmin   bool   `json:"is_admin"`
}

// Issue is an issue or a pull request, which both hosts also list as issues.
type Issue struct {
	Number      int             `json:"number"`
	Title       string          `json:"title"`
	Body        string          `json:"body"`
	State       string          `json:"state"`
	HTMLURL     string          `json:"html_url"`
	User        *User           `json:"user"`
	Labels      []Label         `json:"labels"`
	PullRequest json.RawMessage `json:"pull_request"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// IsPR reports whether the number belongs to a pull request.
func (i Issue) IsPR() bool { return len(i.PullRequest) > 0 && string(i.PullRequest) != "null" }

// IssueQuery filters ListIssues.
type IssueQuery struct {
	// State is open, closed or all. Empty means open.
	State string
	// Label, when set, keeps issues carrying it.
	Label string
	// Since, when set, keeps issues updated at or after it.
	Since time.Time
	// MaxPages caps how many pages of 50 are read; zero means 8.
	MaxPages int
}

// Comment is one comment on an issue or pull request.
type Comment struct {
	ID        int64     `json:"id"`
	Body      string    `json:"body"`
	User      *User     `json:"user"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// RepoComment is a comment on any issue of a repository.
type RepoComment struct {
	Comment
	IssueURL string `json:"issue_url"`
}

// TimelineEvent is one event on an issue's timeline. A label event has Type
// "label", and Body "1" when the label was added or "" when it was removed,
// on GitHub as on Gitea.
type TimelineEvent struct {
	Type      string    `json:"type"`
	Body      string    `json:"body"`
	User      *User     `json:"user"`
	Label     *Label    `json:"label"`
	CreatedAt time.Time `json:"created_at"`
}

// Label is a repository label.
type Label struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Color       string `json:"color"`
	Description string `json:"description"`
}

// pull is a pull request as the API returns it.
type pull struct {
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	State   string `json:"state"`
	Merged  bool   `json:"merged"`
	// Mergeable is null on GitHub while it computes it; Gitea says false.
	Mergeable *bool `json:"mergeable"`
	// MergeableState is GitHub's clean, behind, dirty, blocked, unstable,
	// has_hooks, draft or unknown.
	MergeableState string     `json:"mergeable_state"`
	MergeCommitSHA string     `json:"merge_commit_sha"`
	MergeBase      string     `json:"merge_base"`
	CreatedAt      *time.Time `json:"created_at"`
	ClosedAt       *time.Time `json:"closed_at"`
	MergedAt       *time.Time `json:"merged_at"`
	Labels         []Label    `json:"labels"`
	Head           struct {
		// Label is the branch name. Ref is too, until the branch is
		// deleted, when Gitea points Ref at refs/pull/<n>/head.
		Label string `json:"label"`
		Ref   string `json:"ref"`
		SHA   string `json:"sha"`
		Repo  *struct {
			FullName string `json:"full_name"`
		} `json:"repo"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
		SHA string `json:"sha"`
	} `json:"base"`
}

func (p pull) state() string {
	switch {
	// GitHub lists pull requests without merged, only merged_at.
	case p.Merged || p.MergedAt != nil:
		return StateMerged
	case p.State == "open":
		return StateOpen
	default:
		return StateClosed
	}
}

// fromRepository reports whether the pull request's branch lives in
// repository rather than in a fork.
func (p pull) fromRepository(repository string) bool {
	return p.Head.Repo != nil && strings.EqualFold(p.Head.Repo.FullName, repository)
}

// PRRef is the pull request found for a branch.
type PRRef struct {
	Number int
	URL    string
	State  string
	Head   string
	// Branch is the pull request's branch. Only ReadPR sets it, and only
	// for a branch in the repository itself.
	Branch string
	// MergedAt and ClosedAt are zero until the pull request merges or closes.
	MergedAt  time.Time
	ClosedAt  time.Time
	CreatedAt time.Time
	// MergeSHA is the commit landed on the base branch when State is StateMerged.
	MergeSHA string
	Labels   []Label
}

func (p pull) ref() *PRRef {
	reference := &PRRef{Number: p.Number, URL: p.HTMLURL, State: p.state(), Head: p.Head.SHA, Labels: p.Labels}
	if p.MergedAt != nil {
		reference.MergedAt = *p.MergedAt
	}
	if p.ClosedAt != nil {
		reference.ClosedAt = *p.ClosedAt
	}
	if p.CreatedAt != nil {
		reference.CreatedAt = *p.CreatedAt
	}
	if reference.State == StateMerged {
		reference.MergeSHA = strings.TrimSpace(p.MergeCommitSHA)
	}
	return reference
}

// branch is the name of the pull request's branch. Gitea points Ref at
// refs/pull/<n>/head once the branch is deleted, and GitHub's Label is
// owner:branch, so Ref is preferred and Label is the fallback.
func (p pull) branch() string {
	if ref := p.Head.Ref; ref != "" && !strings.HasPrefix(ref, "refs/") {
		return ref
	}
	label := p.Head.Label
	if i := strings.LastIndex(label, ":"); i >= 0 {
		label = label[i+1:]
	}
	return label
}

// NewPR is a pull request to open or update.
type NewPR struct {
	Head  string
	Base  string
	Title string
	Body  string
}

// PullRequest is one pull request's state, in the terms M-Factory's merge
// watch uses. MergeStateStatus is CLEAN, BEHIND, DIRTY or UNKNOWN for an open
// pull request, and empty otherwise.
type PullRequest struct {
	Number           int    `json:"number"`
	URL              string `json:"url"`
	State            string `json:"state"`
	MergeStateStatus string `json:"mergeStateStatus"`
	HeadRefOid       string `json:"headRefOid"`
	BaseRef          string `json:"baseRef"`
}

// pullRequest is p in the merge watch's terms, without its merge state.
func (p pull) pullRequest() PullRequest {
	return PullRequest{Number: p.Number, URL: p.HTMLURL, State: p.state(), HeadRefOid: p.Head.SHA, BaseRef: p.Base.Ref}
}

// Check is one check on a pull request's head commit: a commit status, or on
// GitHub also a check run. Bucket is pass, fail or pending.
type Check struct {
	Name   string `json:"name"`
	Bucket string `json:"bucket"`
	Link   string `json:"link"`
}

// Review is one submitted review of a pull request.
type Review struct {
	Login       string
	Bot         bool
	State       string
	SubmittedAt time.Time
}

// Repository is what M-Factory reads about a repository.
type Repository struct {
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
	Permissions   struct {
		Admin bool `json:"admin"`
		// Maintain is GitHub's maintainer role.
		Maintain bool `json:"maintain"`
		Push     bool `json:"push"`
		Pull     bool `json:"pull"`
	} `json:"permissions"`
}

// Branch is a branch as the token's account sees it: whether it is
// protected, and whether this account may push to it or merge into it. On
// GitHub only Name, Protected and Commit are set.
type Branch struct {
	Name                string   `json:"name"`
	Protected           bool     `json:"protected"`
	UserCanPush         bool     `json:"user_can_push"`
	UserCanMerge        bool     `json:"user_can_merge"`
	EnableStatusCheck   bool     `json:"enable_status_check"`
	StatusCheckContexts []string `json:"status_check_contexts"`
	Commit              struct {
		// Gitea names the commit id, GitHub sha.
		ID  string `json:"id"`
		SHA string `json:"sha"`
	} `json:"commit"`
}

// Access is what the token's account may do on a repository and one of its
// branches, its default branch unless it says otherwise.
type Access struct {
	// Forge is the kind of code host the answer came from.
	Forge         Kind
	DefaultBranch string
	// Branch is the branch the rest describes.
	Branch string
	// Protected is whether some protection applies to the branch: Gitea
	// branch protection, or on GitHub classic branch protection or a ruleset.
	Protected bool
	// Admin is true when the account can change settings, and so get around
	// branch protection.
	Admin bool
	// CanPush and CanMerge say whether the account may push to, or merge pull
	// requests into, the branch. Where the code host cannot say, they are
	// true: M-Factory never assumes an account is locked out.
	CanPush  bool
	CanMerge bool
}

// branchName is the branch access describes.
func (a Access) branchName() string {
	if a.Branch == "" {
		return a.DefaultBranch
	}
	return a.Branch
}
