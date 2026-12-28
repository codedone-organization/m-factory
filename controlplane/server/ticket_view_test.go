package server

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

// fullTicket sets every field of a ticket, the hidden ones too.
func fullTicket() tickets.Ticket {
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	commits := 2
	remaining := int64(1000)
	return tickets.Ticket{
		ID: "t_1", Source: "api", Origin: "web", SourceURL: "https://example.com/1", Forge: "gitea",
		Repo: "owner/repo", BaseBranch: "develop", IssueNumber: 7, Title: "Add a thing", State: tickets.StateWaiting,
		Agent: "default", Harness: "codex", Model: "gpt", RunsOn: []string{"gpu"}, Vars: map[string]string{"k": "v"},
		PRNumber: 9, PreviousPRNumber: 8, CreatedBy: "alice", HumanCommits: &commits, MergedAt: &at,
		PRState: "open", PRStateAt: &at, MergeGateDecision: "merge", MergeGateRisk: "low", MergeGateReason: "fine",
		StewardRetries: 1, CreatedAt: at, UpdatedAt: at, Shipping: `{"hold":""}`,
		Gate: &tickets.Gate{
			Step: "approve", Message: "Go?", Details: "d", WaitingSince: &at, TimeoutAt: &at,
			Questions: []protocol.GateQuestion{{ID: "Q-1", Question: "Which?", Options: []string{"a", "b"}}},
			DecidedBy: "bob", DecidedAt: &at, Decision: "approved", Reason: "ok",
		},
		RemainingTimeoutMillis: &remaining, ParentTicketID: "t_0", MergeSHA: "abc",
		Tags: []tickets.Tag{{Name: "ui", Color: "blue"}},
	}
}

// The REST API's job JSON is a contract with the web app: this pins it.
func TestTicketViewJSONIsTheAPIContract(t *testing.T) {
	got, err := json.Marshal(newTicketView(fullTicket()))
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"id":"t_1","intake":"api","source":"web","source_url":"https://example.com/1","forge":"gitea",` +
		`"repo":"owner/repo","base_branch":"develop","issue_number":7,"title":"Add a thing","state":"waiting",` +
		`"agent":"default","harness":"codex","model":"gpt","runs_on":["gpu"],"vars":{"k":"v"},"pr_number":9,` +
		`"created_by":"alice","human_commits":2,"merged_at":"2026-12-01T10:00:00Z","pr_state":"open",` +
		`"pr_state_at":"2026-12-01T10:00:00Z","merge_gate_decision":"merge","merge_gate_risk":"low",` +
		`"merge_gate_reason":"fine","steward_retries":1,"created_at":"2026-12-01T10:00:00Z",` +
		`"updated_at":"2026-12-01T10:00:00Z","shipping":"{\"hold\":\"\"}",` +
		`"gate":{"step":"approve","message":"Go?","details":"d","questions":[{"id":"Q-1","question":"Which?","options":["a","b"]}],` +
		`"waiting_since":"2026-12-01T10:00:00Z","timeout_at":"2026-12-01T10:00:00Z","decided_by":"bob",` +
		`"decided_at":"2026-12-01T10:00:00Z","decision":"approved","reason":"ok"},` +
		`"parent_ticket_id":"t_0","merge_sha":"abc","tags":[{"name":"ui","color":"blue"}]}`
	if string(got) != want {
		t.Fatalf("ticket JSON =\n%s\nwant\n%s", got, want)
	}

	empty, err := json.Marshal(newTicketView(tickets.Ticket{}))
	if err != nil {
		t.Fatal(err)
	}
	const wantEmpty = `{"id":"","intake":"","source":"","forge":"","repo":"","title":"","state":"","agent":"",` +
		`"created_by":"","created_at":"0001-01-01T00:00:00Z","updated_at":"0001-01-01T00:00:00Z"}`
	if string(empty) != wantEmpty {
		t.Fatalf("empty ticket JSON =\n%s\nwant\n%s", empty, wantEmpty)
	}
}

// A page of jobs keeps the shape it had when the API returned the stored page
// as it was, an absent list included.
func TestTicketPageViewMatchesTheStoredPage(t *testing.T) {
	doneTotal, doneLimit := 3, 20
	for _, page := range []tickets.TicketPage{
		{},
		{Tickets: []tickets.Ticket{}, Sources: []string{}},
		{Tickets: []tickets.Ticket{fullTicket()}, Total: 1, Limit: 50, Offset: 0, HasMore: true, DoneTotal: &doneTotal, DoneLimit: &doneLimit, Counts: tickets.TicketCounts{Waiting: 1}, Sources: []string{"web"}, ArchiveAfterDays: 7},
	} {
		want, err := json.Marshal(page)
		if err != nil {
			t.Fatal(err)
		}
		got, err := json.Marshal(newTicketPageView(page, page.ArchiveAfterDays))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != string(want) {
			t.Fatalf("page JSON =\n%s\nwant\n%s", got, want)
		}
	}
}
