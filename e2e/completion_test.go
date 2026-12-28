package e2e

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
)

// A finished run that cannot be recorded, here because Gitea refuses the pull
// request lookup, says why in the control plane's log. Once Gitea answers, the
// runner's retry records it.
func TestAFailedCompletionIsLoggedAndRetried(t *testing.T) {
	s := startWith(t, options{factory: func(t *testing.T, directory string) {
		setPipeline(t, directory, "quick", "description: Test.\ntimeout: 1m\nsteps:\n  - name: quick\n    run: \"true\"\n")
	}})
	s.gitea.FailOn("GET /repos/owner/repo/pulls", 401, "invalid token")
	status, body := s.call(t, http.MethodPost, "/m-factory/run", map[string]any{
		"key": "quick-1", "preset": "quick", "vars": map[string]string{"repo": "owner/repo"}, "prompt": "Say hello",
	})
	var created jobView
	if err := json.Unmarshal(body, &created); err != nil || status != http.StatusCreated {
		t.Fatalf("status = %d: %s", status, body)
	}
	deadline := time.Now().Add(20 * time.Second)
	for !strings.Contains(s.log.String(), "recording it failed and the runner will retry") {
		if time.Now().After(deadline) {
			t.Fatalf("log:\n%s", s.log.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(s.log.String(), "invalid token") {
		t.Fatalf("the log does not say why:\n%s", s.log.String())
	}
	if view := s.job(t, created.ID); view.State != "running" {
		t.Fatalf("job = %+v", view)
	}
	s.gitea.Recover()
	s.waitForState(t, created.ID, tickets.StateDone)
}
