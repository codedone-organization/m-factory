package server

import (
	"maps"
	"net/http"
	"strings"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/internal/jobs"
	"github.com/codedone-organization/m-factory/controlplane/sources"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
)

// job is what the run API returns. It hides the ticket model behind it.
type job struct {
	ID string `json:"id"`
	// Key is the key the job was started with. A job from another source shows
	// that source's key.
	Key string `json:"key"`
	// Source is where the job came from: web, api, schedule, or a tracker
	// such as gitea_issues. SourceURL links to the original issue or message.
	Source     string            `json:"source"`
	SourceURL  string            `json:"source_url,omitempty"`
	Pipeline   string            `json:"pipeline"`
	Preset     string            `json:"preset"`
	BaseBranch string            `json:"base_branch,omitempty"`
	Harness    string            `json:"harness,omitempty"`
	Model      string            `json:"model,omitempty"`
	Vars       map[string]string `json:"vars"`
	RunsOn     []string          `json:"runs_on,omitempty"`
	Title      string            `json:"title"`
	State      string            `json:"state"`
	// Gate holds the active approval gate while waiting, or the most recent
	// gate decision metadata once decided.
	Gate     *tickets.Gate `json:"gate,omitempty"`
	ParentID string        `json:"parent_id,omitempty"`
	Children []jobs.Child  `json:"children,omitempty"`
	PRNumber int           `json:"pr_number,omitempty"`
	// PRState is open, merged or closed, once the job has a pull request.
	PRState string `json:"pr_state,omitempty"`
	// MergeGateDecision, MergeGateRisk and MergeGateReason are the merge
	// gate's judgment, once the merge-gate step ran.
	MergeGateDecision string `json:"merge_gate_decision,omitempty"`
	MergeGateRisk     string `json:"merge_gate_risk,omitempty"`
	MergeGateReason   string `json:"merge_gate_reason,omitempty"`
	// CurrentStep is the preset step a running job is on, or empty.
	CurrentStep string `json:"current_step"`
	// Tokens and CostUSD add up what the job's ended runs reported. CostUSD is
	// null until a run reports a cost.
	Tokens    int64     `json:"tokens"`
	CostUSD   *float64  `json:"cost_usd"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (s *Server) buildJob(summary jobs.Summary) job {
	ticket := summary.Ticket
	key := summary.Key
	if ticket.Source == "run" {
		key = strings.TrimPrefix(key, "run:")
	}
	vars := make(map[string]string, len(ticket.Vars)+1)
	maps.Copy(vars, ticket.Vars)
	vars["repo"] = ticket.Repo
	usage := jobs.SumUsage(summary.Runs)
	return job{
		ID:                ticket.ID,
		Key:               key,
		Source:            ticket.Origin,
		SourceURL:         ticket.SourceURL,
		Pipeline:          ticket.Agent,
		Preset:            ticket.Agent,
		BaseBranch:        ticket.BaseBranch,
		Harness:           ticket.Harness,
		Model:             ticket.Model,
		Vars:              vars,
		RunsOn:            s.jobs.RunsOn(ticket),
		Title:             ticket.Title,
		State:             jobs.State(ticket, summary.Runs),
		CurrentStep:       summary.CurrentStep,
		Gate:              ticket.Gate,
		ParentID:          ticket.ParentTicketID,
		PRNumber:          ticket.PRNumber,
		PRState:           ticket.PRState,
		MergeGateDecision: ticket.MergeGateDecision,
		MergeGateRisk:     ticket.MergeGateRisk,
		MergeGateReason:   ticket.MergeGateReason,
		Tokens:            usage.Tokens,
		CostUSD:           usage.CostUSD,
		CreatedBy:         ticket.CreatedBy,
		CreatedAt:         ticket.CreatedAt,
		UpdatedAt:         ticket.UpdatedAt,
	}
}

// writeJob renders a job as the Run API shows it.
func (s *Server) writeJob(w http.ResponseWriter, r *http.Request, status int, ticket tickets.Ticket) {
	summary, err := s.jobs.Summary(r.Context(), ticket)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	writeJSON(w, status, s.buildJob(summary))
}

func (s *Server) runJob(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request sources.RunRequest
	if !decodeJSON(w, r, maxRequestBytes, &request) {
		return
	}
	request.Origin = requestOrigin(r)
	ticket, created, err := s.jobs.Run(r.Context(), request, tokenName)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
		s.auditSucceeded(r, tokenName, "job.started", ticket.ID)
	}
	s.writeJob(w, r, status, ticket)
}

// requestOrigin is web for a request signed in with the web app's session
// cookie, and api for one that sends its token in the Authorization header.
func requestOrigin(r *http.Request) string {
	if hasBearerHeader(r) {
		return tickets.OriginAPI
	}
	return tickets.OriginWeb
}

func (s *Server) listJobs(w http.ResponseWriter, r *http.Request, _ string) {
	query := r.URL.Query()
	summaries, err := s.jobs.ListAll(r.Context(), tickets.TicketFilter{Repo: query.Get("repo"), Source: query.Get("source")})
	if err != nil {
		writeTicketError(w, err)
		return
	}
	views := make([]job, 0, len(summaries))
	for _, summary := range summaries {
		views = append(views, s.buildJob(summary))
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": views})
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request, _ string) {
	ctx := r.Context()
	ticket, err := s.jobs.Get(ctx, r.PathValue("id"))
	if err != nil {
		writeTicketError(w, err)
		return
	}
	summary, err := s.jobs.Summary(ctx, ticket)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	view := s.buildJob(summary)
	if view.Children, err = s.jobs.Children(ctx, ticket.ID, jobs.State); err != nil {
		writeTicketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}
