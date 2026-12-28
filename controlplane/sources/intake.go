package sources

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

const maxRequestIDBytes = 200

// ErrInvalidRequest means the caller must change the request to succeed.
var ErrInvalidRequest = errors.New("invalid request")

// AssignRequest names an issue, or carries the ticket's text.
type AssignRequest struct {
	RequestID   string `json:"request_id"`
	Repo        string `json:"repo"`
	BaseBranch  string `json:"base_branch,omitempty"`
	Pipeline    string `json:"pipeline,omitempty"`
	Preset      string `json:"preset,omitempty"`
	IssueNumber int    `json:"issue_number,omitempty"`
	Title       string `json:"title,omitempty"`
	Body        string `json:"body,omitempty"`
}

// Intake is the one way the Assign box, the run API and schedules create tickets.
type Intake struct {
	// Clients reach each code host, to read an issue a job is started from.
	Clients       map[forge.Kind]forge.Host
	Store         *tickets.Store
	DefaultPreset string
	// Repositories are the repositories listed in config.yaml, on every code
	// host.
	Repositories []string
	// Presets looks up a preset by name.
	Presets func(name string) (factory.Preset, bool)
	mu      sync.RWMutex
	// forges says which code host each repository in Repositories lives on,
	// by lower-case name. A repository it does not name is on Gitea.
	forges map[string]forge.Kind
}

// Repository is a connected repository and the code host it lives on.
type Repository struct {
	Name  string     `json:"name"`
	Forge forge.Kind `json:"forge"`
}

// Update replaces the reloadable intake settings atomically.
func (i *Intake) Update(defaultPreset string, repositories []string, presets func(name string) (factory.Preset, bool)) {
	i.mu.Lock()
	i.DefaultPreset = defaultPreset
	i.Repositories = slices.Clone(repositories)
	i.Presets = presets
	i.mu.Unlock()
}

// SetForges says which code host each repository in config.yaml lives on.
func (i *Intake) SetForges(forges map[string]forge.Kind) {
	clean := make(map[string]forge.Kind, len(forges))
	for name, kind := range forges {
		clean[strings.ToLower(name)] = kind
	}
	i.mu.Lock()
	i.forges = clean
	i.mu.Unlock()
}

// configForge is the code host of a repository listed in config.yaml.
func (i *Intake) configForge(repository string) forge.Kind {
	i.mu.RLock()
	defer i.mu.RUnlock()
	if kind, ok := i.forges[strings.ToLower(repository)]; ok {
		return kind
	}
	return forge.DefaultKind
}

// client is the client for a code host.
func (i *Intake) client(kind forge.Kind) (forge.Host, error) {
	if client := i.Clients[kind]; client != nil {
		return client, nil
	}
	return nil, fmt.Errorf("%s is not set up in config.yaml", kind.Name())
}

// ConfigRepositories returns a copy of the repositories listed in config.yaml.
func (i *Intake) ConfigRepositories() []string {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return slices.Clone(i.Repositories)
}

func (i *Intake) presetConfig() (string, func(name string) (factory.Preset, bool)) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	return i.DefaultPreset, i.Presets
}

func invalid(format string, arguments ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidRequest, fmt.Sprintf(format, arguments...))
}

func issueText(issue forge.Issue, author, request string) string {
	return fmt.Sprintf("%s\n\n%s\n\nRequest from %s:\n%s", issue.Title, issue.Body, author, request)
}

// repository finds a connected repository by name, in any case: one listed in
// config.yaml, or one added in the web app. It returns the name as listed and
// the code host it lives on.
func (i *Intake) repository(ctx context.Context, name string) (Repository, bool, error) {
	repositories, err := i.ConnectedRepositories(ctx)
	if err != nil {
		return Repository{}, false, err
	}
	for _, repository := range repositories {
		if strings.EqualFold(repository.Name, name) {
			return repository, true, nil
		}
	}
	return Repository{}, false, nil
}

// Connected lists the repositories M-Factory works on: the ones in
// config.yaml, then the ones added in the web app.
func (i *Intake) Connected(ctx context.Context) ([]string, error) {
	repositories, err := i.ConnectedRepositories(ctx)
	if err != nil {
		return nil, err
	}
	names := make([]string, len(repositories))
	for index, repository := range repositories {
		names[index] = repository.Name
	}
	return names, nil
}

// ConnectedRepositories lists the repositories M-Factory works on, with the
// code host of each: the ones in config.yaml, then the ones added in the web
// app.
func (i *Intake) ConnectedRepositories(ctx context.Context) ([]Repository, error) {
	var repositories []Repository
	for _, name := range i.ConfigRepositories() {
		repositories = append(repositories, Repository{Name: name, Forge: i.configForge(name)})
	}
	projects, err := i.Store.Projects(ctx)
	if err != nil {
		return nil, err
	}
	for _, project := range projects {
		if slices.ContainsFunc(repositories, func(listed Repository) bool { return strings.EqualFold(listed.Name, project.Repo) }) {
			continue
		}
		kind, err := forge.ParseKind(project.Forge)
		if err != nil {
			kind = forge.DefaultKind
		}
		repositories = append(repositories, Repository{Name: project.Repo, Forge: kind})
	}
	return repositories, nil
}

// Assign returns the ticket for a request. A repeated request ID, or an issue
// that already has an active ticket, returns the existing one. The bool reports
// whether this call created it.
func (i *Intake) Assign(ctx context.Context, request AssignRequest, by string) (tickets.Ticket, bool, error) {
	if request.RequestID == "" || len(request.RequestID) > maxRequestIDBytes {
		return tickets.Ticket{}, false, invalid("request_id is required and at most %d bytes", maxRequestIDBytes)
	}
	if err := protocol.ValidateBaseBranch(request.BaseBranch); err != nil {
		return tickets.Ticket{}, false, invalid("%v", err)
	}
	connectedRepository, connected, err := i.repository(ctx, request.Repo)
	if err != nil {
		return tickets.Ticket{}, false, err
	}
	if !connected {
		return tickets.Ticket{}, false, invalid("repository %q is not connected", request.Repo)
	}
	repository := connectedRepository.Name
	hasText := strings.TrimSpace(request.Title) != "" && strings.TrimSpace(request.Body) != ""
	if request.IssueNumber < 0 || (request.IssueNumber > 0) == hasText {
		return tickets.Ticket{}, false, invalid("send either issue_number, or both title and body")
	}
	key := "api:" + request.RequestID
	pipeline, err := ResolvePipelineAlias(request.Pipeline, request.Preset)
	if err != nil {
		return tickets.Ticket{}, false, invalid("%v", err)
	}
	defaultPreset, presets := i.presetConfig()
	selected := pipeline
	if selected == "" {
		selected = defaultPreset
	}
	var resolvedVars map[string]string
	if pipeline != "" {
		if presets == nil {
			return tickets.Ticket{}, false, invalid("pipeline %q does not exist", selected)
		}
		preset, ok := presets(selected)
		if !ok {
			return tickets.Ticket{}, false, invalid("pipeline %q does not exist", selected)
		}
		if !preset.AllowsJobs() {
			return tickets.Ticket{}, false, invalid("pipeline %q is not for jobs", selected)
		}
		if resolvedVars, err = preset.ResolveVars(nil); err != nil {
			return tickets.Ticket{}, false, invalid("%v", err)
		}
	} else if presets != nil {
		if preset, ok := presets(selected); ok {
			if !preset.AllowsJobs() {
				return tickets.Ticket{}, false, invalid("pipeline %q is not for jobs", selected)
			}
			if resolvedVars, err = preset.ResolveVars(nil); err != nil {
				return tickets.Ticket{}, false, invalid("%v", err)
			}
		}
	}
	ticket := tickets.NewTicket{Source: "api", Origin: tickets.OriginAPI, Forge: string(connectedRepository.Forge), Repo: repository, BaseBranch: request.BaseBranch, Title: request.Title, Body: request.Body, Agent: selected, Vars: resolvedVars, CreatedBy: by, SourceKey: key}
	if request.IssueNumber > 0 {
		if existing, found, err := i.existing(ctx, key, repository, request.IssueNumber); err != nil || found {
			return existing, false, err
		}
		client, err := i.client(connectedRepository.Forge)
		if err != nil {
			return tickets.Ticket{}, false, err
		}
		issue, err := client.Issue(ctx, repository, request.IssueNumber)
		if forge.IsNotFound(err) {
			return tickets.Ticket{}, false, invalid("%s has no issue %d", repository, request.IssueNumber)
		}
		if err != nil {
			return tickets.Ticket{}, false, err
		}
		if issue.IsPR() {
			return tickets.Ticket{}, false, invalid("%d is a pull request, not an issue", request.IssueNumber)
		}
		ticket.IssueNumber, ticket.Title = request.IssueNumber, issue.Title
		ticket.SourceURL = client.IssueURL(repository, request.IssueNumber)
		ticket.Body = issueText(issue, by, "Work on this issue.")
	}
	return i.Store.CreateTicket(ctx, ticket)
}

// existing finds a ticket before reading the code host, so a retry costs no
// call to it.
func (i *Intake) existing(ctx context.Context, key, repository string, issue int) (tickets.Ticket, bool, error) {
	ticket, err := i.Store.TicketBySourceKey(ctx, key)
	if err == nil {
		return ticket, true, nil
	}
	if !errors.Is(err, tickets.ErrNotFound) {
		return tickets.Ticket{}, false, err
	}
	ticket, err = i.Store.ActiveTicketFor(ctx, repository, issue)
	if errors.Is(err, tickets.ErrNotFound) {
		return tickets.Ticket{}, false, nil
	}
	return ticket, err == nil, err
}
