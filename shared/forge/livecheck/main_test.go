// Package livecheck runs the Gitea client against a real Gitea instance. It is
// skipped unless LIVE_GITEA_URL is set, so CI stays hermetic.
//
// It needs a repository whose default branch, main, is protected, a pushed
// branch LIVE_BRANCH, and two tokens: LIVE_RUNNER_TOKEN for an account that
// may push branches but neither push to nor merge into main, and
// LIVE_MERGER_TOKEN for an account in main's merge allowlist.
package livecheck

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/shared/forge"
)

func TestAgainstALiveGitea(t *testing.T) {
	url := os.Getenv("LIVE_GITEA_URL")
	if url == "" {
		t.Skip("set LIVE_GITEA_URL to run against a real Gitea")
	}
	ctx := context.Background()
	repo, branch := os.Getenv("LIVE_REPOSITORY"), os.Getenv("LIVE_BRANCH")
	runner, err := forge.New(forge.Gitea, url, os.Getenv("LIVE_RUNNER_TOKEN"))
	if err != nil {
		t.Fatal(err)
	}
	merger, err := forge.New(forge.Gitea, url, os.Getenv("LIVE_MERGER_TOKEN"))
	if err != nil {
		t.Fatal(err)
	}
	runnerAccount, err := runner.CurrentUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	mergerAccount, err := merger.CurrentUser(ctx)
	if err != nil {
		t.Fatal(err)
	}
	runnerView, err := runner.BranchAccess(ctx, repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	if problem := forge.RunnerProblem(runnerView, runnerAccount.Login); problem != "" {
		t.Fatalf("runner boundary: %s", problem)
	}
	mergerView, err := merger.BranchAccess(ctx, repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	if problem := forge.MergerProblem(mergerView, mergerAccount.Login); problem != "" {
		t.Fatalf("merger boundary: %s", problem)
	}

	pr, err := runner.OpenPR(ctx, repo, forge.NewPR{Head: branch, Title: "Live check", Body: "Opened by the live check."})
	if err != nil {
		t.Fatal(err)
	}
	state, err := merger.PullRequest(ctx, repo, pr.Number)
	if err != nil || state.MergeStateStatus != "CLEAN" || state.HeadRefOid == "" {
		t.Fatalf("PullRequest = %+v, %v", state, err)
	}
	status, err := http.NewRequest(http.MethodPost, url+"/api/v1/repos/"+repo+"/statuses/"+state.HeadRefOid, strings.NewReader(`{"state":"success","context":"ci/live"}`))
	if err != nil {
		t.Fatal(err)
	}
	status.Header.Set("Authorization", "token "+os.Getenv("LIVE_RUNNER_TOKEN"))
	status.Header.Set("Content-Type", "application/json")
	if response, err := http.DefaultClient.Do(status); err != nil || response.StatusCode != http.StatusCreated {
		t.Fatalf("post status = %v, %v", response, err)
	}
	if checks, err := merger.Checks(ctx, repo, pr.Number); err != nil || len(checks) == 0 || checks[0].Bucket != "pass" {
		t.Fatalf("Checks = %+v, %v", checks, err)
	}
	if _, err := runner.MergePR(ctx, repo, pr.Number, state.HeadRefOid); err == nil || forge.IsTransient(err) {
		t.Fatalf("the runner merged: %v", err)
	}
	if _, err := merger.MergePR(ctx, repo, pr.Number, strings.Repeat("0", 40)); forge.HTTPStatus(err) != http.StatusConflict {
		t.Fatalf("merge at a moved head = %v, want 409", err)
	}
	sha, err := merger.MergePR(ctx, repo, pr.Number, state.HeadRefOid)
	if err != nil || sha == "" {
		t.Fatalf("MergePR = %q, %v", sha, err)
	}
	found, err := merger.FindPR(ctx, repo, branch)
	if err != nil || found == nil || found.State != forge.StateMerged || found.MergeSHA != sha {
		t.Fatalf("FindPR after the merge = %+v, %v", found, err)
	}
}
