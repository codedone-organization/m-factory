package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/codedone-organization/m-factory/shared/forgeauth"
	"github.com/codedone-organization/m-factory/shared/harness"
	"github.com/codedone-organization/m-factory/shared/protocol"
	"github.com/codedone-organization/m-factory/shared/ship"
)

const (
	maxControlFile = protocol.MaxControlFileBytes
	defaultSummary = "Every step passed."
)

var varName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

const defaultPath = "/usr/local/bin:/usr/bin:/bin"

// WorkspaceOptions describes the private directory and credentials of one run.
type WorkspaceOptions struct {
	Request protocol.RunRequest
	Root    string
	// Token is the runner's token for the run's code host.
	Token string
	// Environment is the base environment: the allowlist and the runner's env.
	Environment []string
	// Home is private to the run unless the runner shares the user's login.
	Home string
}

// Workspace is an empty directory, the control directory beside it and the
// complete environment of the steps. The control directory holds prompt.md and
// the factory's agents/, prompts/ and scripts/, and a step can leave result.md there. scripts/ is first on PATH, so a step runs a script by name. It is outside the
// workspace, so a clone into the workspace never commits it.
type Workspace struct {
	Directory   string
	Control     string
	Environment []string

	// repository, forge and forgeURL record the repository configured by
	// PrepareWorkspace so checkpoint restoration can apply scoped code host
	// credentials for git fetch without trusting ambient GIT_CONFIG_*
	// overrides.
	repository string
	forge      string
	forgeURL   string
}

// PrepareWorkspace makes an empty workspace and writes the prompt beside it.
// Nothing is cloned: checking out a repository is a step like any other.
func PrepareWorkspace(options WorkspaceOptions) (Workspace, error) {
	request := options.Request
	if err := os.MkdirAll(options.Home, 0o700); err != nil {
		return Workspace{}, err
	}
	var paths [2]string
	for index, name := range []string{"workspace", "control"} {
		directory := filepath.Join(options.Root, name)
		if err := os.MkdirAll(directory, 0o700); err != nil {
			return Workspace{}, err
		}
		canonical, err := filepath.EvalSymlinks(directory)
		if err != nil {
			return Workspace{}, err
		}
		paths[index] = canonical
	}
	workspace := Workspace{
		Directory:  paths[0],
		Control:    paths[1],
		repository: request.Repository,
		forgeURL:   request.ForgeURL,
		forge:      request.Forge,
	}
	if err := os.WriteFile(filepath.Join(workspace.Control, "prompt.md"), []byte(request.Prompt), 0o600); err != nil {
		return Workspace{}, err
	}
	if err := writeFiles(workspace.Control, request.Files); err != nil {
		return Workspace{}, err
	}
	environment, err := stepEnvironment(options, workspace.Control)
	if err != nil {
		return Workspace{}, err
	}
	workspace.Environment = environment
	return workspace, nil
}

// writeFiles writes the factory's agents, prompts and scripts. Scripts are executable.
func writeFiles(control string, files map[string]string) error {
	for path, body := range files {
		if !protocol.FilePath.MatchString(path) || strings.Contains(path, "..") {
			return fmt.Errorf("invalid factory file %q", path)
		}
		mode := os.FileMode(0o600)
		if strings.HasPrefix(path, "scripts/") {
			mode = 0o700
		}
		target := filepath.Join(control, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(target, []byte(body), mode); err != nil {
			return err
		}
	}
	return nil
}

// withScriptsOnPath puts the factory's scripts first on PATH, and the running
// m-runner's own directory last, so a step can call m-runner agent-log even
// when m-runner is not installed on PATH. When a key is listed twice, a
// process sees the last value.
func withScriptsOnPath(environment []string, control string) []string {
	path := defaultPath
	for _, entry := range environment {
		if value, ok := strings.CutPrefix(entry, "PATH="); ok && value != "" {
			path = value
		}
	}
	path = filepath.Join(control, "scripts") + string(os.PathListSeparator) + path
	if executable, err := os.Executable(); err == nil {
		path += string(os.PathListSeparator) + filepath.Dir(executable)
	}
	return append(environment, "PATH="+path)
}

func stepEnvironment(options WorkspaceOptions, control string) ([]string, error) {
	request := options.Request
	if err := protocol.ValidateBaseBranch(request.BaseBranch); err != nil {
		return nil, err
	}
	environment := SanitizedEnvironment(options.Environment)
	environment = append(environment,
		"HOME="+options.Home,
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME="+request.GitName, "GIT_COMMITTER_NAME="+request.GitName,
		"GIT_AUTHOR_EMAIL="+request.GitEmail, "GIT_COMMITTER_EMAIL="+request.GitEmail,
		"M_FACTORY_JOB_ID="+request.TicketID,
		"M_FACTORY_PRESET="+request.Preset,
		"M_FACTORY_BRANCH="+request.Branch,
		"M_FACTORY_BASE_BRANCH="+request.BaseBranch,
		"M_FACTORY_BASE_REF="+protocol.BaseRef(request.BaseBranch),
		"M_FACTORY_DIR="+control,
	)
	if request.ParentTicketID != "" {
		environment = append(environment, "M_FACTORY_PARENT_JOB_ID="+request.ParentTicketID)
	}
	if request.MergeSHA != "" {
		environment = append(environment, "M_FACTORY_MERGE_SHA="+request.MergeSHA)
	}
	environment = withScriptsOnPath(environment, control)
	for _, name := range slices.Sorted(maps.Keys(request.Vars)) {
		if !varName.MatchString(name) {
			return nil, fmt.Errorf("invalid var name %q", name)
		}
		environment = append(environment, "M_FACTORY_"+strings.ToUpper(name)+"="+request.Vars[name])
	}
	for _, name := range slices.Sorted(maps.Keys(request.Inputs)) {
		if !varName.MatchString(name) || name == "repo" {
			return nil, fmt.Errorf("invalid input name %q", name)
		}
		value := request.Inputs[name]
		if strings.ContainsRune(value, '\x00') {
			return nil, fmt.Errorf("invalid input value for %q: contains NUL byte", name)
		}
		environment = append(environment, "M_FACTORY_INPUT_"+strings.ToUpper(name)+"="+value)
	}
	if request.Repository != "" {
		kind, err := forgeKind(request)
		if err != nil {
			return nil, err
		}
		if request.ForgeURL == "" {
			return nil, fmt.Errorf("the run names repository %s but no %s URL; set %s.url on the control plane", request.Repository, kind.Name(), kind)
		}
		credentials, err := forgeauth.Environment(kind, options.Token, request.ForgeURL, request.Repository)
		if err != nil {
			return nil, err
		}
		environment = append(environment, credentials...)
	}
	return environment, nil
}

// RunSteps runs the steps of a request in order in a prepared workspace. Each
// step is a new process, and only the workspace carries over. The run ends at
// the first step that exits non-zero or times out. No step can wait for a
// person. The run timeout covers all steps together.
func RunSteps(ctx context.Context, request protocol.RunRequest, workspace Workspace, dataDirectory string) RunResult {
	if !protocol.ValidRunID(request.RunID) {
		return RunResult{State: StateFailed, Error: fmt.Sprintf("invalid run ID %q", request.RunID)}
	}
	if len(request.Steps) == 0 {
		return RunResult{State: StateFailed, Error: "the preset has no steps"}
	}
	if err := boundaryCheck(ctx, request, workspace.Environment); err != nil {
		if ctx.Err() != nil {
			return RunResult{State: StateCancelled, Error: "run cancelled"}
		}
		return RunResult{State: StateFailed, Error: err.Error()}
	}
	runDirectory := filepath.Join(dataDirectory, "runs", request.RunID)
	if err := createDurableDirectory(runDirectory); err != nil {
		return RunResult{State: StateFailed, Error: fmt.Sprintf("create run directory: %v", err)}
	}
	// Every step appends to one event log, so the sequence numbers stay
	// continuous for the whole run.
	log, err := newEventLogForSteps(filepath.Join(runDirectory, "events.jsonl"), len(request.Steps))
	if err != nil {
		return RunResult{State: StateFailed, Error: err.Error()}
	}

	output := RunResult{State: StateSucceeded}
	results := make([]protocol.StageResult, len(request.Steps))
	for index, step := range request.Steps {
		kind := "step"
		switch {
		case step.Gate != nil:
			kind = "gate"
		case step.Trigger != nil:
			kind = "trigger"
		}
		results[index] = protocol.StageResult{Name: step.Name, Kind: kind, State: protocol.StageSkipped}
	}
	resumeIdx := -1
	checkoutIdx := -1
	if request.ResumeFromStep != "" {
		resumeIdx = stepIndex(request.Steps, request.ResumeFromStep)
		if resumeIdx < 0 {
			_ = log.close()
			return RunResult{State: StateFailed, Error: fmt.Sprintf("resume step %q is not in the preset", request.ResumeFromStep), Stages: results}
		}
		checkoutIdx = stepIndex(request.Steps, "checkout")
	}
	restored := false
	deadline := time.Now().Add(time.Duration(request.TimeoutMillis) * time.Millisecond)
	for index, step := range request.Steps {
		if resumeIdx >= 0 && index < resumeIdx && index != checkoutIdx {
			results[index].Outcome = protocol.StageOutcomeResumed
			continue
		}
		if resumeIdx >= 0 && index == resumeIdx && !restored {
			if restoreErr := restoreCheckpoint(ctx, workspace, request.Checkpoint, log); restoreErr != nil {
				output.State = StateFailed
				output.FailedStep = step.Name
				output.Error = fmt.Sprintf("restore checkpoint: %v", restoreErr)
				break
			}
			restored = true
		}
		if step.Gate != nil {
			entry := &results[index]
			if errors.Is(ctx.Err(), context.Canceled) {
				entry.State = string(StateCancelled)
				entry.Error = "run cancelled"
				output.State = StateCancelled
				output.FailedStep = step.Name
				output.Error = fmt.Sprintf("step %s: %s", step.Name, entry.Error)
				break
			}
			_ = log.append("step.started", "", "name="+step.Name)
			var details string
			var extraFiles []string
			if step.Gate.Details != "" {
				if !protocol.ValidControlFileName(step.Gate.Details) {
					entry.State = string(StateFailed)
					entry.Error = fmt.Sprintf("invalid gate details filename %q", step.Gate.Details)
					output.State = StateFailed
					output.FailedStep = step.Name
					output.Error = fmt.Sprintf("step %s: %s", step.Name, entry.Error)
					break
				}
				var readErr error
				details, readErr = readControlFile(workspace.Control, step.Gate.Details)
				if readErr != nil {
					entry.State = string(StateFailed)
					entry.Error = fmt.Sprintf("read gate details %s: %v", step.Gate.Details, readErr)
					output.State = StateFailed
					output.FailedStep = step.Name
					output.Error = fmt.Sprintf("step %s: %s", step.Name, entry.Error)
					break
				}
				extraFiles = append(extraFiles, step.Gate.Details)
			}
			var questions []protocol.GateQuestion
			if step.Gate.Questions != "" {
				if !protocol.ValidControlFileName(step.Gate.Questions) {
					entry.State = string(StateFailed)
					entry.Error = fmt.Sprintf("invalid gate questions filename %q", step.Gate.Questions)
					output.State = StateFailed
					output.FailedStep = step.Name
					output.Error = fmt.Sprintf("step %s: %s", step.Name, entry.Error)
					break
				}
				// Questions only add to a gate. A file that cannot be read
				// leaves a gate a person can still approve or deny.
				var readErr error
				questions, readErr = readGateQuestions(workspace.Control, step.Gate.Questions)
				if readErr != nil {
					_ = log.appendOutput("stderr", []byte(fmt.Sprintf("m-runner: gate %s: ignoring questions in %s: %v\n", step.Name, step.Gate.Questions, readErr)))
				} else if questions != nil {
					extraFiles = append(extraFiles, step.Gate.Questions)
				}
			}
			extraFiles = append(extraFiles, step.Gate.Keep...)
			cp, cpErr := captureCheckpoint(workspace, request.Branch, request.BaseBranch, step.Name, extraFiles...)
			if cpErr != nil {
				entry.State = string(StateFailed)
				if errors.Is(cpErr, errCheckpointTooLarge) {
					entry.Error = fmt.Sprintf("cannot pause at gate %s: workspace checkpoint exceeds the %d MiB limit (%v)", step.Name, protocol.MaxPatchBytes>>20, cpErr)
				} else {
					entry.Error = fmt.Sprintf("cannot pause at gate %s: capture workspace checkpoint: %v", step.Name, cpErr)
				}
				output.State = StateFailed
				output.FailedStep = step.Name
				output.Error = fmt.Sprintf("step %s: %s", step.Name, entry.Error)
				break
			}
			entry.State = protocol.StageWaiting
			output.State = StateWaiting
			output.GateStep = step.Name
			output.GateDetails = details
			output.GateQuestions = questions
			output.Checkpoint = cp
			break
		}
		if step.Trigger != nil {
			entry := &results[index]
			if errors.Is(ctx.Err(), context.Canceled) {
				entry.State = string(StateCancelled)
				entry.Error = "run cancelled"
				output.State = StateCancelled
				output.FailedStep = step.Name
				output.Error = fmt.Sprintf("step %s: %s", step.Name, entry.Error)
				break
			}
			_ = log.append("step.started", "", "name="+step.Name)
			intent := fmt.Sprintf("Trigger preset %s", step.Trigger.Preset)
			if len(step.Trigger.Vars) > 0 {
				parts := make([]string, 0, len(step.Trigger.Vars))
				for _, k := range slices.Sorted(maps.Keys(step.Trigger.Vars)) {
					parts = append(parts, fmt.Sprintf("%s=%s", k, step.Trigger.Vars[k]))
				}
				intent += " (" + strings.Join(parts, ", ") + ")"
			}
			_ = log.appendOutput("stdout", []byte(intent+"\n"))
			_ = log.append("step.trigger", "", intent)
			var vars map[string]string
			if len(step.Trigger.Vars) > 0 {
				vars = maps.Clone(step.Trigger.Vars)
			}
			output.Triggers = append(output.Triggers, protocol.TriggerRequest{
				Step:   step.Name,
				Preset: step.Trigger.Preset,
				Vars:   vars,
			})
			entry.State = string(StateSucceeded)
			continue
		}
		clearAnsweredQuestions(request.Steps[index+1:], step.Name, workspace.Control)
		beforeResult, _ := readControlFile(workspace.Control, "result.md")
		stderr := &lastLine{}
		result, err := runStep(ctx, request, step, workspace, dataDirectory, log, time.Until(deadline), stderr)
		if result.State == "" {
			result.State = StateFailed
		}
		entry := &results[index]
		entry.State = string(result.State)
		entry.DurationMillis = result.DurationMillis
		stepUsage(workspace.Control, entry)
		if result.State != StateSucceeded {
			output.State = result.State
			output.FailedStep = step.Name
			if err != nil {
				entry.Error = err.Error()
			}
			// A failed step's own last word on stderr is usually why it failed.
			if said := stderr.String(); said != "" && result.State == StateFailed {
				entry.Error = strings.TrimPrefix(entry.Error+": "+said, ": ")
			}
			output.Error = fmt.Sprintf("step %s: %s", step.Name, entry.Error)
			// Keep an explanation the failing step left in result.md.
			if result.State == StateFailed || result.State == StateTimedOut {
				if summary, readErr := readControlFile(workspace.Control, "result.md"); readErr == nil && summary != "" && summary != beforeResult {
					output.Report = &protocol.Report{Outcome: protocol.OutcomeFailed, Summary: summary, FailedStep: step.Name}
				}
				if canCheckpointStep(request.Steps, index) {
					if cp, cpErr := captureCheckpoint(workspace, request.Branch, request.BaseBranch, step.Name, gateFilesBefore(request.Steps, index)...); cpErr == nil {
						output.Checkpoint = cp
					}
				}
				// Only a failure that saved a checkpoint can go back: the
				// earlier step resumes from it.
				if result.State == StateFailed && output.Checkpoint != nil {
					output.Rework = reworkRequested(workspace.Control)
				}
			}
			break
		}
		if resumeIdx >= 0 && index == checkoutIdx && index < resumeIdx && !restored {
			if restoreErr := restoreCheckpoint(ctx, workspace, request.Checkpoint, log); restoreErr != nil {
				output.State = StateFailed
				output.FailedStep = request.Steps[resumeIdx].Name
				output.Error = fmt.Sprintf("restore checkpoint: %v", restoreErr)
				break
			}
			restored = true
		}
		// The pull request this step opened conflicts with its base branch,
		// so the later steps (merge gate, merge) would judge and hand over a
		// change that cannot merge. End the run here: the control plane hands
		// the job back to the agent to resolve the conflict.
		if conflict := conflictFound(workspace.Control); conflict != nil {
			_ = log.appendOutput("stderr", []byte(fmt.Sprintf("m-runner: step %s: %s\n", step.Name, ship.ConflictSummary(*conflict))))
			output.MergeConflict = conflict
			output.Report = &protocol.Report{Outcome: protocol.OutcomePRReady, Summary: ship.ConflictSummary(*conflict)}
			break
		}
	}
	if output.State == StateSucceeded && output.Report == nil {
		output.Report, err = finalReport(workspace.Control)
		if err != nil {
			output.State, output.Error = StateFailed, err.Error()
		}
	}
	if err := log.close(); err != nil && output.Error == "" {
		output.Error = err.Error()
	}
	output.Stages = results
	output.Patch = savedPatch(workspace.Control)
	if output.State == StateSucceeded && output.MergeConflict == nil {
		output.Ship = handedOver(workspace.Control)
	}
	return output
}

// conflictFound is the merge conflict m-runner pr open recorded in
// protocol.MergeConflictFile, or nil. A file that is not valid is ignored:
// the control plane's merge watch still sees the conflict later.
func conflictFound(control string) *protocol.MergeConflict {
	body, err := readControlFile(control, protocol.MergeConflictFile)
	if err != nil || body == "" {
		return nil
	}
	var conflict protocol.MergeConflict
	if json.Unmarshal([]byte(body), &conflict) != nil || conflict.Number <= 0 {
		return nil
	}
	return &conflict
}

// reworkRequested is the request a failed step left in protocol.ReworkFile to
// resume the job from an earlier step, or nil. A file that is not valid is
// ignored, so the job fails as it would have.
func reworkRequested(control string) *protocol.Rework {
	body, err := readControlFile(control, protocol.ReworkFile)
	if err != nil || body == "" {
		return nil
	}
	var rework protocol.Rework
	if json.Unmarshal([]byte(body), &rework) != nil || rework.Validate() != nil {
		return nil
	}
	rework.Step = strings.TrimSpace(rework.Step)
	return &rework
}

// handedOver is the pull request a step handed to the control plane in
// protocol.ShipFile, or nil. A file that is not valid hands over nothing, so
// the pull request stays open for a person.
func handedOver(control string) *protocol.Ship {
	body, err := readControlFile(control, protocol.ShipFile)
	if err != nil || body == "" {
		return nil
	}
	var request protocol.Ship
	if json.Unmarshal([]byte(body), &request) != nil {
		return nil
	}
	return &request
}

// savedPatch is the change a step saved in the control directory because it
// could not push it, or nil. The workspace is removed after the run, so this is
// the only copy. A patch over protocol.MaxPatchBytes, or one that is not a
// regular file, is not kept.
func savedPatch(control string) []byte {
	path := filepath.Join(control, protocol.PatchFile)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > protocol.MaxPatchBytes {
		return nil
	}
	body, err := os.ReadFile(path)
	if err != nil || len(body) > protocol.MaxPatchBytes {
		return nil
	}
	return body
}

// stepUsage reads what the step's agent reported, which m-runner agent
// leaves in the control directory: its tokens and cost, and the agent,
// harness and model that ran. It removes the file so the next step starts
// without it. A missing or unreadable file reports none.
func stepUsage(control string, entry *protocol.StageResult) {
	body, err := readControlFile(control, harness.UsageFile)
	_ = os.Remove(filepath.Join(control, harness.UsageFile))
	if err != nil || body == "" {
		return
	}
	var usage harness.Usage
	if json.Unmarshal([]byte(body), &usage) != nil {
		return
	}
	entry.Agents = usage.Agents
	if usage.Tokens < 0 || usage.Cost < 0 || (usage.Tokens == 0 && usage.Cost == 0) {
		return
	}
	entry.Tokens, entry.CostUnknown = &usage.Tokens, usage.CostUnknown
	// A harness that reports no cost leaves it unknown, not free.
	if usage.Cost > 0 || !usage.CostUnknown {
		entry.Cost = &usage.Cost
	}
}

// finalReport is the run's result: result.md, or a plain summary.
func finalReport(directory string) (*protocol.Report, error) {
	summary, err := readControlFile(directory, "result.md")
	if err != nil {
		return nil, err
	}
	if summary == "" {
		summary = defaultSummary
	}
	return &protocol.Report{Outcome: protocol.OutcomeNoChange, Summary: summary}, nil
}

// readControlFile reads a file a step left for M-Factory. A missing file is empty.
func readControlFile(directory, name string) (string, error) {
	path := filepath.Join(directory, name)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", name)
	}
	if info.Size() > maxControlFile {
		return "", fmt.Errorf("%s is larger than %d bytes", name, maxControlFile)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(body)), nil
}

// readGateQuestions reads and checks a gate's questions file. A file that was
// not written, or holds an empty array, means no questions.
func readGateQuestions(directory, name string) ([]protocol.GateQuestion, error) {
	body, err := readControlFile(directory, name)
	if err != nil {
		return nil, err
	}
	return protocol.ParseGateQuestions(body)
}

// clearAnsweredQuestions removes the questions file of every later gate that
// sends answers back to the step about to run. The step asks again or leaves
// no file, so questions it has had answered never come back to the gate.
func clearAnsweredQuestions(later []protocol.Step, stepName, control string) {
	for _, step := range later {
		if step.Gate == nil || step.Gate.AnswerStep != stepName || !protocol.ValidControlFileName(step.Gate.Questions) {
			continue
		}
		path := filepath.Join(control, step.Gate.Questions)
		if info, err := os.Lstat(path); err == nil && !info.IsDir() {
			_ = os.Remove(path)
		}
	}
}

// runStep starts one step with sh -c and waits for it. The step gets the
// prompt on stdin too, so a command such as claude -p can read it there.

// stepOverrideEnvironment builds a step's environment from the workspace base,
// replacing any inherited M_FACTORY_HARNESS or M_FACTORY_MODEL with the step's
// own overrides (or omitting them when unset).
func stepOverrideEnvironment(base []string, step protocol.Step) []string {
	env := make([]string, 0, len(base)+2)
	for _, entry := range base {
		if strings.HasPrefix(entry, "M_FACTORY_HARNESS=") || strings.HasPrefix(entry, "M_FACTORY_MODEL=") {
			continue
		}
		env = append(env, entry)
	}
	if step.Harness != "" {
		env = append(env, "M_FACTORY_HARNESS="+step.Harness)
	}
	if step.Model != "" {
		env = append(env, "M_FACTORY_MODEL="+step.Model)
	}
	return env
}

func runStep(ctx context.Context, request protocol.RunRequest, step protocol.Step, workspace Workspace, dataDirectory string, log *eventLog, remaining time.Duration, stderr io.Writer) (Result, error) {
	if remaining <= 0 {
		return Result{State: StateTimedOut}, errors.New("the run timed out before this step started")
	}
	timeout := remaining
	if step.TimeoutMillis > 0 {
		timeout = min(timeout, time.Duration(step.TimeoutMillis)*time.Millisecond)
	}
	idle := DefaultIdleTimeout
	if step.IdleTimeoutMillis > 0 {
		idle = time.Duration(step.IdleTimeoutMillis) * time.Millisecond
	}
	if idle >= timeout {
		idle = 0
	}
	if err := log.append("step.started", "", "name="+step.Name); err != nil {
		return Result{}, err
	}
	return Execute(ctx, Options{
		Environment:   stepOverrideEnvironment(workspace.Environment, step),
		Prompt:        request.Prompt,
		RunID:         request.RunID,
		Command:       Command{Name: step.Name, Args: []string{"sh", "-e", "-c", step.Run}, Timeout: timeout, IdleTimeout: idle},
		Directory:     workspace.Directory,
		DataDirectory: dataDirectory,
		Stdout:        io.Discard,
		Stderr:        stderr,
		log:           log,
	})
}

const (
	// lastLineKept is how much of a step's stderr is kept to find its last line.
	lastLineKept = 4096
	// lastLineShown caps the last line a failed step's error carries.
	lastLineShown = 300
)

// lastLine keeps the end of what a step writes, so a failed step's error can
// carry the last line it wrote.
type lastLine struct {
	mu   sync.Mutex
	tail []byte
}

func (l *lastLine) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tail = append(l.tail, p...)
	if extra := len(l.tail) - lastLineKept; extra > 0 {
		l.tail = append(l.tail[:0], l.tail[extra:]...)
	}
	return len(p), nil
}

// String is the last line that is not blank, or "" when there is none. A long
// line keeps its end, where a message usually says what went wrong.
func (l *lastLine) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	text := strings.TrimRight(string(l.tail), " \t\r\n")
	if index := strings.LastIndexByte(text, '\n'); index >= 0 {
		text = text[index+1:]
	}
	text = strings.TrimSpace(text)
	if len(text) > lastLineShown {
		text = "…" + strings.ToValidUTF8(text[len(text)-lastLineShown:], "")
	}
	return text
}

// gateFilesBefore lists the control files the gates before step index carried
// past their pause: details, questions and keep. A retry from a later step
// needs them as much as the run that passed the gate did.
func gateFilesBefore(steps []protocol.Step, index int) []string {
	var files []string
	for _, step := range steps[:index] {
		if step.Gate == nil {
			continue
		}
		for _, name := range append([]string{step.Gate.Details, step.Gate.Questions}, step.Gate.Keep...) {
			if name != "" && !slices.Contains(files, name) {
				files = append(files, name)
			}
		}
	}
	return files
}
