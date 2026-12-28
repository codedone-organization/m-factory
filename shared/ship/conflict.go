package ship

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

// MergeStateReader reads whether a pull request can merge. *forge.Repo is one.
type MergeStateReader interface {
	PullRequest(ctx context.Context, number int) (forge.PullRequest, error)
}

// RecordConflict asks the code host whether the pull request pr, just opened
// or updated, conflicts with its base branch. When it does, it writes
// protocol.MergeConflictFile in the control directory, so the runner ends the
// run after this step and the control plane hands the job back to the agent
// to resolve the conflict, and returns the conflict. It returns nil when the
// pull request can merge, is no longer open, or the host has not finished
// computing it: the control plane's merge watch still catches a conflict
// later. base is the target branch, or empty for the default branch.
func RecordConflict(ctx context.Context, reader MergeStateReader, control string, pr *forge.PRRef, base string) (*protocol.MergeConflict, error) {
	if pr == nil || pr.State != forge.StateOpen {
		return nil, nil
	}
	state, err := reader.PullRequest(ctx, pr.Number)
	if err != nil {
		return nil, fmt.Errorf("read whether pull request #%d can merge: %w", pr.Number, err)
	}
	if state.State != forge.StateOpen || state.MergeStateStatus != "DIRTY" {
		// An earlier call in the same step may have seen a conflict that is
		// gone now, so the run must not stop on it.
		if err := os.Remove(filepath.Join(control, protocol.MergeConflictFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return nil, nil
	}
	conflict := &protocol.MergeConflict{Number: pr.Number, URL: pr.URL, Head: state.HeadRefOid, Base: base}
	if conflict.URL == "" {
		conflict.URL = state.URL
	}
	if conflict.Head == "" {
		conflict.Head = pr.Head
	}
	if conflict.Base == "" {
		conflict.Base = state.BaseRef
	}
	// A MergeConflict is numbers and strings, so it always encodes.
	body, _ := json.Marshal(conflict)
	if err := writeControlFileAtomic(filepath.Join(control, protocol.MergeConflictFile), body); err != nil {
		return nil, err
	}
	return conflict, nil
}

// ConflictHold is why a pull request that conflicts with its base branch
// stays open. baseBranch is the job's target branch, or empty for the
// repository's default branch.
func ConflictHold(baseBranch string) string { return baseConflictMessage(baseBranch) }

// ConflictSummary is the run's result when the pull request it opened
// conflicts with its base branch.
func ConflictSummary(conflict protocol.MergeConflict) string {
	target := "the base branch"
	if conflict.Base != "" {
		target = fmt.Sprintf("base branch %q", conflict.Base)
	}
	return fmt.Sprintf("Pull request #%d has merge conflicts with %s. M-Factory returns the job to the agent to resolve them, then runs the rest of the pipeline. %s", conflict.Number, target, conflict.URL)
}
