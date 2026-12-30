package e2e

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/testkit/fakeforge"
)

// A run stops before its first step when the runner's account could change
// the target branch without the merge gate, on either code host.
func TestTheBoundaryStopsARunOnAnUnprotectedBranch(t *testing.T) {
	forEachForge(t, func(t *testing.T, kind string) {
		s := startWith(t, options{claude: claudeScript, forge: kind})
		s.gitea.SetAccess(false, false)
		ticket := s.createTicket(t)
		s.waitForState(t, ticket.ID, tickets.StateFailed)
		runs, err := s.store.Runs(t.Context(), ticket.ID)
		if err != nil || len(runs) != 1 {
			t.Fatalf("runs = %+v, err = %v", runs, err)
		}
		message, err := s.store.LatestMessage(t.Context(), ticket.ID)
		if err != nil || !strings.Contains(message, "is not protected") || !strings.Contains(message, tokenEnv(kind)) {
			t.Fatalf("message = %q, err = %v", message, err)
		}
		if branches := git(t, s.remote, "branch", "--list", "m-factory/*"); branches != "" {
			t.Fatalf("pushed %q", branches)
		}
	})
}

// A GitHub runner that is a repository admin could change branch protection
// itself, so its runs stop.
func TestAGitHubRunnerThatIsAnAdminIsStopped(t *testing.T) {
	s := startWith(t, options{claude: claudeScript, forge: fakeforge.GitHub})
	s.gitea.SetAccess(true, true)
	ticket := s.createTicket(t)
	s.waitForState(t, ticket.ID, tickets.StateFailed)
	if message, err := s.store.LatestMessage(t.Context(), ticket.ID); err != nil || !strings.Contains(message, "is an admin of the repository") {
		t.Fatalf("message = %q, err = %v", message, err)
	}
}

// One instance works on a Gitea repository and a GitHub repository at once:
// each job clones, pushes, opens its pull request, waits for checks and
// merges on its own code host, with that host's runner token.
func TestGiteaAndGitHubInOneInstance(t *testing.T) {
	s := startWith(t, options{claude: claudeScript, forge: fakeforge.Gitea, also: fakeforge.GitHub})
	status, body := s.call(t, http.MethodGet, "/api/v1/repositories", nil)
	var listed struct {
		Repositories []string          `json:"repositories"`
		Forges       map[string]string `json:"forges"`
	}
	if err := json.Unmarshal(body, &listed); err != nil || status != http.StatusOK || listed.Forges["owner/repo"] != "gitea" || listed.Forges["acme/app"] != "github" {
		t.Fatalf("repositories = %d %s", status, body)
	}
	ids := map[string]string{}
	for _, repo := range []string{"owner/repo", "acme/app"} {
		status, body := s.call(t, http.MethodPost, "/m-factory/run", map[string]any{
			"key": "both:" + repo, "preset": "default", "vars": map[string]string{"repo": repo}, "prompt": "Add a thing\n\nTHE REQUEST",
		})
		var created jobView
		if err := json.Unmarshal(body, &created); err != nil || status != http.StatusCreated {
			t.Fatalf("status = %d: %s", status, body)
		}
		ids[repo] = created.ID
	}
	gitea := s.waitForState(t, ids["owner/repo"], tickets.StateDone)
	github := s.waitForState(t, ids["acme/app"], tickets.StateDone)
	if gitea.Forge != tickets.ForgeGitea || github.Forge != tickets.ForgeGitHub {
		t.Fatalf("forges = %q, %q", gitea.Forge, github.Forge)
	}
	if merged := s.gitea.Merged(); len(merged) != 1 {
		t.Fatalf("merged on Gitea = %v", merged)
	}
	if merged := s.other.Merged(); len(merged) != 1 {
		t.Fatalf("merged on GitHub = %v", merged)
	}
	// Each branch reached only its own host's remote.
	if branches := git(t, s.remote, "branch", "--list", gitea.Branch()); branches == "" {
		t.Fatalf("the Gitea job's branch is not on the Gitea remote")
	}
	if branches := git(t, s.otherRemote, "branch", "--list", github.Branch()); branches == "" {
		t.Fatalf("the GitHub job's branch is not on the GitHub remote")
	}
	if branches := git(t, s.otherRemote, "branch", "--list", gitea.Branch()); branches != "" {
		t.Fatalf("the Gitea job's branch reached the GitHub remote")
	}
	for _, job := range []struct {
		ticket tickets.Ticket
		prefix string
	}{{gitea, s.gitea.URL() + "/owner/repo/pulls/"}, {github, s.other.URL() + "/acme/app/pull/"}} {
		message, err := s.store.LatestMessage(t.Context(), job.ticket.ID)
		if err != nil || !strings.HasPrefix(message, "Merged: "+job.prefix) {
			t.Fatalf("message = %q, err = %v; want a link under %s", message, err, job.prefix)
		}
	}
}
