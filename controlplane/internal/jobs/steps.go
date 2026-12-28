package jobs

import (
	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

// PlannedStep is one step of a pipeline and the agents it runs, with their
// harness and model.
type PlannedStep struct {
	Name   string           `json:"name"`
	Agents []protocol.Agent `json:"agents"`
}

// Step is one step of a job's current or latest pipeline run and how it
// stands.
type Step struct {
	Name           string `json:"name"`
	State          string `json:"state"`
	DurationMillis int64  `json:"duration_millis,omitempty"`
	Error          string `json:"error,omitempty"`
}

// Usage is what a job's runs reported using, added up. CostUSD is nil until a
// run reports a cost.
type Usage struct {
	Tokens  int64
	CostUSD *float64
}

// SumUsage adds up the tokens and cost a job's runs reported.
func SumUsage(runs []tickets.Run) Usage {
	var usage Usage
	for _, run := range runs {
		if run.Tokens != nil {
			usage.Tokens += *run.Tokens
		}
		if run.Cost != nil {
			total := *run.Cost
			if usage.CostUSD != nil {
				total += *usage.CostUSD
			}
			usage.CostUSD = &total
		}
	}
	return usage
}

// PlannedSteps lists the steps of a pipeline, in order, with the agents each
// runs, so a view can draw a job's pipeline before its first run starts. A
// pipeline that is gone has none.
func PlannedSteps(loaded *factory.Factory, pipeline, harnessName, model string) []PlannedStep {
	if loaded == nil {
		return []PlannedStep{}
	}
	preset, ok := loaded.Preset(pipeline)
	if !ok {
		return []PlannedStep{}
	}
	preset = preset.WithOverride(harnessName, model)
	steps := make([]PlannedStep, 0, len(preset.Steps))
	for _, step := range preset.Steps {
		steps = append(steps, PlannedStep{Name: step.Name, Agents: loaded.StepAgents(preset.EffectiveStep(step))})
	}
	return steps
}

// PlannedSteps lists the steps of the pipeline that governs a job.
func (s *Service) PlannedSteps(ticket tickets.Ticket) []PlannedStep {
	return PlannedSteps(s.FactoryFor(ticket), ticket.Agent, ticket.Harness, ticket.Model)
}

// BuildSteps is how each step of a job's pipeline stands. It merges the
// planned steps with the stages the job's runs recorded once they ended, or
// the steps the latest run started while it goes. Runs that a gate resumed
// are stitched into the run they continue, and a gate's waiting stage shows
// its decision. state is the job's state as the view shows it.
func BuildSteps(planned []PlannedStep, ticket tickets.Ticket, runs []tickets.Run, started []string, state string) []Step {
	if len(runs) == 0 {
		steps := make([]Step, 0, len(planned))
		for _, step := range planned {
			steps = append(steps, Step{Name: step.Name, State: "pending"})
		}
		return steps
	}

	// Stitch gate-resumed runs into the latest logical execution.
	start := len(runs) - 1
	for start > 0 && runs[start].ResumeFromStep != "" && runs[start-1].Status == tickets.RunWaiting {
		start--
	}
	group := runs[start:]

	order := make([]string, 0)
	seen := make(map[string]Step)
	put := func(step Step) {
		if _, ok := seen[step.Name]; !ok {
			order = append(order, step.Name)
		}
		seen[step.Name] = step
	}

	for idx, run := range group {
		isContinuation := idx > 0 && run.ResumeFromStep != ""
		isLast := idx == len(group)-1
		going := run.Status == tickets.RunRunning || run.Status == tickets.RunQueued
		if isContinuation {
			for name, existing := range seen {
				if existing.State == protocol.StageWaiting {
					existing.State = tickets.GateDecisionApproved
					seen[name] = existing
				}
			}
		}

		if len(run.Stages) > 0 {
			for _, stage := range run.Stages {
				if isContinuation {
					if stage.Name == "checkout" && seen["checkout"].State == "succeeded" {
						continue
					}
					if stage.State == protocol.StageSkipped && stage.Outcome == protocol.StageOutcomeResumed {
						continue
					}
					if stage.State == protocol.StageSkipped {
						if prev, ok := seen[stage.Name]; ok && (prev.State == "succeeded" || prev.State == tickets.GateDecisionApproved) {
							continue
						}
					}
				}
				put(Step{
					Name:           stage.Name,
					State:          stage.State,
					DurationMillis: stage.DurationMillis,
					Error:          stage.Error,
				})
			}
		} else if isLast && len(started) > 0 {
			for sIdx, name := range started {
				if isContinuation && name == "checkout" && seen["checkout"].State == "succeeded" {
					continue
				}
				stepState := "unknown"
				if going {
					if sIdx == len(started)-1 {
						stepState = "running"
					} else {
						stepState = "succeeded"
					}
				}
				put(Step{Name: name, State: stepState})
			}
		}

		if isContinuation && isLast && going && len(run.Stages) == 0 {
			for name, existing := range seen {
				if existing.State == protocol.StageSkipped {
					existing.State = "pending"
					seen[name] = existing
				}
			}
		}
	}

	latestRun := group[len(group)-1]
	going := latestRun.Status == tickets.RunRunning || latestRun.Status == tickets.RunQueued
	resumingAfterGate := ticket.State == tickets.StateWorking && ticket.Gate != nil && ticket.Gate.Decision == tickets.GateDecisionApproved

	gateResolved := false
	for _, name := range order {
		existing := seen[name]
		if existing.State == protocol.StageWaiting {
			if ticket.State == tickets.StateWaiting {
				gateResolved = true
				continue
			}
			switch {
			case ticket.Gate != nil && ticket.Gate.Decision == tickets.GateDecisionApproved:
				existing.State = tickets.GateDecisionApproved
				if resumingAfterGate {
					gateResolved = true
				}
			case ticket.Gate != nil && ticket.Gate.Decision == tickets.GateDecisionDenied:
				existing.State = tickets.GateDecisionDenied
			case ticket.Gate != nil && ticket.Gate.Decision == tickets.GateDecisionTimedOut:
				existing.State = tickets.GateDecisionTimedOut
			default:
				existing.State = "cancelled"
			}
			seen[name] = existing
		} else if gateResolved && existing.State == protocol.StageSkipped {
			existing.State = "pending"
			seen[name] = existing
		}
	}

	if state == NeedsReview {
		if mergeStep, ok := seen["merge"]; ok && mergeStep.State == "succeeded" {
			mergeStep.State = "held"
			seen["merge"] = mergeStep
		}
	}

	inPlan := make(map[string]bool, len(planned))
	for _, step := range planned {
		inPlan[step.Name] = true
	}
	allPlanned := true
	for _, name := range order {
		if !inPlan[name] {
			allPlanned = false
			break
		}
	}

	if len(planned) == 0 || (len(order) > 0 && !allPlanned) {
		steps := make([]Step, 0, len(order))
		for _, name := range order {
			steps = append(steps, seen[name])
		}
		return steps
	}

	unreached := protocol.StageSkipped
	if going || ticket.State == tickets.StateWaiting || resumingAfterGate {
		unreached = "pending"
	}
	steps := make([]Step, 0, len(planned))
	for _, step := range planned {
		if existing, ok := seen[step.Name]; ok {
			steps = append(steps, existing)
		} else {
			steps = append(steps, Step{Name: step.Name, State: unreached})
		}
	}
	return steps
}
