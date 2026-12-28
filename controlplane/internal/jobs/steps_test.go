package jobs

import (
	"slices"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

func TestBuildStepsApprovedThenCancelledKeepsPostGateStepsSkipped(t *testing.T) {
	preset := []PlannedStep{
		{Name: "plan"},
		{Name: "approve"},
		{Name: "apply"},
	}
	runs := []tickets.Run{
		{
			ID:     "run_1",
			Status: tickets.RunWaiting,
			Stages: []protocol.StageResult{
				{Name: "plan", Kind: "step", State: "succeeded", DurationMillis: 1200},
				{Name: "approve", Kind: "gate", State: protocol.StageWaiting},
				{Name: "apply", Kind: "step", State: protocol.StageSkipped},
			},
		},
	}

	resumingChild := tickets.Ticket{
		State: tickets.StateWorking,
		Gate:  &tickets.Gate{Step: "approve", Decision: tickets.GateDecisionApproved},
	}
	wantResuming := []Step{
		{Name: "plan", State: "succeeded", DurationMillis: 1200},
		{Name: "approve", State: "approved"},
		{Name: "apply", State: "pending"},
	}
	if got := BuildSteps(preset, resumingChild, runs, nil, Queued); !slices.Equal(got, wantResuming) {
		t.Fatalf("resuming child steps = %+v, want %+v", got, wantResuming)
	}

	cancelledChild := tickets.Ticket{
		State: tickets.StateCancelled,
		Gate:  &tickets.Gate{Step: "approve", Decision: tickets.GateDecisionApproved},
	}
	wantCancelled := []Step{
		{Name: "plan", State: "succeeded", DurationMillis: 1200},
		{Name: "approve", State: "approved"},
		{Name: "apply", State: "skipped"},
	}
	if got := BuildSteps(preset, cancelledChild, runs, nil, Cancelled); !slices.Equal(got, wantCancelled) {
		t.Fatalf("cancelled-after-approval child steps = %+v, want %+v", got, wantCancelled)
	}
}

// Every view, the web app's child jobs and MCP's get_job alike, shows a job
// waiting at a gate with the gate waiting and the steps after it still to come.
func TestBuildStepsWaitingAtAGateLeavesLaterStepsPending(t *testing.T) {
	planned := []PlannedStep{{Name: "plan"}, {Name: "approve"}, {Name: "apply"}}
	runs := []tickets.Run{{
		ID:     "run_1",
		Status: tickets.RunWaiting,
		Stages: []protocol.StageResult{
			{Name: "plan", Kind: "step", State: "succeeded"},
			{Name: "approve", Kind: "gate", State: protocol.StageWaiting},
			{Name: "apply", Kind: "step", State: protocol.StageSkipped},
		},
	}}
	waiting := tickets.Ticket{State: tickets.StateWaiting, Gate: &tickets.Gate{Step: "approve"}}
	want := []Step{
		{Name: "plan", State: "succeeded"},
		{Name: "approve", State: protocol.StageWaiting},
		{Name: "apply", State: "pending"},
	}
	if got := BuildSteps(planned, waiting, runs, nil, DetailedState(waiting, runs)); !slices.Equal(got, want) {
		t.Fatalf("steps = %+v, want %+v", got, want)
	}

	// A job with no runs yet shows its whole pipeline pending, and an empty
	// list, not none, when its pipeline is gone.
	if got := BuildSteps(planned, tickets.Ticket{State: tickets.StateNew}, nil, nil, New); len(got) != 3 || got[2] != (Step{Name: "apply", State: "pending"}) {
		t.Fatalf("steps before the first run = %+v", got)
	}
	if got := BuildSteps(nil, tickets.Ticket{State: tickets.StateNew}, nil, nil, New); got == nil || len(got) != 0 {
		t.Fatalf("steps of a gone pipeline = %#v, want an empty list", got)
	}
}

func TestSumUsageAddsTokensAndCostOnlyOnceReported(t *testing.T) {
	tokens, cost := int64(5), 0.25
	if got := SumUsage([]tickets.Run{{}, {Tokens: &tokens}}); got.Tokens != 5 || got.CostUSD != nil {
		t.Fatalf("usage without cost = %+v", got)
	}
	got := SumUsage([]tickets.Run{{Tokens: &tokens, Cost: &cost}, {Tokens: &tokens, Cost: &cost}})
	if got.Tokens != 10 || got.CostUSD == nil || *got.CostUSD != 0.5 {
		t.Fatalf("usage = %+v", got)
	}
}
