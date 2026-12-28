package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/protocol"
	"github.com/codedone-organization/m-factory/shared/ship"
)

// newTwoForgeEngine is an engine with a Gitea and a GitHub, set up
// differently, so a test sees which one a job used.
func newTwoForgeEngine(t *testing.T) *Engine {
	t.Helper()
	e := newEngine(t)
	e.SetForge("github", Forge{URL: "https://github.com", Handle: "gh-bot", AutoMerge: true, StewardRetries: 1})
	return e
}

func newGitHubTicket(t *testing.T, e *Engine, issue int) tickets.Ticket {
	t.Helper()
	ticket, _, err := e.Store.CreateTicket(t.Context(), tickets.NewTicket{Forge: tickets.ForgeGitHub, Source: "api", Repo: "acme/app", IssueNumber: issue, Title: "Title", Body: "Body", Agent: "default", CreatedBy: "alice", SourceKey: "key:" + t.Name()})
	if err != nil {
		t.Fatal(err)
	}
	return ticket
}

func TestAssignSendsTheJobsCodeHost(t *testing.T) {
	e := newTwoForgeEngine(t)
	newGitHubTicket(t, e, 0)
	request := assignRun(t, e)
	if request.Forge != "github" || request.ForgeURL != "https://github.com" {
		t.Fatalf("request forge = %q %q", request.Forge, request.ForgeURL)
	}
	if request.GitName != "gh-bot" || request.GitEmail != "gh-bot@users.noreply.github.com" || request.Vars["auto_merge"] != "true" {
		t.Fatalf("request = %+v", request)
	}
}

func TestAssignSendsTheForgeURLForGiteaJobs(t *testing.T) {
	e := newTwoForgeEngine(t)
	newTicket(t, e, "api")
	request := assignRun(t, e)
	if request.Forge != "gitea" || request.ForgeURL != "https://gitea.test" || request.Vars["auto_merge"] != "false" {
		t.Fatalf("request = %+v", request)
	}
}

func TestAssignFailsAJobOnAHostThatIsNotSetUp(t *testing.T) {
	e := newEngine(t)
	ticket := newGitHubTicket(t, e, 0)
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	request, err := e.Assign(t.Context(), "runner-1", []string{"steps"}, nil, false)
	if err != nil || request != nil {
		t.Fatalf("request = %+v, %v; want none", request, err)
	}
	if got := state(t, e, ticket.ID); got != tickets.StateFailed {
		t.Fatalf("state = %q", got)
	}
	if message := lastMessage(t, e, ticket.ID); !strings.Contains(message, "is on GitHub, which config.yaml does not set up") {
		t.Fatalf("message = %q", message)
	}
}

// withOpenPR runs a ticket to pr_ready with pull request number open.
func withOpenPR(t *testing.T, e *Engine, ticket tickets.Ticket, number int) {
	t.Helper()
	previous := e.FindPR
	e.FindPR = func(context.Context, string, string, string) (*PR, error) { return &PR{Number: number}, nil }
	prReady(t, e, ticket)
	e.FindPR = previous
}

func TestPRWatchAsksTheJobsCodeHost(t *testing.T) {
	e := newTwoForgeEngine(t)
	withOpenPR(t, e, newTicket(t, e, "api"), 7)
	withOpenPR(t, e, newGitHubTicket(t, e, 0), 8)
	var asked []string
	e.FindPR = func(_ context.Context, kind, repository, _ string) (*PR, error) {
		asked = append(asked, kind+":"+repository)
		return nil, nil
	}
	if err := e.CheckPRs(t.Context()); err != nil {
		t.Fatal(err)
	}
	if strings.Join(asked, ",") != "gitea:owner/repo,github:acme/app" {
		t.Fatalf("asked = %v", asked)
	}
}

// A rate limit on GitHub stops asking GitHub this round, not Gitea.
func TestRateLimitOnOneHostLeavesTheOther(t *testing.T) {
	e := newTwoForgeEngine(t)
	var asked []string
	e.FindPR = func(_ context.Context, kind, repository, _ string) (*PR, error) {
		asked = append(asked, kind+":"+repository)
		if kind == "github" {
			return nil, &forge.Error{Forge: forge.GitHub, Kind: forge.ErrorRateLimit, Operation: "list pull requests", Status: 403}
		}
		return &PR{Number: 7}, nil
	}
	find := e.FindPR
	withOpenPR(t, e, newGitHubTicket(t, e, 1), 7)
	second, _, _ := e.Store.CreateTicket(t.Context(), tickets.NewTicket{Forge: tickets.ForgeGitHub, Source: "api", Repo: "acme/two", Title: "T", Body: "B", Agent: "default", CreatedBy: "a", SourceKey: "k2"})
	withOpenPR(t, e, second, 8)
	withOpenPR(t, e, newTicket(t, e, "api"), 9)
	e.FindPR = find
	asked = nil
	err := e.CheckPRs(t.Context())
	if !forge.IsRateLimit(err) {
		t.Fatalf("err = %v", err)
	}
	if strings.Join(asked, ",") != "github:acme/app,gitea:owner/repo" {
		t.Fatalf("asked = %v; want one GitHub call and Gitea still asked", asked)
	}
}

func TestDeliverPostsOnTheJobsCodeHost(t *testing.T) {
	e := newTwoForgeEngine(t)
	var posted []string
	e.Post = func(_ context.Context, kind, repository string, number int, _ string) error {
		posted = append(posted, kind+":"+repository)
		return nil
	}
	newGitHubTicket(t, e, 3)
	if err := e.Deliver(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(posted) != 1 || posted[0] != "github:acme/app" {
		t.Fatalf("posted = %v", posted)
	}
}

// Each host's auto_merge and steward_retries hold for its own jobs.
func TestShippingFollowsTheJobsCodeHost(t *testing.T) {
	e := newTwoForgeEngine(t)
	var hosts []string
	pull := &fakePull{pr: ship.PullRequest{Number: 7, State: "OPEN", MergeStateStatus: "CLEAN", HeadRefOid: "sha1"}, checks: []ship.Check{{Name: "ci", Bucket: "fail", Link: "https://ci/1"}}}
	e.PullRequests = func(kind, _ string, _ int) ship.PullRequestHost {
		hosts = append(hosts, kind)
		return pull
	}
	e.FindPR = func(context.Context, string, string, string) (*PR, error) { return &PR{Number: 7}, nil }
	ticket := newGitHubTicket(t, e, 0)
	request := assignRun(t, e)
	completion := succeed(protocol.OutcomeNoChange, "Merges once its checks pass")
	completion.Ship = &protocol.Ship{Verdict: ship.Accepted}
	if err := e.Complete(t.Context(), request.RunID, completion); err != nil {
		t.Fatal(err)
	}
	if got, _ := e.Store.Ticket(t.Context(), ticket.ID); got.State != tickets.StatePRReady || strings.Contains(got.Shipping, "hold") {
		t.Fatalf("ticket = %+v; want it waiting to auto-merge on GitHub", got)
	}
	if err := e.CheckPRs(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, _ := e.Store.Ticket(t.Context(), ticket.ID)
	if len(hosts) == 0 || hosts[0] != "github" {
		t.Fatalf("hosts = %v", hosts)
	}
	if got.State != tickets.StateWorking || got.StewardRetries != 1 {
		t.Fatalf("ticket = %s, steward retries %d; want GitHub's one steward retry", got.State, got.StewardRetries)
	}
}

func TestAssignSendsSingleAccountForItsHostOnly(t *testing.T) {
	e := newTwoForgeEngine(t)
	e.SetForge("github", Forge{URL: "https://github.com", Handle: "gh-bot", AutoMerge: true, SingleAccount: true})
	newGitHubTicket(t, e, 0)
	if request := assignRun(t, e); !request.SingleAccount {
		t.Fatalf("GitHub request single_account = false")
	}
	e2 := newTwoForgeEngine(t)
	e2.SetForge("github", Forge{URL: "https://github.com", Handle: "gh-bot", SingleAccount: true})
	newTicket(t, e2, "api")
	if request := assignRun(t, e2); request.SingleAccount {
		t.Fatalf("Gitea request single_account = true")
	}
}
