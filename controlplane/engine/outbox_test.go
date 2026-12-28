package engine

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

type post struct {
	repo   string
	number int
	body   string
}

func recordPosts(e *Engine) *[]post {
	posts := &[]post{}
	e.Post = func(_ context.Context, _, repo string, number int, body string) error {
		*posts = append(*posts, post{repo, number, body})
		return nil
	}
	return posts
}

func TestDeliverPostsOnceOnTheIssue(t *testing.T) {
	e := newEngine(t)
	posts := recordPosts(e)
	ticket := newIssueTicket(t, e)
	for range 2 {
		if err := e.Deliver(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if len(*posts) != 1 || (*posts)[0] != (post{"owner/repo", 3, "Working on this as ticket " + ticket.ID + "."}) {
		t.Fatalf("posts = %+v", *posts)
	}
	entries, _ := e.Store.Entries(t.Context(), ticket.ID)
	if entries[1].PostedAt == nil {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestDeliverDoesNotPostToPRWhenThereIsNoIssue(t *testing.T) {
	e := newEngine(t)
	withPR(e)
	posts := recordPosts(e)
	ticket := newTicket(t, e, "run")
	request := assignRun(t, e)
	if err := e.Complete(t.Context(), request.RunID, protocol.Completion{State: tickets.RunFailed, Error: "exit 1"}); err != nil {
		t.Fatal(err)
	}
	if err := e.Deliver(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(*posts) != 0 {
		t.Fatalf("posts = %+v, want none for non-issue job", *posts)
	}
	if message := lastMessage(t, e, ticket.ID); message != "The run ended without a report: exit 1" {
		t.Fatalf("message = %q", message)
	}
	if got, _ := e.Store.Ticket(t.Context(), ticket.ID); got.PRNumber != 42 {
		t.Fatalf("ticket = %+v", got)
	}
}

func TestDeliverKeepsMessagesWithNoDestinationInMFactory(t *testing.T) {
	e := newEngine(t)
	posts := recordPosts(e)
	ticket := newTicket(t, e, "api")
	request := assignRun(t, e)
	if err := e.Complete(t.Context(), request.RunID, succeed("failed", "Stuck")); err != nil {
		t.Fatal(err)
	}
	if message := lastMessage(t, e, ticket.ID); message != "Stuck" {
		t.Fatalf("message = %q", message)
	}
	if err := e.Deliver(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(*posts) != 0 {
		t.Fatalf("posts = %+v", *posts)
	}
}

func TestDeliverContinuesPastAFailure(t *testing.T) {
	e := newEngine(t)
	first := newIssueTicket(t, e)
	second, _, err := e.Store.CreateTicket(t.Context(), tickets.NewTicket{Source: "github", Repo: "owner/repo", IssueNumber: 4, Title: "T", Body: "B", Agent: "default", CreatedBy: "alice", SourceKey: "github:comment:2"})
	if err != nil {
		t.Fatal(err)
	}
	posted := []int{}
	e.Post = func(_ context.Context, _, _ string, number int, _ string) error {
		if number == 3 {
			return errors.New("issue is locked")
		}
		posted = append(posted, number)
		return nil
	}
	if err := e.Deliver(t.Context()); err == nil || !strings.Contains(err.Error(), "issue is locked") {
		t.Fatalf("error = %v", err)
	}
	if len(posted) != 1 || posted[0] != 4 {
		t.Fatalf("posted = %v", posted)
	}
	failedEntries, _ := e.Store.Entries(t.Context(), first.ID)
	sentEntries, _ := e.Store.Entries(t.Context(), second.ID)
	if failedEntries[1].PostedAt != nil || sentEntries[1].PostedAt == nil {
		t.Fatalf("failed = %+v, sent = %+v", failedEntries[1], sentEntries[1])
	}
}

func TestDeliverBacksOffAfterAFailure(t *testing.T) {
	e := newEngine(t)
	newIssueTicket(t, e)
	attempts := 0
	e.Post = func(context.Context, string, string, int, string) error {
		attempts++
		return errors.New("down")
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return now }
	e.deliverDue(t.Context())
	e.deliverDue(t.Context())
	if attempts != 1 {
		t.Fatalf("attempts = %d", attempts)
	}
	now = now.Add(deliverBackoff)
	e.deliverDue(t.Context())
	if attempts != 2 {
		t.Fatalf("attempts = %d", attempts)
	}
}

func TestDeliverStopsPostingToACodeHostThatRejectsTheTokenAndWaitsLonger(t *testing.T) {
	e := newEngine(t)
	first := newIssueTicket(t, e)
	second, _, err := e.Store.CreateTicket(t.Context(), tickets.NewTicket{Source: "github", Repo: "owner/repo", IssueNumber: 4, Title: "T", Body: "B", Agent: "default", CreatedBy: "alice", SourceKey: "github:comment:2"})
	if err != nil {
		t.Fatal(err)
	}
	log := &bytes.Buffer{}
	e.Log = log
	attempts := 0
	e.Post = func(context.Context, string, string, int, string) error {
		attempts++
		return &forge.Error{Kind: forge.ErrorAuth, Account: forge.MergingAccount, Host: "gitea.test", Operation: "post comment", Status: 401, Detail: "invalid token"}
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return now }
	e.deliverDue(t.Context())
	if attempts != 1 {
		t.Fatalf("attempts = %d, want 1: every other post would be rejected too", attempts)
	}
	for _, id := range []string{first.ID, second.ID} {
		if entries, _ := e.Store.Entries(t.Context(), id); entries[1].PostedAt != nil {
			t.Fatalf("a message was dropped after a rejected token: %+v", entries[1])
		}
	}
	if !strings.Contains(log.String(), "GITEA_TOKEN") || !strings.Contains(log.String(), "next try on that code host in 5m0s") {
		t.Fatalf("log does not say which token to replace and when it retries:\n%s", log)
	}
	now = now.Add(deliverBackoff)
	e.deliverDue(t.Context())
	if attempts != 1 {
		t.Fatalf("attempts = %d after %s, want no retry before %s", attempts, deliverBackoff, deliverAuthBackoff)
	}
	now = now.Add(deliverAuthBackoff)
	e.deliverDue(t.Context())
	if attempts != 2 {
		t.Fatalf("attempts = %d, want a retry after %s", attempts, deliverAuthBackoff)
	}
}

func TestDeliverTruncatesLongMessages(t *testing.T) {
	e := newEngine(t)
	posts := recordPosts(e)
	ticket := newIssueTicket(t, e)
	if _, _, err := e.Store.Apply(t.Context(), ticket.ID, tickets.StateWorking, tickets.Transition{State: tickets.StateFailed, Message: strings.Repeat("é", maxPostBytes)}); err != nil {
		t.Fatal(err)
	}
	if err := e.Deliver(t.Context()); err != nil {
		t.Fatal(err)
	}
	body := (*posts)[1].body
	if len(body) > maxPostBytes+20 || !strings.HasSuffix(body, "[truncated]") || !strings.HasPrefix(body, "é") {
		t.Fatalf("length = %d", len(body))
	}
}

func TestDeliverDropsPermanent4xxErrorsAfterLoggingOnce(t *testing.T) {
	for name, postErr := range map[string]error{
		"400 bad request": &forge.Error{Kind: forge.ErrorRequest, Operation: "post comment", Status: 400, Detail: "Bad Request"},
		"403 forbidden":   &forge.Error{Kind: forge.ErrorRequest, Operation: "post comment", Status: 403, Detail: "Issue is locked"},
		"404 not found":   &forge.Error{Kind: forge.ErrorRequest, Operation: "post comment", Status: 404, Detail: "Not Found"},
		"410 gone":        &forge.Error{Kind: forge.ErrorRequest, Operation: "post comment", Status: 410, Detail: "Gone"},
		"422 validation":  &forge.Error{Kind: forge.ErrorRequest, Operation: "post comment", Status: 422, Detail: "Validation Failed"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEngine(t)
			var log bytes.Buffer
			e.Log = &log
			ticket := newIssueTicket(t, e)
			attempts := 0
			e.Post = func(context.Context, string, string, int, string) error {
				attempts++
				return postErr
			}
			if err := e.Deliver(t.Context()); err != nil {
				t.Fatalf("first Deliver error = %v, want nil for dropped permanent 4xx", err)
			}
			if err := e.Deliver(t.Context()); err != nil {
				t.Fatalf("second Deliver error = %v", err)
			}
			if attempts != 1 {
				t.Fatalf("attempts = %d, want 1 (must not retry permanent 4xx)", attempts)
			}
			entries, _ := e.Store.Entries(t.Context(), ticket.ID)
			if entries[1].PostedAt == nil {
				t.Fatalf("entry was not marked handled: %+v", entries[1])
			}
			if !strings.Contains(log.String(), "owner/repo#3") || strings.Count(log.String(), "owner/repo#3") != 1 {
				t.Fatalf("log = %q, want one log line for owner/repo#3", log.String())
			}
		})
	}
}

func TestDeliverStillRetriesTransientAndRateLimitErrors(t *testing.T) {
	for name, postErr := range map[string]error{
		"429 too many requests": &forge.Error{Kind: forge.ErrorRateLimit, Operation: "post comment", Status: 429, Detail: "Too Many Requests"},
		"403 rate limit":        &forge.Error{Kind: forge.ErrorRateLimit, Operation: "post comment", Status: 403, Detail: "API rate limit exceeded"},
		"408 request timeout":   &forge.Error{Kind: forge.ErrorRequest, Operation: "post comment", Status: 408, Detail: "Request Timeout"},
		"401 auth error":        &forge.Error{Kind: forge.ErrorAuth, Operation: "post comment", Status: 401, Detail: "Bad credentials"},
		"502 bad gateway":       &forge.Error{Kind: forge.ErrorRequest, Operation: "post comment", Status: 502, Detail: "Bad Gateway"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEngine(t)
			ticket := newIssueTicket(t, e)
			attempts := 0
			e.Post = func(context.Context, string, string, int, string) error {
				attempts++
				return postErr
			}
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			e.now = func() time.Time { return now }
			if err := e.Deliver(t.Context()); err == nil {
				t.Fatalf("expected transient error to be returned for retry")
			}
			// A refused token leaves its code host alone for a while.
			now = now.Add(deliverAuthBackoff)
			if err := e.Deliver(t.Context()); err == nil {
				t.Fatalf("expected second Deliver to retry")
			}
			if attempts != 2 {
				t.Fatalf("attempts = %d, want 2", attempts)
			}
			entries, _ := e.Store.Entries(t.Context(), ticket.ID)
			if entries[1].PostedAt != nil {
				t.Fatalf("transient failure was wrongly marked handled: %+v", entries[1])
			}
		})
	}
}

// A token one code host refused pauses only that code host: messages for the
// other one keep their usual cadence.
func TestDeliverPausesOnlyTheCodeHostThatRefusedTheToken(t *testing.T) {
	e := newEngine(t)
	newIssueTicket(t, e)
	if _, _, err := e.Store.CreateTicket(t.Context(), tickets.NewTicket{Forge: tickets.ForgeGitHub, Source: "github", Repo: "acme/app", IssueNumber: 5, Title: "T", Body: "B", Agent: "default", CreatedBy: "alice", SourceKey: "github:acme/app#5"}); err != nil {
		t.Fatal(err)
	}
	attempts := map[string]int{}
	githubDown := true
	e.Post = func(_ context.Context, kind, _ string, _ int, _ string) error {
		attempts[kind]++
		if kind == "gitea" {
			return &forge.Error{Kind: forge.ErrorAuth, Account: forge.MergingAccount, Host: "gitea.test", Operation: "post comment", Status: 401, Detail: "invalid token"}
		}
		if githubDown {
			return errors.New("github is down")
		}
		return nil
	}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	e.now = func() time.Time { return now }
	e.deliverDue(t.Context())
	if attempts["gitea"] != 1 || attempts["github"] != 1 {
		t.Fatalf("attempts = %v", attempts)
	}
	now = now.Add(deliverBackoff)
	githubDown = false
	e.deliverDue(t.Context())
	if attempts["gitea"] != 1 || attempts["github"] != 2 {
		t.Fatalf("attempts after %s = %v; want GitHub retried and Gitea left alone", deliverBackoff, attempts)
	}
	now = now.Add(deliverAuthBackoff)
	e.deliverDue(t.Context())
	if attempts["gitea"] != 2 {
		t.Fatalf("attempts after %s = %v; want Gitea tried again", deliverAuthBackoff, attempts)
	}
}
