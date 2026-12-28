package runner

import (
	"errors"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/shared/protocol"
)

func TestRunTokenIsTheRunnersOwnForTheRunsHost(t *testing.T) {
	env := map[string]string{"GITEA_TOKEN": " gitea-token ", "GITHUB_TOKEN": "github-token"}
	getenv := func(name string) string { return env[name] }
	if got, err := RunToken(protocol.RunRequest{Repository: "owner/repo"}, getenv); err != nil || got != "gitea-token" {
		t.Fatalf("RunToken for a request without a forge = %q, %v; want Gitea's", got, err)
	}
	if got, err := RunToken(protocol.RunRequest{Repository: "owner/repo", Forge: "github"}, getenv); err != nil || got != "github-token" {
		t.Fatalf("RunToken on GitHub = %q, %v", got, err)
	}
	delete(env, "GITHUB_TOKEN")
	if _, err := RunToken(protocol.RunRequest{Repository: "owner/repo", Forge: "github"}, getenv); !errors.Is(err, ErrNoToken) || !strings.Contains(err.Error(), "GITHUB_TOKEN") {
		t.Fatalf("RunToken without a GitHub token = %v", err)
	}
	if _, err := RunToken(protocol.RunRequest{Repository: "owner/repo", Forge: "gitlab"}, getenv); err == nil {
		t.Fatal("RunToken accepted an unknown code host")
	}
	if got, err := RunToken(protocol.RunRequest{}, getenv); err != nil || got != "" {
		t.Fatalf("RunToken for a run on no repository = %q, %v", got, err)
	}
}
