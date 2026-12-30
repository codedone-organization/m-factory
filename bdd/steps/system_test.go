package steps

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/bdd/config"
	"github.com/codedone-organization/m-factory/testkit/fakeforge"
	"go.yaml.in/yaml/v3"
)

// Job states the steps wait for or compare with.
const (
	stateWaiting   = "waiting"
	stateCancelled = "cancelled"
)

// deadlineGrace is how long before the test binary's deadline a wait gives up,
// so the test fails with its own message rather than the binary's panic.
const deadlineGrace = 10 * time.Second

// stopTimeout is how long a stopped process may take to exit after SIGTERM.
const stopTimeout = 15 * time.Second

// system is one running M-Factory: a control plane and a local runner, as
// processes, on a fake Gitea that serves a real Git repository.
type system struct {
	// root is the configuration directory m-factory init made, and output the
	// directory the fake claude writes to.
	root, output string
	fake         *fakeforge.Forge
	// url is where the control plane listens, and token the scenario's
	// operator token.
	url, token string
	// cli is the environment m-factory commands run with.
	cli []string
}

// systemOptions changes what startSystem builds.
type systemOptions struct {
	// claude is the fake claude command, given the output directory.
	claude func(output string) string
	// factory adds files to the factory before the control plane starts.
	factory func(t *testing.T, directory string)
	// serverLanguage, when set, is config.yaml's server.language.
	serverLanguage string
}

// startSystem runs m-factory start and m-runner start for the scenario, and
// stops both when it ends.
func startSystem(t *testing.T, chosen systemOptions) *system {
	t.Helper()
	root, output, home, bin := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	if chosen.claude != nil {
		writeFile(t, filepath.Join(bin, "claude"), chosen.claude(output), 0o700)
	}
	// The control plane signs in as merger, the account in main's merge
	// allowlist; the runner as m-factory-bot, which may neither push to main
	// nor merge. Git requests need the runner's token.
	fake := fakeforge.StartKind(t, fakeforge.Gitea, "merger", "merger-token")
	fake.AddUser("m-factory-bot", "fixture-gitea")
	fake.SetRemote(newRemote(t))
	fake.RequireGitAuth()

	base := baseEnv(t, bin, home)
	oauth := []string{"GITEA_OAUTH_CLIENT_ID=bdd-client", "GITEA_OAUTH_CLIENT_SECRET=bdd-secret"}
	cli := append(append([]string{}, base...), oauth...)
	controlPlane := append(append([]string{}, cli...), "GITEA_TOKEN=merger-token")
	runner := append(append([]string{}, base...), "GITEA_TOKEN=fixture-gitea", "ANTHROPIC_API_KEY=fixture-anthropic", "OPENAI_API_KEY=fixture-openai")

	mustRun(t, root, cli, "m-factory", "init", root, "--gitea-url", fake.URL(), "--repo", "owner/repo", "--handle", "m-factory-bot")
	configPath := filepath.Join(root, "config.yaml")
	config.EditYAML(t, configPath, func(document *yaml.Node) {
		server := config.Mapping(document, "server")
		config.SetScalar(server, "listen", "127.0.0.1:0")
		// Gitea sign-in needs a public URL. Any loopback one does: the
		// control plane serves loopback hosts whatever the port, and the URL
		// only names the OAuth redirect, which the fake Gitea does not check.
		config.SetScalar(server, "public_url", "http://127.0.0.1")
		if chosen.serverLanguage != "" {
			config.SetScalar(server, "language", chosen.serverLanguage)
		}
		config.SetScalar(config.Mapping(config.Mapping(document, "auth"), "gitea"), "enabled", "true")
	})
	if chosen.factory != nil {
		chosen.factory(t, filepath.Join(root, "factory"))
	}
	token := firstLine(mustRun(t, root, cli, "m-factory", "--config", configPath, "token", "create", "bdd-operator"))

	s := &system{root: root, output: output, fake: fake, token: token, cli: cli}
	var processes []*process
	t.Cleanup(func() {
		// The runner first, so it does not report to a control plane that is
		// gone.
		for index := len(processes) - 1; index >= 0; index-- {
			processes[index].stop(t)
		}
		if t.Failed() {
			for _, running := range processes {
				t.Logf("last lines of %s:\n%s", running.log, logTail(running.log, 50))
			}
		}
	})
	plane := startProcess(t, root, controlPlane, filepath.Join(root, "control-plane.log"), "m-factory", "start", "--config", configPath)
	processes = append(processes, plane)
	s.url = waitForListening(t, plane)

	runnerPath := filepath.Join(root, "runner.yaml")
	config.EditYAML(t, runnerPath, func(document *yaml.Node) { config.SetScalar(document.Content[0], "control_plane", s.url) })
	processes = append(processes, startProcess(t, root, runner, filepath.Join(root, "runner.log"), "m-runner", "start", "--config", runnerPath))
	return s
}

// baseEnv is the environment every M-Factory process of a scenario starts
// from: the fake commands in bin and the binaries under test first on PATH,
// and a home of its own.
func baseEnv(t *testing.T, bin, home string) []string {
	t.Helper()
	env := []string{
		"PATH=" + bin + string(os.PathListSeparator) + binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"HOME=" + home,
	}
	if temporary := os.Getenv("TMPDIR"); temporary != "" {
		env = append(env, "TMPDIR="+temporary)
	}
	return env
}

// newRemote is a bare repository whose main holds one empty commit.
func newRemote(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	remote := filepath.Join(root, "origin.git")
	git(t, root, "init", "--quiet", "--bare", "--initial-branch=main", remote)
	seed := filepath.Join(root, "seed")
	git(t, root, "init", "--quiet", "--initial-branch=main", seed)
	git(t, seed, "commit", "--quiet", "--allow-empty", "-m", "init")
	git(t, seed, "push", "--quiet", remote, "main")
	return remote
}

func git(t *testing.T, directory string, args ...string) {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = directory
	command.Env = append(os.Environ(), "GIT_AUTHOR_NAME=F", "GIT_AUTHOR_EMAIL=f@example.test", "GIT_COMMITTER_NAME=F", "GIT_COMMITTER_EMAIL=f@example.test")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
}

func writeFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

// commandResult is how a command ended.
type commandResult struct {
	code           int
	stdout, stderr string
}

// runCommand runs one of the binaries under test to its end in directory.
func runCommand(t *testing.T, directory string, env []string, name string, args ...string) commandResult {
	t.Helper()
	command := exec.CommandContext(t.Context(), filepath.Join(binDir, name), args...)
	command.Dir, command.Env = directory, env
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()
	result := commandResult{stdout: stdout.String(), stderr: stderr.String()}
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		result.code = exit.ExitCode()
	case err != nil:
		t.Fatalf("%s %s: %v", name, strings.Join(args, " "), err)
	}
	return result
}

// mustRun runs a command that must succeed and returns its standard output.
func mustRun(t *testing.T, directory string, env []string, name string, args ...string) string {
	t.Helper()
	result := runCommand(t, directory, env, name, args...)
	if result.code != 0 {
		t.Fatalf("%s %s: exit %d\n%s%s", name, strings.Join(args, " "), result.code, result.stdout, result.stderr)
	}
	return result.stdout
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(text, "\n")
	return strings.TrimSpace(line)
}

// setPipeline adds or replaces a named pipeline inside factory/factory.yaml.
func setPipeline(t *testing.T, directory, name, pipelineYAML string) {
	t.Helper()
	path := filepath.Join(directory, factoryFileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc, item yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	if err := yaml.Unmarshal([]byte(pipelineYAML), &item); err != nil {
		t.Fatalf("parse pipeline %s: %v", name, err)
	}
	root := doc.Content[0]
	var pipelines *yaml.Node
	for i := 0; i < len(root.Content); i += 2 {
		if root.Content[i].Value == "pipelines" {
			pipelines = root.Content[i+1]
			break
		}
	}
	if pipelines == nil || pipelines.Kind != yaml.MappingNode {
		t.Fatalf("%s missing pipelines mapping", path)
	}
	replaced := false
	for i := 0; i < len(pipelines.Content); i += 2 {
		if pipelines.Content[i].Value == name {
			pipelines.Content[i+1] = item.Content[0]
			replaced = true
			break
		}
	}
	if !replaced {
		pipelines.Content = append(pipelines.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name},
			item.Content[0],
		)
	}
	updated, err := yaml.Marshal(&doc)
	if err != nil {
		t.Fatalf("encode %s: %v", path, err)
	}
	writeFile(t, path, string(updated), 0o600)
}

// process is a binary under test that runs until the scenario stops it. Its
// standard output and error go to the file log.
type process struct {
	command *exec.Cmd
	log     string
	done    chan struct{}
}

func startProcess(t *testing.T, directory string, env []string, log, name string, args ...string) *process {
	t.Helper()
	file, err := os.Create(log)
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command(filepath.Join(binDir, name), args...)
	command.Dir, command.Env = directory, env
	command.Stdout, command.Stderr = file, file
	if err := command.Start(); err != nil {
		_ = file.Close()
		t.Fatalf("start %s: %v", name, err)
	}
	running := &process{command: command, log: log, done: make(chan struct{})}
	go func() {
		_ = command.Wait()
		_ = file.Close()
		close(running.done)
	}()
	return running
}

func (p *process) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// stop asks the process to stop with SIGTERM and kills it when it does not
// exit in time. Its exit code does not matter: it was told to stop.
func (p *process) stop(t *testing.T) {
	t.Helper()
	if p.exited() {
		return
	}
	_ = p.command.Process.Signal(syscall.SIGTERM)
	wait := stopTimeout
	if deadline, ok := t.Deadline(); ok {
		wait = min(wait, max(time.Until(deadline)-deadlineGrace/2, time.Second))
	}
	select {
	case <-p.done:
	case <-time.After(wait):
		t.Errorf("%s did not stop %s after SIGTERM; killing it", p.command.Path, wait)
		_ = p.command.Process.Kill()
		<-p.done
	}
}

// listeningLine is the line m-factory start logs once it accepts requests.
var listeningLine = regexp.MustCompile(`control plane listening on (\S+)`)

// listenURL finds the control plane's URL in its log.
func listenURL(log string) (string, bool) {
	match := listeningLine.FindStringSubmatch(log)
	if match == nil {
		return "", false
	}
	return match[1], true
}

// waitForListening waits until the control plane logs where it listens, and
// fails at once if it exits first.
func waitForListening(t *testing.T, plane *process) string {
	t.Helper()
	deadline := waitDeadline(t)
	for {
		log, _ := os.ReadFile(plane.log)
		if url, ok := listenURL(string(log)); ok {
			return url
		}
		if plane.exited() {
			t.Fatalf("m-factory start exited before it listened:\n%s", log)
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for m-factory start to listen:\n%s", log)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// logTail is the last lines of a log file.
func logTail(path string, lines int) string {
	body, err := os.ReadFile(path)
	if err != nil {
		return err.Error()
	}
	all := strings.Split(strings.TrimRight(string(body), "\n"), "\n")
	return strings.Join(all[max(0, len(all)-lines):], "\n")
}

func (s *system) read(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(s.output, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// jobDetail is the part of GET /api/v1/tickets/{id} the steps check.
type jobDetail struct {
	Job struct {
		State string `json:"state"`
		Title string `json:"title"`
		Gate  *struct {
			Message   string `json:"message"`
			Questions []struct {
				Question string `json:"question"`
			} `json:"questions"`
		} `json:"gate"`
	} `json:"ticket"`
	Runs []struct {
		Status string `json:"status"`
		Report *struct {
			Summary string `json:"summary"`
		} `json:"report"`
	} `json:"runs"`
	raw []byte
}

// detail reads the scenario's job with the operator token, whoever the
// scenario signed in as, and leaves the scenario's last answer alone.
func (w *world) detail() jobDetail {
	w.t.Helper()
	if w.job == "" {
		w.t.Fatal("the scenario has no job yet")
	}
	request, err := http.NewRequestWithContext(w.t.Context(), http.MethodGet, w.sys.url+"/api/v1/tickets/"+w.job, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+w.sys.token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		w.t.Fatal(err)
	}
	defer response.Body.Close()
	var buffer bytes.Buffer
	if _, err := buffer.ReadFrom(response.Body); err != nil {
		w.t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK {
		w.t.Fatalf("GET job %s = %d: %s", w.job, response.StatusCode, buffer.Bytes())
	}
	var detail jobDetail
	if err := json.Unmarshal(buffer.Bytes(), &detail); err != nil {
		w.t.Fatalf("job %s: %v: %s", w.job, err, buffer.Bytes())
	}
	detail.raw = buffer.Bytes()
	return detail
}

// waitDeadline is when a wait gives up: just before the test binary must end,
// as go test -timeout sets it. A loaded machine runs the same steps slower, so
// a fixed wait fails runs that are still making progress.
func waitDeadline(t *testing.T) time.Time {
	t.Helper()
	if deadline, ok := t.Deadline(); ok {
		return deadline.Add(-deadlineGrace)
	}
	return time.Now().Add(10 * time.Minute)
}

// stateReached says whether a job in state has reached want. It returns an
// error when the job has ended in another final state, since it will not move
// again without a person.
func stateReached(state, want string) (bool, error) {
	if state == want {
		return true, nil
	}
	switch state {
	case "done", "failed", stateCancelled:
		return false, fmt.Errorf("job ended %s, want %s", state, want)
	}
	return false, nil
}

func eventually(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := waitDeadline(t)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitForState waits until the scenario's job is in the wanted state. It
// waits as long as the test binary may run, not a fixed time, and fails at
// once when the job ends in another final state.
func (w *world) waitForState(want string) {
	w.t.Helper()
	deadline := waitDeadline(w.t)
	for {
		detail := w.detail()
		reached, err := stateReached(detail.Job.State, want)
		if reached {
			return
		}
		if err != nil || time.Now().After(deadline) {
			w.t.Fatalf("state = %s, want %s\njob: %s", detail.Job.State, want, detail.raw)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
