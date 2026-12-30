//go:build acceptance

package acceptance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/factory"
	server "github.com/codedone-organization/m-factory/controlplane/server"
	mfactorytemplates "github.com/codedone-organization/m-factory/controlplane/templates"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/shared/protocol"
	"github.com/codedone-organization/m-factory/testkit/fakeforge"
)

// safeBuffer collects the control plane's log and the runner's output while
// they run.
type safeBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

func writeTestFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func gitIn(t *testing.T, directory string, args ...string) {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = directory
	command.Env = append(os.Environ(), "GIT_AUTHOR_NAME=F", "GIT_AUTHOR_EMAIL=f@example.test", "GIT_COMMITTER_NAME=F", "GIT_COMMITTER_EMAIL=f@example.test")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
}

func newBareRemote(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	remote := filepath.Join(root, "origin.git")
	gitIn(t, root, "init", "--quiet", "--bare", "--initial-branch=main", remote)
	seed := filepath.Join(root, "seed")
	gitIn(t, root, "init", "--quiet", "--initial-branch=main", seed)
	gitIn(t, seed, "commit", "--quiet", "--allow-empty", "-m", "init")
	gitIn(t, seed, "push", "--quiet", remote, "main")
	return remote
}

// fakeClaude is the claude command the shipped default pipeline runs. Its
// publish and merge-gate steps call m-runner pr, which must be found next to
// the runner binary, not through the step's PATH.
func fakeClaude(output string) string {
	return `#!/bin/sh
case "$*" in
*"Ваш шаг — открыть pull request"*)
  cat > /dev/null
  { echo "## Summary"; echo; echo "Uses Postgres."; echo; echo "## Assumptions"; echo; cat "$M_FACTORY_DIR/assumptions.md"; } > "$M_FACTORY_DIR/body.md"
  m-runner pr open --title "Use Postgres" --body-file "$M_FACTORY_DIR/body.md" > "$M_FACTORY_DIR/pr-url"
  m-runner pr view > /dev/null
  echo "Opened: $(cat "$M_FACTORY_DIR/pr-url")" > "$M_FACTORY_DIR/result.md"
  exit 0;;
*"Ваш шаг — решить, безопасно ли автоматически смержить это изменение"*)
  cat > /dev/null
  echo '{"decision":"approve","risk":"low","reason":"Low-risk change covered by tests."}' > "$M_FACTORY_DIR/merge-gate.json"
  exit 0;;
esac
env > ` + output + `/env
cat > ` + output + `/prompt
echo '- Used Postgres, because the request named no database.' > "$M_FACTORY_DIR/assumptions.md"
git commit --quiet --allow-empty -m 'use postgres'
echo '{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"git commit"}}]}}'
echo '{"type":"result","subtype":"success","num_turns":2,"duration_ms":1000,"total_cost_usd":0.25,"usage":{"input_tokens":100,"output_tokens":20}}'
`
}

// copyShippedFactory writes the starter factory of controlplane/templates.
func copyShippedFactory(t *testing.T, directory string) {
	t.Helper()
	files, err := fs.Sub(mfactorytemplates.Files, "factory")
	if err != nil {
		t.Fatal(err)
	}
	err = fs.WalkDir(files, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		body, err := fs.ReadFile(files, name)
		if err != nil {
			return err
		}
		mode := os.FileMode(0o600)
		if strings.HasPrefix(name, "scripts/") {
			mode = 0o700
		}
		writeTestFile(t, filepath.Join(directory, filepath.FromSlash(name)), string(body), mode)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TC-070 (AC-006, AC-007, FR-008, FR-009): the shipped default pipeline runs
// to the end on the two separate binaries. The control plane is in process (as
// everywhere in the e2e module); the runner is a real `m-runner start` process
// whose environment holds no directory with m-runner or m-factory in PATH. The
// steps call `m-runner agent-log` (the shipped agent step), `m-runner pr open`,
// `m-runner pr view`, `m-runner gate` and `m-runner merge` and succeed, so the
// runner put its own executable's directory on the steps' PATH.
func TestAC007_StepsFindMRunnerWithoutInstallingItInPATH(t *testing.T) {
	_, runnerBinary := binaries(t)
	root := t.TempDir()
	output := t.TempDir()
	const kind = fakeforge.Gitea

	fake := fakeforge.StartKind(t, kind, "merger", "merger-token")
	fake.AddUser("m-factory-bot", "fixture-runner")
	remote := newBareRemote(t)
	fake.SetRemote(remote)
	fake.RequireGitAuth()

	bin := filepath.Join(root, "bin")
	writeTestFile(t, filepath.Join(bin, "claude"), fakeClaude(output), 0o700)

	// The control plane signs in as merger; the process environment is
	// switched to the runner's token after the configuration is loaded, the
	// order the other e2e tests use. The runner process gets its own explicit
	// environment below.
	t.Setenv("GITEA_TOKEN", "merger-token")
	factoryDirectory := filepath.Join(root, "factory")
	copyShippedFactory(t, factoryDirectory)
	configPath := filepath.Join(root, "config.yaml")
	writeTestFile(t, configPath, "server:\n  listen: 127.0.0.1:0\n  database: tickets.db\n  factory: factory\n\ngitea:\n  url: "+fake.URL()+"\n  handle: m-factory-bot\n  repositories: [owner/repo]\n", 0o600)
	controlConfig, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITEA_TOKEN", "fixture-runner")
	loaded, err := factory.Load(controlConfig.Server.Factory)
	if err != nil {
		t.Fatal(err)
	}
	store, err := tickets.Open(controlConfig.Server.Database)
	if err != nil {
		t.Fatal(err)
	}
	log := &safeBuffer{}
	control, err := server.New(controlConfig, store, loaded, "test", log)
	if err != nil {
		t.Fatal(err)
	}
	control.SetPollInterval(20 * time.Millisecond)
	control.SetPRInterval(20 * time.Millisecond)
	ctx, cancel := context.WithCancel(t.Context())
	listening := make(chan net.Addr, 1)
	serverDone := make(chan error, 1)
	go func() { serverDone <- control.Serve(ctx, func(address net.Addr) { listening <- address }) }()
	address := <-listening

	token, err := store.CreateToken(t.Context(), "runner-1", tickets.RoleAll)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, "runner.token"), token+"\n", 0o600)
	writeTestFile(t, filepath.Join(root, "runner.yaml"), fmt.Sprintf("control_plane: http://%s\ntoken_file: runner.token\ndata_directory: runner-data\nenv: [ANTHROPIC_API_KEY]\n", address), 0o600)

	// The runner's PATH: the fake claude, git and the system tools, and no
	// directory that holds m-runner or m-factory.
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	pathDirs := []string{bin, "/usr/bin", "/bin", filepath.Dir(gitPath)}
	for _, dir := range pathDirs {
		for _, name := range []string{"m-runner", "m-factory"} {
			if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
				t.Fatalf("precondition: %s holds %s, so PATH would hide a missing PATH entry", dir, name)
			}
		}
	}
	runnerHome := filepath.Join(root, "home")
	if err := os.MkdirAll(runnerHome, 0o700); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(runnerBinary, "start")
	command.Dir = root
	command.Env = []string{
		"PATH=" + strings.Join(pathDirs, string(os.PathListSeparator)),
		"HOME=" + runnerHome,
		"ANTHROPIC_API_KEY=fixture-anthropic",
		"GITEA_TOKEN=fixture-runner",
	}
	runnerLog := &safeBuffer{}
	command.Stdout, command.Stderr = runnerLog, runnerLog
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- command.Wait() }()
	t.Cleanup(func() {
		_ = command.Process.Signal(syscall.SIGINT)
		select {
		case <-exited:
		case <-time.After(30 * time.Second):
			_ = command.Process.Kill()
			<-exited
		}
		cancel()
		if err := <-serverDone; err != nil {
			t.Error(err)
		}
		_ = store.Close()
	})

	body, _ := json.Marshal(map[string]any{
		"key": "tracker:ENG-1", "preset": "default", "vars": map[string]string{"repo": "owner/repo"}, "prompt": "Add a thing\n\nTHE REQUEST",
	})
	request, err := http.NewRequest(http.MethodPost, "http://"+address.String()+"/m-factory/run", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	reply, _ := io.ReadAll(response.Body)
	_ = response.Body.Close()
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(reply, &created); err != nil || response.StatusCode != http.StatusCreated {
		t.Fatalf("run request: status %d: %s", response.StatusCode, reply)
	}

	deadline := time.Now().Add(5 * time.Minute)
	if d, ok := t.Deadline(); ok {
		deadline = d.Add(-10 * time.Second)
	}
	for {
		ticket, err := store.Ticket(t.Context(), created.ID)
		if err != nil {
			t.Fatal(err)
		}
		if ticket.State == tickets.StateDone {
			break
		}
		failed := ticket.State == tickets.StateFailed || ticket.State == tickets.StateCancelled
		select {
		case err := <-exited:
			t.Fatalf("m-runner start exited early: %v\nrunner output:\n%s", err, runnerLog.String())
		default:
		}
		if failed || time.Now().After(deadline) {
			entries, _ := store.Entries(t.Context(), created.ID)
			runs, _ := store.Runs(t.Context(), created.ID)
			t.Fatalf("ticket state = %s, want done\nentries: %+v\nruns: %+v\nrunner output:\n%s\ncontrol plane log:\n%s", ticket.State, entries, runs, runnerLog.String(), log.String())
		}
		time.Sleep(50 * time.Millisecond)
	}

	runs, err := store.Runs(t.Context(), created.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	record := runs[0]
	if record.Status != tickets.RunSucceeded || record.Runner != "runner-1" || record.Harness != protocol.StepsHarness {
		t.Fatalf("run = %+v", record)
	}
	var states []string
	for _, step := range record.Stages {
		states = append(states, step.Name+"="+step.State)
	}
	if got := strings.Join(states, " "); got != "checkout=succeeded implement=succeeded publish=succeeded merge-gate=succeeded merge=succeeded" {
		t.Errorf("steps = %s", got)
	}
	// The usage the fake claude printed reached the control plane through
	// m-runner agent-log, which the agent step runs.
	if record.Tokens == nil || *record.Tokens != 120 || record.Cost == nil || *record.Cost != 0.25 {
		t.Errorf("usage = tokens %v cost %v: m-runner agent-log did not report it", record.Tokens, record.Cost)
	}
	if prompt, err := os.ReadFile(filepath.Join(output, "prompt")); err != nil || !strings.Contains(string(prompt), "THE REQUEST") {
		t.Errorf("the agent never received the request: %v", err)
	}
	env, err := os.ReadFile(filepath.Join(output, "env"))
	if err != nil {
		t.Fatal(err)
	}
	// The step's PATH starts with the directory of the runner binary.
	var stepPath string
	for _, line := range strings.Split(string(env), "\n") {
		if value, ok := strings.CutPrefix(line, "PATH="); ok {
			stepPath = value
		}
	}
	if !strings.Contains(stepPath, filepath.Dir(runnerBinary)) {
		t.Errorf("the step's PATH %q lacks the m-runner directory %s (FR-009)", stepPath, filepath.Dir(runnerBinary))
	}
}
