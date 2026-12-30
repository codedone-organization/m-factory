// Package fakeforge runs a fake code host for tests: Gitea, or GitHub (as a
// GitHub Enterprise Server, with its API under /api/v3). It answers the parts
// of the REST API that M-Factory uses from in-memory state, and serves Git
// over smart HTTP through git http-backend, so clones and pushes are real.
// The control plane and step processes reach the same fake by its URL.
package fakeforge

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Repository is the repository every call answers for.
const Repository = "owner/repo"

// Post is a comment the code under test posted.
type Post struct {
	Number int
	Body   string
	Author string
}

// PR is a fake pull request.
type PR struct {
	Number    int
	Head      string
	Base      string
	Title     string
	Body      string
	State     string // "open" or "closed"
	Merged    bool
	MergeSHA  string
	HeadSHA   string
	Mergeable bool
	// MergeableUnknown makes GitHub report mergeable as null, as it does
	// while it computes it.
	MergeableUnknown bool
	// Behind makes the branch behind its base: merge_base differs from the
	// base's head.
	Behind bool
	// BranchDeleted makes the head ref refs/pull/<n>/head, as Gitea reports
	// it once the branch is gone. A merge that deletes the branch sets it.
	BranchDeleted bool
	Fork          bool
	Labels        []string
	CreatedAt     time.Time
	ClosedAt      time.Time
	MergedAt      time.Time
}

// Issue is a fake issue.
type Issue struct {
	Number    int
	Title     string
	Body      string
	State     string
	Author    string
	Labels    []string
	PR        bool
	UpdatedAt time.Time
	// Timeline lists who applied each label, oldest first, as label events.
	Timeline []LabelEvent
}

// LabelEvent is a label applied to or removed from an issue.
type LabelEvent struct {
	Label   string
	Actor   string
	Removed bool
	At      time.Time
}

// Check is a commit status, in the merge watch's terms: Bucket is pass, fail
// or pending. On GitHub, Run makes it a check run instead, with Status and
// Conclusion when set or else ones that match Bucket.
type Check struct {
	Name   string
	Bucket string
	Link   string
	Run    bool
	// Status and Conclusion are a check run's, such as completed and
	// timed_out.
	Status     string
	Conclusion string
}

// Ruleset is a GitHub ruleset on one branch. Type is the rule it holds, such
// as update or pull_request, and Bypass the logins that may always bypass it.
// NoBypassField leaves current_user_can_bypass out, as older GitHub Enterprise
// Servers do.
type Ruleset struct {
	ID            int64
	Branch        string
	Type          string
	Bypass        []string
	Evaluate      bool
	NoBypassField bool
}

type failure struct {
	pattern string
	status  int
	message string
}

// The kinds of code host the fake can be.
const (
	Gitea  = "gitea"
	GitHub = "github"
)

// Forge is one fake code host holding owner/repo.
type Forge struct {
	server *httptest.Server
	kind   string
	// Token is the token the fake accepts; Login owns it.
	Token string
	Login string

	mu          sync.Mutex
	calls       []string
	users       map[string]string // token → login
	repository  map[string]any
	protection  []map[string]any
	permissions map[string]string
	pulls       map[int]*PR
	nextNumber  int
	// conflictNew opens new pull requests that conflict with their base.
	conflictNew   bool
	issues        map[int]*Issue
	comments      map[int][]map[string]any
	nextCommentID int64
	labels        []map[string]any
	reviews       map[int][]map[string]any
	checks        []Check
	mergeRefused  map[int]string
	mergeSHA      map[int]string
	merged        []int
	fail          *failure
	remote        string
	requireAuth   bool
	version       string
	// others are repositories besides owner/repo, by name, with their own
	// default branch protection. They answer only repository and branch
	// reads.
	others map[string]*otherRepo
	// missing are repositories that do not exist. Every other name shares
	// owner/repo's pull requests, issues and statuses, as one repository.
	missing map[string]bool
	// current is the repository the request being answered names.
	current string
	hook    func(call string)
	// rulesets and classic are GitHub's branch protection: rulesets, and
	// classic protection by branch with the logins its push restrictions
	// allow (nil when it restricts no one).
	rulesets []Ruleset
	classic  map[string][]string
	// deletedRefs are branches deleted through the API.
	deletedRefs []string
	// oauth is Gitea's OAuth sign-in, in oauth.go.
	oauth oauthState
}

type otherRepo struct {
	protected bool
}

// Start runs a fake Gitea for the test. token belongs to login.
func Start(t testing.TB, login, token string) *Forge { return StartKind(t, Gitea, login, token) }

// StartGitHub runs a fake GitHub for the test. token belongs to login.
func StartGitHub(t testing.TB, login, token string) *Forge {
	return StartKind(t, GitHub, login, token)
}

// StartKind runs a fake code host of kind, gitea or github, for the test.
func StartKind(t testing.TB, kind, login, token string) *Forge {
	t.Helper()
	g := NewKind(kind, login, token)
	t.Cleanup(g.Close)
	return g
}

// New runs a fake Gitea until Close, for a TestMain that shares one across a
// package. token belongs to login.
func New(login, token string) *Forge { return NewKind(Gitea, login, token) }

// NewKind runs a fake code host of kind until Close.
func NewKind(kind, login, token string) *Forge {
	if kind != GitHub {
		kind = Gitea
	}
	g := &Forge{
		kind:         kind,
		classic:      map[string][]string{},
		Token:        token,
		Login:        login,
		users:        map[string]string{token: login},
		repository:   map[string]any{"full_name": Repository, "default_branch": "main", "permissions": map[string]bool{"admin": false, "push": true, "pull": true}, "allow_merge_commits": true, "allow_merge_commit": true},
		permissions:  map[string]string{},
		pulls:        map[int]*PR{},
		nextNumber:   7,
		issues:       map[int]*Issue{},
		comments:     map[int][]map[string]any{},
		reviews:      map[int][]map[string]any{},
		checks:       []Check{{Name: "test", Bucket: "pass", Link: "https://ci.example.test/1"}},
		mergeRefused: map[int]string{},
		mergeSHA:     map[int]string{},
		version:      "1.24.7",
		others:       map[string]*otherRepo{},
		missing:      map[string]bool{},
	}
	g.SetProtection("main", "merger")
	g.server = httptest.NewServer(http.HandlerFunc(g.serve))
	return g
}

// Close stops the fake.
func (g *Forge) Close() { g.server.Close() }

// AddRepository gives a repository besides owner/repo its own default branch
// protection: main is protected, with only "merger" allowed to merge, when
// protected is true. It also undoes RemoveRepository.
func (g *Forge) AddRepository(name string, protected bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.others[strings.ToLower(name)] = &otherRepo{protected: protected}
	delete(g.missing, strings.ToLower(name))
}

// RemoveRepository makes a repository not exist.
func (g *Forge) RemoveRepository(name string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.others, strings.ToLower(name))
	g.missing[strings.ToLower(name)] = true
}

// SetHook runs hook with each API call, before the fake answers it and
// without its lock held, so a test can hold calls back.
func (g *Forge) SetHook(hook func(call string)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.hook = hook
}

// URL is the fake's base URL.
func (g *Forge) URL() string { return g.server.URL }

// Kind is gitea or github.
func (g *Forge) Kind() string { return g.kind }

// DeletedRefs returns the branches deleted through GitHub's API.
func (g *Forge) DeletedRefs() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.deletedRefs)
}

// Host is the fake's host and port.
func (g *Forge) Host() string { return strings.TrimPrefix(g.server.URL, "http://") }

// PRURL is a pull request's web address on the fake.
func (g *Forge) PRURL(number int) string { return g.prURL(Repository, number) }

func (g *Forge) prURL(repository string, number int) string {
	segment := "pulls"
	if g.kind == GitHub {
		segment = "pull"
	}
	return fmt.Sprintf("%s/%s/%s/%d", g.server.URL, repository, segment, number)
}

// AddUser makes token belong to login, such as a second identity.
func (g *Forge) AddUser(login, token string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.users[token] = login
}

// SetVersion sets what /version reports.
func (g *Forge) SetVersion(version string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.version = version
}

// SetRemote makes owner/repo.git serve this bare Git repository.
func (g *Forge) SetRemote(bare string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.remote = bare
}

// RequireGitAuth makes Git requests without the token's basic auth fail with
// 401, so a credential helper must answer.
func (g *Forge) RequireGitAuth() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.requireAuth = true
}

// SetRepository merges fields into the repository's API answer, such as its
// merge settings.
func (g *Forge) SetRepository(fields map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for key, value := range fields {
		g.repository[key] = value
	}
}

// SetAccess sets whether the default branch is protected (with only merger
// in its merge allowlist) and whether the token's login is a repository admin.
func (g *Forge) SetAccess(protected, admin bool) {
	if protected {
		g.SetProtection("main", "merger")
	} else {
		g.mu.Lock()
		g.protection, g.rulesets, g.classic = nil, nil, map[string][]string{}
		g.mu.Unlock()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.repository["permissions"] = map[string]bool{"admin": admin, "push": true, "pull": true}
}

// SetProtection protects branch: no one may push, and only mergers may merge.
// On GitHub it is the only protection: a ruleset that restricts updates, which
// only mergers may bypass.
func (g *Forge) SetProtection(branch string, mergers ...string) {
	if g.kind == GitHub {
		g.mu.Lock()
		g.rulesets, g.classic = nil, map[string][]string{}
		g.mu.Unlock()
		g.AddRuleset(Ruleset{Branch: branch, Type: "update", Bypass: mergers})
		return
	}
	g.SetProtectionRule(map[string]any{
		"rule_name": branch, "branch_name": branch,
		"enable_push": false, "enable_merge_whitelist": true, "merge_whitelist_usernames": mergers,
	})
}

// AddProtection protects another branch: no one may push, and only mergers
// may merge. Rules already set stay.
func (g *Forge) AddProtection(branch string, mergers ...string) {
	if g.kind == GitHub {
		g.AddRuleset(Ruleset{Branch: branch, Type: "update", Bypass: mergers})
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.protection = append(g.protection, map[string]any{
		"rule_name": branch, "branch_name": branch,
		"enable_push": false, "enable_merge_whitelist": true, "merge_whitelist_usernames": mergers,
	})
}

// SetProtectionRule replaces the protection rules with one rule.
func (g *Forge) SetProtectionRule(rule map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.protection = []map[string]any{rule}
}

// AddRuleset adds a GitHub ruleset. A zero ID gets the next one.
func (g *Forge) AddRuleset(ruleset Ruleset) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if ruleset.ID == 0 {
		ruleset.ID = int64(100 + len(g.rulesets))
	}
	g.rulesets = append(g.rulesets, ruleset)
}

// SetClassicProtection gives branch GitHub classic branch protection. With
// pushers, its push restrictions let only them push and merge; without, it
// restricts no one.
func (g *Forge) SetClassicProtection(branch string, pushers ...string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if pushers == nil {
		pushers = []string{}
	}
	if len(pushers) == 0 {
		g.classic[branch] = nil
		return
	}
	g.classic[branch] = pushers
}

// ClearProtection removes every protection rule, ruleset and classic rule.
func (g *Forge) ClearProtection() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.protection, g.rulesets, g.classic = nil, nil, map[string][]string{}
}

// SetPermission sets a collaborator's permission: admin, write, read or "" for
// none.
func (g *Forge) SetPermission(login, permission string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.permissions[login] = permission
}

// SetPR adds or replaces a pull request. Zero fields get defaults: base main,
// state open, mergeable, head SHA abc123.
func (g *Forge) SetPR(pr PR) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.putPR(pr)
}

func (g *Forge) putPR(pr PR) *PR {
	if pr.Base == "" {
		pr.Base = "main"
	}
	if pr.State == "" {
		pr.State = "open"
	}
	if pr.HeadSHA == "" {
		pr.HeadSHA = "abc123"
	}
	if pr.CreatedAt.IsZero() {
		pr.CreatedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if pr.Merged && pr.MergedAt.IsZero() {
		pr.MergedAt = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	}
	if pr.State == "closed" && pr.ClosedAt.IsZero() {
		pr.ClosedAt = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	}
	stored := pr
	g.pulls[pr.Number] = &stored
	if pr.Number >= g.nextNumber {
		g.nextNumber = pr.Number + 1
	}
	return &stored
}

// SetBranchPR makes number the pull request for a branch, in state OPEN,
// CLOSED or MERGED. fork makes it come from a fork.
func (g *Forge) SetBranchPR(branch string, number int, state string, fork bool) {
	pr := PR{Number: number, Head: branch, Fork: fork, Mergeable: true}
	switch strings.ToUpper(state) {
	case "MERGED":
		pr.State, pr.Merged = "closed", true
	case "CLOSED":
		pr.State = "closed"
	}
	g.SetPR(pr)
}

// SetConflictingNewPRs makes the pull requests opened from now on conflict
// with their base branch (mergeable false), or not.
func (g *Forge) SetConflictingNewPRs(conflict bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.conflictNew = conflict
}

// UpdatePR changes a pull request in place.
func (g *Forge) UpdatePR(number int, change func(*PR)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if pr := g.pulls[number]; pr != nil {
		change(pr)
	}
}

// PR returns a copy of a pull request.
func (g *Forge) PR(number int) (PR, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if pr := g.pulls[number]; pr != nil {
		return *pr, true
	}
	return PR{}, false
}

// PRBody is the body a pull request was opened or updated with.
func (g *Forge) PRBody(number int) string {
	pr, _ := g.PR(number)
	return pr.Body
}

// SetMergeSHA sets the merge commit a merge of number reports.
func (g *Forge) SetMergeSHA(number int, sha string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.mergeSHA[number] = sha
}

// RefuseMerge makes merging number fail with 405 and this message.
func (g *Forge) RefuseMerge(number int, message string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.mergeRefused[number] = message
}

// Merged returns the pull requests merged so far.
func (g *Forge) Merged() []int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.merged)
}

// SetReviews sets a pull request's reviews, as Gitea's API lists them.
func (g *Forge) SetReviews(number int, reviews ...map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reviews[number] = reviews
}

// SetChecks sets the statuses on every head commit.
func (g *Forge) SetChecks(checks ...Check) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.checks = slices.Clone(checks)
}

// SetNoChecks makes every head commit have no statuses.
func (g *Forge) SetNoChecks() { g.SetChecks() }

// SetIssue sets an issue's title and text.
func (g *Forge) SetIssue(number int, title, body string) {
	g.PutIssue(Issue{Number: number, Title: title, Body: body})
}

// PutIssue adds or replaces an issue.
func (g *Forge) PutIssue(issue Issue) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if issue.State == "" {
		issue.State = "open"
	}
	if issue.Author == "" {
		issue.Author = "someone"
	}
	if issue.UpdatedAt.IsZero() {
		issue.UpdatedAt = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	stored := issue
	g.issues[issue.Number] = &stored
}

// SetIssuePR makes an issue number belong to a pull request.
func (g *Forge) SetIssuePR(number int) {
	g.PutIssue(Issue{Number: number, Title: "A PR", Body: "PR text", PR: true})
}

// RemoveIssue makes an issue number not exist.
func (g *Forge) RemoveIssue(number int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.issues, number)
	g.issues[number] = nil
}

// IssueLabels returns the labels an issue carries now.
func (g *Forge) IssueLabels(number int) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if issue := g.issues[number]; issue != nil {
		return slices.Clone(issue.Labels)
	}
	if pr := g.pulls[number]; pr != nil {
		return slices.Clone(pr.Labels)
	}
	return nil
}

// AddComment adds a comment by author to an issue, as a person would.
func (g *Forge) AddComment(number int, author, body string, at time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.addComment(number, author, body, at)
}

func (g *Forge) addComment(number int, author, body string, at time.Time) map[string]any {
	g.nextCommentID++
	comment := map[string]any{
		"id": g.nextCommentID, "body": body, "user": map[string]any{"login": author, "id": 1},
		"created_at": at.UTC().Format(time.RFC3339), "updated_at": at.UTC().Format(time.RFC3339),
	}
	g.comments[number] = append(g.comments[number], comment)
	return comment
}

// Posted returns the comments posted through the API by the token holders,
// oldest first.
func (g *Forge) Posted() []Post {
	g.mu.Lock()
	defer g.mu.Unlock()
	posts := []Post{}
	numbers := slices.Sorted(func(yield func(int) bool) {
		for number := range g.comments {
			if !yield(number) {
				return
			}
		}
	})
	type ordered struct {
		id   int64
		post Post
	}
	var all []ordered
	for _, number := range numbers {
		for _, comment := range g.comments[number] {
			if comment["posted"] != true {
				continue
			}
			author, _ := comment["user"].(map[string]any)["login"].(string)
			all = append(all, ordered{comment["id"].(int64), Post{Number: number, Body: comment["body"].(string), Author: author}})
		}
	}
	slices.SortFunc(all, func(a, b ordered) int { return int(a.id - b.id) })
	for _, item := range all {
		posts = append(posts, item.post)
	}
	return posts
}

// Fail makes every API call fail with status and message.
func (g *Forge) Fail(status int, message string) { g.FailOn("", status, message) }

// FailOn makes API calls whose "METHOD /path" contains pattern fail with
// status and message.
func (g *Forge) FailOn(pattern string, status int, message string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fail = &failure{pattern: pattern, status: status, message: message}
}

// Recover undoes Fail and FailOn.
func (g *Forge) Recover() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.fail = nil
}

// Calls returns each API call so far as "METHOD /path?query", without the
// /api/v1 prefix.
func (g *Forge) Calls() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.calls)
}

var numberedPath = regexp.MustCompile(`^/(pulls|issues)/(\d+)(/.*)?$`)

// gitPath is a Git request for a repository: /<owner>/<name>.git/...
var gitPath = regexp.MustCompile(`^/[^/]+/[^/]+\.git/`)

func (g *Forge) serve(w http.ResponseWriter, r *http.Request) {
	if match := gitPath.FindString(r.URL.Path); match != "" {
		g.serveGit(w, r, strings.TrimSuffix(match, "/"))
		return
	}
	if g.serveOAuth(w, r) {
		return
	}
	prefix := "/api/v1"
	if g.kind == GitHub {
		prefix = "/api/v3"
		if r.URL.Path == "/api/graphql" {
			prefix = "/api"
		}
	}
	if !strings.HasPrefix(r.URL.Path, prefix+"/") {
		http.NotFound(w, r)
		return
	}
	call := r.Method + " " + strings.TrimPrefix(r.URL.Path, prefix)
	if r.URL.RawQuery != "" {
		call += "?" + r.URL.RawQuery
	}
	g.mu.Lock()
	hook := g.hook
	g.mu.Unlock()
	if hook != nil {
		hook(call)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls = append(g.calls, call)
	if g.fail != nil && strings.Contains(call, g.fail.pattern) {
		writeJSON(w, g.fail.status, map[string]string{"message": g.fail.message})
		return
	}
	login := ""
	scheme := "token "
	if g.kind == GitHub {
		scheme = "Bearer "
		if r.Header.Get("X-GitHub-Api-Version") == "" || r.Header.Get("Accept") != "application/vnd.github+json" {
			writeJSON(w, 400, map[string]string{"message": "fake github: missing GitHub API headers"})
			return
		}
	}
	if token, ok := strings.CutPrefix(r.Header.Get("Authorization"), scheme); ok {
		login = g.users[token]
		if login == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "invalid token"})
			return
		}
	}
	path := "/api/v1" + strings.TrimPrefix(r.URL.Path, prefix)
	switch {
	case g.kind == GitHub && r.Method == http.MethodPost && path == "/api/v1/graphql":
		g.serveGraphQL(w, r, login)
	case g.kind == Gitea && r.Method == http.MethodGet && path == "/api/v1/version":
		writeJSON(w, 200, map[string]string{"version": g.version})
	case r.Method == http.MethodGet && path == "/api/v1/user":
		if login == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"message": "token is required"})
			return
		}
		writeJSON(w, 200, map[string]any{"id": len(login), "login": login, "full_name": login, "email": login + "@example.test", "type": "User"})
	case strings.HasPrefix(path, "/api/v1/repos/"):
		parts := strings.SplitN(strings.TrimPrefix(path, "/api/v1/repos/"), "/", 3)
		if len(parts) < 2 {
			writeJSON(w, 404, map[string]string{"message": "not found"})
			return
		}
		name := parts[0] + "/" + parts[1]
		rest := ""
		if len(parts) == 3 {
			rest = "/" + parts[2]
		}
		key := strings.ToLower(name)
		switch {
		case g.missing[key]:
			writeJSON(w, 404, map[string]string{"message": "repository does not exist"})
		case g.others[key] != nil && (rest == "" || strings.HasPrefix(rest, "/branches/") || strings.HasPrefix(rest, "/rules/") || strings.HasPrefix(rest, "/rulesets/")):
			g.serveOther(w, r, strings.TrimPrefix(path, "/api/v1/repos/"), login)
		default:
			g.current = name
			defer func() { g.current = "" }()
			g.serveRepo(w, r, rest, login)
		}
	default:
		writeJSON(w, 404, map[string]string{"message": "fake forge: unknown call " + call})
	}
}

func (g *Forge) serveRepo(w http.ResponseWriter, r *http.Request, rest, login string) {
	switch {
	case rest == "" && r.Method == http.MethodGet:
		answer := map[string]any{}
		for key, value := range g.repository {
			answer[key] = value
		}
		answer["full_name"] = g.repoName()
		writeJSON(w, 200, answer)
		return
	case rest == "/branch_protections" && r.Method == http.MethodGet:
		rules := g.protection
		if rules == nil {
			rules = []map[string]any{}
		}
		writeJSON(w, 200, rules)
		return
	case strings.HasPrefix(rest, "/branches/") && r.Method == http.MethodGet:
		name := strings.TrimPrefix(rest, "/branches/")
		if g.remote != "" && g.revParse("refs/heads/"+name) == "" {
			writeJSON(w, 404, map[string]string{"message": "branch does not exist"})
			return
		}
		if g.kind == GitHub {
			writeJSON(w, 200, g.githubBranchJSON(name))
			return
		}
		writeJSON(w, 200, g.branchJSON(name, login))
		return
	case g.kind == GitHub && strings.HasPrefix(rest, "/rules/branches/") && r.Method == http.MethodGet:
		writeJSON(w, 200, page(w, r, g.rulesJSON(g.rulesets, strings.TrimPrefix(rest, "/rules/branches/"))))
		return
	case g.kind == GitHub && strings.HasPrefix(rest, "/rulesets/") && r.Method == http.MethodGet:
		g.serveRuleset(w, g.rulesets, strings.TrimPrefix(rest, "/rulesets/"), login)
		return
	case g.kind == GitHub && strings.HasPrefix(rest, "/git/refs/heads/") && r.Method == http.MethodDelete:
		branch := strings.TrimPrefix(rest, "/git/refs/heads/")
		g.deletedRefs = append(g.deletedRefs, branch)
		for _, pr := range g.pulls {
			if pr.Head == branch {
				pr.BranchDeleted = true
			}
		}
		w.WriteHeader(http.StatusNoContent)
		return
	case g.kind == GitHub && strings.HasPrefix(rest, "/commits/") && strings.HasSuffix(rest, "/check-runs") && r.Method == http.MethodGet:
		writeJSON(w, 200, map[string]any{"check_runs": page(w, r, g.checkRunsJSON())})
		return
	case g.kind == GitHub && rest == "/actions/runs" && r.Method == http.MethodGet:
		// Workflow runs: the checks marked Run, one workflow each.
		runs := []map[string]any{}
		for _, run := range g.checkRunsJSON() {
			run["workflow_id"] = run["id"]
			runs = append(runs, run)
		}
		writeJSON(w, 200, map[string]any{"workflow_runs": page(w, r, runs)})
		return
	case rest == "/pulls" && r.Method == http.MethodGet:
		g.listPulls(w, r)
		return
	case rest == "/pulls" && r.Method == http.MethodPost:
		g.openPull(w, r)
		return
	case rest == "/labels" && r.Method == http.MethodGet:
		labels := g.labels
		if labels == nil {
			labels = []map[string]any{}
		}
		writeJSON(w, 200, page(w, r, labels))
		return
	case rest == "/labels" && r.Method == http.MethodPost:
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if strings.HasPrefix(body["color"], "#") == (g.kind == GitHub) {
			writeJSON(w, 422, map[string]string{"message": "fake forge: invalid color " + body["color"]})
			return
		}
		label := map[string]any{"id": int64(len(g.labels) + 1), "name": body["name"], "color": body["color"], "description": body["description"]}
		g.labels = append(g.labels, label)
		writeJSON(w, 201, label)
		return
	case rest == "/issues" && r.Method == http.MethodGet:
		g.listIssues(w, r)
		return
	case strings.HasPrefix(rest, "/commits/") && strings.HasSuffix(rest, "/statuses") && r.Method == http.MethodGet:
		statuses := []map[string]any{}
		field := "status"
		if g.kind == GitHub {
			field = "state"
		}
		for i, check := range g.checks {
			if check.Run && g.kind == GitHub {
				continue
			}
			state := map[string]string{"pass": "success", "fail": "failure", "pending": "pending"}[check.Bucket]
			if state == "" {
				state = check.Bucket
			}
			statuses = append(statuses, map[string]any{"id": i + 1, "context": check.Name, field: state, "target_url": check.Link})
		}
		writeJSON(w, 200, page(w, r, statuses))
		return
	case strings.HasPrefix(rest, "/collaborators/") && strings.HasSuffix(rest, "/permission") && r.Method == http.MethodGet:
		user := strings.TrimSuffix(strings.TrimPrefix(rest, "/collaborators/"), "/permission")
		permission := g.permissions[user]
		if permission == "" {
			writeJSON(w, 404, map[string]string{"message": "user is not a collaborator"})
			return
		}
		writeJSON(w, 200, map[string]any{"permission": permission, "role_name": permission, "user": map[string]string{"login": user}})
		return
	}
	match := numberedPath.FindStringSubmatch(rest)
	if match == nil {
		writeJSON(w, 404, map[string]string{"message": "fake forge: unknown call " + r.Method + " " + rest})
		return
	}
	number, _ := strconv.Atoi(match[2])
	kind, sub := match[1], match[3]
	switch {
	case kind == "pulls" && sub == "" && r.Method == http.MethodGet:
		pr := g.pulls[number]
		if pr == nil {
			writeJSON(w, 404, map[string]string{"message": "pull request does not exist"})
			return
		}
		writeJSON(w, 200, g.pullJSON(pr))
	case kind == "pulls" && sub == "" && r.Method == http.MethodPatch:
		pr := g.pulls[number]
		if pr == nil {
			writeJSON(w, 404, map[string]string{"message": "pull request does not exist"})
			return
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if title, ok := body["title"]; ok {
			pr.Title = title
		}
		if text, ok := body["body"]; ok {
			pr.Body = text
		}
		writeJSON(w, 201, g.pullJSON(pr))
	case kind == "pulls" && sub == "/merge" && r.Method == http.MethodPost && g.kind == Gitea:
		g.mergePull(w, r, number)
	case kind == "pulls" && sub == "/merge" && r.Method == http.MethodPut && g.kind == GitHub:
		g.mergePull(w, r, number)
	case kind == "pulls" && sub == "/update-branch" && r.Method == http.MethodPut && g.kind == GitHub:
		pr := g.pulls[number]
		if pr == nil {
			writeJSON(w, 404, map[string]string{"message": "Not Found"})
			return
		}
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if expected := body["expected_head_sha"]; expected != "" && expected != pr.HeadSHA {
			writeJSON(w, 422, map[string]string{"message": "expected head sha didn't match current head ref."})
			return
		}
		if !pr.Mergeable {
			writeJSON(w, 422, map[string]string{"message": "merge conflict between base and head"})
			return
		}
		pr.Behind = false
		pr.HeadSHA += "-updated"
		writeJSON(w, 202, map[string]any{"message": "Updating pull request branch."})
	case kind == "pulls" && sub == "/update" && r.Method == http.MethodPost && g.kind == Gitea:
		pr := g.pulls[number]
		if pr == nil {
			writeJSON(w, 404, map[string]string{"message": "pull request does not exist"})
			return
		}
		if !pr.Mergeable {
			writeJSON(w, 409, map[string]string{"message": "merge conflict"})
			return
		}
		pr.Behind = false
		pr.HeadSHA += "-updated"
		writeJSON(w, 200, map[string]any{})
	case kind == "pulls" && sub == "/reviews" && r.Method == http.MethodGet:
		reviews := g.reviews[number]
		if reviews == nil {
			reviews = []map[string]any{}
		}
		writeJSON(w, 200, page(w, r, reviews))
	case kind == "issues" && sub == "" && r.Method == http.MethodGet:
		issue, exists := g.issues[number]
		if pr := g.pulls[number]; !exists && pr != nil {
			writeJSON(w, 200, map[string]any{"number": number, "title": pr.Title, "body": pr.Body, "state": pr.State, "pull_request": map[string]any{"merged": pr.Merged}})
			return
		}
		if !exists {
			issue = &Issue{Number: number, Title: "An issue", Body: "The issue text", State: "open", Author: "someone"}
		}
		if issue == nil {
			writeJSON(w, 404, map[string]string{"message": "issue does not exist"})
			return
		}
		writeJSON(w, 200, g.issueJSON(issue))
	case kind == "issues" && sub == "/comments" && r.Method == http.MethodGet:
		comments := []map[string]any{}
		since, _ := time.Parse(time.RFC3339, r.URL.Query().Get("since"))
		for _, comment := range g.comments[number] {
			updated, _ := time.Parse(time.RFC3339, comment["updated_at"].(string))
			if !since.IsZero() && updated.Before(since) {
				continue
			}
			comments = append(comments, comment)
		}
		writeJSON(w, 200, comments)
	case kind == "issues" && sub == "/comments" && r.Method == http.MethodPost:
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		comment := g.addComment(number, login, body["body"], time.Now())
		comment["posted"] = true
		writeJSON(w, 201, comment)
	case kind == "issues" && sub == "/labels" && r.Method == http.MethodPost:
		// Gitea adds labels by ID, GitHub by name.
		var body struct {
			Labels []json.RawMessage `json:"labels"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, raw := range body.Labels {
			var id int64
			var name string
			switch {
			case g.kind == Gitea && json.Unmarshal(raw, &id) == nil:
				name = g.labelName(id)
			case g.kind == GitHub && json.Unmarshal(raw, &name) == nil:
			default:
				writeJSON(w, 422, map[string]string{"message": "fake forge: invalid label " + string(raw)})
				return
			}
			g.applyLabel(number, name, login, false)
		}
		writeJSON(w, 200, []map[string]any{})
	case kind == "issues" && strings.HasPrefix(sub, "/labels/") && r.Method == http.MethodDelete:
		key := strings.TrimPrefix(sub, "/labels/")
		name := key
		if g.kind == Gitea {
			id, _ := strconv.ParseInt(key, 10, 64)
			name = g.labelName(id)
		}
		if !g.applyLabel(number, name, login, true) {
			writeJSON(w, 404, map[string]string{"message": "label not on issue"})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case kind == "issues" && sub == "/timeline" && r.Method == http.MethodGet:
		events := []map[string]any{}
		if issue := g.issues[number]; issue != nil {
			for _, event := range issue.Timeline {
				if g.kind == GitHub {
					name := "labeled"
					if event.Removed {
						name = "unlabeled"
					}
					events = append(events, map[string]any{
						"event": name, "label": map[string]string{"name": event.Label},
						"actor": map[string]string{"login": event.Actor}, "created_at": event.At.UTC().Format(time.RFC3339),
					})
					continue
				}
				content := "1"
				if event.Removed {
					content = ""
				}
				events = append(events, map[string]any{
					"type": "label", "body": content, "label": map[string]string{"name": event.Label},
					"user": map[string]string{"login": event.Actor}, "created_at": event.At.UTC().Format(time.RFC3339),
				})
			}
		}
		writeJSON(w, 200, page(w, r, events))
	default:
		writeJSON(w, 404, map[string]string{"message": "fake forge: unknown call " + r.Method + " " + rest})
	}
}

// branchJSON is a branch as login sees it, from the protection rule that
// names it exactly.
func (g *Forge) branchJSON(name, login string) map[string]any {
	var rule map[string]any
	for _, candidate := range g.protection {
		if candidate["rule_name"] == name || candidate["branch_name"] == name {
			rule = candidate
		}
	}
	listed := func(key string) bool {
		users, _ := rule[key].([]string)
		return slices.ContainsFunc(users, func(user string) bool { return strings.EqualFold(user, login) })
	}
	canPush, canMerge := true, true
	if rule != nil {
		enablePush, _ := rule["enable_push"].(bool)
		pushWhitelist, _ := rule["enable_push_whitelist"].(bool)
		canPush = enablePush && (!pushWhitelist || listed("push_whitelist_usernames"))
		if mergeWhitelist, _ := rule["enable_merge_whitelist"].(bool); mergeWhitelist {
			canMerge = listed("merge_whitelist_usernames")
		}
	}
	head := g.revParse("refs/heads/" + name)
	if head == "" {
		head = "base123"
	}
	return map[string]any{
		"name": name, "protected": rule != nil, "user_can_push": canPush, "user_can_merge": canMerge,
		"commit": map[string]string{"id": head},
	}
}

// serveOther answers repository and branch reads for repositories besides
// owner/repo.
func (g *Forge) serveOther(w http.ResponseWriter, r *http.Request, rest, login string) {
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 {
		writeJSON(w, 404, map[string]string{"message": "not found"})
		return
	}
	name := parts[0] + "/" + parts[1]
	repo := g.others[strings.ToLower(name)]
	if repo == nil {
		writeJSON(w, 404, map[string]string{"message": "repository does not exist"})
		return
	}
	sub := ""
	if len(parts) == 3 {
		sub = parts[2]
	}
	switch {
	case sub == "" && r.Method == http.MethodGet:
		writeJSON(w, 200, map[string]any{"full_name": name, "default_branch": "main", "permissions": map[string]bool{"admin": false, "push": true, "pull": true}})
	case g.kind == GitHub && strings.HasPrefix(sub, "branches/") && r.Method == http.MethodGet:
		writeJSON(w, 200, map[string]any{"name": strings.TrimPrefix(sub, "branches/"), "protected": false, "commit": map[string]string{"sha": "base123"}})
	case g.kind == GitHub && strings.HasPrefix(sub, "rules/branches/") && r.Method == http.MethodGet:
		writeJSON(w, 200, g.rulesJSON(otherRulesets(repo), strings.TrimPrefix(sub, "rules/branches/")))
	case g.kind == GitHub && strings.HasPrefix(sub, "rulesets/") && r.Method == http.MethodGet:
		g.serveRuleset(w, otherRulesets(repo), strings.TrimPrefix(sub, "rulesets/"), login)
	case strings.HasPrefix(sub, "branches/") && r.Method == http.MethodGet:
		canMerge := !repo.protected || strings.EqualFold(login, "merger")
		writeJSON(w, 200, map[string]any{"name": strings.TrimPrefix(sub, "branches/"), "protected": repo.protected, "user_can_push": !repo.protected, "user_can_merge": canMerge, "commit": map[string]string{"id": "base123"}})
	default:
		writeJSON(w, 404, map[string]string{"message": "fake forge: unknown call " + r.Method + " " + rest})
	}
}

// repoName is the repository the current request names.
func (g *Forge) repoName() string {
	if g.current != "" {
		return g.current
	}
	return Repository
}

func (g *Forge) labelName(id int64) string {
	for _, label := range g.labels {
		if label["id"] == id {
			return label["name"].(string)
		}
	}
	return ""
}

// applyLabel adds or removes a label and reports whether it changed anything.
func (g *Forge) applyLabel(number int, name, actor string, remove bool) bool {
	var labels *[]string
	if issue := g.issues[number]; issue != nil {
		labels = &issue.Labels
		defer func() {
			issue.Timeline = append(issue.Timeline, LabelEvent{Label: name, Actor: actor, Removed: remove, At: time.Now()})
		}()
	} else if pr := g.pulls[number]; pr != nil {
		labels = &pr.Labels
	} else {
		return false
	}
	index := slices.Index(*labels, name)
	if remove {
		if index < 0 {
			return false
		}
		*labels = slices.Delete(*labels, index, index+1)
		return true
	}
	if index < 0 {
		*labels = append(*labels, name)
	}
	return true
}

func (g *Forge) labelsJSON(names []string) []map[string]any {
	labels := []map[string]any{}
	for _, name := range names {
		var id int64
		for _, label := range g.labels {
			if label["name"] == name {
				id = label["id"].(int64)
			}
		}
		labels = append(labels, map[string]any{"id": id, "name": name})
	}
	return labels
}

func (g *Forge) issueJSON(issue *Issue) map[string]any {
	answer := map[string]any{
		"number": issue.Number, "title": issue.Title, "body": issue.Body, "state": issue.State,
		"html_url": fmt.Sprintf("%s/%s/issues/%d", g.server.URL, g.repoName(), issue.Number),
		"user":     map[string]string{"login": issue.Author}, "labels": g.labelsJSON(issue.Labels),
		"updated_at": issue.UpdatedAt.UTC().Format(time.RFC3339), "pull_request": nil,
	}
	if issue.PR {
		answer["pull_request"] = map[string]any{"merged": false}
	}
	return answer
}

func (g *Forge) listIssues(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	want := query.Get("labels")
	state := query.Get("state")
	if state == "" {
		state = "open"
	}
	numbers := slices.Sorted(func(yield func(int) bool) {
		for number := range g.issues {
			if !yield(number) {
				return
			}
		}
	})
	issues := []map[string]any{}
	for _, number := range numbers {
		issue := g.issues[number]
		if issue == nil || issue.PR || (state != "all" && issue.State != state) {
			continue
		}
		if want != "" && !slices.Contains(issue.Labels, want) {
			continue
		}
		issues = append(issues, g.issueJSON(issue))
	}
	writeJSON(w, 200, page(w, r, issues))
}

func (g *Forge) pullJSON(pr *PR) map[string]any {
	headRepo := map[string]any{"full_name": g.repoName()}
	if pr.Fork {
		headRepo = map[string]any{"full_name": "someone/repo"}
	}
	headRef := pr.Head
	if pr.BranchDeleted {
		headRef = fmt.Sprintf("refs/pull/%d/head", pr.Number)
	}
	mergeBase := "base123"
	if pr.Behind {
		mergeBase = "oldbase"
	}
	answer := map[string]any{
		"number": pr.Number, "html_url": g.prURL(g.repoName(), pr.Number), "title": pr.Title, "body": pr.Body,
		"state": pr.State, "merged": pr.Merged, "mergeable": pr.Mergeable, "merge_base": mergeBase,
		"labels": g.labelsJSON(pr.Labels), "created_at": pr.CreatedAt.UTC().Format(time.RFC3339),
		"head": map[string]any{"label": pr.Head, "ref": headRef, "sha": pr.HeadSHA, "repo": headRepo},
		"base": map[string]any{"ref": pr.Base, "sha": "base123"},
	}
	if g.kind == GitHub {
		// GitHub has no merge_base, names the head owner:branch, keeps the
		// head ref after deleting the branch, and says mergeable_state.
		delete(answer, "merge_base")
		owner, _, _ := strings.Cut(headRepo["full_name"].(string), "/")
		answer["head"] = map[string]any{"label": owner + ":" + pr.Head, "ref": pr.Head, "sha": pr.HeadSHA, "repo": headRepo}
		state := "clean"
		switch {
		case pr.MergeableUnknown:
			answer["mergeable"], state = nil, "unknown"
		case !pr.Mergeable:
			state = "dirty"
		case pr.Behind:
			state = "behind"
		}
		answer["mergeable_state"] = state
	}
	if pr.Merged {
		answer["merge_commit_sha"] = pr.MergeSHA
		answer["merged_at"] = pr.MergedAt.UTC().Format(time.RFC3339)
	}
	if pr.State == "closed" {
		answer["closed_at"] = pr.ClosedAt.UTC().Format(time.RFC3339)
	}
	return answer
}

func (g *Forge) listPulls(w http.ResponseWriter, r *http.Request) {
	state := r.URL.Query().Get("state")
	head := r.URL.Query().Get("head")
	numbers := slices.Sorted(func(yield func(int) bool) {
		for number := range g.pulls {
			if !yield(number) {
				return
			}
		}
	})
	slices.Reverse(numbers)
	pulls := []map[string]any{}
	for _, number := range numbers {
		pr := g.pulls[number]
		if state != "" && state != "all" && pr.State != state {
			continue
		}
		if head != "" {
			owner, branch, _ := strings.Cut(head, ":")
			prOwner, _, _ := strings.Cut(g.repoName(), "/")
			if pr.Fork {
				prOwner = "someone"
			}
			if pr.Head != branch || !strings.EqualFold(owner, prOwner) {
				continue
			}
		}
		answer := g.pullJSON(pr)
		if g.kind == GitHub {
			// GitHub lists pull requests without merged, mergeable and
			// mergeable_state.
			delete(answer, "merged")
			delete(answer, "mergeable")
			delete(answer, "mergeable_state")
		}
		pulls = append(pulls, answer)
	}
	writeJSON(w, 200, page(w, r, pulls))
}

func (g *Forge) openPull(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["head"] == "" || body["base"] == "" || body["title"] == "" {
		writeJSON(w, 422, map[string]string{"message": "head, base and title are required"})
		return
	}
	for _, pr := range g.pulls {
		if pr.Head == body["head"] && pr.State == "open" && !pr.Fork {
			writeJSON(w, 409, map[string]string{"message": "pull request already exists for these targets"})
			return
		}
	}
	head := "abc123"
	if sha := g.revParse("refs/heads/" + body["head"]); sha != "" {
		head = sha
	}
	pr := g.putPR(PR{Number: g.nextNumber, Head: body["head"], Base: body["base"], Title: body["title"], Body: body["body"], HeadSHA: head, Mergeable: !g.conflictNew, CreatedAt: time.Now()})
	writeJSON(w, 201, g.pullJSON(pr))
}

func (g *Forge) mergePull(w http.ResponseWriter, r *http.Request, number int) {
	pr := g.pulls[number]
	if pr == nil {
		writeJSON(w, 404, map[string]string{"message": "pull request does not exist"})
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	if message, refused := g.mergeRefused[number]; refused {
		writeJSON(w, 405, map[string]string{"message": message})
		return
	}
	if pr.Merged || pr.State != "open" {
		writeJSON(w, 405, map[string]string{"message": "pull request is closed"})
		return
	}
	headField := "head_commit_id"
	if g.kind == GitHub {
		headField = "sha"
		if method, _ := body["merge_method"].(string); method == "" {
			writeJSON(w, 422, map[string]string{"message": "fake github: merge_method is required"})
			return
		}
	}
	if head, _ := body[headField].(string); head != "" && head != pr.HeadSHA {
		writeJSON(w, 409, map[string]string{"message": "Head branch was modified. Review and try the merge again."})
		return
	}
	if !pr.Mergeable {
		writeJSON(w, 405, map[string]string{"message": "Please try again later: merge conflict"})
		return
	}
	sha := g.mergeSHA[number]
	if sha == "" {
		sha = "fakemergesha"
	}
	pr.Merged, pr.State, pr.MergeSHA, pr.MergedAt, pr.ClosedAt = true, "closed", sha, time.Now(), time.Now()
	if deleteBranch, _ := body["delete_branch_after_merge"].(bool); deleteBranch {
		pr.BranchDeleted = true
	}
	g.merged = append(g.merged, number)
	if g.kind == GitHub {
		writeJSON(w, http.StatusOK, map[string]any{"sha": sha, "merged": true, "message": "Pull Request successfully merged"})
		return
	}
	w.WriteHeader(http.StatusOK)
}

// revParse resolves a ref in the remote, or returns "" without one.
func (g *Forge) revParse(ref string) string {
	if g.remote == "" {
		return ""
	}
	output, err := exec.Command("git", "--git-dir", g.remote, "rev-parse", "--verify", "--quiet", ref).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(output))
}

// serveGit serves the remote for any repository name that exists: every name
// shares the one remote, as every name shares owner/repo's pull requests.
func (g *Forge) serveGit(w http.ResponseWriter, r *http.Request, prefix string) {
	g.mu.Lock()
	name := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(prefix, "/"), ".git"))
	if g.missing[name] {
		g.mu.Unlock()
		http.NotFound(w, r)
		return
	}
	remote, requireAuth := g.remote, g.requireAuth
	if requireAuth {
		_, password, ok := r.BasicAuth()
		if !ok || g.users[password] == "" {
			g.mu.Unlock()
			w.Header().Set("WWW-Authenticate", `Basic realm="fake forge"`)
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
	}
	g.mu.Unlock()
	if remote == "" {
		http.NotFound(w, r)
		return
	}
	execPath, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	root := filepath.Dir(remote)
	handler := &cgi.Handler{
		Path: filepath.Join(strings.TrimSpace(string(execPath)), "git-http-backend"),
		Env: []string{
			"GIT_PROJECT_ROOT=" + root,
			"GIT_HTTP_EXPORT_ALL=1",
			"REMOTE_USER=m-factory",
			"PATH=" + os.Getenv("PATH"),
		},
	}
	request := r.Clone(r.Context())
	request.URL.Path = "/" + filepath.Base(remote) + strings.TrimPrefix(r.URL.Path, prefix)
	handler.ServeHTTP(w, request)
}

// MaxPageSize is the fake's MAX_RESPONSE_ITEMS: no page is longer, whatever
// limit a request asks for.
var MaxPageSize = 50

// page applies the page and limit (Gitea) or per_page (GitHub) query
// parameters to items, and sets the Link header's rel="next" when more
// remain, as both do.
func page[T any](w http.ResponseWriter, r *http.Request, items []T) []T {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if perPage, err := strconv.Atoi(r.URL.Query().Get("per_page")); err == nil {
		limit = perPage
	}
	number, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if limit <= 0 {
		limit = 30
	}
	limit = min(limit, MaxPageSize)
	if number <= 0 {
		number = 1
	}
	start := (number - 1) * limit
	if start >= len(items) {
		return []T{}
	}
	end := min(start+limit, len(items))
	if end < len(items) {
		next := *r.URL
		query := next.Query()
		query.Set("page", strconv.Itoa(number+1))
		next.RawQuery = query.Encode()
		w.Header().Set("Link", fmt.Sprintf(`<http://%s%s>; rel="next"`, r.Host, next.RequestURI()))
	}
	return items[start:end]
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

// githubBranchJSON is a branch as GitHub shows it to any reader: protected is
// true under classic protection only.
func (g *Forge) githubBranchJSON(name string) map[string]any {
	head := g.revParse("refs/heads/" + name)
	if head == "" {
		head = "base123"
	}
	_, classic := g.classic[name]
	return map[string]any{"name": name, "protected": classic, "commit": map[string]string{"sha": head}}
}

// rulesJSON lists the rules of the active rulesets that apply to branch.
func (g *Forge) rulesJSON(rulesets []Ruleset, branch string) []map[string]any {
	rules := []map[string]any{}
	for _, ruleset := range rulesets {
		if ruleset.Branch != branch || ruleset.Evaluate {
			continue
		}
		rules = append(rules, map[string]any{"type": ruleset.Type, "ruleset_source_type": "Repository", "ruleset_source": g.repoName(), "ruleset_id": ruleset.ID})
	}
	return rules
}

// serveRuleset answers one ruleset as login sees it.
func (g *Forge) serveRuleset(w http.ResponseWriter, rulesets []Ruleset, id, login string) {
	for _, ruleset := range rulesets {
		if strconv.FormatInt(ruleset.ID, 10) != id {
			continue
		}
		enforcement := "active"
		if ruleset.Evaluate {
			enforcement = "evaluate"
		}
		answer := map[string]any{"id": ruleset.ID, "name": "protect " + ruleset.Branch, "target": "branch", "enforcement": enforcement}
		if !ruleset.NoBypassField {
			bypass := "never"
			if slices.ContainsFunc(ruleset.Bypass, func(user string) bool { return strings.EqualFold(user, login) }) {
				bypass = "always"
			}
			answer["current_user_can_bypass"] = bypass
		}
		writeJSON(w, 200, answer)
		return
	}
	writeJSON(w, 404, map[string]string{"message": "Not Found"})
}

// otherRulesets is a protected other repository's ruleset: main restricts
// updates, and only merger may bypass it.
func otherRulesets(repo *otherRepo) []Ruleset {
	if !repo.protected {
		return nil
	}
	return []Ruleset{{ID: 1, Branch: "main", Type: "update", Bypass: []string{"merger"}}}
}

// serveGraphQL answers the one query M-Factory sends: the update rule of a
// branch's classic protection, as login sees it.
func (g *Forge) serveGraphQL(w http.ResponseWriter, r *http.Request, login string) {
	var body struct {
		Query     string            `json:"query"`
		Variables map[string]string `json:"variables"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !strings.Contains(body.Query, "refUpdateRule") {
		writeJSON(w, 200, map[string]any{"errors": []map[string]string{{"message": "fake github: unknown query"}}})
		return
	}
	name := body.Variables["owner"] + "/" + body.Variables["name"]
	if g.missing[strings.ToLower(name)] {
		writeJSON(w, 200, map[string]any{"data": map[string]any{"repository": nil}, "errors": []map[string]string{{"message": "Could not resolve to a Repository with the name '" + name + "'."}}})
		return
	}
	branch := strings.TrimPrefix(body.Variables["ref"], "refs/heads/")
	var rule any
	if g.others[strings.ToLower(name)] == nil {
		if pushers, classic := g.classic[branch]; classic {
			canPush := pushers == nil || slices.ContainsFunc(pushers, func(user string) bool { return strings.EqualFold(user, login) })
			rule = map[string]any{"viewerCanPush": canPush}
		}
	}
	writeJSON(w, 200, map[string]any{"data": map[string]any{"repository": map[string]any{"ref": map[string]any{"refUpdateRule": rule}}}})
}

// checkRunsJSON is the checks marked Run, as GitHub check runs.
func (g *Forge) checkRunsJSON() []map[string]any {
	runs := []map[string]any{}
	for i, check := range g.checks {
		if !check.Run {
			continue
		}
		status, conclusion := check.Status, check.Conclusion
		if status == "" {
			status, conclusion = "completed", map[string]string{"pass": "success", "fail": "failure"}[check.Bucket]
			if check.Bucket == "pending" {
				status, conclusion = "in_progress", ""
			}
		}
		run := map[string]any{"id": i + 1, "name": check.Name, "status": status, "html_url": check.Link}
		if conclusion != "" {
			run["conclusion"] = conclusion
		}
		runs = append(runs, run)
	}
	return runs
}
