package server

import (
	"bytes"
	"context"
	"net/http"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/metrics"
)

// metricsQueryTimeout bounds the database read behind one scrape.
const metricsQueryTimeout = 2 * time.Second

// metrics answers GET /metrics in the Prometheus text exposition format. It
// needs a token with at least read scope, like every other read route: a
// scraper sends one as a bearer token. Job and run counts are read from the
// database on each scrape with one grouped query each.
func (s *Server) metrics(w http.ResponseWriter, r *http.Request, _ string) {
	var body bytes.Buffer
	_ = metrics.WriteGauge(&body, "m_factory_build_info", "The running M-Factory version; the value is always 1.",
		metrics.Sample{Labels: []string{"version", s.version}, Value: 1})
	_ = metrics.WriteGauge(&body, "m_factory_leader", "1 while this instance holds the leader lease and runs the engine, else 0.",
		metrics.Sample{Value: boolValue(s.leader.Load())})
	if s.store != nil {
		ctx, cancel := context.WithTimeout(r.Context(), metricsQueryTimeout)
		counts, err := s.store.Counts(ctx)
		cancel()
		_ = metrics.WriteGauge(&body, "m_factory_database_up", "1 when the last read of job counts from the database succeeded, else 0.",
			metrics.Sample{Value: boolValue(err == nil)})
		if err == nil {
			writeCounts(&body, counts)
		}
	}
	if err := metrics.Default.Write(&body); err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	w.Header().Set("Content-Type", metrics.ContentType)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body.Bytes())
}

func writeCounts(body *bytes.Buffer, counts tickets.Counts) {
	samples := make([]metrics.Sample, 0, len(tickets.States))
	seen := map[tickets.State]bool{}
	for _, state := range tickets.States {
		seen[state] = true
		samples = append(samples, metrics.Sample{Labels: []string{"state", string(state)}, Value: float64(counts.Jobs[state])})
	}
	for state, count := range counts.Jobs {
		if !seen[state] {
			samples = append(samples, metrics.Sample{Labels: []string{"state", string(state)}, Value: float64(count)})
		}
	}
	_ = metrics.WriteGauge(body, "m_factory_jobs", "Jobs by state.", samples...)
	_ = metrics.WriteGauge(body, "m_factory_runs_queued", "Runs waiting for a runner.", metrics.Sample{Value: float64(counts.QueuedRuns)})
	_ = metrics.WriteGauge(body, "m_factory_runs_active", "Runs a runner is running.", metrics.Sample{Value: float64(counts.ActiveRuns)})
}

func boolValue(value bool) float64 {
	if value {
		return 1
	}
	return 0
}

// routeKey holds, in a request's context, where the route pattern the
// ServeMux matched is written for httpMetrics.
type routeKey struct{}

// countRequests counts every answer by route pattern and status class and
// times it. The route is the ServeMux pattern, such as
// "GET /api/v1/tickets/{id}", never the raw path, so job IDs cannot grow the
// number of series; a request no pattern served is counted as "unmatched".
func countRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started := time.Now()
		route := new(string)
		recorder := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(recorder, r.WithContext(context.WithValue(r.Context(), routeKey{}, route)))
		pattern := *route
		if pattern == "" {
			pattern = "unmatched"
		}
		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		metrics.HTTPRequests.Inc(pattern, metrics.StatusClass(status))
		metrics.HTTPDuration.Observe(time.Since(started).Seconds(), pattern)
	})
}

// recordRoute passes on the pattern mux matched to countRequests.
func recordRoute(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mux.ServeHTTP(w, r)
		if route, ok := r.Context().Value(routeKey{}).(*string); ok {
			*route = r.Pattern
		}
	})
}

// statusRecorder remembers the status a handler answered with. Unwrap lets
// http.ResponseController reach the connection for flushes and deadlines.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	if r.status == 0 && status >= http.StatusOK {
		r.status = status
	}
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(body []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(body)
}

func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
