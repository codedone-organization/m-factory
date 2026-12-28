// Package controlplane serves the HTTP API and owns the ticket engine.
package server

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/engine"
	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/internal/aichat"
	"github.com/codedone-organization/m-factory/controlplane/internal/jobs"
	"github.com/codedone-organization/m-factory/controlplane/sources"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/controlplane/web"
	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/ship"
)

const (
	maxRequestBytes               = 1 << 20
	httpShutdownTimeout           = 6 * time.Second
	backgroundShutdownTimeout     = 2 * time.Second
	webhookShutdownTimeout        = 2 * time.Second
	httpReadHeaderTimeout         = 5 * time.Second
	httpReadTimeout               = 30 * time.Second
	httpWriteTimeout              = 120 * time.Second
	httpIdleTimeout               = 60 * time.Second
	defaultRetentionPruneInterval = time.Hour
)

// Server is the one control plane of a deployment. It never starts an agent.
type Server struct {
	mu       sync.RWMutex
	reloadMu sync.Mutex
	config   config.Config
	store    *tickets.Store
	engine   *engine.Engine
	// clients reach each code host config.yaml sets up, as the merging
	// account. They change only on restart.
	clients  map[forge.Kind]forge.Host
	intake   *sources.Intake
	schedule *sources.Schedule
	// jobs runs the commands and queries on jobs that the REST API, the Run
	// API and MCP share.
	jobs    *jobs.Service
	version string
	log     io.Writer
	// giteaIssues takes work from Gitea issues, when it is on.
	giteaIssues        *sources.Poller
	giteaIssuesChanged chan struct{}
	now                func() time.Time
	presets            []presetView
	factory            *factory.Factory
	csrf               *http.CrossOriginProtection
	authLimiter        *ipRateLimiter
	auditLog           *auditLogger
	// oauthBase replaces gitea.url for sign-in, in tests.
	oauthBase       string
	oauthHTTPClient *http.Client
	forgeCache      forgeLookupCache
	forgeSem        chan struct{}
	// ai answers the AI page; aiSem bounds how many answers run at once.
	ai                     *aichat.Service
	aiSem                  chan struct{}
	leaderCfg              leaderConfig
	bgWorkers              func(context.Context)
	retentionPruneInterval time.Duration
	webhookShutdownTimeout time.Duration
	// leader is true while this instance holds the leader lease and runs the
	// engine and the other background workers.
	leader atomic.Bool
	// notReady remembers that the last GET /readyz failed, so an outage is
	// logged once rather than on every probe.
	notReady atomic.Bool
}

type serverState struct {
	config      config.Config
	factory     *factory.Factory
	presets     []presetView
	giteaIssues *sources.Poller
}

func (s *Server) state() serverState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return serverState{
		config:      s.config,
		factory:     s.factory,
		presets:     s.presets,
		giteaIssues: s.giteaIssues,
	}
}

func (s *Server) notifyGiteaIssues() {
	if s.giteaIssuesChanged == nil {
		return
	}
	select {
	case s.giteaIssuesChanged <- struct{}{}:
	default:
	}
}

func (s *Server) runPoller(ctx context.Context, current func() *sources.Poller, changed <-chan struct{}) {
	for {
		poller := current()
		if poller == nil {
			select {
			case <-ctx.Done():
				return
			case <-changed:
				continue
			}
		}
		pollCtx, cancelPoll := context.WithCancel(ctx)
		done := make(chan struct{})
		go func() {
			poller.Run(pollCtx)
			close(done)
		}()
		select {
		case <-ctx.Done():
			cancelPoll()
			<-done
			return
		case <-changed:
			cancelPoll()
			<-done
		}
	}
}

func (s *Server) runGiteaIssues(ctx context.Context) {
	s.runPoller(ctx, func() *sources.Poller { return s.state().giteaIssues }, s.giteaIssuesChanged)
}

func New(mFactoryConfig config.Config, store *tickets.Store, loaded *factory.Factory, version string, log io.Writer) (*Server, error) {
	if err := checkForges(mFactoryConfig); err != nil {
		return nil, err
	}
	if err := validateAuthStartup(mFactoryConfig); err != nil {
		return nil, err
	}
	if err := loaded.Validate(mFactoryConfig.Server.EffectiveDefaultPipeline(), mFactoryConfig.Repositories()); err != nil {
		return nil, err
	}
	clients, err := newForgeClients(mFactoryConfig)
	if err != nil {
		return nil, err
	}
	var notifier engine.Notifier
	if mFactoryConfig.Notify.Webhook != "" {
		notifier = engine.NewWebhookNotifier(mFactoryConfig.Notify.Webhook, mFactoryConfig.Server.PublicURL, log)
	}
	intake := &sources.Intake{
		Clients:       clients,
		Store:         store,
		DefaultPreset: mFactoryConfig.Server.EffectiveDefaultPipeline(),
		Repositories:  mFactoryConfig.Repositories(),
		Presets:       loaded.Preset,
	}
	intake.SetForges(repositoryForges(mFactoryConfig))
	lookup := clientLookup(clients)
	ticketEngine := engine.New(engine.Options{
		Store:      store,
		Factory:    loaded,
		RunTimeout: mFactoryConfig.Server.RunDeadline(),
		Forges:     engineForges(mFactoryConfig),
		FindPR:     findPR(lookup),
		ReadPR:     readPR(lookup),
		PullRequests: func(kind, repository string, number int) ship.PullRequestHost {
			return pullRequest{lookup: lookup, kind: kind, repository: repository, number: number}
		},
		Reviews: humanReviews(lookup),
		Post: func(ctx context.Context, kind, repository string, number int, body string) error {
			client, err := lookup(kind)
			if err != nil {
				return err
			}
			return client.PostComment(ctx, repository, number, body)
		},
		Notify: notifier,
		Trigger: func(ctx context.Context, req engine.TriggerRequest) (tickets.Ticket, bool, error) {
			tk, created, err := intake.Trigger(ctx, sources.TriggerRequest{
				Key:            req.Key,
				Preset:         req.Preset,
				Repo:           req.Repo,
				Prompt:         req.Prompt,
				Vars:           req.Vars,
				ParentTicketID: req.ParentTicketID,
				MergeSHA:       req.MergeSHA,
				SourceURL:      req.SourceURL,
				By:             req.By,
			})
			if errors.Is(err, sources.ErrInvalidRequest) {
				return tk, created, fmt.Errorf("%w: %w", engine.ErrPermanentTrigger, err)
			}
			return tk, created, err
		},
		PublicURL: mFactoryConfig.Server.PublicURL,
		Log:       log,
	})
	giteaIssues, err := giteaIssuesPoller(mFactoryConfig, loaded, clients[forge.Gitea], intake, store, log)
	if err != nil {
		return nil, err
	}
	schedule := sources.NewSchedule(store, loaded.Automations, log)
	schedule.Intake = intake
	server := &Server{
		giteaIssues:        giteaIssues,
		giteaIssuesChanged: make(chan struct{}, 1),
		now:                time.Now,
		config:             mFactoryConfig,
		store:              store,
		engine:             ticketEngine,
		clients:            clients,
		intake:             intake,
		schedule:           schedule,
		version:            version,
		presets:            presetViews(loaded),
		factory:            loaded,
		log:                log,
		csrf:               http.NewCrossOriginProtection(),
		authLimiter:        newIPRateLimiter(authRateLimitMaxEntries, authRateLimitPerSec, authRateLimitBurst, time.Now),
		auditLog:           newAuditLogger(log),
		oauthHTTPClient:    &http.Client{Timeout: 10 * time.Second},
		forgeSem:           make(chan struct{}, maxConcurrentForgeLookups),
		ai:                 &aichat.Service{ReposDir: aiReposDir(mFactoryConfig.Path())},
		aiSem:              make(chan struct{}, maxConcurrentAIChats),
	}
	server.jobs = jobs.NewService(store, ticketEngine, intake, schedule, func() *factory.Factory { return server.state().factory })
	if log != nil {
		if config.IsPostgresURL(mFactoryConfig.Server.Database) {
			fmt.Fprintf(log, "m-factory: storage backend: postgres (%s)\n", config.RedactDatabaseURL(mFactoryConfig.Server.Database))
		} else if mFactoryConfig.Server.Database != "" {
			fmt.Fprintf(log, "m-factory: storage backend: sqlite (%s)\n", mFactoryConfig.Server.Database)
		}
	}
	if store != nil && publicAuthActive(mFactoryConfig) {
		if hasLegacy, err := store.HasActiveRoleAllToken(context.Background()); err == nil && hasLegacy {
			fmt.Fprintf(log, "m-factory: warning: active legacy role-less token(s) exist and will be rejected on this public deployment; replace them with typed operator or --runner tokens\n")
		}
	}
	return server, nil
}

// checkForges checks that config.yaml sets up at least one code host, and a
// runner account on each.
func checkForges(cfg config.Config) error {
	forges := cfg.Forges()
	if len(forges) == 0 {
		return errors.New("gitea.url or github.url is required: set one in config.yaml to the code host jobs work on")
	}
	for _, settings := range forges {
		if settings.Handle == "" {
			return fmt.Errorf("%s.handle is required: the login of the account runners use", settings.Section())
		}
	}
	return nil
}

// engineForges is each code host's settings as the engine uses them.
func engineForges(cfg config.Config) map[string]engine.Forge {
	forges := map[string]engine.Forge{}
	for _, settings := range cfg.Forges() {
		forges[string(settings.ForgeKind())] = engine.Forge{URL: settings.URL, Handle: settings.Handle, AutoMerge: settings.AutoMerges(), StewardRetries: settings.StewardRetryLimit(), SingleAccount: settings.SingleAccount}
	}
	return forges
}

// repositoryForges says which code host each repository in config.yaml lives
// on.
func repositoryForges(cfg config.Config) map[string]forge.Kind {
	forges := map[string]forge.Kind{}
	for _, settings := range cfg.Forges() {
		for _, repository := range settings.Repositories {
			forges[repository] = settings.ForgeKind()
		}
	}
	return forges
}

// newForgeClients makes the control plane's client for each code host
// config.yaml sets up.
func newForgeClients(cfg config.Config) (map[forge.Kind]forge.Host, error) {
	clients := map[forge.Kind]forge.Host{}
	for _, settings := range cfg.Forges() {
		client, err := newForgeClient(settings)
		if err != nil {
			return nil, err
		}
		clients[settings.ForgeKind()] = client
	}
	return clients, nil
}

// clientLookup finds the client for a job's code host, by name.
func clientLookup(clients map[forge.Kind]forge.Host) func(kind string) (forge.Host, error) {
	return func(kind string) (forge.Host, error) {
		parsed, err := forge.ParseKind(kind)
		if err != nil {
			return nil, err
		}
		if client := clients[parsed]; client != nil {
			return client, nil
		}
		return nil, fmt.Errorf("%s is not set up in config.yaml; add its %s: section", parsed.Name(), parsed)
	}
}

// validateAuthStartup enforces fail-closed public deployment guardrails:
//   - Non-loopback server.public_url requires auth.gitea.enabled: true unless
//     auth.allow_token_only_public: true is explicitly set.
//   - auth.gitea.enabled: true requires server.public_url and OAuth env secrets.
func validateAuthStartup(cfg config.Config) error {
	if svc := strings.TrimSpace(os.Getenv("K_SERVICE")); svc != "" {
		if !config.IsPostgresURL(cfg.Server.Database) {
			return fmt.Errorf("refusing to start on Cloud Run (K_SERVICE=%q) with SQLite database; set %s to a PostgreSQL connection URL", svc, config.DatabaseURLEnv)
		}
		if cfg.Server.PublicURL == "" && !cfg.Auth.AllowTokenOnlyPublic {
			return fmt.Errorf("refusing to start on Cloud Run (K_SERVICE=%q) without server.public_url (set server.public_url or auth.allow_token_only_public: true)", svc)
		}
	}
	if isPublicNonLoopback(cfg.Server.PublicURL) && !cfg.Auth.Gitea.Enabled && !cfg.Auth.AllowTokenOnlyPublic {
		return fmt.Errorf("refusing to start on non-loopback server.public_url %q without auth.gitea.enabled: true (set auth.allow_token_only_public: true only if you intentionally want token-only public auth)", cfg.Server.PublicURL)
	}
	if cfg.Auth.Gitea.Enabled {
		if !cfg.Gitea.Configured() {
			return errors.New("gitea.url is required when auth.gitea.enabled is true: people sign in with Gitea")
		}
		if cfg.Server.PublicURL == "" {
			return errors.New("server.public_url is required when auth.gitea.enabled is true")
		}
		if err := cfg.Auth.CheckCredentials(); err != nil {
			return err
		}
	}
	return nil
}

// giteaIssuesPoller validates the gitea_issues section against the factory
// and gitea.repositories, and builds a sources.Poller that reads and comments
// with the control plane's GITEA_TOKEN.
func giteaIssuesPoller(mFactoryConfig config.Config, loaded *factory.Factory, client forge.Host, intake *sources.Intake, store *tickets.Store, log io.Writer) (*sources.Poller, error) {
	giteaIssues := mFactoryConfig.GiteaIssues
	if !giteaIssues.Enabled() {
		return nil, nil
	}
	if err := mFactoryConfig.Gitea.CheckCredentials(); err != nil {
		return nil, fmt.Errorf("gitea_issues: %w", err)
	}
	if client == nil {
		return nil, errors.New("gitea_issues: set gitea.url to the Gitea instance the issues live on")
	}
	preset := giteaIssues.EffectivePipeline()
	if preset == "" {
		preset = mFactoryConfig.Server.EffectiveDefaultPipeline()
	}
	loadedPreset, ok := loaded.Preset(preset)
	if !ok {
		return nil, fmt.Errorf("gitea_issues.pipeline %q is not in the factory", preset)
	}
	if !loadedPreset.AllowsJobs() {
		return nil, fmt.Errorf("gitea_issues.pipeline %q is not for jobs (usage: %s)", preset, strings.Join(loadedPreset.Usage, ", "))
	}
	if required := loadedPreset.RequiredInputs(); len(required) > 0 {
		return nil, fmt.Errorf("gitea_issues.pipeline %q declares required inputs (%s) and cannot be used with Gitea issues", preset, strings.Join(required, ", "))
	}
	repos := giteaIssues.Repositories
	if len(repos) == 0 {
		repos = mFactoryConfig.Gitea.Repositories
	}
	if len(repos) == 0 {
		return nil, errors.New("gitea_issues: set at least one repository in gitea.repositories")
	}
	watched := make([]string, 0, len(repos))
	for _, repo := range repos {
		idx := slices.IndexFunc(mFactoryConfig.Gitea.Repositories, func(listed string) bool {
			return strings.EqualFold(listed, repo)
		})
		if idx < 0 {
			return nil, fmt.Errorf("gitea_issues.repositories: %s must also be listed in gitea.repositories", repo)
		}
		canonical := mFactoryConfig.Gitea.Repositories[idx]
		if !slices.ContainsFunc(watched, func(seen string) bool { return strings.EqualFold(seen, canonical) }) {
			watched = append(watched, canonical)
		}
	}
	tracker := &sources.GiteaIssues{
		Client:          client,
		Repositories:    watched,
		Label:           giteaIssues.EffectiveLabel(),
		InProgressLabel: giteaIssues.InProgressLabel,
	}
	return &sources.Poller{
		Tracker: tracker,
		Rules: sources.TrackerRules{
			AllowedUsers:         slices.Clone(giteaIssues.AllowedUsers),
			CaseInsensitiveUsers: true,
			Preset:               preset,
			Repositories:         watched,
		},
		Intake:         intake,
		Store:          store,
		Interval:       giteaIssues.PollInterval(),
		MaxJobsPerHour: giteaIssues.EffectiveMaxJobsPerHour(),
		PublicURL:      mFactoryConfig.Server.PublicURL,
		PRURL:          client.PRURL,
		Log:            log,
	}, nil
}

func findPR(lookup func(string) (forge.Host, error)) engine.PRFinder {
	return func(ctx context.Context, kind, repository, branch string) (*engine.PR, error) {
		client, err := lookup(kind)
		if err != nil {
			return nil, err
		}
		found, err := client.FindPR(ctx, repository, branch)
		if err != nil || found == nil {
			return nil, err
		}
		return enginePR(found), nil
	}
}

func readPR(lookup func(string) (forge.Host, error)) engine.PRReader {
	return func(ctx context.Context, kind, repository string, number int) (*engine.PR, error) {
		client, err := lookup(kind)
		if err != nil {
			return nil, err
		}
		found, err := client.ReadPR(ctx, repository, number)
		if err != nil || found == nil {
			return nil, err
		}
		return enginePR(found), nil
	}
}

// enginePR is found in the engine's terms.
func enginePR(found *forge.PRRef) *engine.PR {
	pr := &engine.PR{Number: found.Number, Branch: found.Branch, Closed: found.State == forge.StateClosed, Merged: found.State == forge.StateMerged, OpenedAt: found.CreatedAt}
	if pr.Merged {
		pr.ChangedAt = found.MergedAt
		pr.MergeSHA = found.MergeSHA
	} else if pr.Closed {
		pr.ChangedAt = found.ClosedAt
	}
	return pr
}

// pullRequest is one pull request the engine watches until its checks pass,
// on its job's code host.
type pullRequest struct {
	lookup     func(string) (forge.Host, error)
	kind       string
	repository string
	number     int
}

// HostName is the pull request's code host, for the messages people read.
func (p pullRequest) HostName() string {
	kind, err := forge.ParseKind(p.kind)
	if err != nil {
		return p.kind
	}
	return kind.Name()
}

func (p pullRequest) PullRequest(ctx context.Context) (ship.PullRequest, error) {
	client, err := p.lookup(p.kind)
	if err != nil {
		return ship.PullRequest{}, err
	}
	found, err := client.PullRequest(ctx, p.repository, p.number)
	return ship.PullRequest{Number: found.Number, URL: found.URL, State: found.State, MergeStateStatus: found.MergeStateStatus, HeadRefOid: found.HeadRefOid}, err
}

func (p pullRequest) Checks(ctx context.Context) ([]ship.Check, error) {
	client, err := p.lookup(p.kind)
	if err != nil {
		return nil, err
	}
	found, err := client.Checks(ctx, p.repository, p.number)
	checks := make([]ship.Check, len(found))
	for i, check := range found {
		checks[i] = ship.Check(check)
	}
	return checks, err
}

func (p pullRequest) Merge(ctx context.Context, head string) (string, error) {
	client, err := p.lookup(p.kind)
	if err != nil {
		return "", err
	}
	sha, err := client.MergePR(ctx, p.repository, p.number, head)
	return sha, forgeAnswer(err)
}

func (p pullRequest) UpdateBranch(ctx context.Context) error {
	client, err := p.lookup(p.kind)
	if err != nil {
		return err
	}
	return forgeAnswer(client.UpdateBranch(ctx, p.repository, p.number))
}

// forgeAnswer turns a code host failure from Merge or UpdateBranch into either
// a ship.TransientError (so the watcher keeps waiting and retries) or the
// host's refusal message, which the person reads in why their pull request
// stays open. A rejected merging token is not the pull request's fault, so it
// waits too: the pull request checks back off and log which token to replace,
// and the merge goes ahead once it is.
func forgeAnswer(err error) error {
	if err == nil {
		return nil
	}
	if forge.IsTransient(err) || forge.IsAuth(err) {
		return &ship.TransientError{Err: err}
	}
	var failure *forge.Error
	if errors.As(err, &failure) && failure.Detail != "" {
		return errors.New(failure.Detail)
	}
	return err
}

// SetPRInterval changes how often open pull requests are checked. Tests use it.
func (s *Server) SetPRInterval(interval time.Duration) {
	s.engine.PRInterval = interval
}

// humanReviews counts the reviews people submitted on a pull request up to
// until (when non-zero). Bots' reviews and post-merge reviews are left out.
func humanReviews(lookup func(string) (forge.Host, error)) engine.ReviewReader {
	return func(ctx context.Context, kind, repository string, number int, until time.Time) (tickets.Reviews, error) {
		client, err := lookup(kind)
		if err != nil {
			return tickets.Reviews{}, err
		}
		found, err := client.Reviews(ctx, repository, number)
		if err != nil {
			return tickets.Reviews{}, err
		}
		return countHumanReviews(found, until), nil
	}
}

func countHumanReviews(found []forge.Review, until time.Time) tickets.Reviews {
	var reviews tickets.Reviews
	for _, review := range found {
		if review.Bot {
			continue
		}
		if !until.IsZero() && review.SubmittedAt.After(until) {
			continue
		}
		if reviews.First == nil || review.SubmittedAt.Before(*reviews.First) {
			at := review.SubmittedAt
			reviews.First = &at
		}
		reviews.Count++
	}
	return reviews
}

// SetPollInterval changes how often schedules are checked. Tests use it.
func (s *Server) SetPollInterval(interval time.Duration) {
	s.schedule.Interval = interval
}

// newForgeClient is the control plane's client for one code host: the merging
// account's token (GITEA_TOKEN or GITHUB_TOKEN), and the private CA in the
// section's ca_file when one is set.
func newForgeClient(settings config.Forge) (forge.Host, error) {
	options := []forge.Option{forge.WithAccount(forge.MergingAccount)}
	if settings.CAFile != "" {
		pem, err := os.ReadFile(settings.CAFile)
		if err != nil {
			return nil, fmt.Errorf("%s.ca_file: %w", settings.Section(), err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s.ca_file: %s holds no PEM certificate", settings.Section(), settings.CAFile)
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
		options = append(options, forge.WithHTTPClient(&http.Client{Timeout: 30 * time.Second, Transport: transport}))
	}
	return forge.New(settings.ForgeKind(), settings.URL, settings.Token, options...)
}

// Handler returns the routes of the control plane.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.healthz)
	mux.HandleFunc("GET /readyz", s.readyz)
	mux.HandleFunc("GET /metrics", s.requireScope(tickets.ScopeRead, s.metrics))
	mux.HandleFunc("GET /api/v1/auth/status", s.authStatus)
	mux.HandleFunc("GET /auth/gitea/start", s.giteaOAuthStart)
	mux.HandleFunc("GET /auth/gitea/callback", s.giteaOAuthCallback)
	mux.HandleFunc("POST /api/v1/invites/prepare", s.prepareInvite)
	mux.HandleFunc("/mcp", s.handleMCP)
	mux.HandleFunc("POST /api/v1/session", s.signIn)
	mux.HandleFunc("DELETE /api/v1/session", s.requireScope(tickets.ScopeRead, s.signOut))
	mux.HandleFunc("GET /api/v1/me", s.requireScope(tickets.ScopeRead, s.getMe))
	mux.HandleFunc("GET /api/v1/me/sessions", s.requireScope(tickets.ScopeRead, s.listMySessions))
	mux.HandleFunc("DELETE /api/v1/me/sessions/{id}", s.requireScope(tickets.ScopeRead, s.revokeMySession))
	mux.HandleFunc("POST /api/v1/tickets", s.requireScope(tickets.ScopeRun, s.createTicket))
	mux.HandleFunc("GET /api/v1/tickets", s.requireScope(tickets.ScopeRead, s.listTickets))
	mux.HandleFunc("GET /api/v1/tickets/{id}", s.requireScope(tickets.ScopeRead, s.getTicket))
	mux.HandleFunc("DELETE /api/v1/tickets/{id}", s.requireToken(s.deleteJob))
	mux.HandleFunc("PATCH /api/v1/tickets/{id}", s.requireScope(tickets.ScopeRun, s.editJob(s.writeTicket)))
	mux.HandleFunc("PUT /api/v1/tickets/{id}/tags", s.requireScope(tickets.ScopeRun, s.setTicketTags))
	mux.HandleFunc("GET /api/v1/tags", s.requireScope(tickets.ScopeRead, s.listTags))
	mux.HandleFunc("POST /api/v1/tickets/{id}/start", s.requireScope(tickets.ScopeRun, s.startJob(s.writeTicket)))
	mux.HandleFunc("POST /api/v1/tickets/{id}/cancel", s.requireScope(tickets.ScopeRun, s.cancelJob(s.writeTicket)))
	mux.HandleFunc("POST /api/v1/tickets/{id}/archive", s.requireScope(tickets.ScopeRun, s.archiveTicket))
	mux.HandleFunc("POST /api/v1/tickets/{id}/rerun", s.requireScope(tickets.ScopeRun, s.rerunJob(s.writeTicket)))
	mux.HandleFunc("POST /api/v1/tickets/{id}/approve", s.requireScope(tickets.ScopeRun, s.approveJob(s.writeTicket)))
	mux.HandleFunc("POST /api/v1/tickets/{id}/deny", s.requireScope(tickets.ScopeRun, s.denyJob(s.writeTicket)))
	mux.HandleFunc("POST /api/v1/tickets/{id}/answer", s.requireScope(tickets.ScopeRun, s.answerJob(s.writeTicket)))
	mux.HandleFunc("POST /api/v1/tickets/{id}/revise", s.requireScope(tickets.ScopeRun, s.reviseJob(s.writeTicket)))
	mux.HandleFunc("GET /api/v1/runs/{id}/events", s.requireScope(tickets.ScopeRead, s.runEvents))
	mux.HandleFunc("GET /api/v1/runs/{id}/patch", s.requireScope(tickets.ScopeRead, s.runPatch))
	mux.HandleFunc("GET /api/v1/ledger", s.requireScope(tickets.ScopeRead, s.ledger))
	mux.HandleFunc("GET /api/v1/usage", s.requireScope(tickets.ScopeRead, s.usage))
	mux.HandleFunc("GET /api/v1/stats", s.requireScope(tickets.ScopeRead, s.stats))
	mux.HandleFunc("POST /m-factory/run", s.requireScope(tickets.ScopeRun, s.runJob))
	mux.HandleFunc("GET /m-factory/jobs", s.requireScope(tickets.ScopeRead, s.listJobs))
	mux.HandleFunc("GET /m-factory/jobs/{id}", s.requireScope(tickets.ScopeRead, s.getJob))
	mux.HandleFunc("DELETE /m-factory/jobs/{id}", s.requireToken(s.deleteJob))
	mux.HandleFunc("PATCH /m-factory/jobs/{id}", s.requireScope(tickets.ScopeRun, s.editJob(s.writeJob)))
	mux.HandleFunc("POST /m-factory/jobs/{id}/start", s.requireScope(tickets.ScopeRun, s.startJob(s.writeJob)))
	mux.HandleFunc("POST /m-factory/jobs/{id}/cancel", s.requireScope(tickets.ScopeRun, s.cancelJob(s.writeJob)))
	mux.HandleFunc("POST /m-factory/jobs/{id}/rerun", s.requireScope(tickets.ScopeRun, s.rerunJob(s.writeJob)))
	mux.HandleFunc("POST /m-factory/jobs/{id}/approve", s.requireScope(tickets.ScopeRun, s.approveJob(s.writeJob)))
	mux.HandleFunc("POST /m-factory/jobs/{id}/deny", s.requireScope(tickets.ScopeRun, s.denyJob(s.writeJob)))
	mux.HandleFunc("POST /m-factory/jobs/{id}/answer", s.requireScope(tickets.ScopeRun, s.answerJob(s.writeJob)))
	mux.HandleFunc("POST /m-factory/jobs/{id}/revise", s.requireScope(tickets.ScopeRun, s.reviseJob(s.writeJob)))
	mux.HandleFunc("POST /api/v1/runners/poll", s.requireRunner(s.poll))
	mux.HandleFunc("GET /api/v1/runners", s.requireScope(tickets.ScopeRead, s.listRunners))
	mux.HandleFunc("DELETE /api/v1/runners/{name}", s.requireToken(s.removeRunner))
	mux.HandleFunc("POST /api/v1/runs/{id}/heartbeat", s.requireRunner(s.heartbeat))
	mux.HandleFunc("POST /api/v1/runs/{id}/events", s.requireRunner(s.ingestEvents))
	mux.HandleFunc("POST /api/v1/runs/{id}/complete", s.requireRunner(s.complete))
	mux.HandleFunc("GET /api/v1/repositories", s.requireScope(tickets.ScopeRead, s.listRepositories))
	mux.HandleFunc("GET /api/v1/setup", s.requireToken(s.getSetup))
	mux.HandleFunc("POST /api/v1/projects", s.requireToken(s.addProject))
	mux.HandleFunc("DELETE /api/v1/projects/{owner}/{name}", s.requireToken(s.removeProject))
	mux.HandleFunc("GET /api/v1/factory", s.requireScope(tickets.ScopeRead, s.getFactory))
	mux.HandleFunc("GET /api/v1/pipelines", s.requireScope(tickets.ScopeRead, s.listPresets))
	mux.HandleFunc("GET /api/v1/presets", s.requireScope(tickets.ScopeRead, s.listPresets))
	mux.HandleFunc("GET /api/v1/agents", s.requireScope(tickets.ScopeRead, s.listAgents))
	mux.HandleFunc("GET /api/v1/settings/gitea", s.requireToken(s.giteaSettings))
	mux.HandleFunc("GET /api/v1/settings/github", s.requireToken(s.githubSettings))
	mux.HandleFunc("GET /api/v1/settings/forges", s.requireToken(s.listForgeSettings))
	mux.HandleFunc("GET /api/v1/tokens", s.requireToken(s.listTokens))
	mux.HandleFunc("POST /api/v1/tokens", s.requireToken(s.createToken))
	mux.HandleFunc("POST /api/v1/tokens/{name}/regenerate", s.requireToken(s.regenerateToken))
	mux.HandleFunc("DELETE /api/v1/tokens/{name}", s.requireToken(s.revokeToken))
	mux.HandleFunc("GET /api/v1/team/members", s.requireToken(s.listTeamMembers))
	mux.HandleFunc("PATCH /api/v1/team/members/{id}", s.requireToken(s.updateTeamMember))
	mux.HandleFunc("GET /api/v1/team/invites", s.requireToken(s.listTeamInvites))
	mux.HandleFunc("POST /api/v1/team/invites", s.requireToken(s.createTeamInvite))
	mux.HandleFunc("POST /api/v1/team/invites/{id}/regenerate", s.requireToken(s.regenerateTeamInvite))
	mux.HandleFunc("DELETE /api/v1/team/invites/{id}", s.requireToken(s.revokeTeamInvite))
	mux.HandleFunc("GET /api/v1/automations", s.requireScope(tickets.ScopeRead, s.listAutomations))
	mux.HandleFunc("POST /api/v1/automations", s.requireScope(tickets.ScopeRun, s.createAutomation))
	mux.HandleFunc("PUT /api/v1/automations/{name}", s.requireScope(tickets.ScopeRun, s.updateAutomation))
	mux.HandleFunc("DELETE /api/v1/automations/{name}", s.requireScope(tickets.ScopeRun, s.deleteAutomation))
	mux.HandleFunc("POST /api/v1/automations/{name}/run", s.requireScope(tickets.ScopeRun, s.runAutomation))
	mux.HandleFunc("GET /api/v1/ai", s.requireToken(s.getAI))
	mux.HandleFunc("POST /api/v1/ai/chat", s.requireToken(s.aiChat))
	mux.HandleFunc("POST /api/v1/reload", s.requireToken(s.reload))
	mux.Handle("/", http.FileServer(http.FS(mustSub(web.Dist, "dist"))))
	var handler http.Handler = s.csrfMiddleware(recordRoute(mux))
	cfg := s.state().config
	loopback := isLoopbackListen(cfg.Server.Listen)
	if cfg.Server.PublicURL != "" {
		handler = canonicalHostOnly(cfg.Server.PublicURL, handler)
	}
	if loopback {
		handler = loopbackHostOnly(publicURLHost(cfg.Server.PublicURL), handler)
	}
	return countRequests(s.securityHeaders(handler))
}

func mustSub(files fs.FS, directory string) fs.FS {
	sub, err := fs.Sub(files, directory)
	if err != nil {
		panic(err)
	}
	return sub
}

// giteaOrigin is " <scheme>://<host>" of the Gitea instance, where avatars
// come from, or "" when there is none.
func giteaOrigin(giteaURL string) string {
	parsed, err := url.Parse(giteaURL)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return ""
	}
	return " " + parsed.Scheme + "://" + parsed.Host
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' blob:"+giteaOrigin(s.state().config.Gitea.URL)+"; font-src 'self'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		if isHTTPS(s.state().config, r) {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	if isPublicNonLoopback(s.state().config.Server.PublicURL) {
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"version": s.version})
}

// readyzTimeout bounds the database ping behind GET /readyz, below the
// probes' own timeouts.
const readyzTimeout = 2 * time.Second

// readyz answers whether this instance can serve requests: 200 when the
// database answers a query, else 503 with what is wrong and how to fix it.
// An instance that is not the leader still serves HTTP, so it is ready. Like
// /healthz it needs no token, so it never names the database or the driver's
// error, which can carry a host and user; the log has those.
func (s *Server) readyz(w http.ResponseWriter, r *http.Request) {
	if s.store == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ready": false, "database": "missing",
			"error": "the control plane has no database", "fix": "start it with m-factory start, which opens server.database or DATABASE_URL"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), readyzTimeout)
	defer cancel()
	if err := s.store.Ping(ctx); err != nil {
		problem := "the database did not answer a query"
		if errors.Is(err, context.DeadlineExceeded) {
			problem = "the database did not answer within " + readyzTimeout.String()
		}
		// Probes ask every few seconds; log when the answer changes.
		if s.log != nil && r.Context().Err() == nil && s.notReady.CompareAndSwap(false, true) {
			fmt.Fprintf(s.log, "m-factory: readyz: not ready, database ping failed: %v\n", err)
		}
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ready": false, "database": "unreachable", "leader": s.leader.Load(),
			"error": problem, "fix": databaseFix(s.state().config.Server.Database)})
		return
	}
	if s.notReady.CompareAndSwap(true, false) && s.log != nil {
		fmt.Fprintf(s.log, "m-factory: readyz: ready again, the database answers\n")
	}
	writeJSON(w, http.StatusOK, map[string]any{"ready": true, "database": "ok", "leader": s.leader.Load()})
}

// databaseFix says how to check the database behind a failed ping.
func databaseFix(database string) string {
	if config.IsPostgresURL(database) {
		return "check that PostgreSQL in " + config.DatabaseURLEnv + " (or server.database) is running and reachable from this instance, for example psql \"$" + config.DatabaseURLEnv + "\" -c 'select 1'; the control plane log has the driver's error"
	}
	return "check that the SQLite file in server.database still exists, that the control plane's user can write it and that its disk is not full; the control plane log has the driver's error"
}

// Serve runs the API and the engine until ctx ends.
func (s *Server) Serve(ctx context.Context, onListening func(net.Addr)) error {
	cfg := s.state().config
	listener, err := net.Listen("tcp", cfg.Server.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Server.Listen, err)
	}
	defer listener.Close()
	if onListening != nil {
		onListening(listener.Addr())
	}
	httpServer := &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: httpReadHeaderTimeout,
		ReadTimeout:       httpReadTimeout,
		WriteTimeout:      httpWriteTimeout,
		IdleTimeout:       httpIdleTimeout,
	}
	served := make(chan error, 1)
	go func() {
		if cfg.Server.TLSCert != "" {
			served <- httpServer.ServeTLS(listener, cfg.Server.TLSCert, cfg.Server.TLSKey)
			return
		}
		served <- httpServer.Serve(listener)
	}()
	bgCtx, stopBG := context.WithCancel(ctx)
	defer stopBG()
	drainCtx, cancelDrain := context.WithCancel(context.Background())
	defer cancelDrain()
	bgDone := make(chan struct{})
	go func() {
		defer close(bgDone)
		s.runLeaderSupervisorWithDrain(bgCtx, drainCtx)
	}()

	select {
	case err = <-served:
	case <-ctx.Done():
		// Parallel SIGTERM shutdown (Cloud Run 10s budget): cancel background
		// loops immediately while draining active HTTP requests (6s max).
		stopBG()
		shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), httpShutdownTimeout)
		defer cancel()
		err = errors.Join(httpServer.Shutdown(shutdown), <-served)
	}
	stopBG()
	drainBudget := s.leaderCfg.drainTimeout
	if drainBudget <= 0 {
		drainBudget = backgroundShutdownTimeout
	}
	drainTimer := time.AfterFunc(drainBudget, cancelDrain)
	defer drainTimer.Stop()
	<-bgDone
	if s.engine != nil {
		webhookBudget := s.webhookShutdownTimeout
		if webhookBudget <= 0 {
			webhookBudget = webhookShutdownTimeout
		}
		webhookCtx, cancelWebhook := context.WithTimeout(context.Background(), webhookBudget)
		if waitErr := s.engine.WaitNotifications(webhookCtx); waitErr != nil && s.log != nil {
			fmt.Fprintf(s.log, "m-factory: timed out waiting for in-flight webhook notifications: %v\n", waitErr)
		}
		cancelWebhook()
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) pruneAuthOnce(ctx context.Context) {
	if s.store == nil {
		return
	}
	if err := s.store.PruneExpiredAuth(ctx); err != nil && ctx.Err() == nil && s.log != nil {
		fmt.Fprintf(s.log, "m-factory: auth prune failed: %v\n", err)
	}
}

func (s *Server) runAuthPrune(ctx context.Context) {
	if s.store == nil {
		return
	}
	s.pruneAuthOnce(ctx)
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.pruneAuthOnce(ctx)
		}
	}
}

func (s *Server) pruneRunBlobsOnce(ctx context.Context) {
	if s.store == nil {
		return
	}
	serverCfg := s.state().config.Server
	res, err := s.store.PruneRunBlobs(ctx, tickets.RetentionPolicy{
		BlobTTL:       serverCfg.BlobRetention(),
		CheckpointTTL: serverCfg.CheckpointRetention(),
	})
	if err != nil {
		if ctx.Err() == nil && s.log != nil {
			fmt.Fprintf(s.log, "m-factory: retention prune failed: %v\n", err)
		}
		return
	}
	if res.Total() > 0 && s.log != nil {
		fmt.Fprintf(s.log, "m-factory: pruned expired run blobs (events=%d patches=%d progress=%d checkpoints=%d)\n",
			res.ActivityEvents, res.Patches, res.Progress, res.Checkpoints)
	}
}

func (s *Server) runRetentionPrune(ctx context.Context) {
	if s.store == nil {
		return
	}
	interval := s.retentionPruneInterval
	if interval <= 0 {
		interval = defaultRetentionPruneInterval
	}
	s.pruneRunBlobsOnce(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.pruneRunBlobsOnce(ctx)
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, limit int64, target any) bool {
	if !hasBearerHeader(r) {
		mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || mediaType != "application/json" {
			writeError(w, http.StatusUnsupportedMediaType, errors.New("Content-Type must be application/json"))
			return false
		}
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := json.NewDecoder(r.Body).Decode(target); err != nil {
		writeError(w, http.StatusBadRequest, fmt.Errorf("invalid request body: %w", err))
		return false
	}
	return true
}
