package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/forgeauth"
	"github.com/codedone-organization/m-factory/shared/protocol"
	"github.com/codedone-organization/m-factory/testkit/fakeforge"
)

func boundaryEnvironment(t *testing.T, fake *fakeforge.Forge, token string) []string {
	t.Helper()
	env, err := forgeauth.Environment(forge.Kind(fake.Kind()), token, fake.URL(), fakeforge.Repository)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func TestBoundaryPassesWhenTheRunnerCannotChangeTheBase(t *testing.T) {
	fake := fakeforge.Start(t, "m-factory-bot", "bot-token")
	request := protocol.RunRequest{Repository: fakeforge.Repository}
	if err := checkBoundary(t.Context(), request, boundaryEnvironment(t, fake, "bot-token")); err != nil {
		t.Fatal(err)
	}
	fake.SetProtection("dev", "merger")
	request.BaseBranch = "dev"
	if err := checkBoundary(t.Context(), request, boundaryEnvironment(t, fake, "bot-token")); err != nil {
		t.Fatalf("custom base branch: %v", err)
	}
}

func TestBoundaryStopsARunnerThatCouldChangeTheBase(t *testing.T) {
	cases := []struct {
		name string
		rule map[string]any
		want string
	}{
		{"unprotected", nil, "is not protected"},
		{"runner may merge", map[string]any{"rule_name": "main", "enable_merge_whitelist": true, "merge_whitelist_usernames": []string{"m-factory-bot"}}, "lets m-factory-bot merge"},
		{"no merge allowlist", map[string]any{"rule_name": "main"}, "lets m-factory-bot merge"},
		{"runner may push", map[string]any{"rule_name": "main", "enable_push": true, "enable_merge_whitelist": true}, "lets m-factory-bot push"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := fakeforge.Start(t, "m-factory-bot", "bot-token")
			if c.rule == nil {
				fake.SetAccess(false, false)
			} else {
				fake.SetProtectionRule(c.rule)
			}
			err := checkBoundary(t.Context(), protocol.RunRequest{Repository: fakeforge.Repository}, boundaryEnvironment(t, fake, "bot-token"))
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "without the merge gate") {
				t.Fatalf("checkBoundary = %v, want %q", err, c.want)
			}
		})
	}
}

func TestBoundaryNamesAMissingBaseBranch(t *testing.T) {
	fake := fakeforge.Start(t, "m-factory-bot", "bot-token")
	fake.FailOn("/branches/nope", 404, "branch does not exist")
	err := checkBoundary(t.Context(), protocol.RunRequest{Repository: fakeforge.Repository, BaseBranch: "nope"}, boundaryEnvironment(t, fake, "bot-token"))
	if err == nil || !strings.Contains(err.Error(), `target base branch "nope" does not exist`) {
		t.Fatalf("checkBoundary = %v", err)
	}
}

func TestBoundaryFailsClosedWhenGiteaCannotBeAsked(t *testing.T) {
	fake := fakeforge.Start(t, "m-factory-bot", "bot-token")
	fake.Fail(500, "down")
	if err := checkBoundary(t.Context(), protocol.RunRequest{Repository: fakeforge.Repository}, boundaryEnvironment(t, fake, "bot-token")); err == nil {
		t.Fatal("checkBoundary passed while Gitea failed")
	}
	if err := checkBoundary(t.Context(), protocol.RunRequest{}, nil); err != nil {
		t.Fatalf("a run on no repository: %v", err)
	}
}

func TestRunStepsStopsBeforeTheFirstStep(t *testing.T) {
	fake := fakeforge.Start(t, "m-factory-bot", "bot-token")
	fake.SetAccess(false, false)
	request := stepsRequest(protocol.Step{Name: "checkout", Run: `touch "$M_FACTORY_DIR/../ran"`})
	request.Repository, request.ForgeURL = fakeforge.Repository, fake.URL()
	root := t.TempDir()
	workspace, err := PrepareWorkspace(WorkspaceOptions{Request: request, Root: root, Token: "bot-token", Home: root + "/home"})
	if err != nil {
		t.Fatal(err)
	}
	old := boundaryCheck
	boundaryCheck = checkBoundary
	t.Cleanup(func() { boundaryCheck = old })
	result := RunSteps(t.Context(), request, workspace, t.TempDir())
	if result.State != StateFailed || !strings.Contains(result.Error, "is not protected") {
		t.Fatalf("result = %+v", result)
	}
	if _, err := PrepareWorkspace(WorkspaceOptions{Request: protocol.RunRequest{RunID: request.RunID, Repository: "owner/repo"}, Root: t.TempDir(), Token: "t", Home: t.TempDir()}); err == nil || !strings.Contains(err.Error(), "gitea.url") {
		t.Fatalf("a run without a Gitea URL = %v", err)
	}
}

// A run cancelled while it checks branch protection is cancelled, not failed.
func TestRunStepsCancelledDuringTheBoundaryCheckIsCancelled(t *testing.T) {
	fake := fakeforge.Start(t, "m-factory-bot", "bot-token")
	request := stepsRequest(protocol.Step{Name: "checkout", Run: "true"})
	request.Repository, request.ForgeURL = fakeforge.Repository, fake.URL()
	root := t.TempDir()
	workspace, err := PrepareWorkspace(WorkspaceOptions{Request: request, Root: root, Token: "bot-token", Home: root + "/home"})
	if err != nil {
		t.Fatal(err)
	}
	old := boundaryCheck
	boundaryCheck = checkBoundary
	t.Cleanup(func() { boundaryCheck = old })
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if result := RunSteps(ctx, request, workspace, t.TempDir()); result.State != StateCancelled {
		t.Fatalf("result = %+v, want cancelled", result)
	}
}

func TestGitHubBoundaryPassesWhenTheRunnerIsLockedOut(t *testing.T) {
	for name, protect := range map[string]func(*fakeforge.Forge){
		"ruleset that restricts updates": func(*fakeforge.Forge) {},
		"classic push restrictions": func(fake *fakeforge.Forge) {
			fake.ClearProtection()
			fake.SetClassicProtection("main", "merger")
		},
	} {
		t.Run(name, func(t *testing.T) {
			fake := fakeforge.StartGitHub(t, "m-factory-bot", "bot-token")
			protect(fake)
			if err := checkBoundary(t.Context(), protocol.RunRequest{Repository: fakeforge.Repository}, boundaryEnvironment(t, fake, "bot-token")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGitHubBoundaryStopsARunnerThatCouldChangeTheBase(t *testing.T) {
	cases := []struct {
		name    string
		protect func(*fakeforge.Forge)
		want    string
	}{
		{"unprotected", func(f *fakeforge.Forge) { f.ClearProtection() }, "is not protected"},
		{"admin", func(f *fakeforge.Forge) { f.SetAccess(true, true) }, "is an admin of the repository"},
		{"runner bypasses the ruleset", func(f *fakeforge.Forge) {
			f.ClearProtection()
			f.AddRuleset(fakeforge.Ruleset{Branch: "main", Type: "update", Bypass: []string{"m-factory-bot", "merger"}})
		}, "lets m-factory-bot push"},
		{"pull requests required, merges open", func(f *fakeforge.Forge) {
			f.ClearProtection()
			f.AddRuleset(fakeforge.Ruleset{Branch: "main", Type: "pull_request"})
		}, "lets m-factory-bot merge pull requests"},
		{"classic protection without push restrictions", func(f *fakeforge.Forge) {
			f.ClearProtection()
			f.SetClassicProtection("main")
		}, "lets m-factory-bot push"},
		{"runner in the push restrictions", func(f *fakeforge.Forge) {
			f.ClearProtection()
			f.SetClassicProtection("main", "merger", "m-factory-bot")
		}, "lets m-factory-bot push"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fake := fakeforge.StartGitHub(t, "m-factory-bot", "bot-token")
			c.protect(fake)
			err := checkBoundary(t.Context(), protocol.RunRequest{Repository: fakeforge.Repository}, boundaryEnvironment(t, fake, "bot-token"))
			if err == nil || !strings.Contains(err.Error(), c.want) || !strings.Contains(err.Error(), "GITHUB_TOKEN could change main without the merge gate") {
				t.Fatalf("checkBoundary = %v, want %q", err, c.want)
			}
		})
	}
}

// A GitHub token that cannot read the branch's protection stops the run.
func TestGitHubBoundaryFailsClosed(t *testing.T) {
	for _, pattern := range []string{"/rules/branches/", "/rulesets/", "POST /graphql"} {
		fake := fakeforge.StartGitHub(t, "m-factory-bot", "bot-token")
		fake.SetClassicProtection("main", "merger")
		fake.FailOn(pattern, 403, "Resource not accessible by personal access token")
		err := checkBoundary(t.Context(), protocol.RunRequest{Repository: fakeforge.Repository}, boundaryEnvironment(t, fake, "bot-token"))
		if err == nil || !strings.Contains(err.Error(), "cannot read") {
			t.Fatalf("%s: checkBoundary = %v", pattern, err)
		}
	}
}

func TestGitHubBoundaryNamesAMissingBaseBranch(t *testing.T) {
	fake := fakeforge.StartGitHub(t, "m-factory-bot", "bot-token")
	fake.FailOn("/branches/nope", 404, "Branch not found")
	err := checkBoundary(t.Context(), protocol.RunRequest{Repository: fakeforge.Repository, BaseBranch: "nope"}, boundaryEnvironment(t, fake, "bot-token"))
	if err == nil || !strings.Contains(err.Error(), `target base branch "nope" does not exist`) || !strings.Contains(err.Error(), "in GitHub") {
		t.Fatalf("checkBoundary = %v", err)
	}
}

func TestGitHubRunGetsItsTokenAndVariables(t *testing.T) {
	fake := fakeforge.StartGitHub(t, "m-factory-bot", "bot-token")
	request := stepsRequest(protocol.Step{Name: "env", Run: "true"})
	request.Repository, request.Forge, request.ForgeURL = fakeforge.Repository, "github", fake.URL()
	root := t.TempDir()
	workspace, err := PrepareWorkspace(WorkspaceOptions{Request: request, Root: root, Token: "bot-token", Home: root + "/home"})
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{"GITHUB_TOKEN": "bot-token", "M_FACTORY_FORGE": "github", "M_FACTORY_FORGE_URL": fake.URL(), "M_FACTORY_REPOSITORY": fakeforge.Repository, "GITEA_TOKEN": "", "M_FACTORY_GITEA_URL": ""} {
		if got := lastEnvValue(workspace.Environment, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	if err := checkBoundary(t.Context(), request, workspace.Environment); err != nil {
		t.Fatal(err)
	}
}

// A host in single_account mode has no runner/merger boundary by choice: the
// run goes ahead on an unprotected branch, and without asking the host.
func TestSingleAccountSkipsTheBoundaryCheck(t *testing.T) {
	fake := fakeforge.StartGitHub(t, "m-factory-bot", "bot-token")
	fake.ClearProtection()
	environment := boundaryEnvironment(t, fake, "bot-token")
	if err := checkBoundary(t.Context(), protocol.RunRequest{Repository: fakeforge.Repository}, environment); err == nil {
		t.Fatal("checkBoundary passed an unprotected branch without single_account")
	}
	if err := checkBoundary(t.Context(), protocol.RunRequest{Repository: fakeforge.Repository, SingleAccount: true}, environment); err != nil {
		t.Fatalf("checkBoundary with single_account = %v", err)
	}
}
