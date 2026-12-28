package runner

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/shared/protocol"
)

func runConflictSteps(t *testing.T, steps []protocol.Step) RunResult {
	t.Helper()
	root := t.TempDir()
	request := protocol.RunRequest{
		RunID:         "run_0123456789abcdef01234567",
		TicketID:      "t_conflict",
		Preset:        "default",
		Branch:        "m-factory/t_conflict",
		Prompt:        "Change it",
		TimeoutMillis: 30_000,
		GitName:       "bot",
		GitEmail:      "bot@example.com",
		Steps:         steps,
	}
	workspace, err := PrepareWorkspace(WorkspaceOptions{Request: request, Root: root, Home: filepath.Join(root, "home")})
	if err != nil {
		t.Fatalf("PrepareWorkspace: %v", err)
	}
	return RunSteps(t.Context(), request, workspace, t.TempDir())
}

// A step that opened a conflicting pull request ends the run: the merge gate
// and merge after it never run, nothing is handed over, and the run reports
// the conflict so the control plane hands the job back to the agent.
func TestRunStepsEndsAfterTheStepThatOpenedAConflictingPullRequest(t *testing.T) {
	result := runConflictSteps(t, []protocol.Step{
		{Name: "implement", Run: "true"},
		{Name: "publish", Run: `printf '{"number":42,"url":"https://gitea.test/o/r/pulls/42","head":"sha1"}' > "$M_FACTORY_DIR/merge-conflict.json"`},
		{Name: "merge-gate", Run: "touch \"$M_FACTORY_DIR/gate-ran\"; exit 1"},
		{Name: "merge", Run: `printf '{"head":"sha1"}' > "$M_FACTORY_DIR/ship.json"`},
	})
	if result.State != StateSucceeded || result.Error != "" {
		t.Fatalf("state = %s, error = %q", result.State, result.Error)
	}
	want := protocol.MergeConflict{Number: 42, URL: "https://gitea.test/o/r/pulls/42", Head: "sha1"}
	if result.MergeConflict == nil || *result.MergeConflict != want {
		t.Fatalf("merge conflict = %+v", result.MergeConflict)
	}
	if result.Ship != nil {
		t.Fatalf("ship = %+v, want nothing handed over", result.Ship)
	}
	if result.Report == nil || result.Report.Outcome != protocol.OutcomePRReady || !strings.Contains(result.Report.Summary, "#42 has merge conflicts") {
		t.Fatalf("report = %+v", result.Report)
	}
	states := []string{string(StateSucceeded), string(StateSucceeded), protocol.StageSkipped, protocol.StageSkipped}
	for i, stage := range result.Stages {
		if stage.State != states[i] {
			t.Fatalf("stage %s = %s, want %s (stages %+v)", stage.Name, stage.State, states[i], result.Stages)
		}
	}
}

// A conflict file that cannot be read is ignored, so the pipeline goes on and
// the control plane's merge watch is left to see the conflict.
func TestRunStepsIgnoresAnInvalidConflictFile(t *testing.T) {
	result := runConflictSteps(t, []protocol.Step{
		{Name: "publish", Run: `echo nonsense > "$M_FACTORY_DIR/merge-conflict.json"`},
		{Name: "merge", Run: `printf '{"head":"sha1"}' > "$M_FACTORY_DIR/ship.json"; echo handed > "$M_FACTORY_DIR/result.md"`},
	})
	if result.State != StateSucceeded || result.MergeConflict != nil || result.Ship == nil || result.Ship.Head != "sha1" {
		t.Fatalf("result = %+v", result)
	}
}
