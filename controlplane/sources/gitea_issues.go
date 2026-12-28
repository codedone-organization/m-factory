package sources

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/codedone-organization/m-factory/shared/forge"
)

const (
	maxGiteaPages         = 8
	maxGiteaTimelinePages = 20
	maxGiteaReplyPages    = 40
	defaultGiteaLabel     = "m-factory"

	// giteaCommentMarker is an invisible HTML comment appended to every
	// comment M-Factory posts on Gitea issues. Replies leaves out comments
	// carrying it and comments by the token's own account, so M-Factory's
	// status comments, including ones an earlier release tagged
	// differently, are never read as people's follow-ups.
	giteaCommentMarker = "<!-- m-factory -->"
	giteaStartComment  = "M-Factory started a job for this issue. It will comment here with the pull request, or with what it found if no change is needed."
	giteaFinishComment = "M-Factory's pull request was merged. Closing this issue."
)

// GiteaIssues watches open Gitea issues carrying Label across Repositories,
// verifies who applied Label from the issue's timeline, reads people's
// follow-up comments, and posts status updates back. It implements Tracker.
type GiteaIssues struct {
	// Client is the control plane's Gitea client.
	Client forge.Host
	// Repositories are the owner/name repositories to watch.
	Repositories []string
	// Label is the trigger label name. Defaults to "m-factory".
	Label string
	// InProgressLabel, when non-empty, is added on Start and removed on
	// Return, Fail, and Finish.
	InProgressLabel string

	// self is the login of the account Client's token belongs to, read
	// once.
	selfMu sync.Mutex
	self   string
}

var _ Tracker = (*GiteaIssues)(nil)

func (g *GiteaIssues) Name() string { return "gitea" }

func (g *GiteaIssues) label() string {
	if strings.TrimSpace(g.Label) == "" {
		return defaultGiteaLabel
	}
	return strings.TrimSpace(g.Label)
}

// giteaErr maps the client's errors onto the tracker's: a rate limit is
// ErrRateLimited, so the poller backs off.
func giteaErr(err error) error {
	if err != nil && forge.IsRateLimit(err) {
		return fmt.Errorf("gitea: %w: %w", ErrRateLimited, err)
	}
	return err
}

// Assignments lists open issues carrying g.Label updated after since across all
// configured repositories, oldest first. For each issue it reads the timeline
// for the latest add or removal of g.Label to find who applied it, failing
// closed (empty Actor) whenever the actor cannot be determined with certainty.
func (g *GiteaIssues) Assignments(ctx context.Context, since time.Time) ([]Assignment, error) {
	label := g.label()
	var assignments []Assignment
	for _, repo := range g.Repositories {
		if err := validateGiteaRepo(repo); err != nil {
			return nil, err
		}
		issues, _, err := g.Client.ListIssues(ctx, repo, forge.IssueQuery{Label: label, Since: since, MaxPages: maxGiteaPages})
		if err != nil {
			return nil, giteaErr(err)
		}
		for _, item := range issues {
			if !strings.EqualFold(item.State, "open") || !item.UpdatedAt.After(since) || !hasGiteaLabel(item.Labels, label) {
				continue
			}
			actor, givenAt, err := g.labelActor(ctx, repo, item.Number, label)
			if err != nil {
				return nil, err
			}
			issueRef := formatGiteaIssue(repo, item.Number)
			issueURL := item.HTMLURL
			if issueURL == "" {
				issueURL = g.Client.IssueURL(repo, item.Number)
			}
			var labels []string
			for _, l := range item.Labels {
				if l.Name != "" {
					labels = append(labels, l.Name)
				}
			}
			assignments = append(assignments, Assignment{
				Key:        "gitea:" + issueRef,
				Issue:      issueRef,
				Identifier: issueRef,
				Title:      item.Title,
				Body:       item.Body,
				URL:        issueURL,
				Repo:       repo,
				Labels:     labels,
				Actor:      actor,
				GivenAt:    givenAt,
				UpdatedAt:  item.UpdatedAt,
			})
		}
	}
	sort.SliceStable(assignments, func(a, b int) bool {
		return assignments[a].UpdatedAt.Before(assignments[b].UpdatedAt)
	})
	return assignments, nil
}

// labelActor reads the issue's timeline to find who most recently applied
// label. Events come oldest first, so the last matching one wins. It fails
// closed (empty actor) if the timeline is longer than the page cap, if the
// label was removed afterwards, or if the event names no account.
func (g *GiteaIssues) labelActor(ctx context.Context, repo string, number int, label string) (string, time.Time, error) {
	events, truncated, err := g.Client.Timeline(ctx, repo, number, maxGiteaTimelinePages)
	if err != nil {
		return "", time.Time{}, giteaErr(err)
	}
	if truncated {
		// The newest labeling event may be on an unread page.
		return "", time.Time{}, nil
	}
	var actor string
	var givenAt time.Time
	for _, event := range events {
		if event.Type != "label" || event.Label == nil || !strings.EqualFold(event.Label.Name, label) {
			continue
		}
		givenAt = event.CreatedAt
		actor = ""
		if event.Body != "" && event.User != nil {
			actor = event.User.Login
		}
	}
	return actor, givenAt, nil
}

// Start ensures the issue is open, applies the trigger label (and optional
// in-progress label), and posts a concise comment saying M-Factory started a job.
func (g *GiteaIssues) Start(ctx context.Context, issue string) error {
	repo, number, err := parseGiteaIssue(issue)
	if err != nil {
		return err
	}
	if err := g.Client.SetIssueState(ctx, repo, number, "open"); err != nil {
		return giteaErr(err)
	}
	labels := []forge.Label{}
	for _, name := range []string{g.label(), strings.TrimSpace(g.InProgressLabel)} {
		if name == "" {
			continue
		}
		label, err := g.Client.EnsureLabel(ctx, repo, name, "0e8a16", "M-Factory is working on this issue")
		if err != nil {
			return giteaErr(err)
		}
		labels = append(labels, label)
	}
	if err := g.Client.AddLabels(ctx, repo, number, labels...); err != nil {
		return giteaErr(err)
	}
	return g.Comment(ctx, issue, giteaStartComment)
}

// openLabeledIssues returns the numbers of all open issues in repo that carry
// label now.
func (g *GiteaIssues) openLabeledIssues(ctx context.Context, repo, label string) (map[int]struct{}, error) {
	issues, _, err := g.Client.ListIssues(ctx, repo, forge.IssueQuery{Label: label, MaxPages: maxGiteaPages})
	if err != nil {
		return nil, giteaErr(err)
	}
	assigned := make(map[int]struct{})
	for _, item := range issues {
		if strings.EqualFold(item.State, "open") && hasGiteaLabel(item.Labels, label) {
			assigned[item.Number] = struct{}{}
		}
	}
	return assigned, nil
}

// selfLogin is the login of the account Client's token belongs to. It is
// read once and kept; a failed read is tried again on the next call.
func (g *GiteaIssues) selfLogin(ctx context.Context) (string, error) {
	g.selfMu.Lock()
	defer g.selfMu.Unlock()
	if g.self != "" {
		return g.self, nil
	}
	user, err := g.Client.CurrentUser(ctx)
	if err != nil {
		return "", giteaErr(fmt.Errorf("read the token's account: %w", err))
	}
	if strings.TrimSpace(user.Login) == "" {
		return "", errors.New("gitea: the token's account has no login")
	}
	g.self = strings.TrimSpace(user.Login)
	return g.self, nil
}

// Replies returns comments people posted (leaving out M-Factory's own status
// comments, by their marker or by the token's account) on open issues carrying g.Label across all configured
// repositories, created after since and, when until is non-zero, no later than
// until, oldest first.
func (g *GiteaIssues) Replies(ctx context.Context, since, until time.Time) ([]Reply, error) {
	label := g.label()
	var replies []Reply
	for _, repo := range g.Repositories {
		if err := validateGiteaRepo(repo); err != nil {
			return nil, err
		}
		assigned, err := g.openLabeledIssues(ctx, repo, label)
		if err != nil {
			return nil, err
		}
		if len(assigned) == 0 {
			continue
		}
		self, err := g.selfLogin(ctx)
		if err != nil {
			return nil, err
		}
		comments, truncated, err := g.Client.RepoComments(ctx, repo, since, maxGiteaReplyPages)
		if err != nil {
			return nil, giteaErr(err)
		}
		if truncated {
			return nil, fmt.Errorf("gitea: more than %d replies since %s: %w", maxGiteaReplyPages*50, since.Format(time.RFC3339), ErrTooManyReplies)
		}
		for _, comment := range comments {
			if !comment.CreatedAt.After(since) || (!until.IsZero() && comment.CreatedAt.After(until)) {
				continue
			}
			if comment.User == nil || comment.User.Login == "" || strings.TrimSpace(comment.Body) == "" || strings.Contains(comment.Body, giteaCommentMarker) || strings.EqualFold(comment.User.Login, self) {
				continue
			}
			number, ok := issueNumberFromURL(comment.IssueURL)
			if !ok {
				continue
			}
			if _, ok := assigned[number]; !ok {
				continue
			}
			issueRef := formatGiteaIssue(repo, number)
			replies = append(replies, Reply{
				Key:       "gitea:" + issueRef,
				ID:        strconv.FormatInt(comment.ID, 10),
				Issue:     issueRef,
				Author:    comment.User.Login,
				Body:      comment.Body,
				CreatedAt: comment.CreatedAt,
			})
		}
	}
	sort.SliceStable(replies, func(a, b int) bool {
		return replies[a].CreatedAt.Before(replies[b].CreatedAt)
	})
	return replies, nil
}

// Comment posts body on the issue, tagged with an invisible marker so
// M-Factory never mistakes its own status comments for people's replies.
func (g *GiteaIssues) Comment(ctx context.Context, issue, body string) error {
	repo, number, err := parseGiteaIssue(issue)
	if err != nil {
		return err
	}
	text := body
	if !strings.Contains(text, giteaCommentMarker) {
		text = strings.TrimRight(text, "\n") + "\n\n" + giteaCommentMarker
	}
	return giteaErr(g.Client.PostComment(ctx, repo, number, text))
}

// Return removes the optional in-progress label and comments on the issue when
// a job finished without opening a pull request.
func (g *GiteaIssues) Return(ctx context.Context, issue, comment string) error {
	repo, number, err := parseGiteaIssue(issue)
	if err != nil {
		return err
	}
	if err := g.removeLabel(ctx, repo, number, g.InProgressLabel); err != nil {
		return err
	}
	return g.Comment(ctx, issue, comment)
}

// Fail removes the optional in-progress label and comments why the job failed.
// The trigger label is kept so the issue stays with M-Factory and a reply can
// run the job again.
func (g *GiteaIssues) Fail(ctx context.Context, issue, reason string) error {
	repo, number, err := parseGiteaIssue(issue)
	if err != nil {
		return err
	}
	if err := g.removeLabel(ctx, repo, number, g.InProgressLabel); err != nil {
		return err
	}
	return g.Comment(ctx, issue, "M-Factory's job failed: "+reason+"\n\nReply here to tell it what to change, and it will run again.")
}

// Finish removes the trigger label (and optional in-progress label), closes
// the issue, and posts a concise closing comment.
func (g *GiteaIssues) Finish(ctx context.Context, issue string) error {
	repo, number, err := parseGiteaIssue(issue)
	if err != nil {
		return err
	}
	for _, name := range []string{g.label(), g.InProgressLabel} {
		if err := g.removeLabel(ctx, repo, number, name); err != nil {
			return err
		}
	}
	if err := g.Client.SetIssueState(ctx, repo, number, "closed"); err != nil {
		return giteaErr(err)
	}
	return g.Comment(ctx, issue, giteaFinishComment)
}

// States checks whether each issue is still open (Active) and still carries
// the trigger label (Assigned). Deleted or missing issues are left out.
func (g *GiteaIssues) States(ctx context.Context, issues []string) (map[string]IssueState, error) {
	label := g.label()
	states := make(map[string]IssueState, len(issues))
	for _, issue := range issues {
		repo, number, err := parseGiteaIssue(issue)
		if err != nil {
			return nil, err
		}
		got, err := g.Client.Issue(ctx, repo, number)
		if forge.IsNotFound(err) {
			continue
		}
		if err != nil {
			return nil, giteaErr(err)
		}
		states[issue] = IssueState{
			Assigned: hasGiteaLabel(got.Labels, label),
			Active:   strings.EqualFold(got.State, "open"),
		}
	}
	return states, nil
}

// removeLabel takes the label called name off the issue, if the repository
// has it and the issue carries it.
func (g *GiteaIssues) removeLabel(ctx context.Context, repo string, number int, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	got, err := g.Client.Issue(ctx, repo, number)
	if forge.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return giteaErr(err)
	}
	for _, label := range got.Labels {
		if strings.EqualFold(label.Name, name) {
			return giteaErr(g.Client.RemoveLabel(ctx, repo, number, label))
		}
	}
	return nil
}

func hasGiteaLabel(labels []forge.Label, want string) bool {
	for _, l := range labels {
		if strings.EqualFold(l.Name, want) {
			return true
		}
	}
	return false
}

func formatGiteaIssue(repo string, number int) string {
	return fmt.Sprintf("%s#%d", repo, number)
}

func validateGiteaRepo(repo string) error {
	if !forge.ValidRepositoryName(repo) {
		return fmt.Errorf("gitea: invalid repository %q", repo)
	}
	return nil
}

func parseGiteaIssue(issue string) (string, int, error) {
	repo, numStr, ok := strings.Cut(issue, "#")
	if !ok {
		return "", 0, fmt.Errorf("gitea: invalid issue reference %q", issue)
	}
	if err := validateGiteaRepo(repo); err != nil {
		return "", 0, err
	}
	number, err := strconv.Atoi(numStr)
	if err != nil || number <= 0 {
		return "", 0, fmt.Errorf("gitea: invalid issue number in %q", issue)
	}
	return repo, number, nil
}

func issueNumberFromURL(raw string) (int, bool) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return 0, false
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) < 2 || (parts[len(parts)-2] != "issues" && parts[len(parts)-2] != "pulls") {
		return 0, false
	}
	n, err := strconv.Atoi(parts[len(parts)-1])
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}
