// Package forge reads and writes a code host (a forge) through its REST API:
// a Gitea instance (/api/v1), or GitHub (api.github.com, or /api/v3 on GitHub
// Enterprise Server). The rest of M-Factory works with the Host interface.
// gitea.go and github.go implement it on the HTTP plumbing in http.go and the
// calls both hosts answer alike in rest.go; kind.go lists the kinds.
package forge

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Host is one code host, signed in with one token. Gitea's API follows
// GitHub's v3 API, so most calls are the same; each implementation answers
// in the same terms where the two differ.
type Host interface {
	// Kind is the kind of code host.
	Kind() Kind
	// PRURL, IssueURL and CloneURL are web and clone addresses on the host.
	PRURL(repository string, number int) string
	IssueURL(repository string, number int) string
	CloneURL(repository string) string

	// Version is the server's version, or "" when the host reports none.
	Version(ctx context.Context) (string, error)
	// CurrentUser is the account the token belongs to.
	CurrentUser(ctx context.Context) (User, error)

	// Repository reads a repository as the token's account sees it.
	Repository(ctx context.Context, repository string) (Repository, error)
	// Branch reads a branch. Any account that can read the repository may.
	Branch(ctx context.Context, repository, branch string) (Branch, error)
	// RepositoryAccess is BranchAccess on the default branch.
	RepositoryAccess(ctx context.Context, repository string) (Access, error)
	// BranchAccess reads what the token's account may do on branch, or on
	// the default branch when branch is empty. A protection setting the
	// token cannot read is an error, so the caller fails closed.
	BranchAccess(ctx context.Context, repository, branch string) (Access, error)

	// FindPR returns the open pull request for a branch, or otherwise the
	// newest, or nil. Pull requests from forks are ignored, because anyone
	// can name a fork's branch the same way.
	FindPR(ctx context.Context, repository, branch string) (*PRRef, error)
	// ReadPR reads the pull request numbered number, in FindPR's terms,
	// with Branch set when its branch lives in repository rather than a
	// fork. It reads once: unlike PullRequest it does not wait for the host
	// to settle whether the pull request can merge. Nil means the host has
	// no such pull request.
	ReadPR(ctx context.Context, repository string, number int) (*PRRef, error)
	// OpenPR opens a pull request from pr.Head into pr.Base, or the
	// repository's default branch when Base is empty. When the branch
	// already has an open pull request, it updates that one's title and
	// body instead.
	OpenPR(ctx context.Context, repository string, pr NewPR) (*PRRef, error)
	// PullRequest reads a pull request's state, whether it can merge,
	// whether its branch is behind in a way that blocks merging, and its
	// head commit.
	PullRequest(ctx context.Context, repository string, number int) (PullRequest, error)
	// Checks lists the latest result of each check on a pull request's head
	// commit. A commit with no checks has an empty list.
	Checks(ctx context.Context, repository string, number int) ([]Check, error)
	// CommitChecks lists the latest result of each check on a commit, by
	// name.
	CommitChecks(ctx context.Context, repository, sha string) ([]Check, error)
	// Reviews lists a pull request's submitted reviews, oldest first.
	// Pending reviews, which only their author can see, are left out.
	Reviews(ctx context.Context, repository string, number int) ([]Review, error)
	// MergePR merges a pull request and deletes its branch, only if its
	// head is still head. It uses the first of a merge commit, a squash and
	// a rebase that the repository allows, or a merge commit when the
	// settings cannot be read, so the host's answer says what is wrong. It
	// returns the commit landed on the base branch when the host reports it.
	MergePR(ctx context.Context, repository string, number int, head string) (string, error)
	// UpdateBranch brings a pull request's branch up to date with its base
	// by merging the base in. A conflict is an error whose text says
	// "conflict".
	UpdateBranch(ctx context.Context, repository string, number int) error

	// Issue reads an issue.
	Issue(ctx context.Context, repository string, number int) (Issue, error)
	// ListIssues lists a repository's issues, leaving out pull requests. It
	// reports whether more pages remained past MaxPages.
	ListIssues(ctx context.Context, repository string, query IssueQuery) ([]Issue, bool, error)
	// Timeline lists an issue's events, oldest first, reading at most
	// maxPages pages of 50. It reports whether more pages remained.
	Timeline(ctx context.Context, repository string, number, maxPages int) ([]TimelineEvent, bool, error)
	// SetIssueState opens or closes an issue: state is open or closed.
	SetIssueState(ctx context.Context, repository string, number int, state string) error
	// Comments lists the comments on an issue or pull request, oldest
	// first, optionally only those updated since since.
	Comments(ctx context.Context, repository string, number int, since time.Time) ([]Comment, error)
	// RepoComments lists the comments on all of a repository's issues and
	// pull requests updated since since, oldest first, reading at most
	// maxPages pages of 50. It reports whether more pages remained.
	RepoComments(ctx context.Context, repository string, since time.Time, maxPages int) ([]RepoComment, bool, error)
	// PostComment adds a comment to an issue or pull request.
	PostComment(ctx context.Context, repository string, number int, body string) error
	// EnsureLabel returns the repository's label called name, creating it
	// with color (six hex digits, with or without #) and description when
	// it is missing.
	EnsureLabel(ctx context.Context, repository, name, color, description string) (Label, error)
	// AddLabels adds labels to an issue or pull request.
	AddLabels(ctx context.Context, repository string, number int, labels ...Label) error
	// RemoveLabel removes a label from an issue or pull request. A label the
	// issue does not carry is not an error.
	RemoveLabel(ctx context.Context, repository string, number int, label Label) error
}

// Option configures a Host as New makes it.
type Option func(*api)

// WithAccount says whose token the host signs in with, for the hint an error
// about a rejected token gives.
func WithAccount(account Account) Option {
	return func(a *api) { a.account = account }
}

// WithHTTPClient replaces the HTTP client, for a private CA or tests. A nil
// client keeps the default.
func WithHTTPClient(client *http.Client) Option {
	return func(a *api) {
		if client != nil {
			a.http = client
		}
	}
}

// New returns the host of kind at baseURL, such as https://gitea.example.com
// or https://github.com, signed in with token. An empty token sends anonymous
// requests.
func New(kind Kind, baseURL, token string, options ...Option) (Host, error) {
	d, ok := dialects[kind]
	if !ok {
		return nil, fmt.Errorf("unknown code host %q (expected gitea or github)", kind)
	}
	base, err := ParseURL(baseURL)
	if err != nil {
		return nil, err
	}
	return d.open(base, strings.TrimSpace(token), options), nil
}

// ParseURL checks that baseURL is an absolute http or https URL with a host and
// no query or fragment, and returns it without a trailing slash.
func ParseURL(baseURL string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil {
		return nil, fmt.Errorf("invalid URL %q: use an http or https URL such as https://gitea.example.com", baseURL)
	}
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	parsed.RawPath = ""
	return parsed, nil
}

var repositoryName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}/[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)

// ValidRepositoryName checks the owner/name shape of a repository.
func ValidRepositoryName(repository string) bool {
	return repositoryName.MatchString(repository) && !strings.Contains(repository, "..")
}

// Repo is a host bound to one repository, for code that works on a single
// job's repository.
type Repo struct {
	host       Host
	repository string
}

// NewRepo binds host to repository.
func NewRepo(host Host, repository string) *Repo { return &Repo{host: host, repository: repository} }

// Name is the repository, as owner/name.
func (r *Repo) Name() string { return r.repository }

// FindPR finds the pull request on branch.
func (r *Repo) FindPR(ctx context.Context, branch string) (*PRRef, error) {
	return r.host.FindPR(ctx, r.repository, branch)
}

// OpenPR opens or updates the pull request on pr.Head.
func (r *Repo) OpenPR(ctx context.Context, pr NewPR) (*PRRef, error) {
	return r.host.OpenPR(ctx, r.repository, pr)
}

// PullRequest reads whether the pull request numbered number can merge,
// waiting while the host is still computing it.
func (r *Repo) PullRequest(ctx context.Context, number int) (PullRequest, error) {
	return r.host.PullRequest(ctx, r.repository, number)
}

// Comments lists the comments on an issue or pull request.
func (r *Repo) Comments(ctx context.Context, number int) ([]Comment, error) {
	return r.host.Comments(ctx, r.repository, number, time.Time{})
}

// PostComment adds a comment to an issue or pull request.
func (r *Repo) PostComment(ctx context.Context, number int, body string) error {
	return r.host.PostComment(ctx, r.repository, number, body)
}

// EnsureLabel returns the label called name, creating it when missing.
func (r *Repo) EnsureLabel(ctx context.Context, name, color, description string) (Label, error) {
	return r.host.EnsureLabel(ctx, r.repository, name, color, description)
}

// AddLabels adds labels to an issue or pull request.
func (r *Repo) AddLabels(ctx context.Context, number int, labels ...Label) error {
	return r.host.AddLabels(ctx, r.repository, number, labels...)
}

// RemoveLabel removes a label from an issue or pull request.
func (r *Repo) RemoveLabel(ctx context.Context, number int, label Label) error {
	return r.host.RemoveLabel(ctx, r.repository, number, label)
}
