package engine

import (
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

// reworkPreset is the shape of ai-factory: a spec step, a gate a person
// approves, then a plan step that may find the approved spec unworkable.
func reworkPreset() factory.Preset {
	return factory.Preset{Name: "default", Steps: []protocol.Step{
		{Name: "checkout", Run: "gh repo clone", TimeoutMillis: 1000},
		{Name: "spec", Run: "spec.sh"},
		{Name: "approve", Gate: &protocol.Gate{Message: "Approve?"}},
		{Name: "plan", Run: "plan.sh"},
		{Name: "develop", Run: "develop.sh"},
	}}
}

func failWithRework(t *testing.T, e *Engine, runID, step string) {
	t.Helper()
	if err := e.Complete(t.Context(), runID, protocol.Completion{
		State:      tickets.RunFailed,
		Error:      "step plan: exit 1",
		FailedStep: "plan",
		Checkpoint: &protocol.Checkpoint{FailedStep: "plan", HeadSHA: "abc123", ControlFiles: map[string]string{"requirements.md": "REQ-1"}},
		Rework:     &protocol.Rework{Step: step, Reason: "AC-5 says 59 days, REQ-3 means 60."},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestReworkSendsTheJobBackToTheEarlierStepWithTheReason(t *testing.T) {
	e := newEngine(t)
	e.Factory.Presets["default"] = reworkPreset()
	ticket := newTicket(t, e, "api")
	first := assignRun(t, e)
	failWithRework(t, e, first.RunID, "spec")

	if got := state(t, e, ticket.ID); got != tickets.StateWorking {
		t.Fatalf("state = %s, want working", got)
	}
	next := assignRun(t, e)
	if next.ResumeFromStep != "spec" || next.Checkpoint == nil || next.Checkpoint.ControlFiles["requirements.md"] != "REQ-1" {
		t.Fatalf("next run = resume %q checkpoint %+v, want spec with the plan step's checkpoint", next.ResumeFromStep, next.Checkpoint)
	}
	if !strings.Contains(next.Prompt, "AC-5 says 59 days, REQ-3 means 60.") || !strings.Contains(next.Prompt, "back to step spec") {
		t.Fatalf("the reason must reach the next run's prompt:\n%s", next.Prompt)
	}
	touches, err := e.Store.ReworksSinceHuman(t.Context(), ticket.ID)
	if err != nil || touches != 1 {
		t.Fatalf("reworks = %d, err = %v", touches, err)
	}
}

func TestReworkStopsAfterTheLimitAndTheJobFails(t *testing.T) {
	e := newEngine(t)
	e.Factory.Presets["default"] = reworkPreset()
	ticket := newTicket(t, e, "api")
	run := assignRun(t, e)
	for i := 0; i < MaxReworks; i++ {
		failWithRework(t, e, run.RunID, "spec")
		if got := state(t, e, ticket.ID); got != tickets.StateWorking {
			t.Fatalf("rework %d: state = %s, want working", i+1, got)
		}
		run = assignRun(t, e)
	}
	failWithRework(t, e, run.RunID, "spec")
	if got := state(t, e, ticket.ID); got != tickets.StateFailed {
		t.Fatalf("state = %s, want failed once the reworks are used", got)
	}
	// A person writing to the job gives it its reworks back.
	if _, err := e.Store.RerunFromStep(t.Context(), ticket.ID, "alice", "spec"); err != nil {
		t.Fatal(err)
	}
	run = assignRun(t, e)
	failWithRework(t, e, run.RunID, "spec")
	if got := state(t, e, ticket.ID); got != tickets.StateWorking {
		t.Fatalf("after a person's rerun: state = %s, want working", got)
	}
}

func TestReworkToAStepThatCannotRedoWorkFailsTheJob(t *testing.T) {
	for _, step := range []string{"checkout", "approve", "plan", "develop", "missing", ""} {
		t.Run(step, func(t *testing.T) {
			e := newEngine(t)
			e.Factory.Presets["default"] = reworkPreset()
			ticket := newTicket(t, e, "api")
			run := assignRun(t, e)
			failWithRework(t, e, run.RunID, step)
			if got := state(t, e, ticket.ID); got != tickets.StateFailed {
				t.Fatalf("rework to %q: state = %s, want failed", step, got)
			}
		})
	}
}

func TestReworkWithoutACheckpointFailsTheJob(t *testing.T) {
	e := newEngine(t)
	e.Factory.Presets["default"] = reworkPreset()
	ticket := newTicket(t, e, "api")
	run := assignRun(t, e)
	if err := e.Complete(t.Context(), run.RunID, protocol.Completion{
		State: tickets.RunFailed, Error: "step plan: exit 1", FailedStep: "plan",
		Rework: &protocol.Rework{Step: "spec", Reason: "contradiction"},
	}); err != nil {
		t.Fatal(err)
	}
	if got := state(t, e, ticket.ID); got != tickets.StateFailed {
		t.Fatalf("state = %s, want failed", got)
	}
}
