package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/shared/configfile"
	"github.com/codedone-organization/m-factory/shared/forge"
)

const (
	defaultListen     = "127.0.0.1:7331"
	defaultPreset     = "default"
	defaultRunTimeout = 60 * time.Minute
	defaultDatabase   = configfile.StateDir + "/tickets.db"
	defaultFactoryDir = "factory"

	// DefaultStewardRetries is how many times PR Steward automatically requeues
	// a job when its pull request fails CI or hits a merge conflict.
	DefaultStewardRetries = 2
	// MaxStewardRetries caps gitea.steward_retries so a broken pull request
	// cannot loop indefinitely.
	MaxStewardRetries = 10
	// MaxTrustedProxyHops caps server.trusted_proxy_hops.
	MaxTrustedProxyHops = 10
	// DefaultRetentionDays is how long finished run events, patches, and
	// progress rows are kept for inactive tickets when server.retention_days is omitted.
	DefaultRetentionDays = 30
	// DefaultCheckpointRetentionDays is how long terminal/non-waiting run
	// checkpoints are kept when server.checkpoint_retention_days is omitted.
	DefaultCheckpointRetentionDays = 7
	// DefaultArchiveAfterDays is how long a finished job stays on the board
	// before it moves to the archive when server.archive_after_days is omitted.
	DefaultArchiveAfterDays = 7
	// MaxRetentionDays caps server.retention_days, server.checkpoint_retention_days
	// and server.archive_after_days.
	MaxRetentionDays = 3650

	// DatabaseURLEnv overrides server.database with a PostgreSQL connection URL
	// (or SQLite file path) from the environment.
	DatabaseURLEnv = "DATABASE_URL"
	// NotifyWebhookEnv overrides notify.webhook from the environment.
	NotifyWebhookEnv = "NOTIFY_WEBHOOK_URL"
)

// IsPostgresURL reports whether dsn is a PostgreSQL connection URL
// (postgres:// or postgresql://), including empty-host Cloud SQL Unix socket URLs.
func IsPostgresURL(dsn string) bool {
	lower := strings.ToLower(strings.TrimSpace(dsn))
	return strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://")
}

// RedactDatabaseURL removes credentials from a PostgreSQL connection URL so it
// can be safely logged or included in error messages. Non-URL paths are
// returned unchanged. Malformed PostgreSQL URLs still have credentials stripped.
func RedactDatabaseURL(dsn string) string {
	trimmed := strings.TrimSpace(dsn)
	if !IsPostgresURL(trimmed) {
		return dsn
	}
	if parsed, err := url.Parse(trimmed); err == nil {
		if parsed.User != nil {
			if _, hasPass := parsed.User.Password(); hasPass {
				parsed.User = url.UserPassword(parsed.User.Username(), "REDACTED")
			} else if parsed.User.Username() != "" {
				parsed.User = url.User(parsed.User.Username())
			}
		}
		if parsed.RawQuery != "" {
			q, qErr := url.ParseQuery(parsed.RawQuery)
			if qErr != nil {
				parsed.RawQuery = "redacted=true"
			} else if q.Has("password") {
				q.Set("password", "REDACTED")
				parsed.RawQuery = q.Encode()
			}
		}
		return parsed.String()
	}
	// String-level fallback when url.Parse fails (e.g. unescaped password characters).
	schemeIdx := strings.Index(trimmed, "://")
	if schemeIdx < 0 {
		return "postgres://<redacted>"
	}
	prefix := trimmed[:schemeIdx+3]
	rest := trimmed[schemeIdx+3:]
	// Strip query password=... if present.
	if qIdx := strings.IndexByte(rest, '?'); qIdx >= 0 {
		rest = rest[:qIdx] + "?<redacted>"
	}
	if atIdx := strings.LastIndexByte(rest, '@'); atIdx >= 0 {
		return prefix + "REDACTED@" + rest[atIdx+1:]
	}
	return prefix + "<redacted>"
}

type Server struct {
	Listen           string `yaml:"listen"`
	PublicURL        string `yaml:"public_url"`
	TrustedProxyHops int    `yaml:"trusted_proxy_hops"`
	Database         string `yaml:"database"`
	Factory          string `yaml:"factory"`
	DefaultPipeline  string `yaml:"default_pipeline"`
	// DefaultRepository is the repository New job picks first, as owner/name.
	// Empty means the first connected repository.
	DefaultRepository       string `yaml:"default_repository"`
	DefaultPreset           string `yaml:"default_preset"`
	RunTimeout              string `yaml:"run_timeout"`
	RetentionDays           *int   `yaml:"retention_days"`
	CheckpointRetentionDays *int   `yaml:"checkpoint_retention_days"`
	ArchiveAfterDays        *int   `yaml:"archive_after_days"`
	TLSCert                 string `yaml:"tls_cert"`
	TLSKey                  string `yaml:"tls_key"`
	// Language is the web interface's language for everyone who has not
	// chosen their own: ru (the default) or en.
	Language   string `yaml:"language"`
	runTimeout time.Duration
	configDir  string
}

// EffectiveDefaultPipeline returns the configured default pipeline name,
// resolving default_pipeline or legacy default_preset and falling back to
// "default" when neither is set.
func (s Server) EffectiveDefaultPipeline() string {
	if value := strings.TrimSpace(s.DefaultPipeline); value != "" {
		return value
	}
	if value := strings.TrimSpace(s.DefaultPreset); value != "" {
		return value
	}
	return defaultPreset
}

// RunDeadline is the longest one run may last.
func (s Server) RunDeadline() time.Duration { return s.runTimeout }

// EffectiveRetentionDays returns the configured retention period in days for
// finished run events, patches, and progress rows, or DefaultRetentionDays when omitted.
func (s Server) EffectiveRetentionDays() int {
	if s.RetentionDays == nil {
		return DefaultRetentionDays
	}
	return *s.RetentionDays
}

// BlobRetention returns the retention duration for finished run events,
// patches, and progress rows.
func (s Server) BlobRetention() time.Duration {
	return time.Duration(s.EffectiveRetentionDays()) * 24 * time.Hour
}

// EffectiveCheckpointRetentionDays returns the configured retention period in
// days for terminal/non-waiting run checkpoints, or DefaultCheckpointRetentionDays when omitted.
func (s Server) EffectiveCheckpointRetentionDays() int {
	if s.CheckpointRetentionDays == nil {
		return DefaultCheckpointRetentionDays
	}
	return *s.CheckpointRetentionDays
}

// CheckpointRetention returns the retention duration for terminal/non-waiting
// run checkpoints.
func (s Server) CheckpointRetention() time.Duration {
	return time.Duration(s.EffectiveCheckpointRetentionDays()) * 24 * time.Hour
}

// Languages are the languages of the web interface, the default first: the
// same as a factory's.
var Languages = factory.Languages

// ValidLanguage reports whether code is one of Languages.
func ValidLanguage(code string) bool { return factory.ValidLanguage(code) }

// EffectiveLanguage is server.language, or ru when it is omitted.
func (s Server) EffectiveLanguage() string {
	if s.Language == "" {
		return Languages[0]
	}
	return s.Language
}

// EffectiveArchiveAfterDays returns how many days a finished job stays on the
// board before it moves to the archive, or DefaultArchiveAfterDays when omitted.
func (s Server) EffectiveArchiveAfterDays() int {
	if s.ArchiveAfterDays == nil {
		return DefaultArchiveAfterDays
	}
	return *s.ArchiveAfterDays
}

// ArchiveAfter is how long a finished job stays on the board before it moves
// to the archive.
func (s Server) ArchiveAfter() time.Duration {
	return time.Duration(s.EffectiveArchiveAfterDays()) * 24 * time.Hour
}

// Forge is one code host jobs work on: the gitea: or github: section. The
// control plane signs in with the host's token from its environment
// (GITEA_TOKEN or GITHUB_TOKEN), as the account allowed to merge into
// protected branches. Runners use their own token of the same name, for the
// account named by Handle, which must not be able to push to or merge into
// them.
type Forge struct {
	// URL is the host's base URL, such as https://gitea.example.com or
	// https://github.com.
	URL string `yaml:"url"`
	// Handle is the runner account's login. M-Factory ignores comments by it
	// and checks that it cannot get around branch protection.
	Handle       string   `yaml:"handle"`
	Repositories []string `yaml:"repositories"`
	// CAFile is a PEM file of certificate authorities to trust for URL, for an
	// instance behind a private CA.
	CAFile string `yaml:"ca_file"`
	// AutoMerge lets the publish step merge a pull request once its checks
	// pass and its review is clean. It is on unless set to false.
	AutoMerge *bool `yaml:"auto_merge"`
	// StewardRetries is how many times PR Steward automatically requeues a job
	// on the same branch when its pull request fails CI or hits a merge
	// conflict. It defaults to DefaultStewardRetries; 0 disables PR Steward.
	StewardRetries *int `yaml:"steward_retries"`
	// SingleAccount says the runners and the control plane use one account
	// on this host: the runner account also merges. Runs then skip the branch
	// protection check, so an agent can push to or merge into protected
	// branches itself. Only for sandboxes; off by default.
	SingleAccount bool `yaml:"single_account"`
	// Token is the control plane's token, from GITEA_TOKEN or GITHUB_TOKEN.
	// It is never in the file.
	Token string `yaml:"-"`
	// Kind is the section the settings came from. Empty means Gitea.
	Kind forge.Kind `yaml:"-"`
}

// Gitea is the gitea: section, and GitHub the github: section.
type (
	Gitea  = Forge
	GitHub = Forge
)

// ForgeKind is the kind of code host the section describes.
func (g Forge) ForgeKind() forge.Kind {
	if g.Kind == "" {
		return forge.DefaultKind
	}
	return g.Kind
}

// Section is the section's key in config.yaml: gitea or github.
func (g Forge) Section() string { return string(g.ForgeKind()) }

// Configured reports whether the code host is set.
func (g Forge) Configured() bool { return g.URL != "" }

// CheckCredentials reports whether the control plane has the code host's
// token when the host is set. Only the control plane calls it: runners read
// their own token.
func (g Forge) CheckCredentials() error {
	if !g.Configured() || g.Token != "" {
		return nil
	}
	return fmt.Errorf("%s: set %s to a token for the account that merges into protected branches", g.Section(), g.ForgeKind().TokenEnv())
}

// AutoMerges reports whether jobs may merge their own pull requests.
func (g Forge) AutoMerges() bool { return g.AutoMerge == nil || *g.AutoMerge }

// StewardRetryLimit reports how many automatic PR Steward retries are allowed.
// It defaults to DefaultStewardRetries when omitted; 0 disables PR Steward.
func (g Forge) StewardRetryLimit() int {
	if g.StewardRetries == nil {
		return DefaultStewardRetries
	}
	return *g.StewardRetries
}

// HasRepository reports whether repository is listed, in any case, and
// returns it as listed.
func (g Forge) HasRepository(repository string) (string, bool) {
	for _, listed := range g.Repositories {
		if strings.EqualFold(listed, repository) {
			return listed, true
		}
	}
	return "", false
}

const (
	defaultGiteaIssuesLabel       = "m-factory"
	defaultGiteaIssuesPollSeconds = 60
	minGiteaIssuesPollSeconds     = 10
	defaultGiteaIssuesJobsPerHour = 10
)

func validGiteaRepo(repo string) bool { return forge.ValidRepositoryName(repo) }

// ForgeIssues starts jobs from open issues carrying a trigger label, by
// polling the code host's REST API on an interval: the gitea_issues: section.
// GitHub issues are not a job source. It is off until allowed_users is
// configured.
type ForgeIssues struct {
	// Label is the Gitea label whose application queues a job. Defaults to "m-factory".
	Label string `yaml:"label"`
	// InProgressLabel is an optional label added when a job starts and removed
	// when the job returns, fails, or finishes.
	InProgressLabel string `yaml:"in_progress_label"`
	// AllowedUsers are the Gitea logins whose label applications start jobs
	// and whose comments trigger follow-up runs. Required when enabled.
	AllowedUsers []string `yaml:"allowed_users"`
	// Repositories is an optional subset of gitea.repositories to watch.
	// When omitted, all repositories in gitea.repositories are watched.
	Repositories []string `yaml:"repositories"`
	// Pipeline is the pipeline Gitea issues jobs use. Defaults to server.default_pipeline.
	Pipeline string `yaml:"pipeline"`
	// Preset is a backwards-compatible alias for Pipeline.
	Preset string `yaml:"preset"`
	// PollSeconds is how often M-Factory polls Gitea issues, in seconds. Defaults to 60.
	PollSeconds int `yaml:"poll_seconds"`
	// MaxJobsPerHour caps the jobs Gitea issues can start in any hour. Defaults to 10.
	MaxJobsPerHour int `yaml:"max_jobs_per_hour"`
}

// GiteaIssues is the gitea_issues: section.
type GiteaIssues = ForgeIssues

// Enabled reports whether M-Factory takes work from the code host's issues.
func (g ForgeIssues) Enabled() bool { return len(g.AllowedUsers) > 0 }

// EffectivePipeline returns the configured Gitea issues pipeline name,
// resolving pipeline or legacy preset. Empty means fall back to server.default_pipeline.
func (g ForgeIssues) EffectivePipeline() string {
	if value := strings.TrimSpace(g.Pipeline); value != "" {
		return value
	}
	return strings.TrimSpace(g.Preset)
}

// EffectiveLabel returns the configured trigger label, or the default ("m-factory").
func (g ForgeIssues) EffectiveLabel() string {
	if g.Label == "" {
		return defaultGiteaIssuesLabel
	}
	return g.Label
}

// PollInterval returns how often M-Factory polls Gitea issues.
func (g ForgeIssues) PollInterval() time.Duration {
	if g.PollSeconds <= 0 {
		return defaultGiteaIssuesPollSeconds * time.Second
	}
	return time.Duration(g.PollSeconds) * time.Second
}

// EffectiveMaxJobsPerHour returns the configured hourly job cap, or the default (10).
func (g ForgeIssues) EffectiveMaxJobsPerHour() int {
	if g.MaxJobsPerHour <= 0 {
		return defaultGiteaIssuesJobsPerHour
	}
	return g.MaxJobsPerHour
}

// Environment variables for Gitea OAuth sign-in and one-time admin bootstrap.
const (
	GiteaOAuthClientIDEnv     = "GITEA_OAUTH_CLIENT_ID"
	GiteaOAuthClientSecretEnv = "GITEA_OAUTH_CLIENT_SECRET"
	BootstrapAdminEnv         = "M_FACTORY_BOOTSTRAP_ADMIN"
)

// AuthGitea configures Gitea OAuth for human browser sign-in.
type AuthGitea struct {
	Enabled      bool   `yaml:"enabled"`
	ClientID     string `yaml:"-"`
	ClientSecret string `yaml:"-"`
}

// Auth configures human sign-in, public deployment guardrails, and initial admin bootstrap.
type Auth struct {
	// DisableTokenSignin disables quickstart token sign-in (POST /api/v1/session).
	// Defaults to true when auth.gitea.enabled is true, and false otherwise.
	DisableTokenSignin *bool `yaml:"disable_token_signin"`
	// AllowTokenOnlyPublic explicitly permits token-only auth on a non-loopback public_url.
	AllowTokenOnlyPublic bool `yaml:"allow_token_only_public"`
	// BootstrapAdmin names the one-time initial admin in "gitea:<login>" format.
	// M_FACTORY_BOOTSTRAP_ADMIN overrides the YAML value when set.
	BootstrapAdmin string    `yaml:"bootstrap_admin"`
	Gitea          AuthGitea `yaml:"gitea"`
}

// TokenSigninEnabled reports whether POST /api/v1/session accepts operator tokens.
func (a Auth) TokenSigninEnabled() bool {
	if a.DisableTokenSignin != nil {
		return !*a.DisableTokenSignin
	}
	return !a.Gitea.Enabled
}

// CheckCredentials verifies that required OAuth secrets are present in the
// environment when Gitea OAuth is enabled. Only the control plane calls this.
func (a Auth) CheckCredentials() error {
	if !a.Gitea.Enabled {
		return nil
	}
	if a.Gitea.ClientID == "" || a.Gitea.ClientSecret == "" {
		return fmt.Errorf("auth.gitea: set both %s and %s when auth.gitea.enabled is true", GiteaOAuthClientIDEnv, GiteaOAuthClientSecretEnv)
	}
	return nil
}

// Notify posts a JSON message to a webhook when a job needs a person: when its
// pull request waits for a person or the job fails.
type Notify struct {
	Webhook string `yaml:"webhook"`
}

// AIHarnesses are the harnesses the AI chat can run, in the order the chat
// tries them when ai.harness is not set: the first one installed answers.
var AIHarnesses = []string{"codex", "claude", "pi"}

const (
	// DefaultAIHarness is the harness the AI chat reports as missing when
	// ai.harness is not set and none of AIHarnesses is installed.
	DefaultAIHarness = "codex"
	defaultAITimeout = 15 * time.Minute
	maxAITimeout     = 2 * time.Hour
)

// AI configures the AI page: a chat with a coding agent that edits the
// configuration directory and reads the connected repositories. The control
// plane runs the agent itself, on its own machine.
type AI struct {
	// Harness is the agent that answers: codex, claude or pi. Empty means the
	// first of them that is installed, in that order.
	Harness string `yaml:"harness"`
	// Model is the model to ask for. Empty means the harness's default.
	Model string `yaml:"model"`
	// Timeout bounds one answer, such as 15m (the default).
	Timeout string `yaml:"timeout"`
	timeout time.Duration
}

// AnswerTimeout is how long one answer may take.
func (a AI) AnswerTimeout() time.Duration {
	if a.timeout <= 0 {
		return defaultAITimeout
	}
	return a.timeout
}

// EffectiveHarness is the configured harness. When none is set it is the first
// of AIHarnesses whose program lookPath finds (exec.LookPath when nil), or
// DefaultAIHarness when none is installed.
func (a AI) EffectiveHarness(lookPath func(string) (string, error)) string {
	if a.Harness != "" {
		return a.Harness
	}
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	for _, name := range AIHarnesses {
		if _, err := lookPath(name); err == nil {
			return name
		}
	}
	return DefaultAIHarness
}

func applyAIDefaults(ai AI) (AI, error) {
	ai.Harness = strings.TrimSpace(ai.Harness)
	ai.Model = strings.TrimSpace(ai.Model)
	if ai.Harness != "" && !slices.Contains(AIHarnesses, ai.Harness) {
		return AI{}, fmt.Errorf("ai.harness: %q is not supported (use %s)", ai.Harness, strings.Join(AIHarnesses, " or "))
	}
	ai.timeout = defaultAITimeout
	if value := strings.TrimSpace(ai.Timeout); value != "" {
		timeout, err := time.ParseDuration(value)
		if err != nil || timeout <= 0 || timeout > maxAITimeout {
			return AI{}, fmt.Errorf("ai.timeout: %q must be a duration between 1s and %s, such as 15m", value, maxAITimeout)
		}
		ai.timeout = timeout
	}
	return ai, nil
}

type Config struct {
	Server      Server      `yaml:"server"`
	AI          AI          `yaml:"ai"`
	Auth        Auth        `yaml:"auth"`
	Gitea       Gitea       `yaml:"gitea"`
	GiteaIssues GiteaIssues `yaml:"gitea_issues"`
	GitHub      GitHub      `yaml:"github"`
	Notify      Notify      `yaml:"notify"`
	path        string
}

func (c Config) Path() string { return c.path }

// ForgeSettings is the section for a kind of code host, with its Kind set.
func (c Config) ForgeSettings(kind forge.Kind) Forge {
	settings := c.Gitea
	if kind == forge.GitHub {
		settings = c.GitHub
	}
	settings.Kind = kind
	return settings
}

// SetForgeSettings puts settings in the section for kind.
func (c *Config) SetForgeSettings(kind forge.Kind, settings Forge) {
	settings.Kind = kind
	if kind == forge.GitHub {
		c.GitHub = settings
	} else {
		c.Gitea = settings
	}
}

// Forges are the code hosts that are set, Gitea first.
func (c Config) Forges() []Forge {
	var forges []Forge
	for _, kind := range forge.Kinds {
		if settings := c.ForgeSettings(kind); settings.Configured() {
			forges = append(forges, settings)
		}
	}
	return forges
}

// Repositories lists the repositories of every code host, Gitea's first.
func (c Config) Repositories() []string {
	var repositories []string
	for _, kind := range forge.Kinds {
		repositories = append(repositories, c.ForgeSettings(kind).Repositories...)
	}
	return repositories
}

// RepositoryForge finds which code host lists repository, in any case, and
// returns the name as listed.
func (c Config) RepositoryForge(repository string) (forge.Kind, string, bool) {
	for _, kind := range forge.Kinds {
		if listed, ok := c.ForgeSettings(kind).HasRepository(repository); ok {
			return kind, listed, true
		}
	}
	return "", "", false
}

// IssuesSettings is the issues section for a kind of code host. Only Gitea
// issues start jobs; GitHub has none.
func (c Config) IssuesSettings(kind forge.Kind) ForgeIssues {
	if kind == forge.GitHub {
		return ForgeIssues{}
	}
	return c.GiteaIssues
}

func LoadConfig(path string) (Config, error) {
	if path == "" {
		defaultPath, err := configfile.DefaultPath("config.yaml")
		if err != nil {
			return Config{}, err
		}
		path = defaultPath
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return Config{}, fmt.Errorf("resolve M-Factory config: %w", err)
	}
	mFactoryConfig := Config{path: absPath}
	if err := configfile.DecodeFile(absPath, &mFactoryConfig); err != nil {
		return Config{}, err
	}
	mFactoryConfig.Server.configDir = filepath.Dir(absPath)
	mFactoryConfig.Server, err = applyServerDefaults(mFactoryConfig.Server, os.Getenv)
	if err != nil {
		return Config{}, err
	}
	mFactoryConfig.Auth, err = applyAuthDefaults(mFactoryConfig.Auth, os.Getenv)
	if err != nil {
		return Config{}, err
	}
	mFactoryConfig.Gitea, err = applyForgeDefaults(forge.Gitea, mFactoryConfig.Gitea, mFactoryConfig.Server.configDir, os.Getenv)
	if err != nil {
		return Config{}, err
	}
	mFactoryConfig.GitHub, err = applyForgeDefaults(forge.GitHub, mFactoryConfig.GitHub, mFactoryConfig.Server.configDir, os.Getenv)
	if err != nil {
		return Config{}, err
	}
	if err := checkUniqueRepositories(mFactoryConfig.Gitea, mFactoryConfig.GitHub); err != nil {
		return Config{}, err
	}
	mFactoryConfig.Server.DefaultRepository = strings.TrimSpace(mFactoryConfig.Server.DefaultRepository)
	if repo := mFactoryConfig.Server.DefaultRepository; repo != "" && !forge.ValidRepositoryName(repo) {
		return Config{}, fmt.Errorf("server.default_repository: %q must be owner/name", repo)
	}
	mFactoryConfig.GiteaIssues, err = applyIssuesDefaults(mFactoryConfig.GiteaIssues, mFactoryConfig.Gitea)
	if err != nil {
		return Config{}, err
	}
	mFactoryConfig.Notify, err = applyNotifyDefaults(mFactoryConfig.Notify, os.Getenv)
	if err != nil {
		return Config{}, err
	}
	mFactoryConfig.AI, err = applyAIDefaults(mFactoryConfig.AI)
	if err != nil {
		return Config{}, err
	}
	return mFactoryConfig, nil
}

func applyServerDefaults(server Server, getenv func(string) string) (Server, error) {
	server.PublicURL = strings.TrimSpace(server.PublicURL)
	if server.PublicURL != "" {
		parsed, err := url.Parse(server.PublicURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return Server{}, fmt.Errorf("server.public_url: %q must be an http or https URL (for example, https://m-factory.example.com)", server.PublicURL)
		}
		server.PublicURL = strings.TrimRight(server.PublicURL, "/")
	}
	server.Listen = strings.TrimSpace(server.Listen)
	if server.Listen == "" {
		var port string
		var cloudRun bool
		if getenv != nil {
			port = strings.TrimSpace(getenv("PORT"))
			cloudRun = strings.TrimSpace(getenv("K_SERVICE")) != ""
		}
		if port != "" && (cloudRun || server.PublicURL != "") {
			p, err := strconv.Atoi(port)
			if err != nil || p < 1 || p > 65535 {
				return Server{}, fmt.Errorf("PORT must be an integer between 1 and 65535 (got %q)", port)
			}
			server.Listen = ":" + port
		} else {
			server.Listen = defaultListen
		}
	} else {
		_, portStr, err := net.SplitHostPort(server.Listen)
		if err != nil {
			return Server{}, fmt.Errorf("server.listen: %q must be host:port (for example, %s)", server.Listen, defaultListen)
		}
		p, err := strconv.Atoi(portStr)
		if err != nil || p < 0 || p > 65535 {
			return Server{}, fmt.Errorf("server.listen: port %q must be an integer between 0 and 65535 (for example, %s)", portStr, defaultListen)
		}
	}
	if server.TrustedProxyHops < 0 || server.TrustedProxyHops > MaxTrustedProxyHops {
		return Server{}, fmt.Errorf("server.trusted_proxy_hops must be between 0 and %d", MaxTrustedProxyHops)
	}
	server.DefaultPipeline = strings.TrimSpace(server.DefaultPipeline)
	server.DefaultPreset = strings.TrimSpace(server.DefaultPreset)
	if server.DefaultPipeline != "" && server.DefaultPreset != "" {
		return Server{}, errors.New("server: cannot set both default_pipeline and default_preset")
	}
	effectiveDefault := server.DefaultPipeline
	if effectiveDefault == "" {
		effectiveDefault = server.DefaultPreset
	}
	if effectiveDefault == "" {
		effectiveDefault = defaultPreset
	}
	server.DefaultPipeline = effectiveDefault
	server.DefaultPreset = effectiveDefault
	server.runTimeout = defaultRunTimeout
	if server.RunTimeout != "" {
		timeout, err := time.ParseDuration(server.RunTimeout)
		if err != nil {
			return Server{}, fmt.Errorf("server.run_timeout: %w (for example, 60m)", err)
		}
		if timeout <= 0 {
			return Server{}, errors.New("server.run_timeout must be positive (for example, 60m)")
		}
		server.runTimeout = timeout
	}
	if server.RetentionDays != nil {
		if *server.RetentionDays < 1 || *server.RetentionDays > MaxRetentionDays {
			return Server{}, fmt.Errorf("server.retention_days must be between 1 and %d", MaxRetentionDays)
		}
	}
	if server.CheckpointRetentionDays != nil {
		if *server.CheckpointRetentionDays < 1 || *server.CheckpointRetentionDays > MaxRetentionDays {
			return Server{}, fmt.Errorf("server.checkpoint_retention_days must be between 1 and %d", MaxRetentionDays)
		}
	}
	if server.ArchiveAfterDays != nil {
		if *server.ArchiveAfterDays < 1 || *server.ArchiveAfterDays > MaxRetentionDays {
			return Server{}, fmt.Errorf("server.archive_after_days must be between 1 and %d", MaxRetentionDays)
		}
	}
	server.Language = strings.TrimSpace(server.Language)
	if server.Language != "" && !ValidLanguage(server.Language) {
		return Server{}, fmt.Errorf("server.language must be one of %s, not %q", strings.Join(Languages, ", "), server.Language)
	}
	if (server.TLSCert == "") != (server.TLSKey == "") {
		return Server{}, errors.New("server: tls_cert and tls_key must be set together")
	}
	if getenv != nil {
		if envDB := strings.TrimSpace(getenv(DatabaseURLEnv)); envDB != "" {
			server.Database = envDB
		}
	}
	if server.Database == "" {
		server.Database = filepath.FromSlash(defaultDatabase)
	}
	if server.Factory == "" {
		server.Factory = defaultFactoryDir
	}
	var err error
	for _, path := range []*string{&server.Database, &server.Factory, &server.TLSCert, &server.TLSKey} {
		if *path == "" {
			continue
		}
		if path == &server.Database && IsPostgresURL(*path) {
			continue
		}
		*path, err = configfile.ResolvePath(*path, server.configDir)
		if err != nil {
			return Server{}, err
		}
	}
	return server, nil
}

func applyAuthDefaults(auth Auth, getenv func(string) string) (Auth, error) {
	// Read OAuth credentials from env here, checked by Auth.CheckCredentials
	// when the control plane starts (so CLI commands work without secrets set).
	auth.Gitea.ClientID = strings.TrimSpace(getenv(GiteaOAuthClientIDEnv))
	auth.Gitea.ClientSecret = strings.TrimSpace(getenv(GiteaOAuthClientSecretEnv))

	if envBootstrap := strings.TrimSpace(getenv(BootstrapAdminEnv)); envBootstrap != "" {
		auth.BootstrapAdmin = envBootstrap
	} else {
		auth.BootstrapAdmin = strings.TrimSpace(auth.BootstrapAdmin)
	}
	if auth.BootstrapAdmin != "" {
		lower := strings.ToLower(auth.BootstrapAdmin)
		login, ok := strings.CutPrefix(lower, "gitea:")
		login = strings.TrimSpace(login)
		if !ok || login == "" || strings.ContainsAny(login, " \t\r\n/") {
			return Auth{}, errors.New(`auth.bootstrap_admin must be in "gitea:<login>" format`)
		}
		auth.BootstrapAdmin = "gitea:" + login
	}
	return auth, nil
}

// applyIssuesDefaults checks the gitea_issues section against the gitea
// section.
func applyIssuesDefaults(giteaIssues ForgeIssues, gitea Forge) (ForgeIssues, error) {
	section, host := gitea.Section()+"_issues", gitea.Section()
	name := gitea.ForgeKind().Name()
	configured := giteaIssues.Label != "" ||
		giteaIssues.InProgressLabel != "" ||
		giteaIssues.AllowedUsers != nil ||
		giteaIssues.Repositories != nil ||
		giteaIssues.Pipeline != "" ||
		giteaIssues.Preset != "" ||
		giteaIssues.PollSeconds != 0 ||
		giteaIssues.MaxJobsPerHour != 0
	if !configured {
		return ForgeIssues{}, nil
	}

	allowed := make([]string, 0, len(giteaIssues.AllowedUsers))
	for _, user := range giteaIssues.AllowedUsers {
		user = strings.TrimSpace(user)
		if user == "" {
			continue
		}
		if strings.ContainsAny(user, " \t\r\n/") {
			return ForgeIssues{}, fmt.Errorf("%s: invalid %s login %q in allowed_users", section, name, user)
		}
		allowed = append(allowed, user)
	}
	if len(allowed) == 0 {
		return ForgeIssues{}, fmt.Errorf("%s: list the %s logins allowed to label issues in allowed_users", section, name)
	}
	giteaIssues.AllowedUsers = allowed

	giteaIssues.Label = strings.TrimSpace(giteaIssues.Label)
	if giteaIssues.Label == "" {
		giteaIssues.Label = defaultGiteaIssuesLabel
	}
	giteaIssues.InProgressLabel = strings.TrimSpace(giteaIssues.InProgressLabel)
	if giteaIssues.InProgressLabel != "" && strings.EqualFold(giteaIssues.InProgressLabel, giteaIssues.Label) {
		return ForgeIssues{}, fmt.Errorf("%s: in_progress_label must differ from label", section)
	}
	giteaIssues.Pipeline = strings.TrimSpace(giteaIssues.Pipeline)
	giteaIssues.Preset = strings.TrimSpace(giteaIssues.Preset)
	if giteaIssues.Pipeline != "" && giteaIssues.Preset != "" {
		return ForgeIssues{}, fmt.Errorf("%s: cannot set both pipeline and preset", section)
	}
	effectivePipeline := giteaIssues.Pipeline
	if effectivePipeline == "" {
		effectivePipeline = giteaIssues.Preset
	}
	giteaIssues.Pipeline = effectivePipeline
	giteaIssues.Preset = effectivePipeline

	if giteaIssues.PollSeconds < 0 {
		return ForgeIssues{}, fmt.Errorf("%s: poll_seconds must be at least %d", section, minGiteaIssuesPollSeconds)
	}
	if giteaIssues.PollSeconds == 0 {
		giteaIssues.PollSeconds = defaultGiteaIssuesPollSeconds
	} else if giteaIssues.PollSeconds < minGiteaIssuesPollSeconds {
		return ForgeIssues{}, fmt.Errorf("%s: poll_seconds must be at least %d", section, minGiteaIssuesPollSeconds)
	}

	if giteaIssues.MaxJobsPerHour < 0 {
		return ForgeIssues{}, fmt.Errorf("%s: max_jobs_per_hour must be positive", section)
	}
	if giteaIssues.MaxJobsPerHour == 0 {
		giteaIssues.MaxJobsPerHour = defaultGiteaIssuesJobsPerHour
	}

	if len(giteaIssues.Repositories) > 0 {
		repos := make([]string, 0, len(giteaIssues.Repositories))
		for _, repo := range giteaIssues.Repositories {
			repo = strings.TrimSpace(repo)
			if !validGiteaRepo(repo) {
				return ForgeIssues{}, fmt.Errorf("%s.repositories: invalid repository %q", section, repo)
			}
			canonical := ""
			for _, listed := range gitea.Repositories {
				if strings.EqualFold(listed, repo) {
					canonical = listed
					break
				}
			}
			if canonical == "" {
				return ForgeIssues{}, fmt.Errorf("%s.repositories: %s must also be listed in %s.repositories", section, repo, host)
			}
			dup := false
			for _, seen := range repos {
				if strings.EqualFold(seen, canonical) {
					dup = true
					break
				}
			}
			if !dup {
				repos = append(repos, canonical)
			}
		}
		giteaIssues.Repositories = repos
	} else {
		if len(gitea.Repositories) == 0 {
			return ForgeIssues{}, fmt.Errorf("%s: set at least one repository in %s.repositories", section, host)
		}
		giteaIssues.Repositories = nil
	}

	if !gitea.Configured() {
		return ForgeIssues{}, fmt.Errorf("%s: set %s.url to the %s instance the issues live on", section, host, name)
	}
	return giteaIssues, nil
}

func applyNotifyDefaults(notify Notify, getenv func(string) string) (Notify, error) {
	if getenv != nil {
		if envWebhook := strings.TrimSpace(getenv(NotifyWebhookEnv)); envWebhook != "" {
			notify.Webhook = envWebhook
		}
	}
	notify.Webhook = strings.TrimSpace(notify.Webhook)
	if notify.Webhook == "" {
		return notify, nil
	}
	parsed, err := url.Parse(notify.Webhook)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return Notify{}, errors.New("notify.webhook must be an http or https URL")
	}
	return notify, nil
}

// applyForgeDefaults checks a code host's section. github.url defaults to
// https://github.com once anything else in the section is set.
func applyForgeDefaults(kind forge.Kind, gitea Forge, base string, getenv func(string) string) (Forge, error) {
	gitea.Kind = kind
	section := gitea.Section()
	gitea.URL = strings.TrimSpace(gitea.URL)
	gitea.Handle = strings.TrimSpace(gitea.Handle)
	if gitea.URL == "" && kind.DefaultURL() != "" && (gitea.Handle != "" || len(gitea.Repositories) > 0 || strings.TrimSpace(gitea.CAFile) != "" || gitea.AutoMerge != nil || gitea.StewardRetries != nil) {
		gitea.URL = kind.DefaultURL()
	}
	if gitea.URL != "" {
		parsed, err := forge.ParseURL(gitea.URL)
		if err != nil {
			return Forge{}, fmt.Errorf("%s.url: %w", section, err)
		}
		gitea.URL = parsed.String()
	} else if len(gitea.Repositories) > 0 {
		return Forge{}, fmt.Errorf("%s.url: set it to the Gitea instance gitea.repositories live on, such as https://gitea.example.com", section)
	}
	if len(gitea.Repositories) > 0 {
		repos := make([]string, 0, len(gitea.Repositories))
		for _, repo := range gitea.Repositories {
			repo = strings.TrimSpace(repo)
			if !validGiteaRepo(repo) {
				return Forge{}, fmt.Errorf("%s.repositories: invalid repository %q (expected owner/name)", section, repo)
			}
			repos = append(repos, repo)
		}
		gitea.Repositories = repos
	}
	if gitea.StewardRetries != nil {
		if *gitea.StewardRetries < 0 || *gitea.StewardRetries > MaxStewardRetries {
			return Forge{}, fmt.Errorf("%s.steward_retries must be between 0 and %d", section, MaxStewardRetries)
		}
	}
	if gitea.CAFile = strings.TrimSpace(gitea.CAFile); gitea.CAFile != "" {
		path, err := configfile.ResolvePath(gitea.CAFile, base)
		if err != nil {
			return Forge{}, fmt.Errorf("%s.ca_file: %w", section, err)
		}
		gitea.CAFile = path
	}
	if getenv != nil {
		gitea.Token = strings.TrimSpace(getenv(kind.TokenEnv()))
	}
	return gitea, nil
}

// checkUniqueRepositories refuses an owner/name listed on both code hosts:
// links, the API, automations and the CLI name a repository by owner/name
// alone, so it must say which host it means.
func checkUniqueRepositories(gitea, github Forge) error {
	for _, repository := range github.Repositories {
		if listed, ok := gitea.HasRepository(repository); ok {
			return fmt.Errorf("repository %s is listed in both gitea.repositories and github.repositories (as %s); a repository name must be unique across code hosts, so list it under one of them", repository, listed)
		}
	}
	return nil
}
