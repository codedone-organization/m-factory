package ship

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

type mergeStates struct {
	pr  forge.PullRequest
	err error
}

func (m mergeStates) PullRequest(context.Context, int) (forge.PullRequest, error) { return m.pr, m.err }

func TestRecordConflictWritesTheFileOnlyForAConflict(t *testing.T) {
	opened := &forge.PRRef{Number: 7, URL: "https://gitea.test/o/r/pulls/7", State: forge.StateOpen, Head: "sha0"}
	for _, tc := range []struct {
		name  string
		pr    *forge.PRRef
		state forge.PullRequest
		want  bool
	}{
		{name: "conflict", pr: opened, state: forge.PullRequest{State: forge.StateOpen, MergeStateStatus: "DIRTY", HeadRefOid: "sha1", BaseRef: "main"}, want: true},
		{name: "clean", pr: opened, state: forge.PullRequest{State: forge.StateOpen, MergeStateStatus: "CLEAN"}},
		{name: "behind", pr: opened, state: forge.PullRequest{State: forge.StateOpen, MergeStateStatus: "BEHIND"}},
		{name: "still computing", pr: opened, state: forge.PullRequest{State: forge.StateOpen, MergeStateStatus: "UNKNOWN"}},
		{name: "merged meanwhile", pr: opened, state: forge.PullRequest{State: forge.StateMerged}},
		{name: "not open", pr: &forge.PRRef{Number: 7, State: forge.StateClosed}, state: forge.PullRequest{State: forge.StateOpen, MergeStateStatus: "DIRTY"}},
		{name: "no pull request", state: forge.PullRequest{State: forge.StateOpen, MergeStateStatus: "DIRTY"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			control := t.TempDir()
			got, err := RecordConflict(t.Context(), mergeStates{pr: tc.state}, control, tc.pr, "")
			if err != nil {
				t.Fatal(err)
			}
			body, readErr := os.ReadFile(filepath.Join(control, protocol.MergeConflictFile))
			if !tc.want {
				if got != nil || !errors.Is(readErr, os.ErrNotExist) {
					t.Fatalf("conflict = %+v, file error = %v", got, readErr)
				}
				return
			}
			want := protocol.MergeConflict{Number: 7, URL: "https://gitea.test/o/r/pulls/7", Head: "sha1", Base: "main"}
			var written protocol.MergeConflict
			if readErr != nil || json.Unmarshal(body, &written) != nil || written != want || got == nil || *got != want {
				t.Fatalf("conflict = %+v, written = %s (%v)", got, body, readErr)
			}
		})
	}
}

// A conflict seen by an earlier call in the same step that is gone now must
// not stop the run.
func TestRecordConflictRemovesAConflictThatCleared(t *testing.T) {
	control := t.TempDir()
	pr := &forge.PRRef{Number: 7, State: forge.StateOpen}
	if got, err := RecordConflict(t.Context(), mergeStates{pr: forge.PullRequest{State: forge.StateOpen, MergeStateStatus: "DIRTY"}}, control, pr, ""); err != nil || got == nil {
		t.Fatalf("conflict = %+v, err = %v", got, err)
	}
	if got, err := RecordConflict(t.Context(), mergeStates{pr: forge.PullRequest{State: forge.StateOpen, MergeStateStatus: "CLEAN"}}, control, pr, ""); err != nil || got != nil {
		t.Fatalf("conflict = %+v, err = %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(control, protocol.MergeConflictFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale conflict file: %v", err)
	}
}

func TestRecordConflictReportsAFailedRead(t *testing.T) {
	control := t.TempDir()
	pr := &forge.PRRef{Number: 7, State: forge.StateOpen}
	got, err := RecordConflict(t.Context(), mergeStates{err: errors.New("boom")}, control, pr, "")
	if err == nil || got != nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("conflict = %+v, err = %v", got, err)
	}
	if _, statErr := os.Stat(filepath.Join(control, protocol.MergeConflictFile)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("file written after a failed read: %v", statErr)
	}
}

func TestConflictSummaryNamesTheTargetBranch(t *testing.T) {
	if got := ConflictSummary(protocol.MergeConflict{Number: 3, URL: "u", Base: "release"}); !strings.Contains(got, `#3 has merge conflicts with base branch "release"`) || !strings.HasSuffix(got, " u") {
		t.Fatalf("summary = %q", got)
	}
	if got := ConflictSummary(protocol.MergeConflict{Number: 3}); !strings.Contains(got, "with the base branch") {
		t.Fatalf("summary = %q", got)
	}
}
