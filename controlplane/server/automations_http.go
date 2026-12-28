package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"

	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/internal/triggers"
	"github.com/codedone-organization/m-factory/controlplane/sources"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/configfile"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

func (s *Server) listAutomations(w http.ResponseWriter, r *http.Request, _ string) {
	automations, err := s.schedule.Status(r.Context())
	if err != nil {
		writeTicketError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"automations": automations})
}

type automationRequest struct {
	Name       string            `json:"name"`
	Repo       string            `json:"repo"`
	BaseBranch string            `json:"base_branch,omitempty"`
	Pipeline   string            `json:"pipeline"`
	Preset     string            `json:"preset"`
	Prompt     string            `json:"prompt"`
	Schedule   string            `json:"schedule"`
	Timezone   string            `json:"timezone"`
	Harness    string            `json:"harness"`
	Model      string            `json:"model"`
	RunsOn     []string          `json:"runs_on,omitempty"`
	Vars       map[string]string `json:"vars,omitempty"`
}

func (s *Server) resolveConnectedRepo(r *http.Request, repo string) (string, error) {
	connected, err := s.intake.Connected(r.Context())
	if err != nil {
		return "", err
	}
	for _, candidate := range connected {
		if strings.EqualFold(candidate, repo) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("repository %q is not connected", repo)
}

func (s *Server) validateAutomationInput(r *http.Request, name string, req automationRequest) (tickets.Automation, int, error) {
	name = strings.TrimSpace(name)
	if !factory.ValidName(name) {
		return tickets.Automation{}, http.StatusBadRequest, fmt.Errorf("name must start with a letter or digit and contain only letters, digits, hyphens and underscores")
	}
	repo := strings.TrimSpace(req.Repo)
	if repo == "" {
		return tickets.Automation{}, http.StatusBadRequest, errors.New("repo is required")
	}
	canonicalRepo, err := s.resolveConnectedRepo(r, repo)
	if err != nil {
		return tickets.Automation{}, http.StatusBadRequest, err
	}
	if err := protocol.ValidateBaseBranch(req.BaseBranch); err != nil {
		return tickets.Automation{}, http.StatusBadRequest, err
	}
	preset, err := sources.ResolvePipelineAlias(req.Pipeline, req.Preset)
	if err != nil {
		return tickets.Automation{}, http.StatusBadRequest, err
	}
	if preset == "" {
		return tickets.Automation{}, http.StatusBadRequest, errors.New("pipeline is required")
	}
	loaded := s.state().factory
	if loaded == nil {
		return tickets.Automation{}, http.StatusBadRequest, fmt.Errorf("pipeline %q does not exist", preset)
	}
	loadedPreset, ok := loaded.Preset(preset)
	if !ok {
		return tickets.Automation{}, http.StatusBadRequest, fmt.Errorf("pipeline %q does not exist", preset)
	}
	if !loadedPreset.AllowsAutomations() {
		return tickets.Automation{}, http.StatusBadRequest, fmt.Errorf("pipeline %q is not for automations", preset)
	}
	if _, err := loadedPreset.ResolveVars(req.Vars); err != nil {
		return tickets.Automation{}, http.StatusBadRequest, err
	}
	var vars map[string]string
	if len(req.Vars) > 0 {
		vars = maps.Clone(req.Vars)
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return tickets.Automation{}, http.StatusBadRequest, errors.New("prompt is required")
	}
	harnessName := strings.TrimSpace(req.Harness)
	if err := factory.ValidateHarnessOverride(harnessName); err != nil {
		return tickets.Automation{}, http.StatusBadRequest, err
	}
	model := strings.TrimSpace(req.Model)
	runsOn, err := configfile.NormalizeLabels(req.RunsOn)
	if err != nil {
		return tickets.Automation{}, http.StatusBadRequest, fmt.Errorf("runs_on: %w", err)
	}
	schedule := strings.TrimSpace(req.Schedule)
	timezone := strings.TrimSpace(req.Timezone)
	if schedule != "" {
		if timezone == "" {
			timezone = "UTC"
		}
		if _, err := triggers.ParseCron(schedule, timezone); err != nil {
			return tickets.Automation{}, http.StatusBadRequest, err
		}
	} else if timezone != "" {
		return tickets.Automation{}, http.StatusBadRequest, errors.New("timezone requires schedule")
	}
	return tickets.Automation{
		Name:       name,
		Repo:       canonicalRepo,
		BaseBranch: req.BaseBranch,
		Pipeline:   preset,
		Preset:     preset,
		Prompt:     prompt,
		Schedule:   schedule,
		Timezone:   timezone,
		Harness:    harnessName,
		Model:      model,
		RunsOn:     runsOn,
		Vars:       vars,
	}, http.StatusOK, nil
}

func (s *Server) createAutomation(w http.ResponseWriter, r *http.Request, tokenName string) {
	var req automationRequest
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	automation, status, err := s.validateAutomationInput(r, req.Name, req)
	if err != nil {
		writeError(w, status, err)
		return
	}
	if s.schedule.HasFileAutomation(automation.Name) {
		writeError(w, http.StatusConflict, fmt.Errorf("an automation named %q already exists in factory/automations/", automation.Name))
		return
	}
	automation.CreatedBy = tokenName
	created, err := s.store.CreateAutomation(r.Context(), automation)
	if err != nil {
		if errors.Is(err, tickets.ErrAutomationExists) {
			writeError(w, http.StatusConflict, err)
			return
		}
		writeTicketError(w, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "automation.created", actorID, actorName, created.Name, "succeeded")
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) updateAutomation(w http.ResponseWriter, r *http.Request, tokenName string) {
	name := r.PathValue("name")
	if s.schedule.HasFileAutomation(name) {
		writeError(w, http.StatusConflict, errors.New("automations defined in factory/automations/ cannot be edited here"))
		return
	}
	var req automationRequest
	if !decodeJSON(w, r, maxRequestBytes, &req) {
		return
	}
	automation, status, err := s.validateAutomationInput(r, name, req)
	if err != nil {
		writeError(w, status, err)
		return
	}
	updated, err := s.store.UpdateAutomation(r.Context(), automation)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "automation.updated", actorID, actorName, updated.Name, "succeeded")
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteAutomation(w http.ResponseWriter, r *http.Request, tokenName string) {
	name := r.PathValue("name")
	if s.schedule.HasFileAutomation(name) {
		writeError(w, http.StatusConflict, errors.New("automations defined in factory/automations/ cannot be deleted here"))
		return
	}
	removed, err := s.store.DeleteAutomation(r.Context(), name)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	if !removed {
		writeError(w, http.StatusNotFound, tickets.ErrNotFound)
		return
	}
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "automation.deleted", actorID, actorName, name, "succeeded")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) runAutomation(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request struct {
		Prompt     *string            `json:"prompt"`
		Repo       *string            `json:"repo"`
		BaseBranch *string            `json:"base_branch"`
		Pipeline   *string            `json:"pipeline"`
		Preset     *string            `json:"preset"`
		Harness    *string            `json:"harness"`
		Model      *string            `json:"model"`
		RunsOn     *[]string          `json:"runs_on"`
		Vars       *map[string]string `json:"vars"`
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
		err := json.NewDecoder(r.Body).Decode(&request)
		if err != nil && !errors.Is(err, io.EOF) {
			writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
			return
		}
	}
	var overrides sources.RunOverrides
	if request.Prompt != nil {
		overrides.Prompt = strings.TrimSpace(*request.Prompt)
		if overrides.Prompt == "" {
			writeError(w, http.StatusBadRequest, errors.New("prompt cannot be empty"))
			return
		}
	}
	if request.Repo != nil {
		repo := strings.TrimSpace(*request.Repo)
		if repo == "" {
			writeError(w, http.StatusBadRequest, errors.New("repo cannot be empty"))
			return
		}
		canonicalRepo, err := s.resolveConnectedRepo(r, repo)
		if err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		overrides.Repo = canonicalRepo
	}
	if request.BaseBranch != nil {
		if err := protocol.ValidateBaseBranch(*request.BaseBranch); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		overrides.BaseBranch = *request.BaseBranch
		overrides.OverrideBaseBranch = true
	}
	if request.Pipeline != nil || request.Preset != nil {
		var p, leg string
		if request.Pipeline != nil {
			p = strings.TrimSpace(*request.Pipeline)
		}
		if request.Preset != nil {
			leg = strings.TrimSpace(*request.Preset)
		}
		if request.Pipeline != nil && request.Preset != nil && p != leg {
			writeError(w, http.StatusBadRequest, fmt.Errorf("conflicting pipeline %q and preset %q; specify only pipeline", p, leg))
			return
		}
		preset := p
		if preset == "" {
			preset = leg
		}
		if preset == "" {
			writeError(w, http.StatusBadRequest, errors.New("pipeline cannot be empty"))
			return
		}
		loaded := s.state().factory
		if loaded == nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf("pipeline %q does not exist", preset))
			return
		}
		overridePreset, ok := loaded.Preset(preset)
		if !ok {
			writeError(w, http.StatusBadRequest, fmt.Errorf("pipeline %q does not exist", preset))
			return
		}
		if !overridePreset.AllowsAutomations() {
			writeError(w, http.StatusBadRequest, fmt.Errorf("pipeline %q is not for automations", preset))
			return
		}
		overrides.Preset = preset
	}
	if request.Harness != nil {
		harnessName := strings.TrimSpace(*request.Harness)
		if err := factory.ValidateHarnessOverride(harnessName); err != nil {
			writeError(w, http.StatusBadRequest, err)
			return
		}
		overrides.Harness = harnessName
		overrides.OverrideHarness = true
	}
	if request.Model != nil {
		overrides.Model = strings.TrimSpace(*request.Model)
		overrides.OverrideModel = true
	}
	if request.RunsOn != nil {
		runsOn, err := configfile.NormalizeLabels(*request.RunsOn)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Errorf("runs_on: %w", err))
			return
		}
		overrides.RunsOn = runsOn
		overrides.OverrideRunsOn = true
	}
	if request.Vars != nil {
		overrides.Vars = maps.Clone(*request.Vars)
		overrides.OverrideVars = true
	}
	ticket, created, err := s.jobs.RunAutomation(r.Context(), r.PathValue("name"), tokenName, overrides)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
		actorID, actorName := s.actorInfo(r, tokenName)
		s.audit(r, "job.started", actorID, actorName, ticket.ID, "succeeded")
	}
	writeJSON(w, status, newTicketView(ticket))
}
