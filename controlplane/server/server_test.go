package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/harness"
	"github.com/codedone-organization/m-factory/shared/protocol"
	"github.com/codedone-organization/m-factory/shared/ship"
	"github.com/codedone-organization/m-factory/testkit/fakeforge"
)

type fixture struct {
	server *Server
	store  *tickets.Store
	http   *httptest.Server
	token  string
	gitea  *fakeforge.Forge
}

// testGitea is the fake Gitea of the running test, which testConfig points at.
var testGitea *fakeforge.Forge

// installGitea starts a fake Gitea for the test. The control plane's token
// belongs to "merger", the account in the default branch's merge allowlist.
func installGitea(t *testing.T) *fakeforge.Forge {
	t.Helper()
	g := fakeforge.Start(t, "merger", "merger-token")
	testGitea = g
	t.Cleanup(func() {
		if testGitea == g {
			testGitea = nil
		}
	})
	return g
}

func newFixture(t *testing.T) *fixture {
	fake := installGitea(t)
	t.Helper()
	store := openTestStore(t)
	server, err := New(testConfig(), store, testFactory(), "v1.2.3", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	token, err := store.CreateToken(t.Context(), "runner-1", tickets.RoleAll)
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(server.Handler())
	t.Cleanup(web.Close)
	return &fixture{server: server, store: store, http: web, token: token, gitea: fake}
}

func testConfig() config.Config {
	var loaded config.Config
	loaded.Server.Listen = "127.0.0.1:0"
	loaded.Server.DefaultPreset = "default"
	loaded.Gitea.Handle = "m-factory-bot"
	loaded.Gitea.URL = "http://127.0.0.1:1"
	loaded.Gitea.Token = "merger-token"
	if testGitea != nil {
		loaded.Gitea.URL = testGitea.URL()
	}
	return loaded
}

// mergerClient is the control plane's Gitea client for fake.
func mergerClient(t *testing.T, fake *fakeforge.Forge) forge.Host {
	t.Helper()
	client, err := forge.New(forge.Gitea, fake.URL(), "merger-token")
	if err != nil {
		t.Fatal(err)
	}
	return client
}

// testGiteaClient is a Gitea client for code that needs one but never calls
// Gitea in the test.
func testGiteaClient(t *testing.T) forge.Host {
	t.Helper()
	client, err := forge.New(forge.Gitea, "http://127.0.0.1:1", "merger-token")
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func testFactory() *factory.Factory {
	return &factory.Factory{Presets: map[string]factory.Preset{"default": {Name: "default", Steps: []protocol.Step{{Name: "work", Run: "true"}}}}}
}

func (f *fixture) call(t *testing.T, method, path, token string, body any) (*http.Response, []byte) {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(method, f.http.URL+path, bytes.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := f.http.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, _ := io.ReadAll(response.Body)
	return response, data
}

func (f *fixture) queueRun(t *testing.T) protocol.RunRequest {
	t.Helper()
	if _, _, err := f.store.CreateTicket(t.Context(), tickets.NewTicket{Source: "api", Repo: "owner/repo", Title: "T", Body: "Do it", Agent: "default", CreatedBy: "alice", SourceKey: "k"}); err != nil {
		t.Fatal(err)
	}
	if err := f.server.engine.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	response, body := f.call(t, http.MethodPost, "/api/v1/runners/poll", f.token, protocol.PollRequest{Harnesses: []string{protocol.StepsHarness}})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("poll = %d: %s", response.StatusCode, body)
	}
	var run protocol.RunRequest
	if err := json.Unmarshal(body, &run); err != nil {
		t.Fatal(err)
	}
	return run
}

func TestHealthzIsOpenAndReturnsVersion(t *testing.T) {
	f := newFixture(t)
	response, body := f.call(t, http.MethodGet, "/healthz", "", nil)
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body), "v1.2.3") {
		t.Fatalf("%d: %s", response.StatusCode, body)
	}
}

func TestNewRejectsMissingHandleAndUnknownDefaultPreset(t *testing.T) {
	loaded := testConfig()
	loaded.Gitea.Handle = ""
	if _, err := New(loaded, nil, testFactory(), "v", io.Discard); err == nil || !strings.Contains(err.Error(), "handle") {
		t.Fatalf("error = %v", err)
	}
	loaded = testConfig()
	loaded.Server.DefaultPreset = "ghost"
	if _, err := New(loaded, nil, testFactory(), "v", io.Discard); err == nil || !strings.Contains(err.Error(), "default_pipeline") {
		t.Fatalf("error = %v", err)
	}
}

func TestStaticUIIsOpenAndHasSecurityHeaders(t *testing.T) {
	f := newFixture(t)
	response, body := f.call(t, http.MethodGet, "/", "", nil)
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body), `<div id="root">`) {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
	if !strings.Contains(response.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") || response.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("headers = %v", response.Header)
	}
}

func TestRepositoriesRouteTellsTheUIItIsSignedIn(t *testing.T) {
	f := newFixture(t)
	f.connect(t)
	response, body := f.call(t, http.MethodGet, "/api/v1/repositories", f.token, nil)
	if response.StatusCode != http.StatusOK || !strings.Contains(string(body), "owner/repo") {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
}

func TestHeartbeatKeepsABusyRunnerInTheList(t *testing.T) {
	f := newFixture(t)
	now := time.Date(2026, 4, 15, 12, 0, 0, 0, time.UTC)
	f.store.SetClock(func() time.Time { return now })
	run := f.queueRun(t)
	contact := func() tickets.Runner {
		runners, _, err := f.store.Fleet(t.Context())
		if err != nil || len(runners) != 1 {
			t.Fatalf("runners = %+v, err = %v", runners, err)
		}
		return runners[0]
	}
	before := contact().LastContact
	now = now.Add(time.Second)
	if response, body := f.call(t, http.MethodPost, "/api/v1/runs/"+run.RunID+"/heartbeat", f.token, nil); response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d: %s", response.StatusCode, body)
	}
	status := contact()
	if !status.LastContact.After(before) || len(status.Harnesses) != 1 {
		t.Fatalf("status = %+v", status)
	}
}

func TestServeStopsOnCancellation(t *testing.T) {
	installGitea(t)
	store := openTestStore(t)
	server, err := New(testConfig(), store, testFactory(), "v", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	listening := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, func(address net.Addr) { listening <- address }) }()
	address := <-listening
	response, err := http.Get("http://" + address.String() + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("server did not stop")
	}
}

// The runners list names the agents a running job's current step runs, with
// their harness and model, so the board and Runners page can show them.
func TestRunnersListNamesTheCurrentStepsAgents(t *testing.T) {
	f := newFixture(t)
	f.server.factory = &factory.Factory{
		Presets: map[string]factory.Preset{"default": {Name: "default", Steps: []protocol.Step{{Name: "work", Run: "m-runner agent review"}}}},
		Agents:  map[string]harness.Agent{"review": {Name: "review", Harness: "agy", Model: "gemini-4-neon-high"}},
	}
	run := f.queueRun(t)
	event := json.RawMessage(`{"sequence":1,"time":"2026-01-02T03:04:05Z","type":"step.started","message":"name=work"}`)
	if response, body := f.call(t, http.MethodPost, "/api/v1/runs/"+run.RunID+"/events", f.token, protocol.RunEventBatch{Events: []json.RawMessage{event}}); response.StatusCode != http.StatusOK {
		t.Fatalf("events = %d: %s", response.StatusCode, body)
	}
	response, body := f.call(t, http.MethodGet, "/api/v1/runners", f.token, nil)
	var fleet struct {
		Runners []tickets.Runner `json:"runners"`
	}
	if err := json.Unmarshal(body, &fleet); err != nil || response.StatusCode != http.StatusOK || len(fleet.Runners) != 1 || len(fleet.Runners[0].Jobs) != 1 {
		t.Fatalf("status = %d, body = %s, err = %v", response.StatusCode, body, err)
	}
	job := fleet.Runners[0].Jobs[0]
	if job.Step != "work" || job.Preset != "default" || len(job.Agents) != 1 || job.Agents[0] != (protocol.Agent{Name: "review", Harness: "agy", Model: "gemini-4-neon-high"}) {
		t.Fatalf("job = %+v", job)
	}
}

func TestHumanReviewsLeaveOutBotsAndStartAtTheFirstPerson(t *testing.T) {
	fake := installGitea(t)
	fake.SetReviews(7,
		map[string]any{"user": map[string]any{"login": "reviewer[bot]"}, "state": "COMMENT", "submitted_at": "2026-11-20T09:30:00Z"},
		map[string]any{"user": map[string]any{"login": "bob"}, "state": "REQUEST_CHANGES", "submitted_at": "2026-11-20T10:00:00Z"},
		map[string]any{"user": map[string]any{"login": "bob"}, "state": "APPROVED", "submitted_at": "2026-11-20T11:00:00Z"},
		map[string]any{"user": map[string]any{"login": "alice"}, "state": "COMMENT", "submitted_at": "2026-11-20T12:00:00Z"},
	)
	mergedAt := time.Date(2026, 11, 20, 11, 30, 0, 0, time.UTC)
	reviews, err := humanReviews(clientLookup(map[forge.Kind]forge.Host{forge.Gitea: mergerClient(t, fake)}))(t.Context(), "gitea", "owner/repo", 7, mergedAt)
	if err != nil {
		t.Fatal(err)
	}
	if reviews.Count != 2 || reviews.First == nil || reviews.First.Format(time.RFC3339) != "2026-11-20T10:00:00Z" {
		t.Fatalf("reviews = %+v", reviews)
	}
	if reviews, err = humanReviews(clientLookup(map[forge.Kind]forge.Host{forge.Gitea: mergerClient(t, fake)}))(t.Context(), "gitea", "owner/repo", 8, mergedAt); err != nil || reviews.Count != 0 || reviews.First != nil {
		t.Fatalf("no reviews: %+v, err = %v", reviews, err)
	}
}

func TestGiteaAnswerPreservesTransientErrorsAndStripsRefusals(t *testing.T) {
	if got := forgeAnswer(nil); got != nil {
		t.Fatalf("forgeAnswer(nil) = %v", got)
	}

	timeoutErr := &forge.Error{Kind: forge.ErrorTimeout, Operation: "merge pull request", Detail: "signal: killed"}
	got := forgeAnswer(timeoutErr)
	var transient *ship.TransientError
	if !errors.As(got, &transient) || !errors.Is(got, timeoutErr) {
		t.Fatalf("timeout error = %T (%v), want *ship.TransientError wrapping timeoutErr", got, got)
	}

	rateLimitErr := &forge.Error{Kind: forge.ErrorRateLimit, Operation: "merge pull request", Detail: "API rate limit exceeded (HTTP 403)"}
	got = forgeAnswer(rateLimitErr)
	if !errors.As(got, &transient) || !forge.IsRateLimit(got) {
		t.Fatalf("rate limit error = %T (%v), want *ship.TransientError recognized by forge.IsRateLimit", got, got)
	}

	// A rejected merging token is not a refusal of the pull request: it waits
	// for a new token instead of being left open for good.
	authErr := &forge.Error{Kind: forge.ErrorAuth, Operation: "merge pull request", Status: 401, Detail: "invalid token"}
	got = forgeAnswer(authErr)
	if !errors.As(got, &transient) || !forge.IsAuth(got) {
		t.Fatalf("auth error = %T (%v), want *ship.TransientError recognized by forge.IsAuth", got, got)
	}

	refusalErr := &forge.Error{Kind: forge.ErrorRequest, Operation: "merge pull request", Status: 405, Detail: "Required review is missing"}
	got = forgeAnswer(refusalErr)
	if errors.As(got, &transient) || got.Error() != "Required review is missing" {
		t.Fatalf("refusal error = %T (%q), want plain detail", got, got)
	}
}

func TestControlPlanePostsWebhookNotificationOnFailure(t *testing.T) {
	installGitea(t)
	received := make(chan map[string]any, 1)
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		received <- body
		w.WriteHeader(http.StatusOK)
	}))
	defer webhook.Close()

	store := openTestStore(t)

	loaded := testConfig()
	loaded.Server.PublicURL = "https://m-factory.example.com"
	loaded.Auth.AllowTokenOnlyPublic = true
	loaded.Notify.Webhook = webhook.URL
	server, err := New(loaded, store, testFactory(), "v1.2.3", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	token, err := store.CreateToken(t.Context(), "runner-1", tickets.RoleRunner)
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(server.Handler())
	defer web.Close()
	f := &fixture{server: server, store: store, http: web, token: token}

	run := f.queueRun(t)
	response, body := f.call(t, http.MethodPost, "/api/v1/runs/"+run.RunID+"/complete", f.token, protocol.Completion{
		State: tickets.RunFailed,
		Error: "private failure details",
	})
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("complete = %d: %s", response.StatusCode, body)
	}

	select {
	case payload := <-received:
		wantURL := "https://m-factory.example.com/#/jobs/" + run.TicketID
		if payload["ticket_id"] != run.TicketID || payload["title"] != "T" || payload["repo"] != "owner/repo" || payload["state"] != string(tickets.StateFailed) || payload["created_by"] != "alice" || payload["url"] != wantURL {
			t.Fatalf("payload = %+v", payload)
		}
		text, _ := payload["text"].(string)
		if !strings.Contains(text, run.TicketID) || !strings.Contains(text, wantURL) || strings.Contains(text, "private failure details") {
			t.Fatalf("text = %q", text)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("webhook did not receive notification")
	}
}

func TestServeDrainsInFlightWebhooksOnShutdown(t *testing.T) {
	installGitea(t)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var finished atomic.Bool
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		finished.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
		webhook.Close()
	})

	store := openTestStore(t)
	loaded := testConfig()
	loaded.Notify.Webhook = webhook.URL
	server, err := New(loaded, store, testFactory(), "v1.2.3", io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	token, err := store.CreateToken(t.Context(), "runner-1", tickets.RoleRunner)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	listening := make(chan net.Addr, 1)
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(ctx, func(addr net.Addr) { listening <- addr }) }()
	addr := <-listening

	// Create, queue, assign, and fail a run through the live HTTP server to start an in-flight webhook.
	if _, _, err := store.CreateTicket(t.Context(), tickets.NewTicket{
		Source: "api", Repo: "owner/repo", Title: "Drain webhook test", Body: "Body", Agent: "default", CreatedBy: "alice", SourceKey: "drain-webhook",
	}); err != nil {
		t.Fatal(err)
	}
	if err := server.engine.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	pollBody, _ := json.Marshal(protocol.PollRequest{Harnesses: []string{protocol.StepsHarness}})
	pollReq, _ := http.NewRequest(http.MethodPost, "http://"+addr.String()+"/api/v1/runners/poll", bytes.NewReader(pollBody))
	pollReq.Header.Set("Authorization", "Bearer "+token)
	pollReq.Header.Set("Content-Type", "application/json")
	pollResp, err := http.DefaultClient.Do(pollReq)
	if err != nil {
		t.Fatal(err)
	}
	var run protocol.RunRequest
	if err := json.NewDecoder(pollResp.Body).Decode(&run); err != nil {
		t.Fatal(err)
	}
	pollResp.Body.Close()

	compBody, _ := json.Marshal(protocol.Completion{State: tickets.RunFailed, Error: "boom"})
	compReq, _ := http.NewRequest(http.MethodPost, "http://"+addr.String()+"/api/v1/runs/"+run.RunID+"/complete", bytes.NewReader(compBody))
	compReq.Header.Set("Authorization", "Bearer "+token)
	compReq.Header.Set("Content-Type", "application/json")
	compResp, err := http.DefaultClient.Do(compReq)
	if err != nil {
		t.Fatal(err)
	}
	compResp.Body.Close()
	if compResp.StatusCode != http.StatusNoContent {
		t.Fatalf("complete status = %d, want 204", compResp.StatusCode)
	}

	// Wait until the webhook POST is in flight.
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("webhook request did not start")
	}

	// Initiate graceful shutdown while the webhook is still in flight.
	cancel()

	// Serve must still be waiting while the webhook has not finished.
	select {
	case err := <-serveDone:
		t.Fatalf("Serve returned before in-flight webhook finished (finished=%v, err=%v)", finished.Load(), err)
	case <-time.After(150 * time.Millisecond):
	}

	// Let the webhook complete; Serve must now return cleanly.
	close(release)
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("Serve error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not finish after webhook completed")
	}
	if !finished.Load() {
		t.Fatal("Serve returned before webhook handler completed")
	}
}

func TestServeShutdownBoundsWebhookDrainTimeout(t *testing.T) {
	installGitea(t)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(func() {
		close(release)
		webhook.Close()
	})

	store := openTestStore(t)
	loaded := testConfig()
	loaded.Notify.Webhook = webhook.URL
	var logBuf bytes.Buffer
	server, err := New(loaded, store, testFactory(), "v1.2.3", &logBuf)
	if err != nil {
		t.Fatal(err)
	}
	server.webhookShutdownTimeout = 100 * time.Millisecond

	token, err := store.CreateToken(t.Context(), "runner-1", tickets.RoleRunner)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	listening := make(chan net.Addr, 1)
	serveDone := make(chan error, 1)
	go func() { serveDone <- server.Serve(ctx, func(addr net.Addr) { listening <- addr }) }()
	addr := <-listening

	if _, _, err := store.CreateTicket(t.Context(), tickets.NewTicket{
		Source: "api", Repo: "owner/repo", Title: "Hung webhook test", Body: "Body", Agent: "default", CreatedBy: "alice", SourceKey: "hung-webhook",
	}); err != nil {
		t.Fatal(err)
	}
	if err := server.engine.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	pollBody, _ := json.Marshal(protocol.PollRequest{Harnesses: []string{protocol.StepsHarness}})
	pollReq, _ := http.NewRequest(http.MethodPost, "http://"+addr.String()+"/api/v1/runners/poll", bytes.NewReader(pollBody))
	pollReq.Header.Set("Authorization", "Bearer "+token)
	pollReq.Header.Set("Content-Type", "application/json")
	pollResp, err := http.DefaultClient.Do(pollReq)
	if err != nil {
		t.Fatal(err)
	}
	var run protocol.RunRequest
	if err := json.NewDecoder(pollResp.Body).Decode(&run); err != nil {
		t.Fatal(err)
	}
	pollResp.Body.Close()

	compBody, _ := json.Marshal(protocol.Completion{State: tickets.RunFailed, Error: "boom"})
	compReq, _ := http.NewRequest(http.MethodPost, "http://"+addr.String()+"/api/v1/runs/"+run.RunID+"/complete", bytes.NewReader(compBody))
	compReq.Header.Set("Authorization", "Bearer "+token)
	compReq.Header.Set("Content-Type", "application/json")
	compResp, err := http.DefaultClient.Do(compReq)
	if err != nil {
		t.Fatal(err)
	}
	compResp.Body.Close()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("webhook request did not start")
	}

	shutdownStart := time.Now()
	cancel()

	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("Serve error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve hung on blocked webhook instead of honoring bounded shutdown timeout")
	}
	if elapsed := time.Since(shutdownStart); elapsed < 80*time.Millisecond {
		t.Fatalf("Serve returned too early (%s), expected bounded wait ~100ms", elapsed)
	}
	if !strings.Contains(logBuf.String(), "timed out waiting for in-flight webhook notifications") {
		t.Fatalf("expected timeout warning in log, got %q", logBuf.String())
	}
}
