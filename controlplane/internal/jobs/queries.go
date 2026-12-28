package jobs

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/engine"
	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
)

// Get returns one job.
func (s *Service) Get(ctx context.Context, id string) (tickets.Ticket, error) {
	return s.store.Ticket(ctx, id)
}

// List lists a page of jobs, with their tags.
func (s *Service) List(ctx context.Context, filter tickets.TicketFilter) (tickets.TicketPage, error) {
	page, err := s.store.ListTicketsPage(ctx, filter)
	if err != nil {
		return tickets.TicketPage{}, err
	}
	return page, s.store.WithTags(ctx, page.Tickets)
}

// Board lists the jobs the board shows, with at most doneLimit finished ones,
// with their tags.
func (s *Service) Board(ctx context.Context, filter tickets.TicketFilter, doneLimit int) (tickets.TicketPage, error) {
	page, err := s.store.ListBoardTickets(ctx, filter, doneLimit)
	if err != nil {
		return tickets.TicketPage{}, err
	}
	return page, s.store.WithTags(ctx, page.Tickets)
}

// ListPullRequests lists up to filter.Limit pull-request-ready jobs that wait
// for CI to auto-merge (waitingForCI) or are held for review (otherwise),
// newest first, and how many match in all. The database cannot tell the two
// apart, so it reads every pull-request-ready job that matches the filter.
func (s *Service) ListPullRequests(ctx context.Context, filter tickets.TicketFilter, waitingForCI bool) (matched []tickets.Ticket, total int, err error) {
	limit := filter.Limit
	filter.States = []string{string(tickets.StatePRReady)}
	filter.Limit = tickets.MaxTicketLimit
	filter.Offset = 0
	for {
		page, err := s.store.ListTicketsPage(ctx, filter)
		if err != nil {
			return nil, 0, err
		}
		for _, ticket := range page.Tickets {
			if IsWaitingForCI(ticket) != waitingForCI {
				continue
			}
			total++
			if len(matched) < limit {
				matched = append(matched, ticket)
			}
		}
		if !page.HasMore || len(page.Tickets) == 0 {
			return matched, total, nil
		}
		filter.Offset += len(page.Tickets)
	}
}

// Summary is a job in a list: its runs, the key it was started with, and
// the step it is on while it runs.
type Summary struct {
	Ticket      tickets.Ticket
	Runs        []tickets.Run
	Key         string
	CurrentStep string
}

// Summarize loads what a list shows of each job.
func (s *Service) Summarize(ctx context.Context, found []tickets.Ticket) ([]Summary, error) {
	ids := make([]string, len(found))
	for i, ticket := range found {
		ids[i] = ticket.ID
	}
	runsByTicket, err := s.store.RunsByTicketIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	keysByTicket, err := s.store.RequestKeysByTicketIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	var runningIDs []string
	for _, ticket := range found {
		if State(ticket, runsByTicket[ticket.ID]) == Running {
			runningIDs = append(runningIDs, ticket.ID)
		}
	}
	stepsByTicket, err := s.store.CurrentStepsByTicketIDs(ctx, runningIDs)
	if err != nil {
		return nil, err
	}
	summaries := make([]Summary, 0, len(found))
	for _, ticket := range found {
		summaries = append(summaries, Summary{
			Ticket:      ticket,
			Runs:        runsByTicket[ticket.ID],
			Key:         keysByTicket[ticket.ID],
			CurrentStep: stepsByTicket[ticket.ID],
		})
	}
	return summaries, nil
}

// ListAll lists every job that matches filter, newest first, with what a
// list shows of each.
func (s *Service) ListAll(ctx context.Context, filter tickets.TicketFilter) ([]Summary, error) {
	found, err := s.store.ListTickets(ctx, filter)
	if err != nil {
		return nil, err
	}
	return s.Summarize(ctx, found)
}

// Summary loads what a list shows of one job.
func (s *Service) Summary(ctx context.Context, ticket tickets.Ticket) (Summary, error) {
	runs, err := s.store.Runs(ctx, ticket.ID)
	if err != nil {
		return Summary{}, err
	}
	key, err := s.store.RequestKey(ctx, ticket.ID)
	if err != nil {
		return Summary{}, err
	}
	summary := Summary{Ticket: ticket, Runs: runs, Key: key}
	if State(ticket, runs) == Running {
		if summary.CurrentStep, err = s.store.CurrentStep(ctx, ticket.ID); err != nil {
			return Summary{}, err
		}
	}
	return summary, nil
}

// StateOf is a job's state as stateOf gives it from the job's runs.
func (s *Service) StateOf(ctx context.Context, ticket tickets.Ticket, stateOf StateFunc) (string, error) {
	runs, err := s.store.Runs(ctx, ticket.ID)
	if err != nil {
		return "", err
	}
	return stateOf(ticket, runs), nil
}

// RunsOn is the runner labels a job needs: its own, or its pipeline's.
func (s *Service) RunsOn(ticket tickets.Ticket) []string {
	return runsOn(s.FactoryFor(ticket), ticket)
}

func runsOn(loaded *factory.Factory, ticket tickets.Ticket) []string {
	if len(ticket.RunsOn) > 0 {
		return ticket.RunsOn
	}
	if loaded == nil {
		return nil
	}
	preset, ok := loaded.Preset(ticket.Agent)
	if !ok {
		return nil
	}
	return engine.EffectiveRunsOn(preset, ticket.RunsOn)
}

// Child is one job a parent job triggered.
type Child struct {
	ID            string `json:"id"`
	Pipeline      string `json:"pipeline"`
	Preset        string `json:"preset"`
	State         string `json:"state"`
	Title         string `json:"title"`
	Runner        string `json:"runner,omitempty"`
	TriggerOrigin string `json:"trigger_origin,omitempty"`
	Summary       string `json:"summary,omitempty"`
	GateStep      string `json:"gate_step,omitempty"`
	GateMessage   string `json:"gate_message,omitempty"`
	Steps         []Step `json:"steps,omitempty"`
}

// childTriggerOrigin is the step of the parent that triggered a child, or
// on_merge.
func childTriggerOrigin(child tickets.Ticket, requestKey string) string {
	if rest, ok := strings.CutPrefix(requestKey, "trigger:"); ok {
		if _, step, ok := strings.Cut(rest, ":"); ok && step != "" {
			return step
		}
	}
	if strings.HasPrefix(requestKey, "on_merge:") || child.MergeSHA != "" {
		return "on_merge"
	}
	return ""
}

// Children lists the jobs a job triggered, with each one's state as stateOf
// gives it.
func (s *Service) Children(ctx context.Context, parentID string, stateOf StateFunc) ([]Child, error) {
	children, err := s.store.ChildTickets(ctx, parentID)
	if err != nil {
		return nil, err
	}
	if len(children) == 0 {
		return nil, nil
	}
	childIDs := make([]string, len(children))
	for i, child := range children {
		childIDs[i] = child.ID
	}
	runsByTicket, err := s.store.RunsByTicketIDs(ctx, childIDs)
	if err != nil {
		return nil, err
	}
	keysByTicket, err := s.store.RequestKeysByTicketIDs(ctx, childIDs)
	if err != nil {
		return nil, err
	}
	var messageIDs []string
	for _, child := range children {
		if child.State == tickets.StateFailed || child.State == tickets.StateCancelled {
			messageIDs = append(messageIDs, child.ID)
		}
	}
	messagesByTicket, err := s.store.LatestMessagesByTicketIDs(ctx, messageIDs)
	if err != nil {
		return nil, err
	}

	views := make([]Child, 0, len(children))
	for _, child := range children {
		runs := runsByTicket[child.ID]
		state := stateOf(child, runs)
		var runnerName, summary, gateStep, gateMessage string
		var started []string
		if len(runs) > 0 {
			latestRun := &runs[len(runs)-1]
			runnerName = latestRun.Runner
			if latestRun.Report != nil {
				summary = strings.TrimSpace(latestRun.Report.Summary)
			}
			if len(latestRun.Stages) == 0 && (latestRun.Status == tickets.RunRunning || latestRun.Status == tickets.RunQueued) {
				if started, err = s.store.RunStartedSteps(ctx, latestRun.ID); err != nil {
					return nil, err
				}
			}
		}
		if summary == "" && (child.State == tickets.StateFailed || child.State == tickets.StateCancelled) {
			summary = strings.TrimSpace(messagesByTicket[child.ID])
		}
		if child.State == tickets.StateWaiting && child.Gate != nil {
			gateStep = child.Gate.Step
			gateMessage = strings.TrimSpace(child.Gate.Message)
		}
		views = append(views, Child{
			ID:            child.ID,
			Pipeline:      child.Agent,
			Preset:        child.Agent,
			State:         state,
			Title:         child.Title,
			Runner:        runnerName,
			TriggerOrigin: childTriggerOrigin(child, keysByTicket[child.ID]),
			Summary:       summary,
			GateStep:      gateStep,
			GateMessage:   gateMessage,
			Steps:         BuildSteps(s.PlannedSteps(child), child, runs, started, state),
		})
	}
	return views, nil
}

// Inspection is a job as MCP's get_job shows it.
type Inspection struct {
	Ticket   tickets.Ticket
	Runs     []tickets.Run
	State    string
	Children []Child
	Steps    []Step
	Usage    Usage
	// LatestMessage is the last thing M-Factory said on the job.
	LatestMessage string
	// LatestAction is the last line the latest run's agent reported.
	LatestAction string
	// CurrentStep is the step a running job is on.
	CurrentStep string
}

// Inspect loads a job with its detailed state, steps, children and usage.
func (s *Service) Inspect(ctx context.Context, ticket tickets.Ticket) (Inspection, error) {
	runs, err := s.store.Runs(ctx, ticket.ID)
	if err != nil {
		return Inspection{}, err
	}
	latestMessage, err := s.store.LatestMessage(ctx, ticket.ID)
	if err != nil {
		return Inspection{}, err
	}
	children, err := s.Children(ctx, ticket.ID, DetailedState)
	if err != nil {
		return Inspection{}, err
	}
	inspection := Inspection{
		Ticket:        ticket,
		Runs:          runs,
		State:         DetailedState(ticket, runs),
		Children:      children,
		Usage:         SumUsage(runs),
		LatestMessage: latestMessage,
	}
	var started []string
	if len(runs) > 0 {
		latestRun := runs[len(runs)-1]
		progress, err := s.store.RunProgress(ctx, latestRun.ID)
		if err != nil {
			return Inspection{}, err
		}
		inspection.LatestAction = progress.Action
		if inspection.State == Running {
			inspection.CurrentStep = progress.Step
		}
		if len(latestRun.Stages) == 0 {
			if started, err = s.store.RunStartedSteps(ctx, latestRun.ID); err != nil {
				return Inspection{}, err
			}
			if inspection.State == Running && inspection.CurrentStep == "" && len(started) > 0 {
				inspection.CurrentStep = started[len(started)-1]
			}
		}
	}
	inspection.Steps = BuildSteps(s.PlannedSteps(ticket), ticket, runs, started, inspection.State)
	return inspection, nil
}

// specificationFiles are the checkpoint files a job's page shows. Other
// checkpoint files stay private.
var specificationFiles = []string{"requirements.md", "acceptance-criteria.md", "spec.md"}

// Detail is a job as the web app's job page shows it.
type Detail struct {
	// Ticket carries its tags.
	Ticket  tickets.Ticket
	Entries []tickets.Entry
	Runs    []tickets.Run
	Figures tickets.Figures
	// Children have their detailed state.
	Children []Child
	// Factory governs the job, and Planned are its pipeline's steps there.
	Factory *factory.Factory
	Planned []PlannedStep
	// Specification holds the specification documents of the latest
	// checkpoint, by file name.
	Specification map[string]string
	// Archived says the job is in the archive: it finished before
	// archiveBefore or someone archived it.
	Archived bool
	// GateAnswerStep is the step the gate a job waits at can send its work
	// back to, for answers and rework, if it can.
	GateAnswerStep string
	RunsOn         []string
}

// Detail loads a job with its log, runs, figures and children.
func (s *Service) Detail(ctx context.Context, id string, archiveBefore time.Time) (Detail, error) {
	ticket, err := s.store.Ticket(ctx, id)
	if err != nil {
		return Detail{}, err
	}
	var detail Detail
	if detail.Entries, err = s.store.Entries(ctx, id); err != nil {
		return Detail{}, err
	}
	if detail.Runs, err = s.store.Runs(ctx, id); err != nil {
		return Detail{}, err
	}
	if detail.Figures, err = s.store.TicketFigures(ctx, id); err != nil {
		return Detail{}, err
	}
	if detail.Children, err = s.Children(ctx, id, DetailedState); err != nil {
		return Detail{}, err
	}
	withTags := []tickets.Ticket{ticket}
	if err := s.store.WithTags(ctx, withTags); err != nil {
		return Detail{}, err
	}
	detail.Ticket = withTags[0]
	detail.Factory = s.FactoryFor(detail.Ticket)
	detail.Planned = PlannedSteps(detail.Factory, ticket.Agent, ticket.Harness, ticket.Model)
	if _, checkpoint, err := s.store.LatestCheckpoint(ctx, id); err == nil {
		for _, name := range specificationFiles {
			if content := checkpoint.ControlFiles[name]; content != "" {
				if detail.Specification == nil {
					detail.Specification = map[string]string{}
				}
				detail.Specification[name] = content
			}
		}
	} else if !errors.Is(err, tickets.ErrNoCheckpoint) {
		return Detail{}, err
	}
	if detail.Archived, err = s.store.IsArchived(ctx, id, archiveBefore); err != nil {
		return Detail{}, err
	}
	if ticket.State == tickets.StateWaiting && ticket.Gate != nil && ticket.Gate.Step != "" {
		if answerStep, err := s.GateAnswerStep(ticket); err == nil {
			detail.GateAnswerStep = answerStep
		}
	}
	detail.RunsOn = runsOn(detail.Factory, detail.Ticket)
	return detail, nil
}
