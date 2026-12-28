package metrics

// The metrics M-Factory's code records as it runs. GET /metrics also reports
// gauges it reads from the database on each scrape; see
// controlplane/server/metrics_http.go.
var (
	// HTTPRequests counts the control plane's answers by route pattern (the
	// ServeMux pattern, never the raw path) and status class.
	HTTPRequests = Default.Counter("m_factory_http_requests_total",
		"HTTP requests the control plane answered, by route pattern and status class.", "route", "code")
	// HTTPDuration is how long the control plane took to answer, by route
	// pattern.
	HTTPDuration = Default.Histogram("m_factory_http_request_duration_seconds",
		"How long the control plane took to answer HTTP requests, by route pattern.",
		[]float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}, "route")
	// ForgeRequests counts requests to a code host's API, by code host kind.
	ForgeRequests = Default.Counter("m_factory_forge_requests_total",
		"Requests sent to a code host's API, by code host (gitea or github).", "forge")
	// ForgeErrors counts failed code host requests by code host kind and
	// error kind: rate_limit, auth, timeout or other.
	ForgeErrors = Default.Counter("m_factory_forge_errors_total",
		"Failed code host API requests, by code host and kind (rate_limit, auth, timeout, other).", "forge", "kind")
	// LeasesExpired counts runs interrupted because their runner stopped
	// sending heartbeats.
	LeasesExpired = Default.Counter("m_factory_run_leases_expired_total",
		"Runs interrupted because their lease expired without a heartbeat from the runner.")
	// EngineTickErrors counts engine ticks that failed.
	EngineTickErrors = Default.Counter("m_factory_engine_tick_errors_total",
		"Engine ticks (lease expiry, gates, triggers, queueing) that returned an error.")
)

// Forge error kinds, the kind label of ForgeErrors.
const (
	ForgeErrorRateLimit = "rate_limit"
	ForgeErrorAuth      = "auth"
	ForgeErrorTimeout   = "timeout"
	ForgeErrorOther     = "other"
)
