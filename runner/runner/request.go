package runner

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/codedone-organization/m-factory/shared/forge"
	"github.com/codedone-organization/m-factory/shared/protocol"
)

// DefaultIdleTimeout stops a step that has printed nothing for this long. An
// agent prints a line for every message and action, so only a hung one, or a
// single tool call this long, stays quiet for it.
const DefaultIdleTimeout = 15 * time.Minute

// RunResult is what one run produced, on either runner type.
type RunResult struct {
	State  State
	Report *protocol.Report
	Error  string
	Stages []protocol.StageResult
	// Patch is the change a step saved in protocol.PatchFile, because it
	// could not push it.
	Patch []byte `json:",omitempty"`
	// Ship is what the merge step left in protocol.ShipFile, for the control
	// plane to see the pull request through its checks.
	Ship *protocol.Ship `json:",omitempty"`
	// FailedStep names the step that failed or timed out, when any.
	FailedStep string `json:"failed_step,omitempty"`
	// GateStep names the gate step that paused the run, when State is StateWaiting.
	GateStep string `json:"gate_step,omitempty"`
	// GateDetails holds the optional details file body read at a gate step.
	GateDetails string `json:"gate_details,omitempty"`
	// GateQuestions holds the questions read from a gate's questions file.
	GateQuestions []protocol.GateQuestion `json:"gate_questions,omitempty"`
	// Checkpoint holds workspace commits, uncommitted changes and control files
	// captured when a step after checkout fails or pauses at a gate.
	Checkpoint *protocol.Checkpoint `json:"checkpoint,omitempty"`
	// Triggers lists downstream presets recorded by trigger steps during the run.
	Triggers []protocol.TriggerRequest `json:"triggers,omitempty"`
	// MergeConflict is the conflict m-runner pr open recorded, which ended
	// the run after the step that opened the pull request.
	MergeConflict *protocol.MergeConflict `json:"merge_conflict,omitempty"`
	// Rework is the failed step's request, in protocol.ReworkFile, to resume
	// the job from an earlier step.
	Rework *protocol.Rework `json:"rework,omitempty"`
}

// forgeKind is the kind of code host the run's repository lives on. A
// request that names none means forge.DefaultKind.
func forgeKind(r protocol.RunRequest) (forge.Kind, error) { return forge.ParseKind(r.Forge) }

// ErrNoToken means a run works on a repository and the runner has no token
// for its code host.
var ErrNoToken = errors.New("no code host token")

// RunToken is the token a run's steps use: the runner's own GITEA_TOKEN or
// GITHUB_TOKEN, by the code host of the run's repository, read with getenv.
// A run on no repository needs none.
func RunToken(request protocol.RunRequest, getenv func(string) string) (string, error) {
	if request.Repository == "" {
		return "", nil
	}
	kind, err := forgeKind(request)
	if err != nil {
		return "", err
	}
	token := strings.TrimSpace(getenv(kind.TokenEnv()))
	if token == "" {
		return "", fmt.Errorf("%w: set %s on the runner to a token for the runner account (%s.handle) to work on %s", ErrNoToken, kind.TokenEnv(), kind, request.Repository)
	}
	return token, nil
}
