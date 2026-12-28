package protocol

import (
	"encoding/hex"
	"regexp"
	"strings"
)

// Gate pauses a run between steps for human approval. Questions names a
// control file of questions a person answers at the gate; answering sends the
// job back to AnswerStep, which the factory sets whenever Questions is set.
type Gate struct {
	Message       string `json:"message"`
	TimeoutMillis int64  `json:"timeout_millis,omitempty"`
	Details       string `json:"details,omitempty"`
	Questions     string `json:"questions,omitempty"`
	AnswerStep    string `json:"answer_step,omitempty"`
	// Keep names more control files the gate's checkpoint carries to the
	// steps after it. A file that does not exist is skipped.
	Keep []string `json:"keep,omitempty"`
}

// Trigger starts a downstream preset as a linked child job when this step runs.
type Trigger struct {
	Preset string            `json:"preset"`
	Vars   map[string]string `json:"vars,omitempty"`
}

// Step is one shell command, approval gate, or downstream trigger of a preset.
// A command step runs with sh -c in the job's workspace. TimeoutMillis of zero
// means the rest of the run's time. IdleTimeoutMillis of zero means
// DefaultIdleTimeout.
type Step struct {
	Name              string   `json:"name"`
	Run               string   `json:"run,omitempty"`
	Gate              *Gate    `json:"gate,omitempty"`
	Trigger           *Trigger `json:"trigger,omitempty"`
	TimeoutMillis     int64    `json:"timeout_millis,omitempty"`
	IdleTimeoutMillis int64    `json:"idle_timeout_millis,omitempty"`
	Harness           string   `json:"harness,omitempty"`
	Model             string   `json:"model,omitempty"`
}

// RunRequest is everything a runner needs to start one run. It carries no
// secrets. The steps run in order in one empty workspace.
type RunRequest struct {
	RunID          string            `json:"run_id"`
	TicketID       string            `json:"ticket_id"`
	ParentTicketID string            `json:"parent_ticket_id,omitempty"`
	MergeSHA       string            `json:"merge_sha,omitempty"`
	Preset         string            `json:"preset"`
	Repository     string            `json:"repository"`
	Branch         string            `json:"branch"`
	BaseBranch     string            `json:"base_branch,omitempty"`
	Vars           map[string]string `json:"vars,omitempty"`
	Inputs         map[string]string `json:"inputs,omitempty"`
	Prompt         string            `json:"prompt"`
	// Files are the factory's prompts and scripts, by path such as
	// prompts/plan.md. They are written to the control directory.
	Files         map[string]string `json:"files,omitempty"`
	Steps         []Step            `json:"steps"`
	TimeoutMillis int64             `json:"timeout_millis"`
	GitName       string            `json:"git_name"`
	GitEmail      string            `json:"git_email"`
	// Forge is the kind of code host Repository lives on, gitea or github,
	// and ForgeURL its address. Steps reach it with the runner's own token for
	// that host, GITEA_TOKEN or GITHUB_TOKEN.
	Forge    string `json:"forge,omitempty"`
	ForgeURL string `json:"forge_url,omitempty"`
	// SingleAccount says the host's single_account is on: the runner account
	// also merges, so the run skips the branch protection check.
	SingleAccount bool `json:"single_account,omitempty"`
	// ResumeFromStep, when set, runs checkout (if present), restores
	// Checkpoint, skips earlier steps, and executes from this step onward.
	ResumeFromStep string      `json:"resume_from_step,omitempty"`
	Checkpoint     *Checkpoint `json:"checkpoint,omitempty"`
}

// ValidRunID reports whether value has the form run_ and 24 hex characters.
func ValidRunID(value string) bool {
	if len(value) != len("run_")+24 || !strings.HasPrefix(value, "run_") {
		return false
	}
	_, err := hex.DecodeString(strings.TrimPrefix(value, "run_"))
	return err == nil
}

// FilePath is the form of a factory file a run carries.
var FilePath = regexp.MustCompile(`^(agents|prompts|scripts)/[A-Za-z0-9][A-Za-z0-9_.-]*$`)
