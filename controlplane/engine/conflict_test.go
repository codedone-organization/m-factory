package engine

import (
	"bytes"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/protocol"
	"github.com/codedone-organization/m-factory/shared/ship"
)

// conflictedAtOpen ends a run whose pull request conflicted with its base
// branch as soon as the run opened it, so the run stopped before its merge
// gate and reported the conflict instead of handing the pull request over.
func conflictedAtOpen(t *testing.T, stewardRetries int) (*Engine, *fakePull, tickets.Ticket, *bytes.Buffer) {
	t.Helper()
	return conflictedAtOpenWith(t, stewardRetries, nil)
}

// conflictedAtOpenWith is conflictedAtOpen, with change applied to the pull
// request the control plane then sees.
func conflictedAtOpenWith(t *testing.T, stewardRetries int, change func(*fakePull)) (*Engine, *fakePull, tickets.Ticket, *bytes.Buffer) {
	t.Helper()
	e := newEngine(t)
	log := &bytes.Buffer{}
	e.Log = log
	setGitea(e, func(f *Forge) { f.AutoMerge = true; f.StewardRetries = stewardRetries })
	withPR(e)
	pull := &fakePull{
		pr:     ship.PullRequest{Number: 42, URL: "https://gitea.test/owner/repo/pulls/42", State: "OPEN", MergeStateStatus: "DIRTY", HeadRefOid: "sha1"},
		checks: []ship.Check{{Name: "test", Bucket: "pending"}},
	}
	e.PullRequests = func(_, repository string, number int) ship.PullRequestHost {
		if repository != "owner/repo" || number != 42 {
			t.Errorf("watched %s#%d", repository, number)
		}
		return pull
	}
	if change != nil {
		change(pull)
	}
	ticket := newTicket(t, e, "api")
	run := assignRun(t, e)
	conflict := protocol.MergeConflict{Number: 42, URL: "https://gitea.test/owner/repo/pulls/42", Head: "sha1"}
	completion := succeed(protocol.OutcomePRReady, ship.ConflictSummary(conflict))
	completion.MergeConflict = &conflict
	if err := e.Complete(t.Context(), run.RunID, completion); err != nil {
		t.Fatal(err)
	}
	return e, pull, ticket, log
}

// A pull request that conflicts as soon as it is opened goes straight back to
// the agent, without waiting for the next round of pull request checks, and
// the follow-up run then goes through the whole pipeline again.
func TestAConflictAtPullRequestOpenGoesBackToTheAgentAtOnce(t *testing.T) {
	e, pull, ticket, log := conflictedAtOpen(t, 2)

	got := ticketOf(t, e, ticket.ID)
	if got.State != tickets.StateWorking || got.Shipping != "" || got.StewardRetries != 1 {
		t.Fatalf("ticket = %+v", got)
	}
	if pull.looks == 0 || len(pull.merged) != 0 || pull.updated != 0 {
		t.Fatalf("looks = %d, merged = %v, updated = %d", pull.looks, pull.merged, pull.updated)
	}
	if !strings.Contains(log.String(), "steward attempt 1/2: merge conflict") {
		t.Fatalf("log = %q", log.String())
	}
	run := assignRun(t, e)
	if run.Branch != ticket.Branch() || !strings.Contains(run.Prompt, "PR Steward (attempt 1/2): merge conflict on pull request #42") || !strings.Contains(run.Prompt, "Resolve all merge conflicts") {
		t.Fatalf("run = %+v", run)
	}

	// The agent resolved the conflict and the rest of the pipeline handed the
	// pull request over, so it merges once its checks pass.
	pull.pr.HeadRefOid = "sha2"
	pull.pr.MergeStateStatus = "CLEAN"
	pull.checks = []ship.Check{{Name: "test", Bucket: "pass"}}
	completion := succeed(protocol.OutcomeNoChange, "Merges once its checks pass: https://gitea.test/owner/repo/pulls/42")
	completion.Ship = &protocol.Ship{WithoutReview: true, MergeGateDecision: "approve", MergeGateRisk: "low", Head: "sha2"}
	if err := e.Complete(t.Context(), run.RunID, completion); err != nil {
		t.Fatal(err)
	}
	checkPRs(t, e)
	final := ticketOf(t, e, ticket.ID)
	if final.State != tickets.StateDone || final.PRState != tickets.PRMerged || len(pull.merged) != 1 || pull.merged[0] != "sha2" {
		t.Fatalf("final = %+v, merged = %v", final, pull.merged)
	}
}

// With PR Steward off, the conflicting pull request stays open for a person,
// and never merges, since the run stopped before its merge gate.
func TestAConflictAtPullRequestOpenStaysOpenWhenPRStewardIsOff(t *testing.T) {
	e, pull, ticket, _ := conflictedAtOpen(t, 0)

	got := ticketOf(t, e, ticket.ID)
	if got.State != tickets.StatePRReady || got.Shipping != "" || got.StewardRetries != 0 {
		t.Fatalf("ticket = %+v", got)
	}
	if msg := lastMessage(t, e, ticket.ID); !strings.Contains(msg, "merge conflicts with the base branch") {
		t.Fatalf("message = %q", msg)
	}
	// Even once the conflict is gone and checks pass, nothing merges it.
	pull.pr.MergeStateStatus = "CLEAN"
	pull.checks = []ship.Check{{Name: "test", Bucket: "pass"}}
	checkPRs(t, e)
	if len(pull.merged) != 0 {
		t.Fatalf("merged = %v", pull.merged)
	}
}

// A conflict that is gone by the time the control plane looks still sends the
// job back, so a new run's merge gate judges the change before it can merge.
func TestAConflictAtPullRequestOpenThatClearedRunsThePipelineAgain(t *testing.T) {
	e, pull, ticket, _ := conflictedAtOpenWith(t, 2, func(pull *fakePull) {
		pull.pr.MergeStateStatus = "CLEAN"
		pull.checks = []ship.Check{{Name: "test", Bucket: "pass"}}
	})
	got := ticketOf(t, e, ticket.ID)
	if got.State != tickets.StateWorking || got.StewardRetries != 1 || len(pull.merged) != 0 {
		t.Fatalf("ticket = %+v, merged = %v", got, pull.merged)
	}
	if run := assignRun(t, e); !strings.Contains(run.Prompt, "merge conflict on pull request #42 is gone, but its merge gate has not run") {
		t.Fatalf("prompt = %q", run.Prompt)
	}
}

// With PR Steward off, a cleared conflict stays open and says how to finish.
func TestAConflictAtPullRequestOpenThatClearedSaysWhatToDo(t *testing.T) {
	e, pull, ticket, _ := conflictedAtOpenWith(t, 0, func(pull *fakePull) {
		pull.pr.MergeStateStatus = "CLEAN"
		pull.checks = []ship.Check{{Name: "test", Bucket: "pass"}}
	})
	got := ticketOf(t, e, ticket.ID)
	if got.State != tickets.StatePRReady || len(pull.merged) != 0 {
		t.Fatalf("ticket = %+v, merged = %v", got, pull.merged)
	}
	if msg := lastMessage(t, e, ticket.ID); !strings.Contains(msg, "run the job again") {
		t.Fatalf("message = %q", msg)
	}
}

// A commit pushed after the conflict was seen, such as one resolving it, does
// not strand the job: it still goes back to the agent.
func TestAConflictAtPullRequestOpenWithAMovedHeadGoesBackToTheAgent(t *testing.T) {
	e, _, ticket, _ := conflictedAtOpenWith(t, 2, func(pull *fakePull) { pull.pr.HeadRefOid = "sha9" })
	if got := ticketOf(t, e, ticket.ID); got.State != tickets.StateWorking || got.StewardRetries != 1 {
		t.Fatalf("ticket = %+v", got)
	}
}

// A pipeline whose first steps are a spec and a person's approval names the
// step PR Steward resumes from, so the conflict goes to that step on the
// pushed branch, not back to the analyst and the gate.
func TestAConflictResumesFromThePipelinesStewardStep(t *testing.T) {
	e := newEngine(t)
	e.Log = &bytes.Buffer{}
	e.Factory.Presets["default"] = factory.Preset{Name: "default", StewardFrom: "sync", Steps: []protocol.Step{
		{Name: "checkout", Run: "checkout.sh", TimeoutMillis: 1000},
		{Name: "spec", Run: "spec.sh"},
		{Name: "approve", Gate: &protocol.Gate{Message: "Approve?"}},
		{Name: "develop", Run: "develop.sh"},
		{Name: "sync", Run: "sync.sh"},
		{Name: "publish", Run: "publish.sh"},
	}}
	setGitea(e, func(f *Forge) { f.AutoMerge = true; f.StewardRetries = 2 })
	withPR(e)
	pull := &fakePull{
		pr:     ship.PullRequest{Number: 42, URL: "https://gitea.test/owner/repo/pulls/42", State: "OPEN", MergeStateStatus: "DIRTY", HeadRefOid: "sha1"},
		checks: []ship.Check{{Name: "test", Bucket: "pending"}},
	}
	e.PullRequests = func(string, string, int) ship.PullRequestHost { return pull }
	ticket := newTicket(t, e, "api")
	run := assignRun(t, e)
	conflict := protocol.MergeConflict{Number: 42, URL: "https://gitea.test/owner/repo/pulls/42", Head: "sha1"}
	completion := succeed(protocol.OutcomePRReady, ship.ConflictSummary(conflict))
	completion.MergeConflict = &conflict
	if err := e.Complete(t.Context(), run.RunID, completion); err != nil {
		t.Fatal(err)
	}
	if got := ticketOf(t, e, ticket.ID); got.State != tickets.StateWorking || got.StewardRetries != 1 {
		t.Fatalf("ticket = %+v", got)
	}
	next := assignRun(t, e)
	if next.ResumeFromStep != "sync" || next.Checkpoint != nil || next.Branch != ticket.Branch() {
		t.Fatalf("steward run = resume %q checkpoint %+v branch %q, want sync on the pushed branch", next.ResumeFromStep, next.Checkpoint, next.Branch)
	}
}

// A person can rerun a job whose pull request is open from the pipeline's
// steward step, though its last run failed before it, as a steward run would.
func TestRerunFromTheStewardStepNeedsNoCheckpoint(t *testing.T) {
	e := newEngine(t)
	e.Factory.Presets["default"] = factory.Preset{Name: "default", StewardFrom: "sync", Steps: []protocol.Step{
		{Name: "checkout", Run: "checkout.sh", TimeoutMillis: 1000},
		{Name: "spec", Run: "spec.sh"},
		{Name: "sync", Run: "sync.sh"},
	}}
	ticket := newTicket(t, e, "api")
	run := assignRun(t, e)
	if err := e.Complete(t.Context(), run.RunID, protocol.Completion{State: tickets.RunFailed, Error: "step spec: exit 1", FailedStep: "spec"}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store.RerunFromStewardStep(t.Context(), ticket.ID, "alice", "sync"); err != nil {
		t.Fatal(err)
	}
	next := assignRun(t, e)
	if next.ResumeFromStep != "sync" || next.Checkpoint != nil {
		t.Fatalf("rerun = resume %q checkpoint %+v", next.ResumeFromStep, next.Checkpoint)
	}
}
