package e2e

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/tickets"
)

func seedCustomBaseBranch(t *testing.T, remote string) {
	t.Helper()
	seed := t.TempDir()
	git(t, seed, "clone", "--quiet", remote, ".")
	// Commit a strict merge policy on the default branch (main / origin/HEAD).
	writeFile(t, filepath.Join(seed, ".m-factory", "merge-policy.md"), "STRICT_DEFAULT_BRANCH_POLICY\n", 0o644)
	git(t, seed, "add", ".m-factory/merge-policy.md")
	git(t, seed, "commit", "--quiet", "-m", "Add default branch merge policy")
	git(t, seed, "push", "--quiet", "origin", "main")

	// Create custom target branch feature/batch with a weakened policy, a workflow
	// file already on the target branch, and a marker file.
	git(t, seed, "switch", "--quiet", "-c", "feature/batch")
	writeFile(t, filepath.Join(seed, ".m-factory", "merge-policy.md"), "WEAK_FEATURE_BRANCH_POLICY\n", 0o644)
	writeFile(t, filepath.Join(seed, ".github", "workflows", "batch.yml"), "name: batch\n", 0o644)
	writeFile(t, filepath.Join(seed, "batch.txt"), "from feature/batch\n", 0o644)
	git(t, seed, "add", ".")
	git(t, seed, "commit", "--quiet", "-m", "Feature batch base commits")
	git(t, seed, "push", "--quiet", "-u", "origin", "feature/batch")
}

func customBaseClaudeScript(output string) string {
	return `#!/bin/sh
set -e
case "$*" in
*"Ваш шаг — открыть pull request"*)
  cat > /dev/null
  echo "## Summary" > "$M_FACTORY_DIR/body.md"
  if [ -n "${M_FACTORY_BASE_BRANCH:-}" ]; then
    m-runner pr open --title "Targeted change" --body-file "$M_FACTORY_DIR/body.md" > "$M_FACTORY_DIR/pr-url"
  else
    m-runner pr open --title "Targeted change" --body-file "$M_FACTORY_DIR/body.md" > "$M_FACTORY_DIR/pr-url"
  fi
  echo "Opened: $(cat "$M_FACTORY_DIR/pr-url")" > "$M_FACTORY_DIR/result.md"
  exit 0;;
*"Ваш шаг — решить, безопасно ли автоматически смержить это изменение"*)
  cat > /dev/null
  printf '%s' "$*" > ` + output + `/merge-gate-args
  git show origin/HEAD:.m-factory/merge-policy.md > ` + output + `/policy-from-origin-head
  cat .m-factory/merge-policy.md > ` + output + `/policy-from-worktree
  git diff --name-only "${M_FACTORY_BASE_REF:-origin/HEAD}...HEAD" > ` + output + `/diff-names
  echo '{"decision":"approve","risk":"low","reason":"Low-risk change against target base branch."}' > "$M_FACTORY_DIR/merge-gate.json"
  exit 0;;
esac
cat > /dev/null
printf '%s|%s\n' "$M_FACTORY_BASE_BRANCH" "$M_FACTORY_BASE_REF" > ` + output + `/base-env
test -f batch.txt
if [ -f work.txt ]; then
  echo "rerun" >> work.txt
  git add work.txt
  git commit --quiet -m "Second work commit"
else
  echo "work" > work.txt
  git add work.txt
  git commit --quiet -m "First work commit"
fi
echo '{"type":"result","subtype":"success","num_turns":1,"duration_ms":100,"total_cost_usd":0.05,"usage":{"input_tokens":10,"output_tokens":5}}'
`
}

func TestEndToEndCustomBaseBranchCheckoutPublishMergeGateAndRerun(t *testing.T) {
	s := startWith(t, options{claude: customBaseClaudeScript, gitea: "  auto_merge: true\n"})
	// The runner refuses a base branch it could push to, so protect it.
	s.gitea.AddProtection("feature/batch", "merger")
	seedCustomBaseBranch(t, s.remote)

	status, body := s.call(t, http.MethodPost, "/m-factory/run", map[string]any{
		"key":         "e2e:custom-base",
		"base_branch": "feature/batch",
		"vars":        map[string]string{"repo": "owner/repo"},
		"prompt":      "Add work on feature/batch",
	})
	if status != http.StatusCreated {
		t.Fatalf("POST /m-factory/run status = %d: %s", status, body)
	}
	var started struct {
		ID         string `json:"id"`
		BaseBranch string `json:"base_branch"`
	}
	if err := json.Unmarshal(body, &started); err != nil {
		t.Fatalf("decode run response: %v", err)
	}
	if started.BaseBranch != "feature/batch" {
		t.Fatalf("started.BaseBranch = %q, want feature/batch", started.BaseBranch)
	}

	done := s.waitForState(t, started.ID, tickets.StateDone)
	if done.PRState != tickets.PRMerged || done.BaseBranch != "feature/batch" {
		t.Fatalf("done ticket = %+v", done)
	}

	// Verify step environment variables.
	baseEnv, err := os.ReadFile(filepath.Join(s.output, "base-env"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(baseEnv)) != "feature/batch|origin/feature/batch" {
		t.Fatalf("base-env = %q, want feature/batch|origin/feature/batch", baseEnv)
	}

	// Verify merge-gate security invariant: policy comes from origin/HEAD (main),
	// even while the working tree / feature branch has a weakened policy, and the
	// diff is computed against origin/feature/batch (only work.txt, NOT batch.yml).
	originHeadPolicy, err := os.ReadFile(filepath.Join(s.output, "policy-from-origin-head"))
	if err != nil {
		t.Fatal(err)
	}
	worktreePolicy, err := os.ReadFile(filepath.Join(s.output, "policy-from-worktree"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(originHeadPolicy)) != "STRICT_DEFAULT_BRANCH_POLICY" {
		t.Fatalf("policy-from-origin-head = %q", originHeadPolicy)
	}
	if strings.TrimSpace(string(worktreePolicy)) != "WEAK_FEATURE_BRANCH_POLICY" {
		t.Fatalf("policy-from-worktree = %q", worktreePolicy)
	}
	diffNames, err := os.ReadFile(filepath.Join(s.output, "diff-names"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(diffNames)) != "work.txt" {
		t.Fatalf("merge-gate diff names = %q, want work.txt only", diffNames)
	}
	mergeGateArgs, err := os.ReadFile(filepath.Join(s.output, "merge-gate-args"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(mergeGateArgs), "origin/HEAD:.m-factory/merge-policy.md") ||
		!strings.Contains(string(mergeGateArgs), "${M_FACTORY_BASE_REF:-origin/HEAD}...HEAD") {
		t.Fatalf("merge-gate prompt missing expected policy/diff instructions:\n%s", mergeGateArgs)
	}

	// Verify m-runner pr open targeted feature/batch.
	if pr, ok := s.gitea.PR(7); !ok || pr.Base != "feature/batch" {
		t.Fatalf("pull request = %+v, want base feature/batch", pr)
	}

	// Verify the pushed branch forked from feature/batch (has batch.txt + work.txt, 1 commit ahead of feature/batch).
	branch := "m-factory/" + started.ID
	ahead := git(t, s.remote, "rev-list", "--count", "refs/heads/feature/batch..refs/heads/"+branch)
	if ahead != "1" {
		t.Fatalf("commits ahead of feature/batch = %q, want 1", ahead)
	}

	// Rerun on the same job: checkout switches to existing m-factory/<id> branch,
	// preserving work.txt and adding a second commit on top of it.
	status, body = s.call(t, http.MethodPost, "/m-factory/jobs/"+started.ID+"/rerun", nil)
	if status != http.StatusOK {
		t.Fatalf("rerun status = %d: %s", status, body)
	}
	s.waitForState(t, started.ID, tickets.StateDone)
	aheadAfterRerun := git(t, s.remote, "rev-list", "--count", "refs/heads/feature/batch..refs/heads/"+branch)
	if aheadAfterRerun != "2" {
		t.Fatalf("commits ahead of feature/batch after rerun = %q, want 2", aheadAfterRerun)
	}
}

func TestEndToEndMissingRemoteBaseBranchFailsCheckoutClearly(t *testing.T) {
	s := startWith(t, options{claude: customBaseClaudeScript})

	status, body := s.call(t, http.MethodPost, "/m-factory/run", map[string]any{
		"key":         "e2e:missing-base",
		"base_branch": "does-not-exist",
		"vars":        map[string]string{"repo": "owner/repo"},
		"prompt":      "Try missing base branch",
	})
	if status != http.StatusCreated {
		t.Fatalf("POST /m-factory/run status = %d: %s", status, body)
	}
	var started struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &started); err != nil {
		t.Fatal(err)
	}

	failed := s.waitForState(t, started.ID, tickets.StateFailed)
	runs, err := s.store.Runs(t.Context(), failed.ID)
	if err != nil || len(runs) == 0 {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	// The run stops before its first step, when it checks the base branch's
	// protection and finds no such branch.
	lastRun := runs[len(runs)-1]
	if lastRun.FailedStep != "" || len(lastRun.Stages) != 0 {
		t.Fatalf("the run reached a step: %+v", lastRun)
	}
	latestMsg, err := s.store.LatestMessage(t.Context(), failed.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(latestMsg, `"does-not-exist" does not exist`) {
		t.Fatalf("failure message = %q, want clear missing base branch message", latestMsg)
	}
}
