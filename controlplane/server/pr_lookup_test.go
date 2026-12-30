package server

import (
	"net/http"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/protocol"
	"github.com/codedone-organization/m-factory/testkit/fakeforge"
)

// TestRecordedPullRequestIsFoundByNumber covers a job whose pull request was
// opened on a branch named differently from the job's own branch, as an
// earlier release named them. M-Factory reads it by the number it recorded:
// it keeps tracking it, a reply works on its branch, and its merge is seen.
func TestRecordedPullRequestIsFoundByNumber(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	ticket := f.assign(t, "earlier-branch")
	earlier := "earlier/" + ticket.ID
	if earlier == ticket.Branch() {
		t.Fatalf("test branch %q must differ from the job's branch", earlier)
	}
	f.gitea.SetPR(fakeforge.PR{Number: 42, Head: earlier, Mergeable: true, HeadSHA: "h1"})
	if _, _, err := f.store.Apply(ctx, ticket.ID, tickets.StateWorking, tickets.Transition{State: tickets.StatePRReady, PRNumber: 42}); err != nil {
		t.Fatal(err)
	}

	if err := f.server.engine.CheckPRs(ctx); err != nil {
		t.Fatalf("CheckPRs: %v", err)
	}
	if got, _ := f.store.Ticket(ctx, ticket.ID); got.State != tickets.StatePRReady || got.PRNumber != 42 || got.PRState != tickets.PROpen {
		t.Fatalf("open pull request on %s: %+v", earlier, got)
	}

	// A reply runs on the pull request's own branch, so it updates that pull
	// request rather than opening a second one.
	if _, err := f.store.Reply(ctx, ticket.ID, "alice", []tickets.Comment{{Body: "One more thing."}}); err != nil {
		t.Fatal(err)
	}
	if err := f.server.engine.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	request, err := f.server.engine.Assign(ctx, "runner-1", []string{protocol.StepsHarness}, nil, false)
	if err != nil || request == nil {
		t.Fatalf("Assign = %+v, %v", request, err)
	}
	if request.Branch != earlier {
		t.Fatalf("run branch = %q, want the pull request's branch %q", request.Branch, earlier)
	}
	if resp, body := f.call(t, http.MethodPost, "/api/v1/runs/"+request.RunID+"/complete", f.token, protocol.Completion{
		State:  tickets.RunSucceeded,
		Report: &protocol.Report{Outcome: protocol.OutcomePRReady, Summary: "Updated."},
	}); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("complete = %d: %s", resp.StatusCode, body)
	}
	if got, _ := f.store.Ticket(ctx, ticket.ID); got.State != tickets.StatePRReady || got.PRNumber != 42 {
		t.Fatalf("after the reply: %+v", got)
	}

	f.gitea.UpdatePR(42, func(pr *fakeforge.PR) { pr.State, pr.Merged = "closed", true })
	if err := f.server.engine.CheckPRs(ctx); err != nil {
		t.Fatalf("CheckPRs: %v", err)
	}
	if got, _ := f.store.Ticket(ctx, ticket.ID); got.State != tickets.StateDone || got.PRState != tickets.PRMerged {
		t.Fatalf("merged pull request on %s: %+v", earlier, got)
	}
}
