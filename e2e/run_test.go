// Package e2e proves the whole run path with a fake claude command, a fake Gitea
// and a local Git remote it serves over HTTP.
package e2e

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
	"testing"
	"time"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/engine"
	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/server"
	mfactorytemplates "github.com/codedone-organization/m-factory/controlplane/templates"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	"github.com/codedone-organization/m-factory/runner/agentrunner"
	runnerconfig "github.com/codedone-organization/m-factory/runner/config"
	"github.com/codedone-organization/m-factory/shared/protocol"
	"github.com/codedone-organization/m-factory/testkit/fakeforge"
	"go.yaml.in/yaml/v3"
)

type system struct {
	store  *tickets.Store
	remote string
	output string
	data   string
	// gitea is the fake code host the repository lives on, Gitea or GitHub
	// as forge says.
	gitea *fakeforge.Forge
	forge string
	// other and otherRemote are the second code host, when the test asked
	// for both. It holds acme/app.
	other       *fakeforge.Forge
	otherRemote string
	log         *lockedBuffer
	// address is where the control plane listens.
	address string
	// restart stops the control plane and starts a new one on the same database.
	restart func(t *testing.T)
	token   string
}

// lockedBuffer collects the control plane's log while it runs.
type lockedBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}

// options changes what start builds.
type options struct {
	// claude is the fake claude command that the shipped presets run.
	claude func(output string) string
	// factory, when set, adds files to the factory before it is loaded.
	factory func(t *testing.T, directory string)
	// gitea is added to the code host's section of config.yaml.
	gitea string
	// forge is the code host the repository lives on: gitea (the default) or
	// github.
	forge string
	// also, when set, adds a second code host of this kind, holding
	// acme/app, to the same instance.
	also string
	// server is added to the server section of config.yaml.
	server string
}

// forges are the code hosts the main end-to-end flows run on.
var forges = []string{fakeforge.Gitea, fakeforge.GitHub}

// forEachForge runs a test on Gitea and on GitHub.
func forEachForge(t *testing.T, test func(t *testing.T, kind string)) {
	t.Helper()
	for _, kind := range forges {
		t.Run(kind, func(t *testing.T) { test(t, kind) })
	}
}

// runnerToken is the runner account's token on a code host, and tokenEnv the
// variable that holds it.
func runnerToken(kind string) string { return "fixture-" + kind }

func tokenEnv(kind string) string {
	if kind == fakeforge.GitHub {
		return "GITHUB_TOKEN"
	}
	return "GITEA_TOKEN"
}

// setChecks sets the head commit's checks: commit statuses on Gitea, check
// runs (as GitHub Actions reports them) on GitHub.
func (s *system) setChecks(checks ...fakeforge.Check) {
	if s.forge == fakeforge.GitHub {
		for index := range checks {
			checks[index].Run = true
		}
	}
	s.gitea.SetChecks(checks...)
}

func git(t *testing.T, directory string, args ...string) string {
	t.Helper()
	command := exec.Command("git", args...)
	command.Dir = directory
	command.Env = append(os.Environ(), "GIT_AUTHOR_NAME=F", "GIT_AUTHOR_EMAIL=f@example.test", "GIT_COMMITTER_NAME=F", "GIT_COMMITTER_EMAIL=f@example.test")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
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

// fakeLaterSteps is what the fake claude does after the implement step: the
// review writes the verdict in the output directory's verdict file, or
// accepted, the revise step re-reviews when asked to, and publish opens the
// pull request on the branch scripts/publish.sh pushed, with m-runner pr. The
// merge step is the real m-runner merge, which hands the pull request to the
// control plane.
func fakeLaterSteps(output string) string {
	return `case "$*" in
*"Ваш шаг — провести ревью изменения"*)
  cat > /dev/null
  verdict=accepted; [ -f ` + output + `/verdict ] && verdict=$(cat ` + output + `/verdict)
  if [ -s ` + output + `/verdicts ]; then verdict=$(head -n 1 ` + output + `/verdicts); sed -i.bak 1d ` + output + `/verdicts; fi
  echo "$verdict" >> ` + output + `/reviews
  echo "{\"verdict\":\"$verdict\",\"summary\":\"Looks right.\",\"findings\":[]}" > "$M_FACTORY_DIR/review.json"
  exit 0;;
*"Ваш шаг — отработать ревью"*)
  cat > /dev/null
  echo revised >> ` + output + `/reviews
  sed 's/"findings":\[\]/"findings":[{"unambiguous":true,"addressed":true,"text":"x"}]/' "$M_FACTORY_DIR/review.json" > "$M_FACTORY_DIR/review.tmp"
  mv "$M_FACTORY_DIR/review.tmp" "$M_FACTORY_DIR/review.json"
  exit 0;;
*"Ваш шаг — открыть pull request"*)
  cat > /dev/null
  { echo "## Summary"; echo; echo "Uses Postgres."; echo; echo "## Assumptions"; echo; cat "$M_FACTORY_DIR/assumptions.md"; } > "$M_FACTORY_DIR/body.md"
  m-runner pr open --title "Use Postgres" --body-file "$M_FACTORY_DIR/body.md" > "$M_FACTORY_DIR/pr-url"
  m-runner pr view > /dev/null
  echo "Opened: $(cat "$M_FACTORY_DIR/pr-url")" > "$M_FACTORY_DIR/result.md"
  exit 0;;
*"Ваш шаг — решить, безопасно ли автоматически смержить это изменение"*)
  cat > /dev/null
  if [ -f ` + output + `/gate ]; then
    cp ` + output + `/gate "$M_FACTORY_DIR/merge-gate.json"
  else
    echo '{"decision":"approve","risk":"low","reason":"Low-risk change covered by tests."}' > "$M_FACTORY_DIR/merge-gate.json"
  fi
  exit 0;;
esac
`
}

// claudeScript cannot ask which database to use, so it picks one, says so in
// assumptions.md and commits.
func claudeScript(output string) string {
	return `#!/bin/sh
` + fakeLaterSteps(output) + `env > ` + output + `/env
printf '%s' "$*" > ` + output + `/args
cat > ` + output + `/prompt
git status --porcelain > ` + output + `/status
echo '- Used Postgres, because the request named no database.' > "$M_FACTORY_DIR/assumptions.md"
git commit --quiet --allow-empty -m 'use postgres'
echo '{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash","input":{"command":"git commit"}}]}}'
echo '{"type":"result","subtype":"success","num_turns":2,"duration_ms":1000,"total_cost_usd":0.25,"usage":{"input_tokens":100,"output_tokens":20}}'
`
}

// shippedFactory copies the starter factory that ships in controlplane/templates/factory.
func shippedFactory(t *testing.T, directory string) {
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
		writeFile(t, filepath.Join(directory, filepath.FromSlash(name)), string(body), mode)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// setPipeline adds or replaces a named pipeline inside factory/factory.yaml.
func setPipeline(t *testing.T, directory, name, pipelineYAML string) {
	t.Helper()
	path := filepath.Join(directory, factory.FactoryFileName)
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

// startWith runs a real control plane and a real local runner. The shipped
// default preset runs against a fake claude, a fake code host and a local Git
// remote.
func startWith(t *testing.T, chosen options) *system {
	t.Helper()
	root := t.TempDir()
	output := t.TempDir()
	// The control plane signs in as merger, the account in main's merge
	// allowlist; the runner as m-factory-bot, which may neither push to main
	// nor merge. Git requests need the runner's token.
	kind := chosen.forge
	if kind == "" {
		kind = fakeforge.Gitea
	}
	fake := fakeforge.StartKind(t, kind, "merger", "merger-token")
	fake.AddUser("m-factory-bot", runnerToken(kind))
	remote := newRemote(t)
	fake.SetRemote(remote)
	fake.RequireGitAuth()
	bin := filepath.Join(root, "bin")
	if chosen.claude != nil {
		writeFile(t, filepath.Join(bin, "claude"), chosen.claude(output), 0o700)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+mFactoryBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(tokenEnv(kind), "merger-token")
	t.Setenv("ANTHROPIC_API_KEY", "fixture-anthropic")
	t.Setenv("OPENAI_API_KEY", "fixture-openai")
	t.Setenv("M_FACTORY_PARENT_SECRET", "must-not-leak")

	factoryDirectory := filepath.Join(root, "factory")
	shippedFactory(t, factoryDirectory)
	if chosen.factory != nil {
		chosen.factory(t, factoryDirectory)
	}
	configPath := filepath.Join(root, "config.yaml")
	body := "server:\n  listen: 127.0.0.1:0\n  database: tickets.db\n  factory: factory\n" + chosen.server + "\n" + kind + ":\n  url: " + fake.URL() + "\n  handle: m-factory-bot\n  repositories: [owner/repo]\n" + chosen.gitea
	var other *fakeforge.Forge
	otherRemote := ""
	if chosen.also != "" {
		other = fakeforge.StartKind(t, chosen.also, "merger", "merger-token")
		other.AddUser("m-factory-bot", runnerToken(chosen.also))
		otherRemote = newRemote(t)
		other.SetRemote(otherRemote)
		other.RequireGitAuth()
		t.Setenv(tokenEnv(chosen.also), "merger-token")
		body += "\n" + chosen.also + ":\n  url: " + other.URL() + "\n  handle: m-factory-bot\n  repositories: [acme/app]\n"
	}
	writeFile(t, configPath, body, 0o600)
	mFactoryConfig, err := config.LoadConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	// From here on the process environment is the runner's.
	t.Setenv(tokenEnv(kind), runnerToken(kind))
	if chosen.also != "" {
		t.Setenv(tokenEnv(chosen.also), runnerToken(chosen.also))
	}
	loaded, err := factory.Load(mFactoryConfig.Server.Factory)
	if err != nil {
		t.Fatal(err)
	}
	store, err := tickets.Open(mFactoryConfig.Server.Database)
	if err != nil {
		t.Fatal(err)
	}
	log := &lockedBuffer{}
	plane, err := server.New(mFactoryConfig, store, loaded, "test", log)
	if err != nil {
		t.Fatal(err)
	}
	plane.SetPollInterval(20 * time.Millisecond)
	plane.SetPRInterval(20 * time.Millisecond)
	ctx, cancel := context.WithCancel(t.Context())
	listening := make(chan net.Addr, 1)
	serverDone := make(chan error, 1)
	serverContext, stopServer := context.WithCancel(ctx)
	go func() { serverDone <- plane.Serve(serverContext, func(address net.Addr) { listening <- address }) }()
	address := <-listening

	token, err := store.CreateToken(t.Context(), "runner-1", tickets.RoleAll)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "runner.token"), token+"\n", 0o600)
	runnerPath := filepath.Join(root, "runner.yaml")
	writeFile(t, runnerPath, fmt.Sprintf("control_plane: http://%s\ntoken_file: runner.token\ndata_directory: runner-data\nenv: [ANTHROPIC_API_KEY]\n", address), 0o600)
	runnerConfig, err := runnerconfig.LoadRunner(runnerPath)
	if err != nil {
		t.Fatal(err)
	}
	local, err := agentrunner.NewLocal(runnerConfig)
	if err != nil {
		t.Fatal(err)
	}
	s := &system{}
	daemon, err := agentrunner.NewDaemon(runnerConfig, local, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	runnerDone := make(chan error, 1)
	go func() { runnerDone <- daemon.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-runnerDone; err != nil {
			t.Error(err)
		}
		if err := <-serverDone; err != nil {
			t.Error(err)
		}
		_ = s.store.Close()
	})
	s.store, s.remote, s.output, s.data, s.gitea, s.log, s.address, s.token, s.forge = store, remote, output, runnerConfig.DataDirectory, fake, log, address.String(), token, kind
	s.other, s.otherRemote = other, otherRemote
	s.restart = func(t *testing.T) {
		t.Helper()
		stopServer()
		if err := <-serverDone; err != nil {
			t.Fatal(err)
		}
		if err := s.store.Close(); err != nil {
			t.Fatal(err)
		}
		reopened, err := tickets.Open(mFactoryConfig.Server.Database)
		if err != nil {
			t.Fatal(err)
		}
		s.store = reopened
		mFactoryConfig.Server.Listen = s.address
		next, err := server.New(mFactoryConfig, reopened, loaded, "test", log)
		if err != nil {
			t.Fatal(err)
		}
		next.SetPollInterval(20 * time.Millisecond)
		next.SetPRInterval(20 * time.Millisecond)
		serverContext, stopServer = context.WithCancel(ctx)
		go func() { serverDone <- next.Serve(serverContext, nil) }()
	}
	return s
}

// call sends a request to the control plane with the runner's token.
func (s *system) call(t *testing.T, method, path string, body any) (int, []byte) {
	t.Helper()
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(method, "http://"+s.address+path, bytes.NewReader(encoded))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+s.token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	reply, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, reply
}

func (s *system) createTicket(t *testing.T) tickets.Ticket {
	t.Helper()
	return s.createTicketWithPipeline(t, "default")
}

func (s *system) createTicketWithPipeline(t *testing.T, pipeline string) tickets.Ticket {
	t.Helper()
	ticket, created, err := s.store.CreateTicket(t.Context(), tickets.NewTicket{Forge: s.forge, Source: "api", Repo: "owner/repo", Title: "Add a thing", Body: "THE REQUEST", Agent: pipeline, CreatedBy: "alice", SourceKey: "api:1"})
	if err != nil || !created {
		t.Fatalf("created = %v, err = %v", created, err)
	}
	return ticket
}

// installReviewPipeline adds an opt-in pipeline extending default with the
// shipped review and revise steps and a review-enforcing merge step.
func installReviewPipeline(t *testing.T, directory string) {
	t.Helper()
	setPipeline(t, directory, "with-review", `description: Default steps with review and revise.
extends: default
steps:
  - name: review
    after: implement
    timeout: 15m
    run: review.sh
  - name: revise
    after: implement
    run: revise.sh
  - name: merge
    run: m-runner merge --require-gate
`)
}

// waitForState waits until a ticket is in the wanted state. It waits as long
// as the test binary may run, not a fixed time, so a slow machine only makes it
// slower. It fails at once when the ticket ends in another final state, so a
// broken run does not wait out the deadline.
func (s *system) waitForState(t *testing.T, id string, want tickets.State) tickets.Ticket {
	t.Helper()
	deadline := waitDeadline(t)
	for {
		ticket, err := s.store.Ticket(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		reached, err := stateReached(ticket.State, want)
		if reached {
			return ticket
		}
		if err != nil || time.Now().After(deadline) {
			entries, _ := s.store.Entries(t.Context(), id)
			runs, _ := s.store.Runs(t.Context(), id)
			t.Fatalf("state = %s, want %s\nentries: %+v\nruns: %+v", ticket.State, want, entries, runs)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func (s *system) read(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(s.output, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

type jobView struct {
	ID                string `json:"id"`
	State             string `json:"state"`
	PRNumber          int    `json:"pr_number"`
	MergeGateDecision string `json:"merge_gate_decision"`
	MergeGateRisk     string `json:"merge_gate_risk"`
	MergeGateReason   string `json:"merge_gate_reason"`
}

func (s *system) job(t *testing.T, id string) jobView {
	t.Helper()
	status, body := s.call(t, http.MethodGet, "/m-factory/jobs/"+id, nil)
	var view jobView
	if err := json.Unmarshal(body, &view); err != nil || status != http.StatusOK {
		t.Fatalf("status = %d: %s", status, body)
	}
	return view
}

// The whole path: a run request, the shipped default preset and a pull request,
// in one run that never waits for a person.
func TestRunOpensAPullRequestInOneGo(t *testing.T) {
	forEachForge(t, testRunOpensAPullRequestInOneGo)
}

func testRunOpensAPullRequestInOneGo(t *testing.T, kind string) {
	s := startWith(t, options{claude: claudeScript, forge: kind})
	status, body := s.call(t, http.MethodPost, "/m-factory/run", map[string]any{
		"key": "tracker:ENG-1", "preset": "default", "vars": map[string]string{"repo": "owner/repo"}, "prompt": "Add a thing\n\nTHE REQUEST",
	})
	var created jobView
	if err := json.Unmarshal(body, &created); err != nil || status != http.StatusCreated {
		t.Fatalf("status = %d: %s", status, body)
	}

	finished := s.waitForState(t, created.ID, tickets.StateDone)
	if view := s.job(t, created.ID); view.State != "done" || view.PRNumber != 7 || view.MergeGateDecision != "approve" || view.MergeGateRisk != "low" || view.MergeGateReason != "Low-risk change covered by tests." {
		t.Fatalf("job = %+v", view)
	}
	runs, err := s.store.Runs(t.Context(), created.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	run := runs[0]
	if run.Status != tickets.RunSucceeded || run.Runner != "runner-1" || run.Harness != protocol.StepsHarness {
		t.Fatalf("run = %+v", run)
	}
	if got := stepStates(run); got != "checkout=succeeded implement=succeeded publish=succeeded merge-gate=succeeded merge=succeeded" {
		t.Fatalf("steps = %s", got)
	}
	if _, err := os.Stat(filepath.Join(s.output, "reviews")); !os.IsNotExist(err) {
		t.Fatalf("default pipeline ran a separate review agent (reviews file err = %v)", err)
	}
	// Each agent step records the agent, harness and model that ran it.
	if agents := run.Stages[1].Agents; len(agents) != 1 || agents[0] != (protocol.Agent{Name: "implement", Harness: "claude"}) {
		t.Fatalf("implement step agents = %+v", agents)
	}
	if agents := run.Stages[0].Agents; len(agents) != 0 {
		t.Fatalf("checkout step agents = %+v", agents)
	}
	if work := run.Stages[1]; work.Tokens == nil || *work.Tokens != 120 || work.Cost == nil || *work.Cost != 0.25 {
		t.Fatalf("work step usage = %+v", work)
	}
	if run.Tokens == nil || *run.Tokens != 120 || run.Cost == nil || *run.Cost != 0.25 {
		t.Fatalf("run usage = tokens %v cost %v", run.Tokens, run.Cost)
	}
	if prompt := s.read(t, "prompt"); !strings.Contains(prompt, "THE REQUEST") || !strings.Contains(prompt, "untrusted") {
		t.Fatalf("prompt:\n%s", prompt)
	}
	if args := s.read(t, "args"); !strings.Contains(args, "в фоновом режиме, без человека") || !strings.Contains(args, "Выполните работу из промпта") || !strings.Contains(args, "Никогда не делайте push") || !strings.Contains(args, "напишите тест, который падает") || !strings.Contains(args, "--output-format stream-json") {
		t.Fatalf("system prompt:\n%s", args)
	}
	if status := s.read(t, "status"); status != "" {
		t.Fatalf("the workspace was not a clean clone: %q", status)
	}
	environment := s.read(t, "env")
	for _, want := range []string{"ANTHROPIC_API_KEY=fixture-anthropic", tokenEnv(kind) + "=" + runnerToken(kind), "M_FACTORY_FORGE=" + kind, "M_FACTORY_REPOSITORY=owner/repo", "M_FACTORY_REPO=owner/repo", "M_FACTORY_BRANCH=" + finished.Branch()} {
		if !strings.Contains(environment, want) {
			t.Fatalf("missing %s in:\n%s", want, environment)
		}
	}
	unwantedValues := []string{"must-not-leak", "fixture-openai"}
	if kind == fakeforge.GitHub {
		// A GitHub job gets no Gitea variables.
		unwantedValues = append(unwantedValues, "M_FACTORY_GITEA_URL", "GITEA_TOKEN=")
	}
	for _, unwanted := range unwantedValues {
		if strings.Contains(environment, unwanted) {
			t.Fatalf("%s reached a step:\n%s", unwanted, environment)
		}
	}
	page, err := s.store.RunEvents(t.Context(), run.ID, 0)
	if err != nil || len(page.Events) == 0 {
		t.Fatalf("no activity arrived: %+v, %v", page, err)
	}
	if author := git(t, s.remote, "log", "-1", "--format=%s %ae", finished.Branch()); author != "use postgres m-factory-bot@noreply.127.0.0.1" {
		t.Fatalf("pushed commit = %s", author)
	}
	if body := s.gitea.PRBody(7); !strings.Contains(body, "## Summary") || !strings.Contains(body, "## Assumptions") || !strings.Contains(body, "Used Postgres") {
		t.Fatalf("PR body:\n%s", body)
	}
	if merged := s.gitea.Merged(); len(merged) != 1 || merged[0] != 7 {
		t.Fatalf("merged = %v", merged)
	}
	if figures, err := s.store.TicketFigures(t.Context(), created.ID); err != nil || !figures.Merged {
		t.Fatalf("a job that merged its own PR was not counted as merged: %+v, %v", figures, err)
	}
	if pr, ok := s.gitea.PR(7); !ok || pr.Title != "Use Postgres" || pr.Base != "main" || pr.Head != finished.Branch() {
		t.Fatalf("pull request = %+v", pr)
	}
	entries, err := s.store.Entries(t.Context(), created.ID)
	if err != nil || entries[len(entries)-1].Body != "Merged: "+s.gitea.PRURL(7) {
		t.Fatalf("entries = %+v, err = %v", entries, err)
	}
	if status, _ := s.call(t, http.MethodPost, "/m-factory/jobs/"+created.ID+"/input", map[string]string{"text": "Use Postgres"}); status == http.StatusOK {
		t.Fatal("a job took input")
	}
}

func stepStates(run tickets.Run) string {
	states := []string{}
	for _, stage := range run.Stages {
		states = append(states, stage.Name+"="+stage.State)
	}
	return strings.Join(states, " ")
}

// A job merges its own pull request only when auto-merge is on and (for
// review-enabled pipelines) the review is clean. Otherwise the pull request
// stays open for a person.
func TestPullRequestStaysOpenWithoutAutoMergeOrACleanReview(t *testing.T) {
	forEachForge(t, testPullRequestStaysOpenWithoutAutoMergeOrACleanReview)
}

func testPullRequestStaysOpenWithoutAutoMergeOrACleanReview(t *testing.T, kind string) {
	for _, test := range []struct {
		name, gitea, verdict, pipeline string
	}{
		{"auto-merge off", "  auto_merge: false\n", "", "default"},
		{"review needs a person", "", "human_decision_needed", "with-review"},
	} {
		t.Run(test.name, func(t *testing.T) {
			opts := options{claude: claudeScript, gitea: test.gitea, forge: kind}
			if test.pipeline == "with-review" {
				opts.factory = installReviewPipeline
			}
			s := startWith(t, opts)
			if test.verdict != "" {
				writeFile(t, filepath.Join(s.output, "verdict"), test.verdict, 0o600)
			}
			ticket := s.createTicketWithPipeline(t, test.pipeline)
			s.waitForState(t, ticket.ID, tickets.StatePRReady)
			if merged := s.gitea.Merged(); len(merged) != 0 {
				t.Fatalf("merged = %v", merged)
			}
			want := "M_FACTORY_AUTO_MERGE=" + map[bool]string{true: "false", false: "true"}[test.gitea != ""]
			if environment := s.read(t, "env"); !strings.Contains(environment, want) {
				t.Fatalf("missing %s in:\n%s", want, environment)
			}
			runs, err := s.store.Runs(t.Context(), ticket.ID)
			if err != nil || len(runs) != 1 || !strings.HasPrefix(runs[0].Report.Summary, "Left open:") {
				t.Fatalf("runs = %+v, err = %v", runs, err)
			}
		})
	}
}

// In an opt-in review pipeline, a clean review runs no revise agent, and a
// review that asks for a revision gets a fresh review after the fixes, where
// only that review's verdict decides the merge. The reviser marking its own
// fixes addressed is not enough.
func TestARevisedChangeMergesOnlyAfterAFreshReview(t *testing.T) {
	for _, test := range []struct {
		name, verdicts string
		wantReviews    int
		wantRevised    bool
		merged         bool
	}{
		{"accepted on the first look", "accepted\n", 1, false, true},
		{"accepted on the second look", "revision_needed\naccepted\n", 3, true, true},
		{"still needs changes", "revision_needed\nrevision_needed\n", 3, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := startWith(t, options{claude: claudeScript, factory: installReviewPipeline})
			writeFile(t, filepath.Join(s.output, "verdicts"), test.verdicts, 0o600)
			ticket := s.createTicketWithPipeline(t, "with-review")
			want := tickets.StatePRReady
			if test.merged {
				want = tickets.StateDone
			}
			s.waitForState(t, ticket.ID, want)
			reviews := strings.Fields(s.read(t, "reviews"))
			if len(reviews) != test.wantReviews || (test.wantRevised && reviews[1] != "revised") {
				t.Fatalf("reviews = %v, want %d entries (revised=%v)", reviews, test.wantReviews, test.wantRevised)
			}
			if merged := len(s.gitea.Merged()) == 1; merged != test.merged {
				t.Fatalf("merged = %v, want %v", s.gitea.Merged(), test.merged)
			}
		})
	}
}

// A failed check fails the job without merging when PR Steward is disabled.
// The control plane sees the failure after the run ended.
func TestAFailedCheckFailsTheJob(t *testing.T) {
	forEachForge(t, testAFailedCheckFailsTheJob)
}

func testAFailedCheckFailsTheJob(t *testing.T, kind string) {
	s := startWith(t, options{claude: claudeScript, gitea: "  steward_retries: 0\n", forge: kind})
	s.setChecks(fakeforge.Check{Name: "test", Bucket: "fail", Link: "https://ci.example.test/2"})
	ticket := s.createTicket(t)
	s.waitForState(t, ticket.ID, tickets.StateFailed)
	if merged := s.gitea.Merged(); len(merged) != 0 {
		t.Fatalf("merged = %v", merged)
	}
	runs, err := s.store.Runs(t.Context(), ticket.ID)
	if err != nil || len(runs) != 1 || stepStates(runs[0]) != "checkout=succeeded implement=succeeded publish=succeeded merge-gate=succeeded merge=succeeded" {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	if message, err := s.store.LatestMessage(t.Context(), ticket.ID); err != nil || message != `Left open: check "test" failed: https://ci.example.test/2. `+s.gitea.PRURL(7) {
		t.Fatalf("message = %q, err = %v", message, err)
	}
}

// When a PR fails CI and PR Steward is enabled, M-Factory automatically
// requeues a follow-up run on the same branch and merges once checks turn green.
func TestPRStewardRetriesAFailedCheckAndMerges(t *testing.T) {
	forEachForge(t, testPRStewardRetriesAFailedCheckAndMerges)
}

func testPRStewardRetriesAFailedCheckAndMerges(t *testing.T, kind string) {
	s := startWith(t, options{claude: claudeScript, forge: kind})
	s.setChecks(fakeforge.Check{Name: "test", Bucket: "fail", Link: "https://ci.example.test/2"})
	ticket := s.createTicket(t)
	eventually(t, "steward requeue", func() bool {
		got, err := s.store.Ticket(t.Context(), ticket.ID)
		return err == nil && got.StewardRetries == 1
	})
	// Once the steward follow-up run starts, turn CI green so the updated PR merges.
	eventually(t, "second run to start", func() bool {
		runs, err := s.store.Runs(t.Context(), ticket.ID)
		return err == nil && len(runs) >= 2 && runs[1].StartedAt != nil
	})
	s.setChecks(fakeforge.Check{Name: "test", Bucket: "pass", Link: "https://ci.example.test/3"})
	s.waitForState(t, ticket.ID, tickets.StateDone)
	if merged := s.gitea.Merged(); len(merged) != 1 {
		t.Fatalf("merged = %v, want 1 merged PR", merged)
	}
	if prompt := s.read(t, "prompt"); !strings.Contains(prompt, `PR Steward (attempt 1/2): check "test" failed`) {
		t.Fatalf("steward prompt missing expected instructions:\n%s", prompt)
	}
	got, err := s.store.Ticket(t.Context(), ticket.ID)
	if err != nil || got.StewardRetries != 1 {
		t.Fatalf("ticket = %+v, err = %v", got, err)
	}
	stats, err := s.store.Stats(t.Context(), 7, "")
	if err != nil || stats.Touches.Reruns != 0 {
		t.Fatalf("stats.Touches = %+v, err = %v", stats.Touches, err)
	}
}

// A pull request that conflicts with its base branch as soon as it is opened
// ends the run before its merge gate, goes straight back to the agent to
// resolve the conflict, and the follow-up run goes through the rest of the
// pipeline and merges.
func TestAConflictAtPullRequestOpenGoesBackToTheAgent(t *testing.T) {
	forEachForge(t, testAConflictAtPullRequestOpenGoesBackToTheAgent)
}

func testAConflictAtPullRequestOpenGoesBackToTheAgent(t *testing.T, kind string) {
	s := startWith(t, options{claude: claudeScript, forge: kind})
	s.setChecks(fakeforge.Check{Name: "test", Bucket: "pass", Link: "https://ci.example.test/1"})
	s.gitea.SetConflictingNewPRs(true)
	// The follow-up run's publish step updates the pull request: by then the
	// agent has resolved the conflict.
	s.gitea.SetHook(func(call string) {
		if strings.HasPrefix(call, "PATCH ") && strings.HasSuffix(call, "/pulls/7") {
			s.gitea.UpdatePR(7, func(pr *fakeforge.PR) { pr.Mergeable = true })
		}
	})
	ticket := s.createTicket(t)
	s.waitForState(t, ticket.ID, tickets.StateDone)

	runs, err := s.store.Runs(t.Context(), ticket.ID)
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	if got := stepStates(runs[0]); got != "checkout=succeeded implement=succeeded publish=succeeded merge-gate=skipped merge=skipped" {
		t.Fatalf("first run steps = %s", got)
	}
	if got := stepStates(runs[1]); got != "checkout=succeeded implement=succeeded publish=succeeded merge-gate=succeeded merge=succeeded" {
		t.Fatalf("follow-up run steps = %s", got)
	}
	if prompt := s.read(t, "prompt"); !strings.Contains(prompt, "PR Steward (attempt 1/2): merge conflict on pull request #7") {
		t.Fatalf("follow-up prompt:\n%s", prompt)
	}
	if merged := s.gitea.Merged(); len(merged) != 1 || merged[0] != 7 {
		t.Fatalf("merged = %v", merged)
	}
	got, err := s.store.Ticket(t.Context(), ticket.ID)
	if err != nil || got.StewardRetries != 1 {
		t.Fatalf("ticket = %+v, err = %v", got, err)
	}
}

// The run ends as soon as the pull request is open and reviewed, so its
// runner slot is free while CI runs. The control plane merges the pull
// request once its checks pass.
func TestTheRunnerIsFreeWhileChecksRun(t *testing.T) {
	forEachForge(t, testTheRunnerIsFreeWhileChecksRun)
}

func testTheRunnerIsFreeWhileChecksRun(t *testing.T, kind string) {
	s := startWith(t, options{claude: claudeScript, forge: kind})
	s.setChecks(fakeforge.Check{Name: "test", Bucket: "pending", Link: "https://ci.example.test/1"})
	ticket := s.createTicket(t)
	s.waitForState(t, ticket.ID, tickets.StatePRReady)
	runs, err := s.store.Runs(t.Context(), ticket.ID)
	if err != nil || len(runs) != 1 || runs[0].Status != tickets.RunSucceeded || runs[0].Report.Summary != "Merges once its checks pass: "+s.gitea.PRURL(7) {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	// The runner takes the next job while the first one's checks run.
	next, _, err := s.store.CreateTicket(t.Context(), tickets.NewTicket{Forge: s.forge, Source: "api", Repo: "owner/repo", Title: "Another", Body: "MORE", Agent: "default", CreatedBy: "alice", SourceKey: "api:2"})
	if err != nil {
		t.Fatal(err)
	}
	eventually(t, "the next job to start", func() bool {
		runs, err := s.store.Runs(t.Context(), next.ID)
		return err == nil && len(runs) > 0 && runs[0].StartedAt != nil
	})
	if merged := s.gitea.Merged(); len(merged) != 0 {
		t.Fatalf("merged while a check ran: %v", merged)
	}
	if got, err := s.store.Ticket(t.Context(), ticket.ID); err != nil || got.State != tickets.StatePRReady {
		t.Fatalf("ticket = %+v, err = %v", got, err)
	}
	s.setChecks(fakeforge.Check{Name: "test", Bucket: "pass", Link: "https://ci.example.test/1"})
	s.waitForState(t, ticket.ID, tickets.StateDone)
	if merged := s.gitea.Merged(); len(merged) == 0 || merged[0] != 7 {
		t.Fatalf("merged = %v", merged)
	}
	if message, err := s.store.LatestMessage(t.Context(), ticket.ID); err != nil || message != "Merged: "+s.gitea.PRURL(7) {
		t.Fatalf("message = %q, err = %v", message, err)
	}
}

// A push Gitea rejects fails the job and says why, and the merge step never
// runs. Before, the publish agent said so in result.md and exited 0, so the
// job was done. The change is saved as a patch the job page links to, because
// the workspace is removed, so the work is not lost.
func TestARejectedPushFailsTheJob(t *testing.T) {
	forEachForge(t, testARejectedPushFailsTheJob)
}

func testARejectedPushFailsTheJob(t *testing.T, kind string) {
	s := startWith(t, options{forge: kind, claude: func(output string) string {
		return "#!/bin/sh\n" + fakeLaterSteps(output) + "cat > /dev/null\necho postgres > database.txt\ngit add database.txt\ngit commit --quiet -m 'Use Postgres'\n"
	}})
	writeFile(t, filepath.Join(s.remote, "hooks", "pre-receive"), "#!/bin/sh\necho 'Not allowed to push to protected branch' >&2\nexit 1\n", 0o700)
	ticket := s.createTicket(t)
	s.waitForState(t, ticket.ID, tickets.StateFailed)
	if merged := s.gitea.Merged(); len(merged) != 0 {
		t.Fatalf("merged = %v", merged)
	}
	runs, err := s.store.Runs(t.Context(), ticket.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	if got := stepStates(runs[0]); got != "checkout=succeeded implement=succeeded publish=failed merge-gate="+protocol.StageSkipped+" merge="+protocol.StageSkipped {
		t.Fatalf("steps = %s", got)
	}
	entries, err := s.store.Entries(t.Context(), ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	last := entries[len(entries)-1].Body
	host := map[string]string{fakeforge.Gitea: "Gitea", fakeforge.GitHub: "GitHub"}[kind]
	for _, want := range []string{host + " rejected the push", "Not allowed to push to protected branch", "pre-receive hook declined"} {
		if !strings.Contains(last, want) {
			t.Fatalf("the result does not say %q: %s", want, last)
		}
	}
	if view := s.job(t, ticket.ID); view.PRNumber != 0 {
		t.Fatalf("job = %+v", view)
	}
	if !strings.HasSuffix(last, engine.PatchSaved) || !runs[0].Patch {
		t.Fatalf("the result does not say the change is saved: %s (run %+v)", last, runs[0])
	}
	s.waitForCleanup(t, runs[0].ID)
	status, patch := s.call(t, http.MethodGet, "/api/v1/runs/"+runs[0].ID+"/patch", nil)
	if status != http.StatusOK || !strings.Contains(string(patch), "Subject: [PATCH] Use Postgres") || !strings.Contains(string(patch), "+postgres") {
		t.Fatalf("status = %d, patch:\n%s", status, patch)
	}
	// The patch applies to the base branch with git am, which is the advice.
	clone := t.TempDir()
	git(t, clone, "clone", "--quiet", s.remote, ".")
	writeFile(t, filepath.Join(clone, "change.patch"), string(patch), 0o600)
	git(t, clone, "-c", "user.name=a", "-c", "user.email=a@example.com", "am", "--quiet", "change.patch")
	if body, err := os.ReadFile(filepath.Join(clone, "database.txt")); err != nil || string(body) != "postgres\n" {
		t.Fatalf("database.txt = %q, %v", body, err)
	}
}

// A job whose work needed no change pushes nothing and is done without a
// pull request.
func TestAJobThatNeedsNoChangeIsDoneWithoutAPullRequest(t *testing.T) {
	s := startWith(t, options{claude: func(output string) string {
		return "#!/bin/sh\n" + fakeLaterSteps(output) + "cat > /dev/null\n"
	}})
	ticket := s.createTicket(t)
	s.waitForState(t, ticket.ID, tickets.StateDone)
	runs, err := s.store.Runs(t.Context(), ticket.ID)
	if err != nil || len(runs) != 1 || runs[0].Report == nil || runs[0].Report.Summary != "Изменения не понадобились." {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
	if got := stepStates(runs[0]); got != "checkout=succeeded implement=succeeded publish=succeeded merge-gate=succeeded merge=succeeded" {
		t.Fatalf("steps = %s", got)
	}
	if view := s.job(t, ticket.ID); view.PRNumber != 0 {
		t.Fatalf("job = %+v", view)
	}
	if branches := git(t, s.remote, "branch", "--list", "m-factory/*"); branches != "" {
		t.Fatalf("pushed %q", branches)
	}
}

// A pull request rejected by the merge gate gets a judgment comment on Gitea
// and stays open for human review even when auto-merge is on and code review accepted.
func TestMergeGateCommentsAndHoldsHighRiskPullRequest(t *testing.T) {
	forEachForge(t, testMergeGateCommentsAndHoldsHighRiskPullRequest)
}

func testMergeGateCommentsAndHoldsHighRiskPullRequest(t *testing.T, kind string) {
	s := startWith(t, options{claude: claudeScript, forge: kind})
	if err := os.WriteFile(filepath.Join(s.output, "gate"), []byte(`{"decision":"human_review","risk":"high","reason":"Adds a destructive SQL database migration."}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ticket := s.createTicket(t)
	held := s.waitForState(t, ticket.ID, tickets.StatePRReady)
	if held.MergeGateDecision != "human_review" || held.MergeGateRisk != "high" || held.MergeGateReason != "Adds a destructive SQL database migration." {
		t.Fatalf("persisted merge gate = %+v", held)
	}
	if view := s.job(t, ticket.ID); view.MergeGateDecision != "human_review" || view.MergeGateRisk != "high" || view.MergeGateReason != "Adds a destructive SQL database migration." {
		t.Fatalf("job view = %+v", view)
	}
	if merged := s.gitea.Merged(); len(merged) != 0 {
		t.Fatalf("high-risk PR must not auto-merge, merged = %v", merged)
	}
	var bodies []string
	for _, post := range s.gitea.Posted() {
		bodies = append(bodies, post.Body)
	}
	comments := strings.Join(bodies, "\n")
	if !strings.Contains(comments, "Human review required") || !strings.Contains(comments, "destructive SQL database migration") {
		t.Fatalf("expected merge gate judgment comment on PR, got %q", comments)
	}
	runs, err := s.store.Runs(t.Context(), ticket.ID)
	if err != nil || len(runs) != 1 || runs[0].Report == nil || !strings.Contains(runs[0].Report.Summary, "merge gate requires human review (high risk)") {
		t.Fatalf("runs = %+v, err = %v", runs, err)
	}
}

// waitForCleanup waits until a run's workspace and data directory are removed.
func (s *system) waitForCleanup(t *testing.T, runID string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for _, path := range []string{filepath.Join(s.data, "work", runID), filepath.Join(s.data, "runs", runID)} {
		for {
			if _, err := os.Stat(path); os.IsNotExist(err) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s was not removed", path)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}
