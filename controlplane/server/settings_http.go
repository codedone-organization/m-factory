package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/forge"
)

// The Settings pages show how M-Factory is configured. config.yaml and the
// factory files stay the source of truth, so every route here reads, except
// managing tokens. A token's plaintext is only returned once, when it is
// created or regenerated; listing never returns a secret.

// ForgeSettings is one code host on the settings pages: where it is, the two
// accounts M-Factory uses there, whether issues polling is on, and what each
// of its repositories lets the control plane do.
type ForgeSettings struct {
	// Forge is gitea or github, and Name how pages call it.
	Forge forge.Kind `json:"forge"`
	Name  string     `json:"name"`
	// Configured is whether config.yaml sets the host up. The rest is empty
	// when it does not.
	Configured bool `json:"configured"`
	// URL is the section's url.
	URL string `json:"url"`
	// Handle is the section's handle, the runner account steps push and open
	// pull requests as.
	Handle string `json:"handle"`
	// TokenEnv names the variable that holds the host's token on the control
	// plane and on runners: GITEA_TOKEN or GITHUB_TOKEN.
	TokenEnv string `json:"token_env"`
	// Merger is the account the control plane's token belongs to, which
	// merges pull requests.
	Merger *MergerView `json:"merger"`
	// Version is the Gitea version, when Gitea answered. GitHub reports none.
	Version        string `json:"version,omitempty"`
	AutoMerge      bool   `json:"auto_merge"`
	StewardRetries int    `json:"steward_retries"`
	// SingleAccount is the section's single_account: one account opens and
	// merges pull requests, and runs skip the branch protection check.
	SingleAccount bool `json:"single_account"`
	// Issues is the host's issues polling: gitea_issues on Gitea, always off on GitHub.
	Issues IssuesSettings `json:"issues"`
	// GiteaIssues is Issues on Gitea, under the name the Gitea page reads.
	GiteaIssues *IssuesSettings `json:"gitea_issues,omitempty"`
	// Repositories says, for each connected repository on this host, how its
	// default branch is protected.
	Repositories []RepositoryAccess `json:"repositories"`
	Docs         string             `json:"docs"`
}

// GiteaSettings is the Gitea page.
type GiteaSettings = ForgeSettings

// MergerView is the control plane's account on a code host.
type MergerView struct {
	Login string `json:"login,omitempty"`
	// Error says why M-Factory cannot sign in to the host, if it can't.
	Error string `json:"error,omitempty"`
}

// IssuesSettings is a code host's issues polling configuration on the
// settings pages. Tokens are never exposed.
type IssuesSettings struct {
	Enabled         bool     `json:"enabled"`
	Label           string   `json:"label,omitempty"`
	InProgressLabel string   `json:"in_progress_label,omitempty"`
	AllowedUsers    []string `json:"allowed_users"`
	Repositories    []string `json:"repositories"`
	Pipeline        string   `json:"pipeline,omitempty"`
	Preset          string   `json:"preset,omitempty"`
	PollSeconds     int64    `json:"poll_seconds,omitempty"`
	MaxJobsPerHour  int      `json:"max_jobs_per_hour,omitempty"`
	Docs            string   `json:"docs"`
}

// RepositoryAccess is one project's default branch and what is wrong with it.
type RepositoryAccess struct {
	Repo string `json:"repo"`
	// Forge is the code host the repository lives on.
	Forge         forge.Kind `json:"forge"`
	DefaultBranch string     `json:"default_branch,omitempty"`
	Protected     bool       `json:"protected"`
	// CanMerge is whether the control plane's account may merge into the
	// default branch.
	CanMerge bool `json:"can_merge"`
	Admin    bool `json:"admin"`
	// Warnings say what could go wrong, such as the control plane's account
	// being able to get around branch protection.
	Warnings []string `json:"warnings"`
	// Problem says why jobs cannot work on the repository, if they can't.
	Problem string `json:"problem,omitempty"`
}

func watchedGiteaIssueRepos(cfg config.Config) []string {
	if len(cfg.GiteaIssues.Repositories) > 0 {
		return slices.Clone(cfg.GiteaIssues.Repositories)
	}
	return slices.Clone(cfg.Gitea.Repositories)
}

// forgeDocs is the guide to setting a code host up.
func forgeDocs(kind forge.Kind) string {
	return docs + string(kind) + ".md"
}

func (s *Server) giteaSettings(w http.ResponseWriter, r *http.Request, _ string) {
	settings, err := s.forgeSettings(r.Context(), forge.Gitea, refreshRequested(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

func (s *Server) githubSettings(w http.ResponseWriter, r *http.Request, _ string) {
	settings, err := s.forgeSettings(r.Context(), forge.GitHub, refreshRequested(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

// listForgeSettings is every code host, set up or not, Gitea first.
func (s *Server) listForgeSettings(w http.ResponseWriter, r *http.Request, _ string) {
	refresh := refreshRequested(r)
	forges := make([]ForgeSettings, len(forge.Kinds))
	for index, kind := range forge.Kinds {
		settings, err := s.forgeSettings(r.Context(), kind, refresh)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		forges[index] = settings
	}
	writeJSON(w, http.StatusOK, map[string]any{"forges": forges})
}

func (s *Server) forgeSettings(ctx context.Context, kind forge.Kind, refresh bool) (ForgeSettings, error) {
	st := s.state()
	section := st.config.ForgeSettings(kind)
	settings := ForgeSettings{
		Forge:        kind,
		Name:         kind.Name(),
		Configured:   section.Configured(),
		TokenEnv:     kind.TokenEnv(),
		Merger:       &MergerView{},
		Issues:       s.issuesSettings(st, kind),
		Repositories: []RepositoryAccess{},
		Docs:         forgeDocs(kind),
	}
	if kind == forge.Gitea {
		issues := settings.Issues
		settings.GiteaIssues = &issues
	}
	if !settings.Configured {
		settings.Merger.Error = fmt.Sprintf("%s is not set up: add a %s: section to config.yaml.", kind.Name(), kind)
		return settings, nil
	}
	settings.URL, settings.Handle = section.URL, section.Handle
	settings.AutoMerge, settings.StewardRetries = section.AutoMerges(), section.StewardRetryLimit()
	settings.SingleAccount = section.SingleAccount
	if err := section.CheckCredentials(); err != nil {
		settings.Merger.Error = err.Error()
	} else if merger, err := s.mergerAccount(ctx, kind, refresh); err != nil {
		settings.Merger.Error = "M-Factory cannot sign in to " + kind.Name() + ": " + err.Error()
	} else {
		settings.Merger.Login = merger.Login
		if client, err := s.client(kind); err == nil {
			if version, err := client.Version(ctx); err == nil {
				settings.Version = version
			}
		}
	}
	projects, err := s.projects(ctx, nil, refresh)
	if err != nil {
		return settings, err
	}
	projects = slices.DeleteFunc(projects, func(project ProjectView) bool { return project.Forge != kind })
	settings.Repositories = make([]RepositoryAccess, len(projects))
	var wait sync.WaitGroup
	for index, project := range projects {
		wait.Go(func() {
			settings.Repositories[index] = s.repositoryAccess(ctx, kind, project.Repo, settings.Merger.Login, refresh)
		})
	}
	wait.Wait()
	return settings, nil
}

// issuesSettings is a code host's issues polling, as its settings page shows
// it. GitHub issues never start jobs, so GitHub gets the empty settings and no
// setup link.
func (s *Server) issuesSettings(st serverState, kind forge.Kind) IssuesSettings {
	issues := IssuesSettings{
		AllowedUsers: []string{},
		Repositories: []string{},
	}
	if kind != forge.Gitea {
		return issues
	}
	issues.Docs = docs + "gitea-issues.md#set-it-up"
	if st.giteaIssues == nil {
		return issues
	}
	giteaIssues := st.config.GiteaIssues
	issues.Enabled = true
	issues.Label = giteaIssues.EffectiveLabel()
	issues.InProgressLabel = giteaIssues.InProgressLabel
	issues.AllowedUsers = append(issues.AllowedUsers, giteaIssues.AllowedUsers...)
	issues.Repositories = append(issues.Repositories, watchedGiteaIssueRepos(st.config)...)
	pipeline := giteaIssues.EffectivePipeline()
	if pipeline == "" {
		pipeline = st.config.Server.EffectiveDefaultPipeline()
	}
	issues.Pipeline = pipeline
	issues.Preset = pipeline
	issues.PollSeconds = int64(giteaIssues.PollInterval() / time.Second)
	issues.MaxJobsPerHour = giteaIssues.EffectiveMaxJobsPerHour()
	return issues
}

// repositoryAccess asks a code host about one repository and says what to
// watch for.
func (s *Server) repositoryAccess(ctx context.Context, kind forge.Kind, repository, merger string, refresh bool) RepositoryAccess {
	view := RepositoryAccess{Repo: repository, Forge: kind, Warnings: []string{}}
	if merger == "" {
		view.Problem = "M-Factory cannot sign in to " + kind.Name() + ", so it cannot check this repository."
		return view
	}
	access, err := s.repoAccess(ctx, kind, repository, refresh)
	if err != nil {
		view.Problem = "M-Factory could not read this repository from " + kind.Name() + ": " + err.Error()
		return view
	}
	view.DefaultBranch, view.Protected, view.CanMerge, view.Admin = access.DefaultBranch, access.Protected, access.CanMerge, access.Admin
	if problem := accessProblem(access, merger); problem != "" {
		if s.state().config.ForgeSettings(kind).SingleAccount {
			view.Warnings = append(view.Warnings, singleAccountWarning(problem))
		} else {
			view.Problem = problem + "."
		}
	}
	if access.Admin {
		view.Warnings = append(view.Warnings, kind.AdminWarning(merger))
	}
	return view
}

// TokenView is one API token, without the token itself.
type TokenView struct {
	Name       string     `json:"name"`
	Role       string     `json:"role"`
	Scope      string     `json:"scope,omitempty"`
	Prefix     string     `json:"prefix,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	// Current is true for the token that made this request.
	Current bool `json:"current,omitempty"`
}

// CreatedToken is returned once when a token is created or regenerated.
type CreatedToken struct {
	Token  string      `json:"token"`
	Name   string      `json:"name"`
	Role   string      `json:"role"`
	Scope  string      `json:"scope,omitempty"`
	Prefix string      `json:"prefix"`
	Tokens []TokenView `json:"tokens"`
}

// roleName is how a page names a role. A token from before roles can act as
// a person and as a runner.
func roleName(role string) string {
	if role == tickets.RoleAll {
		return "all"
	}
	return role
}

func (s *Server) tokenViews(ctx context.Context, tokenName string) ([]TokenView, error) {
	tokens, err := s.store.ListTokens(ctx)
	if err != nil {
		return nil, err
	}
	views := make([]TokenView, 0, len(tokens))
	for _, token := range tokens {
		views = append(views, TokenView{
			Name:       token.Name,
			Role:       roleName(token.Role),
			Scope:      token.Scope,
			Prefix:     token.Prefix,
			CreatedAt:  token.CreatedAt,
			LastUsedAt: token.LastUsedAt,
			RevokedAt:  token.RevokedAt,
			Current:    token.RevokedAt == nil && token.Name == tokenName,
		})
	}
	return views, nil
}

func (s *Server) currentTokenName(r *http.Request, fallback string) string {
	if p, ok := principalFromRequest(r); ok {
		if p.Kind == "token" {
			return p.Name
		}
		return ""
	}
	return fallback
}

func (s *Server) listTokens(w http.ResponseWriter, r *http.Request, tokenName string) {
	views, err := s.tokenViews(r.Context(), s.currentTokenName(r, tokenName))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": views})
}

func (s *Server) createToken(w http.ResponseWriter, r *http.Request, tokenName string) {
	var request struct {
		Name  string `json:"name"`
		Role  string `json:"role"`
		Scope string `json:"scope"`
	}
	if !decodeJSON(w, r, maxRequestBytes, &request) {
		return
	}
	name := strings.TrimSpace(request.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, errors.New("token name is required"))
		return
	}
	if strings.Contains(name, "/") {
		writeError(w, http.StatusBadRequest, errors.New("token name cannot contain /"))
		return
	}
	if request.Role != tickets.RoleOperator && request.Role != tickets.RoleRunner {
		writeError(w, http.StatusBadRequest, errors.New("token role must be operator or runner"))
		return
	}
	scope := strings.TrimSpace(request.Scope)
	if scope != tickets.ScopeAll && scope != tickets.ScopeRead && scope != tickets.ScopeRun {
		writeError(w, http.StatusBadRequest, errors.New("token scope must be read or run"))
		return
	}
	if scope != tickets.ScopeAll && request.Role != tickets.RoleOperator {
		writeError(w, http.StatusBadRequest, errors.New("runner tokens cannot have a scope"))
		return
	}
	token, err := s.store.CreateScopedToken(r.Context(), name, request.Role, scope)
	if errors.Is(err, tickets.ErrTokenExists) {
		writeError(w, http.StatusConflict, err)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	fmt.Fprintf(s.log, "m-factory: %s created %s token %q from the web app\n", tokenName, request.Role, name)
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "token.created", actorID, actorName, name, "succeeded")
	views, err := s.tokenViews(r.Context(), s.currentTokenName(r, tokenName))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var prefix string
	for _, view := range views {
		if view.Name == name && view.RevokedAt == nil {
			prefix = view.Prefix
			break
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, CreatedToken{
		Token:  token,
		Name:   name,
		Role:   roleName(request.Role),
		Scope:  scope,
		Prefix: prefix,
		Tokens: views,
	})
}

func (s *Server) regenerateToken(w http.ResponseWriter, r *http.Request, tokenName string) {
	name := r.PathValue("name")
	token, newTokenID, err := s.store.RegenerateTokenWithID(r.Context(), name)
	if errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusNotFound, fmt.Errorf("no active token is named %q", name))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	fmt.Fprintf(s.log, "m-factory: %s regenerated token %q from the web app\n", tokenName, name)
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "token.regenerated", actorID, actorName, name, "succeeded")
	if p, ok := principalFromRequest(r); ok && p.Kind == "token" && p.ViaCookie && p.Name == name {
		cfg := s.state().config
		secret, _, err := s.store.CreateTokenSession(r.Context(), newTokenID, r.UserAgent(), clientIP(r, cfg.Server.TrustedProxyHops))
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		s.setSessionCookie(w, r, secret, sessionMaxAge)
	}
	views, err := s.tokenViews(r.Context(), s.currentTokenName(r, tokenName))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var role, scope, prefix string
	for _, view := range views {
		if view.Name == name && view.RevokedAt == nil {
			role = view.Role
			scope = view.Scope
			prefix = view.Prefix
			break
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, CreatedToken{
		Token:  token,
		Name:   name,
		Role:   role,
		Scope:  scope,
		Prefix: prefix,
		Tokens: views,
	})
}

func (s *Server) revokeToken(w http.ResponseWriter, r *http.Request, tokenName string) {
	name := r.PathValue("name")
	err := s.store.RevokeToken(r.Context(), name)
	if errors.Is(err, tickets.ErrNotFound) {
		writeError(w, http.StatusNotFound, fmt.Errorf("no active token is named %q", name))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	fmt.Fprintf(s.log, "m-factory: %s revoked token %q from the web app\n", tokenName, name)
	actorID, actorName := s.actorInfo(r, tokenName)
	s.audit(r, "token.revoked", actorID, actorName, name, "succeeded")
	if p, ok := principalFromRequest(r); ok && p.Kind == "token" && p.Name == name {
		// The workspace token that authenticated this request is gone, so its
		// sign-in ends here. OAuth sessions (p.Kind == "user") are never touched.
		s.setSessionCookie(w, r, "", -time.Second)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.listTokens(w, r, tokenName)
}

// AgentUse is one pipeline step that runs an agent, with the effective harness
// and model for that step after any pipeline or step overrides.
type AgentUse struct {
	Pipeline string `json:"pipeline"`
	Preset   string `json:"preset"`
	Step     string `json:"step"`
	Harness  string `json:"harness"`
	Model    string `json:"model,omitempty"`
}

// AgentView is one agent file: its front matter (harness, model, optional
// command), its prompt body, where it is defined, and the pipelines and steps
// that run it.
type AgentView struct {
	Name      string     `json:"name"`
	Source    string     `json:"source,omitempty"`
	Harness   string     `json:"harness"`
	Model     string     `json:"model,omitempty"`
	Command   string     `json:"command,omitempty"`
	Prompt    string     `json:"prompt"`
	Pipelines []string   `json:"pipelines"`
	Presets   []string   `json:"presets"`
	Uses      []AgentUse `json:"uses"`
}

func (s *Server) agentViews(st serverState) []AgentView {
	agents := []AgentView{}
	if st.factory == nil {
		return agents
	}
	usedBy := map[string][]string{}
	usesBy := map[string][]AgentUse{}
	for _, preset := range st.presets {
		for _, step := range preset.Steps {
			for _, agent := range step.Agents {
				if !slices.Contains(usedBy[agent.Name], preset.Name) {
					usedBy[agent.Name] = append(usedBy[agent.Name], preset.Name)
				}
				use := AgentUse{Pipeline: preset.Name, Preset: preset.Name, Step: step.Name, Harness: agent.Harness, Model: agent.Model}
				if !slices.Contains(usesBy[agent.Name], use) {
					usesBy[agent.Name] = append(usesBy[agent.Name], use)
				}
			}
		}
	}
	for name, agent := range st.factory.Agents {
		agents = append(agents, AgentView{
			Name:      name,
			Source:    "factory/agents/" + name + ".md",
			Harness:   agent.Harness,
			Model:     agent.Model,
			Command:   agent.Program,
			Prompt:    agent.Prompt,
			Pipelines: append([]string{}, usedBy[name]...),
			Presets:   append([]string{}, usedBy[name]...),
			Uses:      append([]AgentUse{}, usesBy[name]...),
		})
	}
	sort.Slice(agents, func(a, b int) bool { return agents[a].Name < agents[b].Name })
	return agents
}

func (s *Server) listAgents(w http.ResponseWriter, _ *http.Request, _ string) {
	writeJSON(w, http.StatusOK, map[string]any{"agents": s.agentViews(s.state())})
}

// FactoryEditLocations reports where each part of the loaded factory is edited.
type FactoryEditLocations struct {
	Pipelines       string `json:"pipelines"`
	Agents          string `json:"agents"`
	Scripts         string `json:"scripts"`
	Automations     string `json:"automations"`
	DefaultPipeline string `json:"default_pipeline"`
}

// FactoryAutomationView is one automation linked to a pipeline in the read-only
// Factory view.
type FactoryAutomationView struct {
	Name       string            `json:"name"`
	Pipeline   string            `json:"pipeline"`
	Preset     string            `json:"preset"`
	Repo       string            `json:"repo"`
	BaseBranch string            `json:"base_branch,omitempty"`
	Schedule   string            `json:"schedule,omitempty"`
	Timezone   string            `json:"timezone,omitempty"`
	Harness    string            `json:"harness,omitempty"`
	Model      string            `json:"model,omitempty"`
	RunsOn     []string          `json:"runs_on,omitempty"`
	Vars       map[string]string `json:"vars,omitempty"`
	Source     string            `json:"source"`
	Location   string            `json:"location,omitempty"`
	Editable   bool              `json:"editable"`
}

// FactoryView is the read-only snapshot of the currently loaded factory:
// identity, layout, edit locations, effective pipelines and steps, agents,
// linked automations, and any outdated shipped files.
type FactoryView struct {
	Layout        string `json:"layout"`
	SchemaVersion string `json:"schema_version,omitempty"`
	Name          string `json:"name,omitempty"`
	Description   string `json:"description,omitempty"`
	// Language is the language the factory's agents write in, from
	// factory.yaml: ru (the default) or en.
	Language        string                  `json:"language"`
	DefaultPipeline string                  `json:"default_pipeline"`
	EditLocations   FactoryEditLocations    `json:"edit_locations"`
	Pipelines       []presetView            `json:"pipelines"`
	Agents          []AgentView             `json:"agents"`
	Automations     []FactoryAutomationView `json:"automations"`
}

func factoryEditLocations(loaded *factory.Factory) FactoryEditLocations {
	locations := FactoryEditLocations{
		Pipelines:       "factory/pipelines/",
		Agents:          "factory/agents/",
		Scripts:         "factory/scripts/",
		Automations:     "factory/automations/",
		DefaultPipeline: "config.yaml",
	}
	if loaded == nil {
		return locations
	}
	switch loaded.EffectiveLayout() {
	case factory.LayoutConsolidated:
		locations.Pipelines = "factory/" + factory.FactoryFileName
	case factory.LayoutDirectory:
		var hasPipelines, hasPresets bool
		for name := range loaded.Presets {
			src := loaded.PipelineSource(name)
			if strings.HasPrefix(src, "pipelines/") {
				hasPipelines = true
			} else if strings.HasPrefix(src, "presets/") {
				hasPresets = true
			}
		}
		switch {
		case hasPipelines && hasPresets:
			locations.Pipelines = "factory/pipelines/ and factory/presets/"
		case hasPresets:
			locations.Pipelines = "factory/presets/"
		default:
			locations.Pipelines = "factory/pipelines/"
		}
	}
	return locations
}

func (s *Server) factoryAutomations(ctx context.Context, st serverState) ([]FactoryAutomationView, error) {
	seen := map[string]bool{}
	views := []FactoryAutomationView{}
	if st.factory != nil {
		for _, a := range st.factory.Automations {
			seen[a.Name] = true
			var schedule, timezone string
			if a.Cron != nil {
				schedule = a.Cron.Expression()
				timezone = a.Cron.Timezone()
			}
			views = append(views, FactoryAutomationView{
				Name:       a.Name,
				Pipeline:   a.Preset,
				Preset:     a.Preset,
				Repo:       a.Repo,
				BaseBranch: a.BaseBranch,
				Schedule:   schedule,
				Timezone:   timezone,
				Harness:    a.Harness,
				Model:      a.Model,
				RunsOn:     slices.Clone(a.RunsOn),
				Vars:       maps.Clone(a.Vars),
				Source:     "file",
				Location:   "factory/automations/" + a.Name + ".md",
				Editable:   false,
			})
		}
	}
	if s.store != nil {
		stored, err := s.store.Automations(ctx)
		if err != nil {
			return nil, err
		}
		for _, a := range stored {
			if seen[a.Name] {
				continue
			}
			schedule := strings.TrimSpace(a.Schedule)
			timezone := strings.TrimSpace(a.Timezone)
			if schedule != "" && timezone == "" {
				timezone = "UTC"
			}
			views = append(views, FactoryAutomationView{
				Name:       a.Name,
				Pipeline:   a.Preset,
				Preset:     a.Preset,
				Repo:       a.Repo,
				BaseBranch: a.BaseBranch,
				Schedule:   schedule,
				Timezone:   timezone,
				Harness:    a.Harness,
				Model:      a.Model,
				RunsOn:     slices.Clone(a.RunsOn),
				Vars:       maps.Clone(a.Vars),
				Source:     "app",
				Editable:   true,
			})
		}
	}
	sort.Slice(views, func(a, b int) bool { return views[a].Name < views[b].Name })
	return views, nil
}

func (s *Server) getFactory(w http.ResponseWriter, r *http.Request, _ string) {
	st := s.state()
	automations, err := s.factoryAutomations(r.Context(), st)
	if err != nil {
		writeTicketError(w, err)
		return
	}
	pipelines := st.presets
	if pipelines == nil {
		pipelines = []presetView{}
	}
	view := FactoryView{
		Layout:          st.factory.EffectiveLayout().String(),
		Language:        st.factory.EffectiveLanguage(),
		DefaultPipeline: st.config.Server.EffectiveDefaultPipeline(),
		EditLocations:   factoryEditLocations(st.factory),
		Pipelines:       pipelines,
		Agents:          s.agentViews(st),
		Automations:     automations,
	}
	if st.factory != nil {
		view.SchemaVersion = st.factory.SchemaVersion
		view.Name = st.factory.Name
		view.Description = st.factory.Description
	}
	writeJSON(w, http.StatusOK, view)
}
