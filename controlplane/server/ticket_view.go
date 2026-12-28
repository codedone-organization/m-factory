package server

import (
	"time"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
)

// ticketView is a job as the web app's REST API (/api/v1/tickets) shows it.
// It is the API's contract, kept apart from the stored tickets.Ticket so a
// column added to the database does not reach clients unless it is added
// here. ticket_view_test.go pins its JSON.
type ticketView struct {
	ID                string            `json:"id"`
	Intake            string            `json:"intake"`
	Source            string            `json:"source"`
	SourceURL         string            `json:"source_url,omitempty"`
	Forge             string            `json:"forge"`
	Repo              string            `json:"repo"`
	BaseBranch        string            `json:"base_branch,omitempty"`
	IssueNumber       int               `json:"issue_number,omitempty"`
	Title             string            `json:"title"`
	State             tickets.State     `json:"state"`
	Agent             string            `json:"agent"`
	Harness           string            `json:"harness,omitempty"`
	Model             string            `json:"model,omitempty"`
	RunsOn            []string          `json:"runs_on,omitempty"`
	Vars              map[string]string `json:"vars,omitempty"`
	PRNumber          int               `json:"pr_number,omitempty"`
	CreatedBy         string            `json:"created_by"`
	HumanCommits      *int              `json:"human_commits,omitempty"`
	MergedAt          *time.Time        `json:"merged_at,omitempty"`
	PRState           string            `json:"pr_state,omitempty"`
	PRStateAt         *time.Time        `json:"pr_state_at,omitempty"`
	MergeGateDecision string            `json:"merge_gate_decision,omitempty"`
	MergeGateRisk     string            `json:"merge_gate_risk,omitempty"`
	MergeGateReason   string            `json:"merge_gate_reason,omitempty"`
	StewardRetries    int               `json:"steward_retries,omitempty"`
	CreatedAt         time.Time         `json:"created_at"`
	UpdatedAt         time.Time         `json:"updated_at"`
	// Shipping lets the web app tell a pull request that waits for CI to
	// auto-merge from one held for review.
	Shipping       string        `json:"shipping,omitempty"`
	Gate           *tickets.Gate `json:"gate,omitempty"`
	ParentTicketID string        `json:"parent_ticket_id,omitempty"`
	MergeSHA       string        `json:"merge_sha,omitempty"`
	Tags           []tickets.Tag `json:"tags,omitempty"`
}

func newTicketView(ticket tickets.Ticket) ticketView {
	return ticketView{
		ID:                ticket.ID,
		Intake:            ticket.Source,
		Source:            ticket.Origin,
		SourceURL:         ticket.SourceURL,
		Forge:             ticket.Forge,
		Repo:              ticket.Repo,
		BaseBranch:        ticket.BaseBranch,
		IssueNumber:       ticket.IssueNumber,
		Title:             ticket.Title,
		State:             ticket.State,
		Agent:             ticket.Agent,
		Harness:           ticket.Harness,
		Model:             ticket.Model,
		RunsOn:            ticket.RunsOn,
		Vars:              ticket.Vars,
		PRNumber:          ticket.PRNumber,
		CreatedBy:         ticket.CreatedBy,
		HumanCommits:      ticket.HumanCommits,
		MergedAt:          ticket.MergedAt,
		PRState:           ticket.PRState,
		PRStateAt:         ticket.PRStateAt,
		MergeGateDecision: ticket.MergeGateDecision,
		MergeGateRisk:     ticket.MergeGateRisk,
		MergeGateReason:   ticket.MergeGateReason,
		StewardRetries:    ticket.StewardRetries,
		CreatedAt:         ticket.CreatedAt,
		UpdatedAt:         ticket.UpdatedAt,
		Shipping:          ticket.Shipping,
		Gate:              ticket.Gate,
		ParentTicketID:    ticket.ParentTicketID,
		MergeSHA:          ticket.MergeSHA,
		Tags:              ticket.Tags,
	}
}

// ticketPageView is a page of jobs on /api/v1/tickets.
type ticketPageView struct {
	Tickets          []ticketView         `json:"tickets"`
	Total            int                  `json:"total"`
	Limit            int                  `json:"limit"`
	Offset           int                  `json:"offset"`
	HasMore          bool                 `json:"has_more"`
	DoneTotal        *int                 `json:"done_total,omitempty"`
	DoneLimit        *int                 `json:"done_limit,omitempty"`
	Counts           tickets.TicketCounts `json:"counts"`
	Sources          []string             `json:"sources"`
	ArchiveAfterDays int                  `json:"archive_after_days,omitempty"`
}

func newTicketPageView(page tickets.TicketPage, archiveAfterDays int) ticketPageView {
	var views []ticketView
	if page.Tickets != nil {
		views = make([]ticketView, len(page.Tickets))
		for i, ticket := range page.Tickets {
			views[i] = newTicketView(ticket)
		}
	}
	return ticketPageView{
		Tickets:          views,
		Total:            page.Total,
		Limit:            page.Limit,
		Offset:           page.Offset,
		HasMore:          page.HasMore,
		DoneTotal:        page.DoneTotal,
		DoneLimit:        page.DoneLimit,
		Counts:           page.Counts,
		Sources:          page.Sources,
		ArchiveAfterDays: archiveAfterDays,
	}
}
