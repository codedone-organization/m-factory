package server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

func (f *fixture) newToken(t *testing.T, name, role string) string {
	t.Helper()
	token, err := f.store.CreateToken(t.Context(), name, role)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func (f *fixture) newScopedToken(t *testing.T, name, scope string) string {
	t.Helper()
	token, err := f.store.CreateScopedToken(t.Context(), name, tickets.RoleOperator, scope)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

// A person's token cannot take runs, so it cannot get a run's Gitea token,
// and a runner's token cannot use the API or sign in.
func TestTokensOnlyDoWhatTheirRoleAllows(t *testing.T) {
	f := newFixture(t)
	operator := f.newToken(t, "alice", tickets.RoleOperator)
	runner := f.newToken(t, "runner-2", tickets.RoleRunner)
	for _, test := range []struct {
		name, method, path, token string
		body                      any
		want                      int
	}{
		{"operator polls", http.MethodPost, "/api/v1/runners/poll", operator, protocol.PollRequest{}, http.StatusForbidden},
		{"runner polls", http.MethodPost, "/api/v1/runners/poll", runner, protocol.PollRequest{}, http.StatusNoContent},
		{"operator lists jobs", http.MethodGet, "/api/v1/tickets", operator, nil, http.StatusOK},
		{"runner lists jobs", http.MethodGet, "/api/v1/tickets", runner, nil, http.StatusForbidden},
		{"runner adds a project", http.MethodPost, "/api/v1/projects", runner, map[string]string{"repository": "owner/other"}, http.StatusForbidden},
		{"runner signs in", http.MethodPost, "/api/v1/session", "", map[string]string{"token": runner}, http.StatusForbidden},
		{"operator signs in", http.MethodPost, "/api/v1/session", "", map[string]string{"token": operator}, http.StatusOK},
		// A token from before roles keeps working for both.
		{"old token polls", http.MethodPost, "/api/v1/runners/poll", f.token, protocol.PollRequest{}, http.StatusNoContent},
		{"old token lists jobs", http.MethodGet, "/api/v1/tickets", f.token, nil, http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, body := f.call(t, test.method, test.path, test.token, test.body)
			if response.StatusCode != test.want {
				t.Fatalf("status = %d, want %d: %s", response.StatusCode, test.want, body)
			}
		})
	}
}

// One runner cannot keep alive, write into or finish a run another runner
// holds.
func TestARunnerCanOnlyReportOnItsOwnRuns(t *testing.T) {
	f := newFixture(t)
	run := f.queueRun(t)
	other := f.newToken(t, "runner-2", tickets.RoleRunner)
	for _, path := range []string{"/heartbeat", "/events", "/complete"} {
		var body any = struct{}{}
		switch path {
		case "/events":
			body = protocol.RunEventBatch{}
		case "/complete":
			body = protocol.Completion{State: tickets.RunFailed, Error: "forged"}
		}
		response, data := f.call(t, http.MethodPost, "/api/v1/runs/"+run.RunID+path, other, body)
		if response.StatusCode != http.StatusForbidden {
			t.Fatalf("%s by another runner = %d: %s", path, response.StatusCode, data)
		}
	}
	got, err := f.store.Run(t.Context(), run.RunID)
	if err != nil || got.Status != tickets.RunRunning {
		t.Fatalf("run = %+v, err = %v", got, err)
	}
	if response, data := f.call(t, http.MethodPost, "/api/v1/runs/"+run.RunID+"/heartbeat", f.token, struct{}{}); response.StatusCode != http.StatusOK {
		t.Fatalf("heartbeat by its runner = %d: %s", response.StatusCode, data)
	}
}

// A run carries the Gitea instance and no token: each runner uses its own
// GITEA_TOKEN, and the control plane never hands its own out.
func TestARunCarriesTheGiteaURLAndNoToken(t *testing.T) {
	f := newFixture(t)
	run := f.queueRun(t)
	if run.ForgeURL != f.gitea.URL() {
		t.Fatalf("run.ForgeURL = %q, want %q", run.ForgeURL, f.gitea.URL())
	}
	body, err := json.Marshal(run)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "merger-token") || strings.Contains(strings.ToLower(string(body)), "token") {
		t.Fatalf("run request carries a token: %s", body)
	}
	if response, data := f.call(t, http.MethodPost, "/api/v1/runs/"+run.RunID+"/gitea-token", f.token, struct{}{}); response.StatusCode != http.StatusNotFound && response.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("a token route answered %d: %s", response.StatusCode, data)
	}
}

func TestScopedTokensLimitHTTPRoutes(t *testing.T) {
	f := newFixture(t)
	f.connect(t)
	readToken := f.newScopedToken(t, "watcher", tickets.ScopeRead)
	runToken := f.newScopedToken(t, "grokbot", tickets.ScopeRun)
	operatorToken := f.newToken(t, "alice", tickets.RoleOperator)

	for _, test := range []struct {
		name, method, path, token string
		body                      any
		want                      int
	}{
		{"read lists jobs", http.MethodGet, "/m-factory/jobs", readToken, nil, http.StatusOK},
		{"read lists automations", http.MethodGet, "/api/v1/automations", readToken, nil, http.StatusOK},
		{"read cannot run job", http.MethodPost, "/m-factory/run", readToken, runRequest("k-read"), http.StatusForbidden},
		{"read cannot cancel job", http.MethodPost, "/m-factory/jobs/t_missing/cancel", readToken, nil, http.StatusForbidden},
		{"read cannot archive job", http.MethodPost, "/api/v1/tickets/t_missing/archive", readToken, nil, http.StatusForbidden},
		{"read cannot list tokens", http.MethodGet, "/api/v1/tokens", readToken, nil, http.StatusForbidden},
		{"read cannot sign in", http.MethodPost, "/api/v1/session", "", map[string]string{"token": readToken}, http.StatusForbidden},
		{"run lists jobs", http.MethodGet, "/m-factory/jobs", runToken, nil, http.StatusOK},
		{"run starts job", http.MethodPost, "/m-factory/run", runToken, runRequest("k-run"), http.StatusCreated},
		{"run cannot list tokens", http.MethodGet, "/api/v1/tokens", runToken, nil, http.StatusForbidden},
		{"run cannot add project", http.MethodPost, "/api/v1/projects", runToken, map[string]string{"repository": "owner/other"}, http.StatusForbidden},
		{"run cannot sign in", http.MethodPost, "/api/v1/session", "", map[string]string{"token": runToken}, http.StatusForbidden},
		{"operator lists tokens", http.MethodGet, "/api/v1/tokens", operatorToken, nil, http.StatusOK},
		{"operator signs in", http.MethodPost, "/api/v1/session", "", map[string]string{"token": operatorToken}, http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			response, body := f.call(t, test.method, test.path, test.token, test.body)
			if response.StatusCode != test.want {
				t.Fatalf("status = %d, want %d: %s", response.StatusCode, test.want, body)
			}
		})
	}
}
