package jobs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

// MaxOutputPages is how many pages of run events one Output call reads.
const MaxOutputPages = 64

// OutputRequest asks for the decoded output of a job's run.
type OutputRequest struct {
	ID string
	// RunID is the run to read, or empty for the job's latest run.
	RunID string
	// Step keeps only the output of the step of that name.
	Step string
	// After is the event sequence to read after.
	After int64
	// MaxBytes is the most output to return. The first chunk that does not
	// fit alone is cut to it.
	MaxBytes int
}

// StepOutput is the output of one step.
type StepOutput struct {
	Name   string `json:"name"`
	Output string `json:"output"`
}

// Output is a run's decoded output after a cursor.
type Output struct {
	JobID     string       `json:"job_id"`
	RunID     string       `json:"run_id,omitempty"`
	State     string       `json:"state"`
	RunStatus string       `json:"run_status,omitempty"`
	Cursor    int64        `json:"cursor"`
	HasMore   bool         `json:"has_more"`
	Truncated bool         `json:"truncated,omitempty"`
	Output    string       `json:"output"`
	Steps     []StepOutput `json:"steps,omitempty"`
}

// Output reads the decoded process output of a job's run after a cursor, up
// to a byte budget. Cursor is where to read on from.
func (s *Service) Output(ctx context.Context, request OutputRequest) (Output, error) {
	ticket, err := s.store.Ticket(ctx, request.ID)
	if err != nil {
		return Output{}, err
	}
	runs, err := s.store.Runs(ctx, ticket.ID)
	if err != nil {
		return Output{}, err
	}
	state := DetailedState(ticket, runs)
	if len(runs) == 0 {
		return Output{JobID: ticket.ID, State: state, Cursor: request.After}, nil
	}

	var run *tickets.Run
	if request.RunID != "" {
		for index := range runs {
			if runs[index].ID == request.RunID {
				run = &runs[index]
				break
			}
		}
		if run == nil {
			return Output{}, fmt.Errorf("run %q not found for job %q", request.RunID, ticket.ID)
		}
	} else {
		run = &runs[len(runs)-1]
	}

	currentStep, err := s.store.RunStepAt(ctx, run.ID, request.After)
	if err != nil {
		return Output{}, err
	}

	cursor := request.After
	var combined strings.Builder
	var steps []StepOutput
	var activeStep *StepOutput
	hasMore := false
	truncated := false

	appendText := func(stepName, text string) {
		combined.WriteString(text)
		if stepName == "" {
			return
		}
		if activeStep == nil || activeStep.Name != stepName {
			steps = append(steps, StepOutput{Name: stepName})
			activeStep = &steps[len(steps)-1]
		}
		activeStep.Output += text
	}

	for pageNum := 0; pageNum < MaxOutputPages; pageNum++ {
		page, err := s.store.RunEvents(ctx, run.ID, cursor)
		if err != nil {
			return Output{}, err
		}
		if len(page.Events) == 0 {
			break
		}
		budgetReached := false
		for index, rawEvent := range page.Events {
			var event protocol.RunEvent
			if json.Unmarshal(rawEvent, &event) != nil {
				continue
			}
			if name, ok := tickets.EventStepName(event); ok {
				currentStep = name
				cursor = event.Sequence
				continue
			}
			var chunk string
			switch event.Type {
			case "process.output":
				if event.Encoding == "base64" {
					decoded, err := base64.StdEncoding.DecodeString(event.Data)
					if err == nil {
						chunk = string(decoded)
					}
				}
			case "process.output_truncated":
				if event.Message != "" {
					chunk = "\n[" + event.Message + "]\n"
				}
			}
			if chunk == "" || (request.Step != "" && currentStep != request.Step) {
				cursor = event.Sequence
				continue
			}
			if combined.Len()+len(chunk) > request.MaxBytes {
				if combined.Len() > 0 {
					hasMore = true
					budgetReached = true
					break
				}
				chunk = TruncateUTF8(chunk, request.MaxBytes)
				truncated = true
				appendText(currentStep, chunk)
				cursor = event.Sequence
				if index < len(page.Events)-1 || len(page.Events) == protocol.MaxRunEventBatch {
					hasMore = true
				}
				budgetReached = true
				break
			}
			appendText(currentStep, chunk)
			cursor = event.Sequence
		}
		if budgetReached {
			break
		}
		if len(page.Events) < protocol.MaxRunEventBatch {
			break
		}
		if pageNum == MaxOutputPages-1 {
			hasMore = true
		}
	}

	return Output{
		JobID:     ticket.ID,
		RunID:     run.ID,
		State:     state,
		RunStatus: run.Status,
		Cursor:    cursor,
		HasMore:   hasMore,
		Truncated: truncated,
		Output:    combined.String(),
		Steps:     steps,
	}, nil
}
