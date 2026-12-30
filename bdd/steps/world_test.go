package steps

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/codedone-organization/m-factory/bdd/fixtures"
	"github.com/cucumber/godog"
)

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
	// signIns counts the people the scenario signed in, for their Gitea IDs.
	signIns int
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
		if got := w.detail().Job.State; got != state {
			w.t.Fatalf("state = %s, want %s", got, state)
		}
	})
	step(`задача приходит в состояние `+quoted, func(state string) { w.waitForState(state) })
	step(`у задачи нет прогонов`, func() { w.expectRuns(0) })
	step(`у задачи (\d+) прогона?`, func(count int) { w.expectRuns(count) })
	step(`итог задачи `+quoted, func(summary string) {
		runs := w.detail().Runs
		if len(runs) == 0 {
			w.t.Fatalf("the job has no runs, want one with summary %q", summary)
		}
		last := runs[len(runs)-1]
		if last.Report == nil || strings.TrimSpace(last.Report.Summary) != summary {
			w.t.Fatalf("last run report = %+v, want summary %q", last.Report, summary)
		}
	})
	step(`заголовок задачи `+quoted, func(title string) {
		if got := w.detail().Job.Title; got != title {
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
			Jobs []struct {
				ID string `json:"id"`
			} `json:"jobs"`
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
		if gate := w.detail().Job.Gate; gate == nil || gate.Message != message {
			w.t.Fatalf("gate = %+v, want message %q", gate, message)
		}
	})
	step(`gate задаёт вопрос `+quoted, func(question string) {
		gate := w.detail().Job.Gate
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
			job := w.detail().Job
			return job.State == stateWaiting && job.Gate != nil && len(job.Gate.Questions) == 0
		})
	})
	step(`шаг после gate не выполнялся`, func() {
		if _, err := os.Stat(filepath.Join(w.seen, "after-gate")); err == nil {
			w.t.Fatal("the step after the denied gate ran")
		}
	})
	step(`задача не отменена`, func() {
		if state := w.detail().Job.State; state == stateCancelled {
			w.t.Fatalf("state = %s", state)
		}
	})
	step(`задача отменена`, func() { w.waitForState(stateCancelled) })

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
	step(`я использую токен раннера`, func() { w.useToken("bdd-runner", "--runner") })
	step(`я использую токен оператора с областью `+quoted, func(scope string) { w.useToken("bdd-operator-"+scope, "--scope", scope) })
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
	language := ""
	if w.serverLanguageSet && w.serverLanguage != "" {
		language = w.serverLanguage
	}
	w.sys = startSystem(w.t, systemOptions{claude: fixtures.ClaudeScript, factory: w.installPipelines, serverLanguage: language})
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

// factoryFileName is the factory's main file in the factory directory.
const factoryFileName = "factory.yaml"

// setFactoryLanguage puts language: value at the top of factory.yaml.
func setFactoryLanguage(t *testing.T, directory, value string) {
	t.Helper()
	path := filepath.Join(directory, factoryFileName)
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	updated := regexp.MustCompile(`(?m)^language:.*\n`).ReplaceAllString(string(body), "")
	updated = strings.Replace(updated, "schema_version: \"1\"\n", "schema_version: \"1\"\nlanguage: "+value+"\n", 1)
	writeFile(t, path, updated, 0o600)
}

// loadConfig has m-factory check a config.yaml with the scenario's
// server.language, as the control plane loads it at start.
func (w *world) loadConfig() {
	path := filepath.Join(w.t.TempDir(), "config.yaml")
	writeFile(w.t, path, "server:\n  language: "+w.serverLanguage+"\n", 0o600)
	w.loadErr = commandError(runCommand(w.t, filepath.Dir(path), baseEnv(w.t, w.t.TempDir(), w.t.TempDir()), "m-factory", "factory", "validate", "--config", path))
}

// loadFactory has m-factory check the shipped factory with the scenario's
// language, as the control plane loads it at start.
func (w *world) loadFactory() {
	root := w.t.TempDir()
	env := baseEnv(w.t, w.t.TempDir(), w.t.TempDir())
	mustRun(w.t, root, env, "m-factory", "init", root)
	directory := filepath.Join(root, "factory")
	setFactoryLanguage(w.t, directory, w.factoryLanguage)
	w.loadErr = commandError(runCommand(w.t, root, env, "m-factory", "factory", "validate", directory))
}

// commandError is nil when a command succeeded, and its standard error
// otherwise.
func commandError(result commandResult) error {
	if result.code == 0 {
		return nil
	}
	return errors.New(result.stderr)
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
	request, err := http.NewRequestWithContext(w.t.Context(), method, w.sys.url+path, reader)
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

func (w *world) expectRuns(count int) {
	if runs := w.detail().Runs; len(runs) != count {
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
