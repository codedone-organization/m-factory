package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/internal/jobs"
	"github.com/codedone-organization/m-factory/controlplane/sources"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
)

// writeTicketError maps an error of a job command or query to its status.
func writeTicketError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, sources.ErrInvalidRequest), errors.Is(err, jobs.ErrInvalid), errors.Is(err, tickets.ErrNoCheckpoint), errors.Is(err, tickets.ErrInvalidResumeStep), errors.Is(err, tickets.ErrInvalidAnswers), errors.Is(err, tickets.ErrEmptyPrompt), errors.Is(err, tickets.ErrInvalidTag):
		writeError(w, http.StatusBadRequest, err)
	case errors.Is(err, tickets.ErrNotFound):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, tickets.ErrTicketEnded), errors.Is(err, tickets.ErrStillWorking), errors.Is(err, tickets.ErrNotWaiting), errors.Is(err, tickets.ErrGateChanged), errors.Is(err, tickets.ErrNotNew), errors.Is(err, tickets.ErrNotFinished), errors.Is(err, tickets.ErrNotStarted), errors.Is(err, tickets.ErrNoGateQuestions), errors.Is(err, jobs.ErrGateUnresumable):
		writeError(w, http.StatusConflict, err)
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
}

// auditSucceeded records that the caller did action to target.
func (s *Server) auditSucceeded(r *http.Request, tokenName, action, target string) {
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, action, actorID, actorName, target, "succeeded")
}

// jobWriter renders a job a command changed: the REST API shows the ticket
// (writeTicket) and the Run API the job (writeJob). Each command serves both.
type jobWriter func(w http.ResponseWriter, r *http.Request, status int, ticket tickets.Ticket)

func (s *Server) writeTicket(w http.ResponseWriter, _ *http.Request, status int, ticket tickets.Ticket) {
	writeJSON(w, status, newTicketView(ticket))
}

func (s *Server) createTicket(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request sources.AssignRequest
	if !decodeJSON(w, r, maxRequestBytes, &request) {
		return
	}
	ticket, created, err := s.jobs.Create(r.Context(), request, tokenName)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
		s.auditSucceeded(r, tokenName, "job.started", ticket.ID)
	}
	s.writeTicket(w, r, status, ticket)
}

func (s *Server) listTickets(w http.ResponseWriter, r *http.Request, _ string) {
	query := r.URL.Query()
	filter := tickets.TicketFilter{
		Repo:   query.Get("repo"),
		Source: query.Get("source"),
		Tag:    strings.TrimSpace(query.Get("tag")),
		Search: strings.TrimSpace(query.Get("q")),
	}
	if rawState := strings.TrimSpace(query.Get("state")); rawState != "" {
		for _, part := range strings.Split(rawState, ",") {
			if state := strings.TrimSpace(part); state != "" {
				filter.States = append(filter.States, state)
			}
		}
	}
	if sortBy := strings.TrimSpace(query.Get("sort")); sortBy != "" {
		if sortBy != "created" && sortBy != "updated" {
			writeError(w, http.StatusBadRequest, errors.New("sort must be created or updated"))
			return
		}
		filter.Sort = sortBy
	}

	view := strings.TrimSpace(query.Get("view"))
	if view != "" && view != "board" && view != "list" {
		writeError(w, http.StatusBadRequest, errors.New("view must be board or list"))
		return
	}

	// Finished jobs older than server.archive_after_days leave the board for
	// the archive. The list shows both unless it asks for one side.
	archiveAfter := s.state().config.Server.ArchiveAfter()
	filter.ArchiveBefore = time.Now().Add(-archiveAfter)
	switch archive := strings.TrimSpace(query.Get("archive")); {
	case view == "board" || archive == tickets.ArchiveExclude:
		filter.Archive = tickets.ArchiveExclude
	case archive == tickets.ArchiveOnly:
		filter.Archive = tickets.ArchiveOnly
	case archive != "":
		writeError(w, http.StatusBadRequest, errors.New("archive must be only or exclude"))
		return
	}
	archiveAfterDays := int(archiveAfter / (24 * time.Hour))

	var page tickets.TicketPage
	var err error
	if view == "board" {
		doneLimit := tickets.DefaultBoardDoneLimit
		if raw := strings.TrimSpace(query.Get("done_limit")); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 1 || parsed > tickets.MaxTicketLimit {
				writeError(w, http.StatusBadRequest, fmt.Errorf("done_limit must be a whole number from 1 to %d", tickets.MaxTicketLimit))
				return
			}
			doneLimit = parsed
		}
		page, err = s.jobs.Board(r.Context(), filter, doneLimit)
	} else {
		if raw := strings.TrimSpace(query.Get("limit")); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 1 || parsed > tickets.MaxTicketLimit {
				writeError(w, http.StatusBadRequest, fmt.Errorf("limit must be a whole number from 1 to %d", tickets.MaxTicketLimit))
				return
			}
			filter.Limit = parsed
		}
		if raw := strings.TrimSpace(query.Get("offset")); raw != "" {
			parsed, err := strconv.Atoi(raw)
			if err != nil || parsed < 0 {
				writeError(w, http.StatusBadRequest, errors.New("offset must be a non-negative whole number"))
				return
			}
			filter.Offset = parsed
		}
		page, err = s.jobs.List(r.Context(), filter)
	}
	if err != nil {
		writeTicketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, newTicketPageView(page, archiveAfterDays))
}

func (s *Server) getTicket(w http.ResponseWriter, r *http.Request, _ string) {
	detail, err := s.jobs.Detail(r.Context(), r.PathValue("id"), time.Now().Add(-s.state().config.Server.ArchiveAfter()))
	if err != nil {
		writeTicketError(w, err)
		return
	}
	ticket := detail.Ticket
	body := map[string]any{"ticket": newTicketView(ticket), "entries": detail.Entries, "runs": detail.Runs, "figures": detail.Figures, "steps": detail.Planned, "archived": detail.Archived}
	// Only the specification documents, not arbitrary checkpoint files.
	if len(detail.Specification) > 0 {
		body["specification"] = detail.Specification
	}
	if ticket.ParentTicketID != "" {
		body["parent_id"] = ticket.ParentTicketID
	}
	// The step a waiting gate can send its work back to, for answers and rework.
	if detail.GateAnswerStep != "" {
		body["gate_answer_step"] = detail.GateAnswerStep
	}
	if len(detail.Children) > 0 {
		body["children"] = detail.Children
	}
	if len(detail.RunsOn) > 0 {
		body["runs_on"] = detail.RunsOn
	}
	if runs := detail.Runs; len(runs) > 0 && runs[len(runs)-1].Status == tickets.RunQueued {
		runners, _, err := s.store.Fleet(r.Context())
		if err != nil {
			writeTicketError(w, err)
			return
		}
		// waiting_for names the harnesses and waiting_for_labels names the
		// runs_on labels no online runner has, which keep the queued run from
		// starting.
		missingH, missingL := waitingForFrom(detail.Factory, s.onlineRunners(runners), ticket.Agent, ticket.Harness, ticket.Model, ticket.RunsOn)
		if len(missingH) > 0 {
			body["waiting_for"] = missingH
		}
		if len(missingL) > 0 {
			body["waiting_for_labels"] = missingL
		}
	}
	writeJSON(w, http.StatusOK, body)
}

// The commands below serve both the REST API and the Run API, which differ
// only in how they render the job: see jobWriter.

// startJob starts a new job by hand, so a runner takes it.
func (s *Server) startJob(write jobWriter) authenticatedHandler {
	return func(w http.ResponseWriter, r *http.Request, tokenName string) {
		_, by := s.actorInfo(r, tokenName)
		if by == "" {
			by = tokenName
		}
		ticket, err := s.jobs.Start(r.Context(), r.PathValue("id"), by)
		if err != nil {
			writeTicketError(w, err)
			return
		}
		s.auditSucceeded(r, tokenName, "job.started", ticket.ID)
		write(w, r, http.StatusOK, ticket)
	}
}

// editJob changes a new job's prompt, which is only allowed before it starts.
func (s *Server) editJob(write jobWriter) authenticatedHandler {
	return func(w http.ResponseWriter, r *http.Request, tokenName string) {
		var request struct {
			Prompt string `json:"prompt"`
		}
		if !decodeJSON(w, r, maxRequestBytes, &request) {
			return
		}
		ticket, err := s.jobs.Edit(r.Context(), r.PathValue("id"), request.Prompt)
		if err != nil {
			writeTicketError(w, err)
			return
		}
		s.auditSucceeded(r, tokenName, "job.edited", ticket.ID)
		write(w, r, http.StatusOK, ticket)
	}
}

func (s *Server) cancelJob(write jobWriter) authenticatedHandler {
	return func(w http.ResponseWriter, r *http.Request, tokenName string) {
		ticket, err := s.jobs.Cancel(r.Context(), r.PathValue("id"), tokenName)
		if err != nil {
			writeTicketError(w, err)
			return
		}
		s.auditSucceeded(r, tokenName, "job.cancelled", ticket.ID)
		write(w, r, http.StatusOK, ticket)
	}
}

// rerunJob starts a new attempt of an ended job, from {"from_step"} if the
// request names one.
func (s *Server) rerunJob(write jobWriter) authenticatedHandler {
	return func(w http.ResponseWriter, r *http.Request, tokenName string) {
		var request struct {
			FromStep string `json:"from_step"`
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
			err := json.NewDecoder(r.Body).Decode(&request)
			if err != nil && !errors.Is(err, io.EOF) {
				writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
				return
			}
		}
		ticket, err := s.jobs.Rerun(r.Context(), r.PathValue("id"), tokenName, request.FromStep)
		if err != nil {
			writeTicketError(w, err)
			return
		}
		s.auditSucceeded(r, tokenName, "job.rerun", ticket.ID)
		write(w, r, http.StatusOK, ticket)
	}
}

// decodeGateReason reads the optional {"reason"} of an approval or denial.
func decodeGateReason(w http.ResponseWriter, r *http.Request) (string, bool) {
	if r.Body == nil {
		return "", true
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return "", false
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return "", true
	}
	if !hasBearerHeader(r) {
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, errors.New("Content-Type must be application/json"))
			return "", false
		}
	}
	var request struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return "", false
	}
	return request.Reason, true
}

func (s *Server) approveJob(write jobWriter) authenticatedHandler {
	return func(w http.ResponseWriter, r *http.Request, tokenName string) {
		reason, ok := decodeGateReason(w, r)
		if !ok {
			return
		}
		ticket, err := s.jobs.Approve(r.Context(), r.PathValue("id"), tokenName, reason)
		if err != nil {
			writeTicketError(w, err)
			return
		}
		s.auditSucceeded(r, tokenName, "gate.approved", ticket.ID)
		write(w, r, http.StatusOK, ticket)
	}
}

func (s *Server) denyJob(write jobWriter) authenticatedHandler {
	return func(w http.ResponseWriter, r *http.Request, tokenName string) {
		reason, ok := decodeGateReason(w, r)
		if !ok {
			return
		}
		ticket, err := s.jobs.Deny(r.Context(), r.PathValue("id"), tokenName, reason)
		if err != nil {
			writeTicketError(w, err)
			return
		}
		s.auditSucceeded(r, tokenName, "gate.denied", ticket.ID)
		write(w, r, http.StatusOK, ticket)
	}
}

// answerJob answers the gate a job waits at with the request's
// {"answers": [{"id", "answer"}], "comment"}.
func (s *Server) answerJob(write jobWriter) authenticatedHandler {
	return func(w http.ResponseWriter, r *http.Request, tokenName string) {
		var request struct {
			Answers []tickets.GateAnswer `json:"answers"`
			// Comment is an optional note kept in the log with the answers.
			Comment string `json:"comment"`
		}
		if !decodeJSON(w, r, maxRequestBytes, &request) {
			return
		}
		ticket, err := s.jobs.Answer(r.Context(), r.PathValue("id"), tokenName, request.Answers, request.Comment)
		if err != nil {
			writeTicketError(w, err)
			return
		}
		s.auditSucceeded(r, tokenName, "gate.answered", ticket.ID)
		write(w, r, http.StatusOK, ticket)
	}
}

// reviseJob sends a job waiting at a gate back for rework with {"notes"}.
func (s *Server) reviseJob(write jobWriter) authenticatedHandler {
	return func(w http.ResponseWriter, r *http.Request, tokenName string) {
		var request struct {
			Notes string `json:"notes"`
		}
		if !decodeJSON(w, r, maxRequestBytes, &request) {
			return
		}
		ticket, err := s.jobs.Revise(r.Context(), r.PathValue("id"), tokenName, request.Notes)
		if err != nil {
			writeTicketError(w, err)
			return
		}
		s.auditSucceeded(r, tokenName, "gate.revised", ticket.ID)
		write(w, r, http.StatusOK, ticket)
	}
}

// archiveTicket puts a finished job in the archive right away.
func (s *Server) archiveTicket(w http.ResponseWriter, r *http.Request, tokenName string) {
	ticket, err := s.jobs.Archive(r.Context(), r.PathValue("id"))
	if err != nil {
		writeTicketError(w, err)
		return
	}
	s.auditSucceeded(r, tokenName, "job.archived", ticket.ID)
	s.writeTicket(w, r, http.StatusOK, ticket)
}

// deleteJob removes a job for good, on both the REST API and the Run API.
func (s *Server) deleteJob(w http.ResponseWriter, r *http.Request, tokenName string) {
	id := r.PathValue("id")
	if err := s.jobs.Delete(r.Context(), id); err != nil {
		writeTicketError(w, err)
		return
	}
	s.auditSucceeded(r, tokenName, "job.deleted", id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listTags(w http.ResponseWriter, r *http.Request, _ string) {
	tags, err := s.store.Tags(r.Context())
	if err != nil {
		writeTicketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tags": tags})
}

// setTicketTags replaces a job's tags, creating tags it names for the first time.
func (s *Server) setTicketTags(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request struct {
		Tags []string `json:"tags"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &request) {
		return
	}
	tags, err := s.jobs.SetTags(r.Context(), r.PathValue("id"), request.Tags)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	s.auditSucceeded(r, tokenName, "job.tagged", r.PathValue("id"))
	writeJSON(w, http.StatusOK, map[string]any{"tags": tags})
}

func (s *Server) runEvents(w http.ResponseWriter, r *http.Request, _ string) {
	id := r.PathValue("id")
	if _, err := s.store.Run(r.Context(), id); err != nil {
		writeTicketError(w, err)
		return
	}
	var after int64
	if value := r.URL.Query().Get("after"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed < 0 {
			writeError(w, http.StatusBadRequest, errors.New("after must be a non-negative number"))
			return
		}
		after = parsed
	}
	page, err := s.store.RunEvents(r.Context(), id, after)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// runPatch downloads the change a run saved as a patch because it could not
// push it, for git am.
func (s *Server) runPatch(w http.ResponseWriter, r *http.Request, _ string) {
	run, err := s.store.Run(r.Context(), r.PathValue("id"))
	if err != nil {
		writeTicketError(w, err)
		return
	}
	body, err := s.store.RunPatch(r.Context(), run.ID)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/x-diff; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+patchName(run.TicketID)+`"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// patchName names a job's patch file after the job, keeping only characters
// that are safe in a header and a file name.
func patchName(ticketID string) string {
	safe := strings.Map(func(r rune) rune {
		if r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, ticketID)
	if safe == "" {
		safe = "change"
	}
	return safe + ".patch"
}

func (s *Server) ledger(w http.ResponseWriter, r *http.Request, _ string) {
	var since time.Time
	if value := r.URL.Query().Get("since"); value != "" {
		parsed, err := time.Parse(time.RFC3339, value)
		if err != nil {
			writeError(w, http.StatusBadRequest, errors.New("since must be an RFC 3339 time"))
			return
		}
		since = parsed
	}
	ledger, err := s.store.Ledger(r.Context(), r.URL.Query().Get("repo"), since)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ledger)
}

// usageDays is how far back the usage charts on Home look.
const usageDays = 14

func (s *Server) usage(w http.ResponseWriter, r *http.Request, _ string) {
	usage, err := s.store.Usage(r.Context(), usageDays)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, usage)
}

// maxStatsDays is the longest window the dashboard can ask for.
const maxStatsDays = 90

func (s *Server) stats(w http.ResponseWriter, r *http.Request, _ string) {
	days := usageDays
	if value := r.URL.Query().Get("days"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > maxStatsDays {
			writeError(w, http.StatusBadRequest, errors.New("days must be a whole number from 1 to 90"))
			return
		}
		days = parsed
	}
	repo := strings.TrimSpace(r.URL.Query().Get("repo"))
	stats, err := s.store.Stats(r.Context(), days, repo)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

// listRepositories lists the connected repositories by name, and in forges
// the code host each one lives on.
func (s *Server) listRepositories(w http.ResponseWriter, r *http.Request, tokenName string) {
	connected, err := s.intake.ConnectedRepositories(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	repositories := make([]string, len(connected))
	forges := make(map[string]string, len(connected))
	preferred := s.state().config.Server.DefaultRepository
	defaultRepository := ""
	for index, repository := range connected {
		repositories[index] = repository.Name
		forges[repository.Name] = string(repository.Forge)
		if preferred != "" && strings.EqualFold(repository.Name, preferred) {
			defaultRepository = repository.Name
		}
	}
	// default is server.default_repository when it is connected, so New job
	// starts there; empty otherwise.
	writeJSON(w, http.StatusOK, map[string]any{"repositories": repositories, "forges": forges, "default": defaultRepository, "name": tokenName})
}
