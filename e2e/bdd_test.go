package e2e

// The BDD scenarios in features/*.feature run here with godog, against the
// same real control plane, local runner and fake code host as the other
// end-to-end tests. Each scenario is a subtest of its own, so steps get the
// scenario's *testing.T (temporary directories, environment, cleanup) and a
// failing step fails exactly that scenario.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/controlplane/config"
	"github.com/codedone-organization/m-factory/controlplane/factory"
	"github.com/codedone-organization/m-factory/controlplane/tickets"
	gherkin "github.com/cucumber/gherkin/go/v42"
	"github.com/cucumber/godog"
	messages "github.com/cucumber/messages/go/v34"
)

func TestFeatures(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("features", "*.feature"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no features: %v", err)
	}
	sort.Strings(paths)
	for _, path := range paths {
		t.Run(strings.TrimSuffix(filepath.Base(path), ".feature"), func(t *testing.T) {
			for _, scenario := range scenarioLines(t, path) {
				t.Run(scenario.name, func(t *testing.T) {
					runScenario(t, scenarioFile(t, path, scenario.drop), scenario.line)
				})
			}
		})
	}
}

// scenario is one runnable scenario of a feature file: a Scenario, or one
// Examples row of a Scenario Outline. line is the scenario's line, which godog
// filters on, and drop the other rows of an outline's examples, which the
// file it runs leaves out so that only this row runs.
type scenario struct {
	name string
	line int64
	drop map[int64]bool
}

func scenarioLines(t *testing.T, path string) []scenario {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	document, err := gherkin.ParseGherkinDocument(bytes.NewReader(body), (&messages.Incrementing{}).NewId)
	if err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	var found []scenario
	add := func(definition *messages.Scenario) {
		if len(definition.Examples) == 0 {
			found = append(found, scenario{definition.Name, definition.Location.Line, nil})
			return
		}
		var rows []*messages.TableRow
		for _, examples := range definition.Examples {
			rows = append(rows, examples.TableBody...)
		}
		for _, row := range rows {
			cells := make([]string, len(row.Cells))
			for index, cell := range row.Cells {
				cells[index] = cell.Value
			}
			drop := map[int64]bool{}
			for _, other := range rows {
				if other != row {
					drop[other.Location.Line] = true
				}
			}
			found = append(found, scenario{definition.Name + " [" + strings.Join(cells, "|") + "]", definition.Location.Line, drop})
		}
	}
	for _, child := range document.Feature.Children {
		if child.Scenario != nil {
			add(child.Scenario)
		}
		if child.Rule != nil {
			for _, ruleChild := range child.Rule.Children {
				if ruleChild.Scenario != nil {
					add(ruleChild.Scenario)
				}
			}
		}
	}
	return found
}

// scenarioFile is the feature file to run: path itself, or a copy without the
// lines in drop, which keeps every other line where it was.
func scenarioFile(t *testing.T, path string, drop map[int64]bool) string {
	t.Helper()
	if len(drop) == 0 {
		return path
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(body), "\n")
	for index := range lines {
		if drop[int64(index+1)] {
			lines[index] = ""
		}
	}
	copied := filepath.Join(t.TempDir(), filepath.Base(path))
	writeFile(t, copied, strings.Join(lines, "\n"), 0o600)
	return copied
}

// runScenario runs the one scenario at path:line in this goroutine, so a
// step's t.Fatal ends the scenario's subtest.
func runScenario(t *testing.T, path string, line int64) {
	location := fmt.Sprintf("%s:%d", path, line)
	world := &world{t: t}
	ran := 0
	var output bytes.Buffer
	suite := godog.TestSuite{
		Name: location,
		ScenarioInitializer: func(ctx *godog.ScenarioContext) {
			ctx.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
				ran++
				return ctx, nil
			})
			world.register(ctx)
		},
		Options: &godog.Options{
			Format:   "progress",
			Output:   &output,
			Paths:    []string{location},
			Strict:   true,
			NoColors: true,
		},
	}
	if status := suite.Run(); status != 0 {
		t.Fatalf("scenario %s failed (godog status %d):\n%s", location, status, output.String())
	}
	if ran != 1 {
		t.Fatalf("%s ran %d scenarios, want exactly 1", location, ran)
	}
}

// world is what one scenario knows: how to start the system, the system once
// started, the job it works on and the last answer it got.
type world struct {
	t *testing.T
	// serverLanguage and factoryLanguage are config.yaml's server.language
	// and factory.yaml's language; set says whether the scenario set them.
	serverLanguage, factoryLanguage       string
	serverLanguageSet, factoryLanguageSet bool
	seen                                  string
	sys                                   *system
	// job is the job the scenario works on, and firstJob the job before a
	// repeated request.
	job, firstJob string
	// auth is how requests sign in: a bearer token, a session cookie or none.
	bearer, cookie string
	anonymous      bool
	requests       int
	// answered is the job ID the last response named, if any; rerunStatus
	// and rerunID are the rerun request's answer.
	answered    string
	rerunStatus int
	rerunID     string
	status      int
	body        []byte
	loadErr     error
}

var quoted = `«([^»]*)»`

func (w *world) register(ctx *godog.ScenarioContext) {
	step := func(expression string, handler any) { ctx.Step("^"+expression+"$", handler) }

	step(`запущены control plane и раннер`, w.start)
	step(`server\.language в config\.yaml равен `+quoted, w.setServerLanguage)
	step(`language в factory\.yaml равен `+quoted, w.setFactoryLanguage)
	step(`control plane загружает конфигурацию`, w.loadConfig)
	step(`control plane загружает фабрику`, w.loadFactory)
	step(`загрузка отклонена с сообщением `+quoted, w.loadRejected)

	step(`я создаю задачу на пайплайне `+quoted+` без запуска`, func(pipeline string) { w.run(pipeline, "", "Добавить кнопку", true) })
	step(`я создаю задачу на пайплайне `+quoted+` без запуска с промптом `+quoted, func(pipeline, prompt string) { w.run(pipeline, "", prompt, true) })
	step(`я создаю и запускаю задачу на пайплайне `+quoted, func(pipeline string) { w.run(pipeline, "", "Добавить кнопку", false) })
	step(`я создаю и запускаю задачу на пайплайне `+quoted+` с ключом `+quoted, func(pipeline, key string) { w.run(pipeline, key, "Добавить кнопку", false) })
	step(`я ещё раз создаю и запускаю задачу на пайплайне `+quoted+` с ключом `+quoted, func(pipeline, key string) {
		w.firstJob = w.job
		w.run(pipeline, key, "Добавить кнопку", false)
	})
	step(`есть работающая задача на пайплайне `+quoted, func(pipeline string) {
		w.run(pipeline, "", "Добавить кнопку", false)
		w.stepStarted()
	})
	step(`я запускаю задачу`, func() { w.act(http.MethodPost, "/start", nil) })
	step(`я отменяю задачу`, func() { w.act(http.MethodPost, "/cancel", nil) })
	step(`я повторяю задачу`, func() {
		w.firstJob = w.job
		w.act(http.MethodPost, "/rerun", nil)
		w.rerunStatus, w.rerunID = w.status, w.answered
	})
	step(`я утверждаю gate`, func() { w.act(http.MethodPost, "/approve", nil) })
	step(`я отклоняю gate с причиной `+quoted, func(reason string) { w.act(http.MethodPost, "/deny", map[string]string{"reason": reason}) })
	step(`я меняю промпт задачи на `+quoted, func(prompt string) { w.act(http.MethodPatch, "", map[string]string{"prompt": prompt}) })
	step(`я отвечаю на вопрос `+quoted+`: `+quoted, func(id, answer string) {
		w.act(http.MethodPost, "/answer", map[string]any{"answers": []map[string]string{{"id": id, "answer": answer}}})
		w.expectStatus(http.StatusOK)
	})
	step(`шаг задачи начал выполняться`, w.stepStarted)

	step(`задача в состоянии `+quoted, func(state string) {
		if got := w.ticket().State; string(got) != state {
			w.t.Fatalf("state = %s, want %s", got, state)
		}
	})
	step(`задача приходит в состояние `+quoted, func(state string) { w.sys.waitForState(w.t, w.job, tickets.State(state)) })
	step(`у задачи нет прогонов`, func() { w.expectRuns(0) })
	step(`у задачи (\d+) прогона?`, func(count int) { w.expectRuns(count) })
	step(`итог задачи `+quoted, func(summary string) {
		runs := w.runs()
		last := runs[len(runs)-1]
		if last.Report == nil || strings.TrimSpace(last.Report.Summary) != summary {
			w.t.Fatalf("last run report = %+v, want summary %q", last.Report, summary)
		}
	})
	step(`заголовок задачи `+quoted, func(title string) {
		if got := w.ticket().Title; got != title {
			w.t.Fatalf("title = %q, want %q", got, title)
		}
	})
	step(`запрос выполнен успешно`, func() { w.expectStatus(http.StatusOK) })
	step(`запрос отклонён с кодом (\d+)`, w.expectStatus)
	step(`ответ имеет код (\d+)`, w.expectStatus)
	step(`второй запрос вернул ту же задачу`, func() {
		if w.status != http.StatusOK || w.answered != w.firstJob {
			w.t.Fatalf("the second request = %d with job %q, want 200 with the first job %s: %s", w.status, w.answered, w.firstJob, w.body)
		}
	})
	step(`всего задач (\d+)`, func(count int) {
		w.request(http.MethodGet, "/m-factory/jobs", nil)
		var list struct {
			Jobs []jobView `json:"jobs"`
		}
		if err := json.Unmarshal(w.body, &list); err != nil || w.status != http.StatusOK || len(list.Jobs) != count {
			w.t.Fatalf("jobs = %d %s, want %d jobs", w.status, w.body, count)
		}
	})
	step(`ID задачи не изменился`, func() {
		if w.rerunStatus != http.StatusOK || w.rerunID != w.firstJob {
			w.t.Fatalf("rerun = %d with job %q, want 200 with the same job %s", w.rerunStatus, w.rerunID, w.firstJob)
		}
	})
	step(`gate спрашивает `+quoted, func(message string) {
		if gate := w.ticket().Gate; gate == nil || gate.Message != message {
			w.t.Fatalf("gate = %+v, want message %q", gate, message)
		}
	})
	step(`gate задаёт вопрос `+quoted, func(question string) {
		gate := w.ticket().Gate
		if gate == nil || len(gate.Questions) != 1 || gate.Questions[0].Question != question {
			w.t.Fatalf("gate = %+v, want the question %q", gate, question)
		}
	})
	step(`шаг ответа получил в промпте `+quoted, func(text string) {
		path := filepath.Join(w.seen, "prompt-2.md")
		eventually(w.t, "the answer step to run again", func() bool {
			_, err := os.Stat(path)
			return err == nil
		})
		if prompt, _ := os.ReadFile(path); !strings.Contains(string(prompt), text) {
			w.t.Fatalf("the answer step's prompt has no %q:\n%s", text, prompt)
		}
	})
	step(`задача снова ждёт на gate без вопросов`, func() {
		eventually(w.t, "the job to wait at the gate again without questions", func() bool {
			ticket := w.ticket()
			return ticket.State == tickets.StateWaiting && ticket.Gate != nil && len(ticket.Gate.Questions) == 0
		})
	})
	step(`шаг после gate не выполнялся`, func() {
		if _, err := os.Stat(filepath.Join(w.seen, "after-gate")); err == nil {
			w.t.Fatal("the step after the denied gate ran")
		}
	})
	step(`задача не отменена`, func() {
		if state := w.ticket().State; state == tickets.StateCancelled {
			w.t.Fatalf("state = %s", state)
		}
	})
	step(`задача отменена`, func() { w.sys.waitForState(w.t, w.job, tickets.StateCancelled) })

	step(`я без входа запрашиваю состояние входа`, func() {
		w.anonymous = true
		w.request(http.MethodGet, "/api/v1/auth/status", nil)
	})
	step(`ответ называет язык интерфейса `+quoted, func(language string) {
		var status struct {
			Language string `json:"language"`
		}
		if err := json.Unmarshal(w.body, &status); err != nil || w.status != http.StatusOK || status.Language != language {
			w.t.Fatalf("auth/status = %d %s, want language %q", w.status, w.body, language)
		}
	})
	step(`шаг увидел M_FACTORY_LANGUAGE `+quoted, func(language string) {
		if got, _ := os.ReadFile(filepath.Join(w.seen, "language")); string(got) != language {
			w.t.Fatalf("M_FACTORY_LANGUAGE = %q, want %q", got, language)
		}
	})
	step(`системный промпт агента содержит `+quoted, func(text string) {
		if system := w.sys.read(w.t, "system"); !strings.Contains(system, text) {
			w.t.Fatalf("the agent's system prompt (--append-system-prompt) has no %q:\n%s", text, system)
		}
	})

	step(`я вошёл как (администратор|участник|наблюдатель)`, w.signInAs)
	step(`я не вошёл`, func() { w.anonymous, w.bearer, w.cookie = true, "", "" })
	step(`я использую токен раннера`, func() { w.useToken(tickets.RoleRunner, tickets.ScopeAll) })
	step(`я использую токен оператора с областью `+quoted, func(scope string) { w.useToken(tickets.RoleOperator, scope) })
	step(`я запрашиваю список задач`, func() { w.request(http.MethodGet, "/api/v1/tickets", nil) })
}

// pipelineNames are the factory's names of the pipelines the scenarios name
// in Russian; pipeline names are Latin.
var pipelineNames = map[string]string{
	"быстрый": "fast", "долгий": "long", "нестабильный": "flaky", "с gate": "gated",
	"с вопросами": "questions", "язык": "language", "агент": "agent",
}

// start runs the system once, with the scenario's languages and the test
// pipelines the steps name in Russian.
func (w *world) start() {
	if w.sys != nil {
		return
	}
	w.seen = w.t.TempDir()
	chosen := options{
		claude: func(output string) string {
			return "#!/bin/sh\nwhile [ $# -gt 0 ]; do\n  if [ \"$1\" = --append-system-prompt ]; then printf '%s' \"$2\" > " + output + "/system; fi\n  shift\ndone\ncat > /dev/null\n" +
				`echo '{"type":"result","subtype":"success","num_turns":1,"duration_ms":10,"total_cost_usd":0,"usage":{"input_tokens":1,"output_tokens":1}}'` + "\n"
		},
		factory: w.installPipelines,
	}
	if w.serverLanguageSet && w.serverLanguage != "" {
		chosen.server = "  language: " + w.serverLanguage + "\n"
	}
	w.sys = startWith(w.t, chosen)
	w.bearer = w.sys.token
}

func (w *world) setServerLanguage(value string) {
	w.serverLanguage, w.serverLanguageSet = value, true
}

func (w *world) setFactoryLanguage(value string) {
	w.factoryLanguage, w.factoryLanguageSet = value, true
}

// installPipelines adds the pipelines the scenarios name, and the factory's
// language when the scenario set one.
func (w *world) installPipelines(t *testing.T, directory string) {
	t.Helper()
	seen := w.seen
	pipelines := map[string]string{
		"fast": `description: One step that succeeds.
timeout: 1m
steps:
  - name: work
    run: echo Готово > "$M_FACTORY_DIR/result.md"
`,
		"long": fmt.Sprintf(`description: One step that runs until it is stopped.
timeout: 5m
steps:
  - name: work
    run: touch %[1]q/started && sleep 120
`, seen),
		"flaky": fmt.Sprintf(`description: Fails the first time, succeeds the next.
timeout: 1m
steps:
  - name: work
    run: |
      if [ ! -e %[1]q/failed-once ]; then touch %[1]q/failed-once; exit 1; fi
      echo Готово > "$M_FACTORY_DIR/result.md"
`, seen),
		"gated": fmt.Sprintf(`description: Waits for a person between two steps.
timeout: 1m
steps:
  - name: work
    run: echo draft > "$M_FACTORY_DIR/draft.md"
  - name: approve
    gate:
      message: Утвердить изменение?
      details: draft.md
  - name: finish
    run: touch %[1]q/after-gate && echo Утверждено > "$M_FACTORY_DIR/result.md"
`, seen),
		"questions": fmt.Sprintf(`description: A gate that asks a question once.
timeout: 1m
steps:
  - name: spec
    run: |
      n=$(( $(cat %[1]q/count 2>/dev/null || echo 0) + 1 ))
      echo "$n" > %[1]q/count
      cp "$M_FACTORY_DIR/prompt.md" %[1]q/prompt-$n.tmp && mv %[1]q/prompt-$n.tmp %[1]q/prompt-$n.md
      echo "Draft $n" > "$M_FACTORY_DIR/spec.md"
      if [ "$n" -eq 1 ]; then
        printf '[{"id":"Q-1","question":"Какой способ входа?","options":["SSO","Пароль"]}]' > "$M_FACTORY_DIR/questions.json"
      fi
  - name: approve
    gate:
      message: Утвердить спецификацию?
      details: spec.md
      questions: questions.json
      answer_step: spec
  - name: finish
    run: echo Готово > "$M_FACTORY_DIR/result.md"
`, seen),
		"language": fmt.Sprintf(`description: Writes down the factory's language.
timeout: 1m
steps:
  - name: work
    run: printf '%%s' "$M_FACTORY_LANGUAGE" > %[1]q/language
`, seen),
		"agent": `description: Runs one agent.
timeout: 1m
steps:
  - name: think
    agent: language-probe
`,
	}
	names := make([]string, 0, len(pipelines))
	for name := range pipelines {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		setPipeline(t, directory, name, pipelines[name])
	}
	writeFile(t, filepath.Join(directory, "agents", "language-probe.md"), "---\nharness: claude\n---\nОпишите, что нужно сделать.\n", 0o600)
	if w.factoryLanguageSet && w.factoryLanguage != "" {
		setFactoryLanguage(t, directory, w.factoryLanguage)
	}
}

// setFactoryLanguage puts language: value at the top of factory.yaml.
func setFactoryLanguage(t *testing.T, directory, value string) {
	t.Helper()
	path := filepath.Join(directory, factory.FactoryFileName)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	updated := regexp.MustCompile(`(?m)^language:.*\n`).ReplaceAllString(string(body), "")
	updated = strings.Replace(updated, "schema_version: \"1\"\n", "schema_version: \"1\"\nlanguage: "+value+"\n", 1)
	writeFile(t, path, updated, 0o600)
}

func (w *world) loadConfig() {
	path := filepath.Join(w.t.TempDir(), "config.yaml")
	writeFile(w.t, path, "server:\n  language: "+w.serverLanguage+"\n", 0o600)
	_, w.loadErr = config.LoadConfig(path)
}

func (w *world) loadFactory() {
	directory := filepath.Join(w.t.TempDir(), "factory")
	shippedFactory(w.t, directory)
	setFactoryLanguage(w.t, directory, w.factoryLanguage)
	_, w.loadErr = factory.Load(directory)
}

func (w *world) loadRejected(message string) {
	if w.loadErr == nil || !strings.Contains(w.loadErr.Error(), message) {
		w.t.Fatalf("load error = %v, want one containing %q", w.loadErr, message)
	}
}

// run asks the Run API for a job on pipeline; asNew leaves it new.
func (w *world) run(pipeline, key, prompt string, asNew bool) {
	w.start()
	name, ok := pipelineNames[pipeline]
	if !ok {
		w.t.Fatalf("no pipeline «%s» for scenarios", pipeline)
	}
	pipeline = name
	if key == "" {
		w.requests++
		key = fmt.Sprintf("bdd-%d", w.requests)
	}
	w.request(http.MethodPost, "/m-factory/run", map[string]any{
		"key": key, "pipeline": pipeline, "vars": map[string]string{"repo": "owner/repo"}, "prompt": prompt, "new": asNew,
	})
	var created struct {
		ID string `json:"id"`
	}
	if w.status == http.StatusOK || w.status == http.StatusCreated {
		if err := json.Unmarshal(w.body, &created); err != nil || created.ID == "" {
			w.t.Fatalf("run = %d %s", w.status, w.body)
		}
		w.job = created.ID
	}
}

// act sends a command for the scenario's job to the Run API.
func (w *world) act(method, action string, body any) {
	if w.job == "" {
		w.t.Fatal("the scenario has no job yet")
	}
	w.request(method, "/m-factory/jobs/"+w.job+action, body)
}

// request sends a request signed in as the scenario chose: the operator token
// by default, a person's session, another token or nobody.
func (w *world) request(method, path string, body any) {
	w.start()
	var reader *bytes.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			w.t.Fatal(err)
		}
		reader = bytes.NewReader(encoded)
	} else {
		reader = bytes.NewReader(nil)
	}
	request, err := http.NewRequestWithContext(w.t.Context(), method, "http://"+w.sys.address+path, reader)
	if err != nil {
		w.t.Fatal(err)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	switch {
	case w.anonymous:
	case w.cookie != "":
		request.AddCookie(&http.Cookie{Name: "m_factory_session", Value: w.cookie})
	case w.bearer != "":
		request.Header.Set("Authorization", "Bearer "+w.bearer)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		w.t.Fatal(err)
	}
	defer response.Body.Close()
	var buffer bytes.Buffer
	if _, err := buffer.ReadFrom(response.Body); err != nil {
		w.t.Fatal(err)
	}
	w.status, w.body = response.StatusCode, buffer.Bytes()
	var named struct {
		ID string `json:"id"`
	}
	w.answered = ""
	if json.Unmarshal(w.body, &named) == nil {
		w.answered = named.ID
	}
}

func (w *world) expectStatus(want int) {
	if w.status != want {
		w.t.Fatalf("status = %d, want %d: %s", w.status, want, w.body)
	}
}

func (w *world) ticket() tickets.Ticket {
	ticket, err := w.sys.store.Ticket(w.t.Context(), w.job)
	if err != nil {
		w.t.Fatal(err)
	}
	return ticket
}

func (w *world) runs() []tickets.Run {
	runs, err := w.sys.store.Runs(w.t.Context(), w.job)
	if err != nil {
		w.t.Fatal(err)
	}
	return runs
}

func (w *world) expectRuns(count int) {
	if runs := w.runs(); len(runs) != count {
		w.t.Fatalf("%d runs, want %d: %+v", len(runs), count, runs)
	}
}

// stepStarted waits until the long step is running on the runner.
func (w *world) stepStarted() {
	eventually(w.t, "the step to start", func() bool {
		_, err := os.Stat(filepath.Join(w.seen, "started"))
		return err == nil
	})
}

// signInAs gives the scenario a browser session of a person with the role,
// invited and signed in the way Gitea OAuth signs people in.
func (w *world) signInAs(name string) {
	w.start()
	role := map[string]string{"администратор": tickets.UserRoleAdmin, "участник": tickets.UserRoleMember, "наблюдатель": tickets.UserRoleViewer}[name]
	ctx := w.t.Context()
	login := "user-" + role
	invite, _, err := w.sys.store.CreateInvite(ctx, role, login, "", "bdd")
	if err != nil {
		w.t.Fatal(err)
	}
	result, err := w.sys.store.ResolveGiteaLogin(ctx, tickets.GiteaProfile{ID: strconv.Itoa(len(login)) + role, Login: login}, "", invite.ID)
	if err != nil {
		w.t.Fatal(err)
	}
	secret, _, err := w.sys.store.CreateUserSession(ctx, result.User.ID, "bdd", "127.0.0.1")
	if err != nil {
		w.t.Fatal(err)
	}
	w.cookie, w.bearer, w.anonymous = secret, "", false
}

func (w *world) useToken(role, scope string) {
	w.start()
	var token string
	var err error
	if role == tickets.RoleRunner {
		token, err = w.sys.store.CreateToken(w.t.Context(), "bdd-runner", role)
	} else {
		token, err = w.sys.store.CreateScopedToken(w.t.Context(), "bdd-operator-"+scope, role, scope)
	}
	if err != nil {
		w.t.Fatal(err)
	}
	w.bearer, w.cookie, w.anonymous = token, "", false
}
