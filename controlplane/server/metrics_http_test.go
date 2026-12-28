package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/metrics"
)

func TestMetricsNeedAReadTokenAndReportJobsRunsAndRoutes(t *testing.T) {
	f := newFixture(t)
	if response, body := f.call(t, http.MethodGet, "/metrics", "", nil); response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous /metrics = %d: %s", response.StatusCode, body)
	}
	runnerToken, err := f.store.CreateToken(t.Context(), "scraper-runner", tickets.RoleRunner)
	if err != nil {
		t.Fatal(err)
	}
	if response, body := f.call(t, http.MethodGet, "/metrics", runnerToken, nil); response.StatusCode != http.StatusForbidden {
		t.Fatalf("runner token /metrics = %d: %s", response.StatusCode, body)
	}

	f.queueRun(t)
	ticket, _, err := f.store.CreateTicket(t.Context(), tickets.NewTicket{Source: "api", Repo: "owner/repo", Title: "T", Body: "Do it", Agent: "default", CreatedBy: "alice", SourceKey: "second"})
	if err != nil {
		t.Fatal(err)
	}
	readToken := f.newScopedToken(t, "scraper", tickets.ScopeRead)
	if response, body := f.call(t, http.MethodGet, "/api/v1/tickets/"+ticket.ID, readToken, nil); response.StatusCode != http.StatusOK {
		t.Fatalf("get ticket = %d: %s", response.StatusCode, body)
	}
	before := metrics.HTTPRequests.Value("GET /api/v1/tickets/{id}", "2xx")
	f.call(t, http.MethodGet, "/api/v1/tickets/"+ticket.ID, readToken, nil)
	if after := metrics.HTTPRequests.Value("GET /api/v1/tickets/{id}", "2xx"); after != before+1 {
		t.Fatalf("ticket route count went from %d to %d, want one more", before, after)
	}
	f.call(t, http.MethodGet, "/no/such/route/"+ticket.ID, readToken, nil)

	response, body := f.call(t, http.MethodGet, "/metrics", readToken, nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("/metrics = %d: %s", response.StatusCode, body)
	}
	if got := response.Header.Get("Content-Type"); got != metrics.ContentType {
		t.Fatalf("Content-Type = %q", got)
	}
	text := string(body)
	for _, want := range []string{
		`m_factory_build_info{version="v1.2.3"} 1`,
		"m_factory_leader 0",
		"m_factory_database_up 1",
		`m_factory_jobs{state="working"} 2`,
		`m_factory_jobs{state="done"} 0`,
		"m_factory_runs_queued 0",
		"m_factory_runs_active 1",
		`m_factory_http_requests_total{route="GET /api/v1/tickets/{id}",code="2xx"}`,
		`m_factory_http_requests_total{route="GET /metrics",code="4xx"}`,
		`m_factory_http_request_duration_seconds_bucket{route="GET /api/v1/tickets/{id}",le="+Inf"}`,
		"# TYPE m_factory_forge_requests_total counter",
		"# TYPE m_factory_forge_errors_total counter",
		"# TYPE m_factory_run_leases_expired_total counter",
		"# TYPE m_factory_engine_tick_errors_total counter",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("/metrics lacks %q", want)
		}
	}
	if strings.Contains(text, ticket.ID) {
		t.Fatalf("/metrics names a raw path with job ID %s; routes must be patterns", ticket.ID)
	}
}

func TestMetricsReportTheDatabaseDown(t *testing.T) {
	f := newFixture(t)
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	// Checking a token needs the database too, so ask the handler directly.
	recorder := httptest.NewRecorder()
	f.server.metrics(recorder, httptest.NewRequest(http.MethodGet, "/metrics", nil), "")
	text := recorder.Body.String()
	if recorder.Code != http.StatusOK || !strings.Contains(text, "m_factory_database_up 0") || strings.Contains(text, "m_factory_jobs{") || !strings.Contains(text, "m_factory_build_info") {
		t.Fatalf("/metrics with the database down = %d:\n%s", recorder.Code, text)
	}
}
