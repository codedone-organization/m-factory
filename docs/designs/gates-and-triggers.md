# Инженерная спецификация: gates, входные параметры пресетов и триггеры

* **Автор:** M-Factory
* **Статус:** Implemented
* **Дата:** 2026-11-27
* **Issues:** ENG-247 (срезы: с ENG-248 по ENG-255)
* **Базовая версия:** M-Factory `main` (`92d88c84`, включая метки раннеров/`runs_on` из ENG-242 и checkpoints рабочей копии/`RerunFromStep` из ENG-243)

--------------------------------------------------------------------------------

<a id="summary"></a>
## Кратко

Эта спецификация добавляет к пресетам M-Factory три связанные возможности и при этом сохраняет линейную модель шагов M-Factory:

1. **Входные параметры пресета (`inputs`):** именованные строковые параметры с валидацией, которые объявляются в пресете (помимо `repo`) и доступны как `M_FACTORY_INPUT_<NAME>` во всех точках входа: Run API, форма «Новая задача», автоматизации из файлов и из БД, MCP и триггеры.
2. **Gates (шлюзы утверждения) с участием человека (шаги `gate`):** шаг, который сохраняет снимок состояния рабочей копии через существующий в M-Factory механизм checkpoint (снимок состояния), освобождает слот раннера, ставит задачу на паузу в состоянии `waiting` и после утверждения продолжает работу с шага, следующего за gate (или отменяет задачу при отклонении/истечении времени).
3. **Триггеры связанных задач (шаги `trigger` и `on_merge`):** запуск последующих пресетов как связанных дочерних задач — либо из шага, либо автоматически, когда pull request задачи смержен (с передачей `M_FACTORY_MERGE_SHA`).

| Что добавляется | Что делает | На чём основано (сегодня в `main`) |
| --- | --- | --- |
| `inputs` | Именованные переменные, которые пресет объявляет помимо `repo` | Заменяет единственный `repoVar` в `controlplane/sources/run.go` |
| Шаг `gate` | Сохраняет checkpoint рабочей копии, освобождает раннер и ждёт утверждения/отклонения/истечения времени | `runner/runner/checkpoint.go`, `protocol.Checkpoint`, `run_checkpoints`, `Store.RerunFromStep` (ENG-243) |
| Размещение в `extends` | Необязательные `before:` / `after:` у новых шагов в дочерних пресетах | `resolvePresets` в `controlplane/factory/factory.go` |
| Шаг `trigger` | Записывает запуски последующих пресетов, которые control plane выполняет при завершении или паузе прогона | `sources.Intake` в control plane + выбор хоста через `runs_on` (ENG-242) |
| `on_merge` | Запускает один или несколько последующих пресетов, когда pull request этой задачи смержен | Отслеживание merge в control plane (`controlplane/engine/pulls.go`) + `ghclient` |

<a id="goals--non-goals"></a>
## Цели и не-цели

<a id="goals"></a>
### Цели

* Дать человеку возможность утвердить или отклонить работу в любом месте пресета (утверждение спецификации до реализации, проверка на staging перед production), не занимая слот раннера.
* Чисто изолировать учётные данные между этапами, связывая пресеты с разными метками `runs_on` (уже выпущено в ENG-242).
* Одинаково работать на **локальных раннерах, раннерах Docker и Kubernetes** (изолированным контейнерам/подам никогда не нужен входящий сетевой доступ или доступ к control plane (управляющему серверу) посреди прогона).
* Поддерживать и **SQLite**, и **PostgreSQL** (`schema_migrations` v5–v7) и фоновые циклы с выбором лидера (`leader_leases`).
* Не менять ни один существующий пресет (`default`) и быстрый старт без настройки.

<a id="non-goals"></a>
### Не-цели

* Никаких циклов, ветвлений, параллельных шагов или синтаксиса DAG. Пресет остаётся простым списком шагов.
* Никаких вопросов и ответов с агентом посреди шага. Gate стоит между шагами.
* Пресеты не переименовываются в пайплайны.
* Поставляемый пресет `default` не меняется.
* В v1 нет отдельного OAuth-приложения Slack и почтовой рассылки через SMTP (`notify.webhook` уже отправляет payload, совместимый со Slack).

--------------------------------------------------------------------------------

<a id="1-preset-inputs"></a>
## 1. Входные параметры пресета

Сейчас `vars.repo` — единственная переменная, которую принимает `POST /m-factory/run`, а `repoVar` в `controlplane/sources/run.go` отклоняет все остальные.

<a id="yaml-syntax"></a>
### Синтаксис YAML

```yaml
# factory/presets/deploy.yaml
description: Deploy the merged main branch to staging, then to production after approval.
runs_on: [deploy]
inputs:
  environment:
    description: Where to deploy first
    default: staging
  release_tag:
    description: Optional release tag to stamp
```

<a id="validation--runtime-rules"></a>
### Правила валидации и выполнения

* **Имена входных параметров:** должны соответствовать `^[a-z][a-z0-9_]*$` (строчные буквы, начинаются с буквы; это исключает коллизии регистра при переводе в верхний регистр). Имя `repo` зарезервировано и запрещено в `inputs:`.
* **Обязательные и необязательные:** входной параметр без `default` (или с пустым `default`, если он не задан явно через `*string`) обязателен. Если не передан обязательный параметр или передано необъявленное имя, возвращается `400 Bad Request`.
* **Значения:** строки UTF-8, не более `1024` байт (`1 KiB`), без байтов NUL (`\x00`).
* **`repo` остаётся обязательным:** каждая задача по-прежнему направлена на подключённый репозиторий через `vars.repo`.
* **Переменные окружения:** каждый объявленный входной параметр передаётся в каждый шаг как `M_FACTORY_INPUT_<UPPER(NAME)>` (например, `M_FACTORY_INPUT_ENVIRONMENT`). Отдельный префикс никогда не пересекается со встроенными переменными `M_FACTORY_*` (`M_FACTORY_REPO`, `M_FACTORY_JOB_ID`, `M_FACTORY_AUTO_MERGE` и т. д.).
* **Наследование (`extends`):** дочерние пресеты наследуют `inputs:` родителя и могут добавлять новые входные параметры или переопределять `description`/`default` унаследованного параметра.
* **Неинтерактивные точки входа:** `Factory.Validate` и `linearPoller` отклоняют любой пресет, настроенный как `server.default_preset` или `linear.preset`, если он объявляет обязательный входной параметр (без значения по умолчанию), потому что приём issue из GitHub (`POST /api/v1/tickets`) и назначения в Linear не могут передать собственные `vars`.
* **Автоматизации (из файлов и из БД/UI) и MCP:**
  * Автоматизации из файлов (`factory/automations/*.md`) принимают необязательную YAML-карту `vars:` во front matter; она проверяется при загрузке по пресету автоматизации.
  * Автоматизации из БД/UI (`controlplane/tickets/automations.go`, `POST/PUT /api/v1/automations`, `POST /api/v1/automations/{name}/run` и `automations-view.jsx`) сохраняют и проверяют `vars` (JSON-столбец в `automations`) и поддерживают переопределение `vars` для отдельного прогона.
  * MCP `run_job` (`controlplane/server/mcp_http.go`) получает необязательный объект `vars` (`map[string]string`) для пользовательских задач.
  * Страница **Новая задача** (`new-job-page.jsx`) показывает по одному полю на каждый входной параметр выбранного пресета (заполненному значением по умолчанию, обязательные параметры помечены) и отправляет их в `vars` в `POST /m-factory/run`.
  * Страница задачи показывает непустые входные параметры в сведениях о задаче.

--------------------------------------------------------------------------------

<a id="2-step-positioning-in-extends"></a>
## 2. Размещение шагов в `extends`

Сейчас `resolvePresets` в `controlplane/factory/factory.go` переопределяет шаги с совпадающими именами на их месте, а новые шаги добавляет в конец. Чтобы пресеты вроде `feature` могли вставить `spec` и `approve-spec` между `checkout` и `implement`, не дублируя `default`:

```yaml
extends: default
steps:
  - name: spec
    before: implement
    agent: spec
  - name: approve-spec
    before: implement
    gate:
      message: Build this spec?
      details: spec.md
      timeout: 72h
```

* Новые шаги в дочернем пресете с `extends` могут указать либо `before: <step>`, либо `after: <step>` (одно исключает другое).
* Ошибкой загрузки считается: `before`/`after` в пресете без `extends`, у шага, имя которого уже есть в базовом пресете, или ссылка на неизвестное имя шага.
* Шаги вставляются в порядке объявления, поэтому два подряд идущих шага с `before: implement` (`spec`, затем `approve-spec`) встают по порядку прямо перед `implement`.

--------------------------------------------------------------------------------

<a id="3-gate-steps"></a>
## 3. Шаги gate

<a id="yaml-syntax-1"></a>
### Синтаксис YAML

Краткая форма:

```yaml
- name: approve-production
  gate: Promote to production?
```

Форма в виде карты:

```yaml
- name: approve-production
  gate:
    message: Promote to production?
    timeout: 24h
    details: smoke-test.md
```

* `gate` нельзя сочетать с `run`, `agent` и `trigger`.
* `message` обязателен (непустая строка, пробелы по краям обрезаются, не более 1 KiB).
* `timeout` необязателен (положительная длительность в формате Go, например `24h`, `72h`). Если он не указан у ручной задачи, задачи из API или из Linear, задача ждёт, пока не будет принято решение или пока её не отменят.
* `details` необязателен. Это должно быть одно безопасное имя файла, соответствующее `^[A-Za-z0-9][A-Za-z0-9_.-]*$` (без `/`, без `..`, без символических ссылок), внутри `$M_FACTORY_DIR`. Читается не более `64 KiB` (`maxControlFile`).
* `extends` обращается с gate как с любым другим шагом: дочерний пресет может добавить gate по имени или переопределить `message`, `timeout` или `details` унаследованного gate.

<a id="load-time-placement-rules"></a>
### Правила размещения при загрузке

Проверяются при загрузке и перезагрузке фабрики (и после разрешения `extends`):

* Gate не может быть **первым** шагом.
* Gate не может быть **последним** шагом (после него нечего решать).
* Если в пресете есть шаг `checkout`, каждый gate должен стоять **после** `checkout` (в соответствии с `canCheckpointStep` в `runner/runner/checkpoint.go`).
* `stepsFitInAToken` (`controlplane/server/server.go`) пропускает шаги `gate` и `trigger`, чтобы тайм-аут gate в `24h`/`72h` никогда не срабатывал на проверке часового токена GitHub App.

<a id="how-a-gate-pauses-and-resumes"></a>
### Как gate ставит задачу на паузу и возобновляет её

Используется инфраструктура checkpoint в M-Factory (`runner/runner/checkpoint.go`, `protocol.Checkpoint`, `run_checkpoints`):

1. **Раннер доходит до gate:** когда `RunSteps` доходит до шага `gate`:
   * Если настроен `details`, читается `$M_FACTORY_DIR/<details>` (с проверками: обычный файл, `Lstat`, не более `64 KiB`). Если файла нет, текст `details` пуст; если файл нечитаем, слишком велик или не является обычным файлом, прогон завершается ошибкой.
   * Через `captureCheckpoint` сохраняется checkpoint. В нём записываются неизменяемый разрешённый `BaseSHA` (точный SHA коммита, в который разрешился `BaseRef`, или `HeadSHA`, если `Patch` пуст) вместе с `BaseRef`, коммиты поверх `BaseSHA`, незакоммиченный diff `Worktree`, `protocol.CheckpointControlFiles` **и** файл `details` (если он есть).
   * В отличие от checkpoint при ошибке (которые молча отбрасывают слишком большие данные), если checkpoint gate превышает `protocol.MaxPatchBytes` (4 MiB) или снимок git не удаётся в рабочем дереве git, **прогон сразу завершается ошибкой** с явным сообщением, а не ждёт на checkpoint, из которого нельзя продолжить.
   * Этап gate помечается состоянием `waiting` (новое `protocol.StageWaiting = "waiting"`), последующие этапы остаются `skipped`, и раннер сообщает `Completion{State: tickets.RunWaiting, GateStep: step.Name, GateDetails: detailsText, Checkpoint: cp, ...}` (плюс все `Triggers`, записанные до gate).
2. **Control plane ставит задачу на стоянку:**
   * Сохраняет checkpoint в `run_checkpoints`, сохраняет метаданные gate (`gate_step`, `gate_message`, `gate_details`, `gate_waiting_since`, `gate_timeout_at`) и переводит тикет в `waiting`.
   * Слот раннера сразу освобождается, а рабочая копия удаляется, как после любого прогона.
   * Отправляет уведомление `notify.webhook` (с `gate.message` и URL задачи — **никогда** с `gate.details`; так сохраняется контракт приватности `notify.go`, который запрещает утечку вывода агента/скрипта).
3. **При утверждении:**
   * Проверяет, что тикет в состоянии `waiting` (иначе `409 Conflict`), и ищет `ticket.GateStep` в текущем пресете, чтобы найти следующий шаг (если пресет или шаг gate удалили при перезагрузке, возвращается понятная ошибка или задача завершается ошибкой).
   * Записывает в тикет и в хронологию, кто утвердил, когда и с какой причиной, если она указана (`EntryComment` / вмешательство человека, чтобы `TurnsSinceHuman` сбрасывался и `maxAttempts` никогда не срабатывал в пресетах с несколькими gate).
   * Атомарно устанавливает `state = working`, `resume_from_step = nextStep`, `resume_checkpoint_run = checkpointRunID` и очищает поля активного ожидания gate (история решений сохраняется).
   * Любой подключённый раннер, подходящий под `runs_on` пресета и его harness (среду запуска агента), забирает возобновлённый прогон, выполняет `checkout`, восстанавливает checkpoint на закреплённый `BaseSHA` (получая `BaseSHA` из `origin`, если его нет в shallow-клоне; откат на `BaseRef` только для старых checkpoint без `BaseSHA`; восстанавливаются `protocol.CheckpointControlFiles` и любой проверенный файл из одного сегмента пути, который есть в `checkpoint.ControlFiles`) и выполняет шаги начиная с `nextStep`. Это гарантирует, что продвижение `main`, пока gate ждёт, никогда незаметно не подменит утверждаемый код.
4. **При отклонении, истечении времени или отмене:**
   * Переводит `waiting -> cancelled`, не ставит прогон в очередь, очищает ожидание и записывает:
     * Отклонение: `"Denied by <actor>: <reason>"` (или `"Denied by <actor>."`, если причины нет)
     * Истечение времени: `"Gate timed out after <duration>."`
     * Отмена: `"Cancelled by <actor>"`
   * Завершение в состоянии `cancelled` не влияет на долю успешных прогонов на Обзоре (`succeeded / (succeeded + failed)`).

<a id="job-states--rules"></a>
### Состояния задачи и правила

```mermaid
stateDiagram-v2
    [*] --> working
    working --> waiting: runner reaches gate
    waiting --> working: approve (resumes from next step)
    waiting --> cancelled: deny / timeout / cancel
    working --> pr_ready: PR opened
    working --> done: finished
    working --> failed: step failed / checkpoint too large
    working --> cancelled: cancel
```

* **Автоматизации и gates:** задача, запущенная автоматизацией (`ticket.Automation()`), **может** ждать на gate, если у gate задан `timeout:` (поэтому `deploy` по расписанию с `timeout: 24h` безопасно работает и не задерживает расписание бесконечно). Если задача автоматизации доходит до gate **без `timeout:`**, control plane сразу завершает задачу ошибкой с сообщением `"Gate %q has no timeout and cannot pause an automated job."`
* **Проверка тайм-аутов:** выполняется внутри `Engine.Tick` (уже защищён `leader_leases`). Любой тикет в `waiting` с `gate_timeout_at <= now` атомарно переходит в `cancelled`.
* **Бюджет времени выполнения:** тайм-аут задачи учитывает только время выполнения. При переходе в `waiting` control plane вычитает длительность прогона из бюджета тайм-аута задачи и сохраняет `remaining_timeout_ms`; возобновлённый прогон получает `remaining_timeout_ms` (если бюджет исчерпан, задача завершается ошибкой, а не запускает прогон длиной 0 мс).
* **Затраченное время и стоимость:** `Store.TicketFigures` уже суммирует `ended_at - started_at` по прогонам и не учитывает время ожидания; страница задачи показывает общее затраченное время и расходы рядом с данными по каждой попытке.
* **Ограничения по состоянию:**
  * `Cancel` допускается в `working`, `waiting` и `pr_ready`.
  * `Rerun`, `RerunFromStep` и `Reply` возвращают `409 Conflict` (`ErrStillWorking`), пока задача в `waiting`.
* **Поведение Linear / трекера в состоянии `waiting` (`controlplane/sources/tracker.go`):**
  * Ответы в issue Linear, пока `ticket.State == StateWaiting`, откладываются (так же, как при `StateWorking`), чтобы комментарии не сбрасывали gate.
  * Снятие назначения или перевод issue из In Progress при `StateWaiting` отменяет задачу.
  * Когда gate ставит задачу на паузу, `syncJob` публикует один комментарий в issue Linear (`ReportGate`) со ссылкой на страницу задачи в M-Factory (с фиксированным `gate.message`, но никогда с `details`).
  * `one_active_ticket_per_issue` и `one_active_ticket_per_schedule` включают `'waiting'`.

<a id="deciding-a-gate-http-api-mcp-and-web-ui"></a>
### Решение по gate: HTTP API, MCP и веб-интерфейс

* **Авторизация:** утверждение и отклонение требуют `tickets.ScopeRun` (пользователи `admin` и `member`, операторские токены `full`/`run`; токены `viewer` и `read` получают `403 Forbidden`). Все решения записываются в `s.audit(...)` (`gate.approved`, `gate.denied`).
* **HTTP API:**
  * `POST /m-factory/jobs/{id}/approve` и `POST /api/v1/tickets/{id}/approve` (необязательное JSON-тело `{"reason": "..."}`, возвращают `409`, если задача не в `waiting`).
  * `POST /m-factory/jobs/{id}/deny` и `POST /api/v1/tickets/{id}/deny` (необязательное JSON-тело `{"reason": "..."}`, возвращают `409`, если задача не в `waiting`).
  * `GET /m-factory/jobs` и `GET /m-factory/jobs/{id}` возвращают `"state": "waiting"` с `"gate": {"step", "message", "details", "waiting_since", "timeout_at"}`.
  * `GET /api/v1/tickets/{id}` включает объект `gate` в `ticket` (и историю решений, если решение принято).
* **MCP (`controlplane/server/mcp_http.go`):**
  * Добавить `waiting` в фильтр состояния `list_jobs` и в `mcpJobSummary` / `mcpJobDetail` (включая сводку `gate` в состоянии ожидания).
  * Добавить инструменты `approve_job` (`id`, необязательный `reason`) и `deny_job` (`id`, необязательный `reason`) с `ScopeRun`.
* **Веб-интерфейс:**
  * Задачи в `waiting` попадают в существующий столбец **Ревью** на доске (группа `needs_you`) со значком `"Gate"` (и тегом пресета на карточках) и подходят под быстрый фильтр `"Needs a person"`.
  * `waiting` считается активным/ожидающим состоянием — **не** `Done` — в `ListBoardTickets`, `ticketSummary` и `JobCounts` (в `JobCounts` добавляется `Waiting int`, и это число показывается на Обзоре).
  * Страница задачи показывает отдельную панель **Gate** с `message` gate, его `details`, безопасно выведенными в блоке `<pre>` (никогда не как сырой HTML), обратным отсчётом/сведениями о тайм-ауте, если он задан, и кнопками **Утвердить** / **Отклонить** с необязательным полем причины (скрыты для роли `viewer`).

--------------------------------------------------------------------------------

<a id="4-triggers-trigger-steps-and-on_merge"></a>
## 4. Триггеры (шаги `trigger` и `on_merge`)

<a id="syntax"></a>
### Синтаксис

Триггер в шаге (краткая форма и форма в виде карты):

```yaml
- name: start-tests
  trigger: gpu-tests

- name: start-deploy
  trigger:
    preset: deploy
    vars:
      environment: staging
```

`on_merge` верхнего уровня (принимает один объект или список; внутри приводится к `[]TriggerSpec`):

```yaml
on_merge:
  preset: deploy
  vars:
    environment: staging
```

```yaml
on_merge:
  - preset: deploy
    vars:
      environment: staging
  - preset: notify-release
```

<a id="what-the-child-job-receives"></a>
### Что получает дочерняя задача

* `repo` и исходный `prompt` родителя (с `Origin = tickets.OriginTrigger` (`"trigger"`), `ParentTicketID = parent.ID` и `SourceURL` со ссылкой на родительскую задачу).
* `vars` родителя, отфильтрованные по входным параметрам, объявленным в дочернем пресете, поверх которых накладываются явные `vars:` триггера.
* Переменные окружения в дочерних шагах:
  * `M_FACTORY_PARENT_JOB_ID=<parent_ticket_id>`
  * Из `on_merge`: `M_FACTORY_MERGE_SHA=<merge_commit_sha>` (реальный SHA коммита, попавшего в базовую ветку; работает для merge-коммитов, squash merge и rebase merge).
* Собственные `runs_on`, `timeout`, `harness`/`model` и `steps`. Это обычная независимая задача, которую можно отдельно перезапустить, отменить или изучить.

<a id="execution--sandbox-safety"></a>
### Выполнение и безопасность песочницы

* **Как шаги `trigger` выполняются на раннерах любого типа (локальных, Docker, Kubernetes):**
  * Песочницы Docker и Kubernetes изолированы от сети и не имеют обратного соединения с control plane посреди прогона.
  * Когда `RunSteps` выполняет шаг `trigger`, он отправляет события шага, добавляет `protocol.TriggerRequest{Step, Preset, Vars}` в `RunResult.Triggers`, помечает этап как `succeeded` и продолжает работу, не дожидаясь.
  * При завершении прогона (в том числе когда прогон встаёт на паузу на следующем шаге `gate` или завершается обычным образом) раннер отправляет `Completion.Triggers` в своём существующем вызове `/api/v1/runs/{id}/complete`.
  * Control plane идемпотентно создаёт каждую дочернюю задачу через `sources.Intake` (`SourceKey: "trigger:" + runID + ":" + stepName`). Ни раннеру, ни песочницам никогда не нужны API-токен или сетевой доступ посреди прогона.
* **Как срабатывает `on_merge`:**
  * `ghclient.FindPR` получает `mergeCommit{oid}` вместе с `number,state,isCrossRepository,mergedAt,closedAt,createdAt`, а `ghclient.MergePR` после merge фиксирует/читает SHA merge-коммита.
  * Срабатывает один раз и идемпотентно (`SourceKey: "on_merge:" + parent.ID + ":" + idx + ":" + spec.Preset`), когда pull request переходит в состояние merged по любому пути merge в control plane (автоматический merge в `Engine.lookAt`, merge человеком в `Engine.checkPR` или уже смерженный PR в `Engine.Complete`).
  * **Не** срабатывает, если PR открыт, закрыт без merge, никогда не открывался или если родительский тикет был `cancelled`.
* **Проверки при загрузке:**
  * Каждый шаг `trigger` и каждая запись `on_merge` должны называть существующий пресет и передавать (через собственные `vars:` или объявленные `inputs:` родителя) каждый обязательный входной параметр дочернего пресета, без необъявленных параметров дочернего пресета.
  * Поиск циклов выполняется **после** раскрытия `extends` по общему графу из шагов `trigger` и рёбер `on_merge`. Любой цикл (`A -> B -> A`) приводит к ошибке загрузки/перезагрузки фабрики.
* **Перезапуск и отношения родитель/потомок:**
  * Перезапуск родителя с начала (`Rerun`), при котором шаг `trigger` выполняется снова, даёт новый `runID` и запускает новую дочернюю задачу. Возобновление после gate (`ResumeFromStep`) пропускает ранние шаги и **не** запускает повторно триггеры, стоящие до gate.
  * Отмена родителя не отменяет уже запущенные дочерние задачи.
  * Страница родительской задачи перечисляет её прямых потомков (ID, пресет, состояние, ссылка); страница дочерней задачи ссылается на родителя.
  * Карточки на доске показывают значок пресета задачи, чтобы родитель (`feature`) и запущенный им потомок (`deploy`) с одинаковым заголовком визуально различались.

--------------------------------------------------------------------------------

<a id="5-data-model--migrations-sqlite--postgresql"></a>
## 5. Модель данных и миграции (SQLite + PostgreSQL)

Все изменения схемы одинаково применяются в `controlplane/tickets/store.go` (SQLite `addColumns` + индексы) и `controlplane/tickets/postgres.go` (`postgresMigrations`, сейчас v4):

* **Миграция v5 (срез 1 — входные параметры пресета):**
  * `tickets`: `vars TEXT NOT NULL DEFAULT ''` (JSON `map[string]string`)
  * `automations`: `vars TEXT NOT NULL DEFAULT ''` (JSON `map[string]string`)
* **Миграция v6 (срез 2 — состояние gate):**
  * `tickets`: `gate_step`, `gate_message`, `gate_details`, `gate_waiting_since`, `gate_timeout_at`, `gate_decided_by`, `gate_decided_at`, `gate_decision`, `gate_reason`, `remaining_timeout_ms`
  * Пересоздать/обновить частичные уникальные индексы `one_active_ticket_per_issue` и `one_active_ticket_per_schedule`, чтобы они включали `'waiting'`.
* **Миграция v7 (срез 6 — триггеры и `on_merge`):**
  * `tickets`: `parent_ticket_id TEXT NOT NULL DEFAULT ''`, `merge_sha TEXT NOT NULL DEFAULT ''`
  * Индекс `idx_tickets_parent ON tickets(parent_ticket_id) WHERE parent_ticket_id <> ''`

--------------------------------------------------------------------------------

<a id="6-worked-example-issue-to-production"></a>
## 6. Разобранный пример: от issue до production

<a id="factorypresetsfeatureyaml"></a>
### `factory/presets/feature.yaml`

```yaml
description: Write a spec and wait for approval, then build it with the default steps and deploy once it merges.
extends: default
on_merge:
  preset: deploy

steps:
  - name: spec
    before: implement
    agent: spec            # factory/agents/spec.md пишет $M_FACTORY_DIR/spec.md
  - name: approve-spec
    before: implement
    gate:
      message: Build this spec?
      details: spec.md
      timeout: 72h
```

<a id="factorypresetsdeployyaml"></a>
### `factory/presets/deploy.yaml`

```yaml
description: Deploy a merged commit to staging, test it, and promote it to production after approval.
runs_on: [deploy]
inputs:
  environment:
    description: Initial deployment environment
    default: staging

steps:
  - name: checkout
    run: |
      checkout.sh
      git checkout --detach "${M_FACTORY_MERGE_SHA:-origin/HEAD}"
  - name: deploy-staging
    run: deploy.sh "$M_FACTORY_INPUT_ENVIRONMENT"
  - name: smoke-staging
    run: smoke-test.sh "$M_FACTORY_INPUT_ENVIRONMENT" > "$M_FACTORY_DIR/smoke.md"
  - name: approve-production
    gate:
      message: Promote to production?
      details: smoke.md
      timeout: 24h
  - name: deploy-production
    run: deploy.sh production
  - name: smoke-production
    run: smoke-test.sh production
```

`m-factory init` по-прежнему устанавливает только `default`. Разобранный пример находится в `docs/factory.md`.

--------------------------------------------------------------------------------

<a id="7-implementation-slices-linear-breakdown"></a>
## 7. Срезы реализации (разбивка в Linear)

Каждый срез выпускается одним PR, который можно проверить независимо, в таком порядке:

1. **Срез 1 — входные параметры пресета:** `inputs:` в загрузчике фабрики и в `extends`, валидация в `controlplane/sources`, SQLite+Postgres v5 (`tickets.vars`, `automations.vars`), `M_FACTORY_INPUT_*` в окружении раннера, поля формы «Новая задача», `vars` в автоматизациях из БД/UI, `vars` в MCP `run_job` и показ входных параметров на странице задачи.
2. **Срез 2 — состояние gate и проверка тайм-аутов:** `StateWaiting`, столбцы gate в SQLite+Postgres v6 и обновление индексов, `remaining_timeout_ms`, проверка тайм-аутов в `Engine.Tick`, ограничения для `Cancel`/`Rerun`/`Reply` и обработка `waiting` в трекере Linear.
3. **Срез 3 — шаги gate, размещение в `extends` и пауза/возобновление через checkpoint:** `before:`/`after:` в `resolvePresets`, разбор `gate:` и проверка размещения, пропуск в `stepsFitInAToken`, сохранение checkpoint в раннере с файлом `details` + отказ при превышении размера + восстановление дополнительных файлов в `restoreCheckpoint`, и переход в `waiting` в control plane.
4. **Срез 4 — решения по gates (HTTP API, MCP и уведомления):** `POST /approve` и `POST /deny` на `/m-factory/jobs/{id}/` и `/api/v1/tickets/{id}/` (`ScopeRun`, журналы аудита, `409`, если задача не ожидает), payload `gate` в ответах по задачам/тикетам, MCP `approve_job`/`deny_job` + фильтр `waiting`, оповещения о gate через `notify.webhook` (только фиксированный `message`, никогда `details`).
5. **Срез 5 — UI для gate:** состояние задачи `waiting` в столбце `Review` на доске со значком `"Gate"`, панель Gate на странице задачи (сообщение, безопасный `<pre>` с details, Утвердить/Отклонить + причина), общий показ затраченного времени/стоимости и число `waiting` на Обзоре.
6. **Срез 6 — шаги trigger и связи родитель/потомок:** синтаксис `trigger:`, проверка при загрузке после `extends` и поиск циклов, SQLite+Postgres v7 (`parent_ticket_id`, `merge_sha`), безопасная для песочницы передача через `RunResult.Triggers` / `Completion.Triggers`, `OriginTrigger`, `M_FACTORY_PARENT_JOB_ID`, связи родитель/потомок на странице задачи и значок пресета на карточках доски.
7. **Срез 7 — триггеры `on_merge` и `M_FACTORY_MERGE_SHA`:** `on_merge:` (один объект или список), `mergeCommit.oid` в `ghclient`, идемпотентное создание дочерних задач на путях автоматического merge / merge человеком / завершения прогона (с пропуском `cancelled`) и передача `M_FACTORY_MERGE_SHA`.
8. **Срез 8 — документация продукта и разобранный пример:** обновить `docs/factory.md`, `docs/run-api.md`, `docs/mcp.md`, `docs/configuration.md`, `docs/linear.md`, `VISION.md` и `ARCHITECTURE.md` полной справочной документацией и разобранным примером «от issue до production», проверенным через `cd e2e && go test ./examples`.
