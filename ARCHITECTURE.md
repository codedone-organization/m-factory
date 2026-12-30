# Архитектура

M-Factory состоит из одного control plane (управляющего сервера) на Go со встроенным интерфейсом на React и любого числа раннеров.

<a id="words-we-use"></a>
## Термины

Общий словарь и устаревшие названия описаны в [терминологии M-Factory](TERMINOLOGY.md).

<a id="control-plane-and-ui"></a>
## Control plane и интерфейс

Control plane хранит задачи, прогоны, автоматизации, пользователей, токены и пайплайны в SQLite или
PostgreSQL (`DATABASE_URL`). Сам он никогда не выполняет шаги пайплайнов (единственное исключение — чат на странице AI, см. ниже). Раннеры сами подключаются к control plane, поэтому
раннеру за файрволом не нужен входящий маршрут. В Cloud Run таблица `leader_leases` в базе данных
гарантирует, что во время rolling-деплоя периодические фоновые циклы выполняет только одна ревизия control plane.
Control plane отдаёт метрики Prometheus на `GET /metrics` (с токеном на чтение): очередь и активные
прогоны, задачи по состояниям, лидерство, истёкшие аренды, ошибки хостинга и HTTP. Счётчики живут в
памяти процесса (`shared/metrics`, без внешних зависимостей). `GET /healthz` отвечает, пока процесс жив,
а `GET /readyz` — только когда отвечает база данных; пока база недоступна, `Engine.Tick` повторяется с
экспоненциальной задержкой до 30 секунд. См. [Наблюдаемость](docs/observability.md).

В интерфейсе шесть разделов верхнего уровня и седьмой, **AI**, который виден только администратору:

- **Обзор (Dashboard):** счётчики (включая gate, ожидающие утверждения), доли, токены и стоимость из
  `GET /api/v1/stats`.
- **Задачи:** доска из 5 колонок (**Новые**, **В очереди**, **Выполняется**, **Ревью**, **Готово**) и список с
  постраничной навигацией. В **Готово** лежат завершённые и отменённые задачи, пока они не старше `server.archive_after_days`
  (7 дней по умолчанию); у карточки в этой колонке есть кнопка «Поместить в архив». Pull request с автоматическим merge, ожидающие CI, остаются в **Выполняется** со статусом `Waiting for CI`; задачи,
  остановленные на gate (шлюзе утверждения) (`waiting`, с меткой `Gate`), и pull request, ожидающие
  человека (`Needs you`), показываются в **Ревью**. На карточках доски отображается пайплайн каждой задачи.
- **Архив:** завершённые (`done`) и отменённые задачи, ушедшие с доски по сроку `server.archive_after_days`
  или кнопкой «Поместить в архив», постранично, свежие сверху, с поиском по названию, ID, репозиторию, меткам и номеру PR
  (`GET /api/v1/tickets?archive=only&q=…`). Архив только прячет задачу с доски: ничего не удаляется, а повторный запуск
  возвращает задачу на доску. Ручная пометка хранится в `tickets.archived_at`, срок считается по `updated_at`.
  Упавшие задачи в архив не попадают.
- **Автоматизации:** сохранённые и запланированные задачи из базы данных или `factory/automations/`, с
  необязательными cron-расписаниями, `vars` пайплайна, `runs_on` и переопределениями harness или модели.
- **Раннеры:** раннеры в сети, их метки и harness, занятые слоты и время ожидания в очереди.
- **AI** (только `admin`): чат с кодирующим агентом (`ai.harness`; пусто — первый установленный из Codex, Claude Code и Pi), который
  control plane запускает сам на своей машине: на каждый ответ один процесс, который пишет только в каталог
  конфигурации и читает неизменяемые копии подключённых репозиториев. Беседу хранит браузер (она
  переживает переходы между страницами и пропадает при перезагрузке страницы и выходе), сервер её не
  сохраняет. Это единственное исключение из правила «control plane не выполняет агентов»; границы описаны
  в [SECURITY.md](SECURITY.md) и [docs/ai-chat.md](docs/ai-chat.md); у Pi песочницы нет.
- **Настройки:** проверки настройки, проекты, хостинги (аккаунты и защита веток Gitea и GitHub), токены, команда и
  приглашения (RBAC с 3 ролями: `admin`, `member`, `viewer`, с необязательным Gitea OAuth), пайплайны и агенты,
  интерфейс (язык), а также аккаунт. Новая установка открывается на обзоре настроек, пока не пройдут все обязательные проверки.

Проект — это репозиторий, с которым работает M-Factory: он указан в `gitea.repositories` или
`github.repositories` либо добавлен в
настройках (хранится в таблице `projects` и начинает действовать без перезапуска). Изменения в `config.yaml` или
`factory/` применяются на лету через `m-factory reload` (`POST /api/v1/reload`).

Страница задачи показывает состояние каждого шага (включая `waiting` на gate и `Held` на `merge`, когда
шаг ждёт человека), панель **Gate** с сообщением gate, безопасными деталями в `<pre>` и
кнопками **Утвердить** / **Отклонить** (для ролей `admin`/`member`), ссылки на родительскую и прямые дочерние задачи,
вердикт merge gate (оценки риска перед merge), если он есть, и вывод в реальном времени для каждого прогона. **Запустить снова** добавляет запись в задачу и
ставит в очередь новый прогон на той же ветке (а неудачные прогоны с сохранённым checkpoint (снимком состояния) можно возобновить с
определённого шага). Форма **Новая задача** показывает поля для всех объявленных входных параметров пайплайна и отправляет
`POST /m-factory/run`: **Создать задачу** оставляет задачу новой, **Создать и запустить** сразу ставит её в очередь.
Если шаг `spec` уже сохранил в checkpoint файлы `requirements.md`, `acceptance-criteria.md` или `spec.md`, страница задачи
показывает их под «Открыть спецификацию», а у упавшей задачи, прошедшей `spec`, есть кнопка «Сформировать требования и BDD заново»
(перезапуск со шага `spec`). Задачи запускаются из веб-приложения, через [run API](docs/run-api.md),
[MCP](docs/mcp.md) (`POST /mcp`), автоматизации, связанные триггеры (`trigger:` / `on_merge:`),
[issue в Gitea](docs/gitea-issues.md).

<a id="languages"></a>
### Языки

Язык интерфейса и язык текстов фабрики выбираются независимо; поддерживаются `ru` (по умолчанию) и `en`,
другое значение останавливает загрузку конфигурации или фабрики.

- **Интерфейс:** `server.language` отдаётся без входа в `GET /api/v1/auth/status`, личный выбор хранится в
  `localStorage` браузера. Исходный текст в `controlplane/web/src` — русский, обёрнутый в `t("…")`;
  английские словари лежат в `controlplane/web/src/i18n/en/`.
- **Тексты фабрики:** `language` в `factory.yaml` control plane передаёт каждому прогону, шаги видят
  `M_FACTORY_LANGUAGE`, а `m-runner agent` называет этот язык в системном промпте.

Подробности — в [дизайне языков](docs/designs/languages.md).

```mermaid
flowchart LR
    Assign[Web app, Run API, MCP] --> Intake
    Schedule[Automations & Gitea issues] --> Intake
    Intake --> Store[(SQLite or PostgreSQL)]
    Store --> Engine[Job engine & PR Steward]
    Engine --> Queue[Run queue]
    Local[Local runner] -->|poll, heartbeat, events, complete| Queue
    Docker[Docker / gVisor runner] -->|poll, heartbeat, events, complete| Queue
    Kube[Kubernetes runner] -->|poll, heartbeat, events, complete| Queue
    Local --> Steps[Pipeline steps in an empty workspace]
    Docker --> Container[Hardened container / runsc per run]
    Kube --> Job[gVisor Job per run]
    Steps --> Forge[Gitea or GitHub: branch, PR, comments]
    Container --> Forge
    Job --> Forge
    Engine -->|merge as the merging account| Forge
```

<a id="jobs-and-runs"></a>
## Задачи и прогоны

У задачи один пайплайн, вычисленные `vars` пайплайна (доступны как `M_FACTORY_INPUT_<NAME>`) и одна фиксированная
ветка, `m-factory/<job id>`. Новый прогон начинается с первого шага в пустой рабочей копии. Шаги
выполняются без интерфейса и без вопросов и ответов посреди шага; когда агент делает допущение, он записывает каждое допущение в `assumptions.md`,
а шаг публикации переносит их в pull request.

Между прогонами M-Factory сохраняет то, что шаг отправил в Git, журнал задачи и (если прогон завершился ошибкой
после `checkout` или остановился на шаге `gate:`) **checkpoint рабочей копии** в `run_checkpoints`
(`BaseSHA`, коммиты после `BaseSHA`, незакоммиченный diff рабочего дерева и control-файлы `$M_FACTORY_DIR`).

**Gate утверждения человеком (шаги `gate:`):** Дойдя до шага `gate:`, раннер читает
настроенный файл `details`, если он есть (до `64 KiB`), снимает checkpoint (и завершается ошибкой, если он больше `4 MiB`
или если снимок git не удался), сообщает control plane `RunWaiting`, освобождает свой слот
и удаляет рабочую копию. Control plane сохраняет checkpoint и метаданные gate, вычитает
затраченное время выполнения из бюджета таймаута выполнения задачи (`remaining_timeout_ms`) и
переводит тикет в `waiting` (или сразу переводит его в ошибку, если задача пришла из автоматизации, а у
gate нет `timeout:`). Утверждение (через веб-интерфейс, Run API или MCP с областью `run`) атомарно
возвращает тикет в `working` с `resume_from_step`, указывающим на шаг после gate, и
ставит прогон в очередь для любого раннера в сети, подходящего под `runs_on` и harness; этот раннер делает checkout
репозитория, восстанавливает checkpoint относительно закреплённого `BaseSHA` и продолжает работу. Отклонение, отмена
или наступление `gate_timeout_at` (проверяется в `Engine.Tick` под `leader_leases`) переводит `waiting`
в `cancelled`.

**Связанные триггеры задач (шаги `trigger:` и `on_merge:`):** Шаг `trigger:` выполняется внутри
раннера без обращения к control plane (это сохраняет изоляцию песочницы в раннерах Docker и
Kubernetes). Раннер прикладывает запущенные пайплайны к отчёту о завершении прогона (независимо от того,
завершился прогон или остановился на gate), а control plane идемпотентно создаёт каждую дочернюю задачу
через `sources.Intake` (`source: trigger`, `parent_ticket_id` и `M_FACTORY_PARENT_JOB_ID`).
Правила `on_merge:` верхнего уровня срабатывают в control plane один раз и идемпотентно, когда pull request
неотменённой родительской задачи смержен (через автоматический merge, merge человеком или если он уже смержен к завершению
прогона), и передают SHA итогового merge-коммита как `M_FACTORY_MERGE_SHA`. Проверка при загрузке
проверяет целевые пайплайны, обязательные входные параметры и циклы во всём графе `trigger` + `on_merge`
после раскрытия `extends`.

Раннер сводит результаты шагов в один отчёт. Если любой шаг завершился ошибкой, прогон завершается ошибкой. Если
достигнут gate, задача переходит в `waiting`. Иначе отчёт — `no_change`, а `result.md` служит
его сводкой. После завершённого прогона control plane проверяет, есть ли у ветки pull request:
открытый pull request переводит задачу в `pr_ready`, а смерженный — в `done` (и запускает
триггеры `on_merge`, если они есть).

Настройки `auto_merge` и `steward_retries` у каждого хостинга свои (`gitea.*` и `github.*`); действуют настройки
хостинга задачи. `auto_merge` передаётся каждому шагу как `M_FACTORY_AUTO_MERGE`. Пайплайн по умолчанию заканчивается
шагами `merge-gate` и `m-runner merge --without-review --require-gate` (`shared/ship`). Этот шаг публикует
вердикт merge gate в pull request, сохраняет его `decision`, `risk` и `reason` в задаче,
передаёт pull request control plane и сразу завершается, чтобы раннер не ждал
CI.

Каждую минуту `engine.CheckPRs` проверяет каждый отслеживаемый pull request. Он выполняет merge, только когда
`auto_merge` равен `true`, `merge-gate.json` утвердил его с риском `low` (плюс `review.json`
`accepted` в пайплайнах, где есть шаг review без `--without-review`) и все проверки прошли. Если проверка не прошла или параллельный merge вызвал конфликт
(`DIRTY` или конфликтующее обновление ветки), **PR Steward** ставит в очередь прогон-исправление на той же ветке до
`steward_retries` раз (по умолчанию `2`, максимум `10`), не перезаписывая коммиты людей и не увеличивая
счётчики перезапусков людьми. Когда попытки steward исчерпаны (или если задано `0`), непрошедшая проверка переводит
задачу в ошибку, а конфликт остаётся открытым для человека. Конфликт, который есть уже при создании pull request,
`m-runner pr open` записывает в `merge-conflict.json`: раннер завершает прогон после этого шага, не запуская
`merge-gate` и `merge`, а control plane сразу передаёт задачу PR Steward. Отсутствующий или некорректный `review.json` или
`merge-gate.json` оставляет pull request открытым. Если задан `notify.webhook`, движок отправляет
Slack-совместимый JSON-запрос (со ссылкой на основе `server.public_url` и, для gate, статическим
`gate.message` — никогда не `gate.details`, промпты или вывод агента), когда задача останавливается на gate,
нуждается в человеке или завершается ошибкой. См. [Файлы фабрики](docs/factory.md#pipelines).

| Внутреннее состояние | Значение |
| --- | --- |
| `working` | Прогон в очереди или выполняется |
| `waiting` | Остановлена на gate утверждения человеком с сохранённым checkpoint; слот раннера свободен, пока задачу не утвердят, не отклонят, не отменят или не истечёт время |
| `pr_ready` | Pull request открыт, активного прогона нет |
| `done` | Завершена, открытого pull request нет |
| `failed` | Шаг завершился ошибкой, checkpoint gate не удалось сохранить, автоматизация дошла до gate без таймаута, пайплайн удалён или раннер был потерян три раза |
| `cancelled` | Кто-то отменил или отклонил задачу, либо истекло время gate. Её pull request остаётся открытым |

Прогон, раннер которого потерян, повторяется всего до трёх раз. У каждого прогона есть крайний срок из
`timeout` пайплайна или `server.run_timeout`. Шаг, который ничего не выводит в течение своего
`idle_timeout` (по умолчанию 15 минут), останавливается, чтобы зависший агент освободил слот. M-Factory
записывает токены и стоимость, о которых сообщают агенты, но не ограничивает расходы. Используйте лимиты расходов
вашего провайдера моделей.

Допустимые переходы между состояниями — таблица `allowedTransitions` в `controlplane/tickets/state.go`.
Каждая запись `tickets.state` проходит через одну функцию хранилища, которая сверяется с таблицей в той же
транзакции; задача, уходящая из `working`, теряет поставленные в очередь прогоны. Тест перебирает таблицу на
SQLite и PostgreSQL. Исходный замысел таблицы — в
[более раннем дизайне](docs/designs/m-factory-redesign.md#ticket-states).

<a id="intake"></a>
## Приём задач

Работа поступает из веб-приложения (**Новая задача** и **Автоматизации**), через [run API](docs/run-api.md)
(`POST /m-factory/run`), [MCP](docs/mcp.md) (`POST /mcp`, с bearer-токенами с областью `read` или
`run`), по расписаниям автоматизаций, от связанных дочерних триггеров (шаги `trigger:` и `on_merge:`),
из [issue в Gitea](docs/gitea-issues.md). Каждая задача записывает свой источник (`web`, `api`, `mcp`, `schedule`,
`trigger` или `gitea`) и ссылку на исходную issue или родительскую задачу, если она есть; см.
[источники задач](docs/designs/issue-sources.md).

Трекер, например Gitea issues, реализует `sources.Tracker`. `sources.Poller` опрашивает его каждую минуту,
запускает задачи через тот же путь приёма и сообщает о каждом этапе один раз (In Progress с
комментарием, комментарий о gate утверждения со статическим сообщением gate и ссылкой на задачу, ссылка на pull request,
Done при merge, комментарий при закрытии, результат, если pull request нет, или
ошибка). Ответ в issue от разрешённого пользователя после завершения задачи запускает эту задачу снова с
ответом в её журнале; ответы, оставленные, пока задача в `working` или `waiting` на gate, откладываются
до её завершения. Удаление M-Factory или перевод issue из начатых состояний отменяет задачу в `working`
или `waiting`. Отправленные обновления хранятся в `tracker_reports`, а позиция чтения хранится как
курсор.

У каждого запроса есть уникальный ключ источника, поэтому повторная отправка ни на что не влияет. M-Factory не
читает комментарии pull request (когда включён приём из [issue в Gitea](docs/gitea-issues.md),
он читает последующие комментарии от `allowed_users` в issue с лейблом). Из GitHub issues задачи не
запускаются. Каждую минуту `engine.CheckPRs` проверяет на хостинге pull request на ветке каждой
задачи в `pr_ready`. Merge или закрытие переводит задачу в `done` с заполненными `pr_state` и
`pr_state_at`, при merge запускает триггеры `on_merge`, если они есть (передавая `M_FACTORY_MERGE_SHA`), а
трекер сообщает об этом при следующем опросе.

Статистика времени до merge на обзоре строится только по сохранённым временным меткам (`pr_opened_at`,
`first_review_at`, `human_reviews` и `human_touches`). Ревью ботов не учитываются. Каждый ответ
человека или **Запустить снова** добавляет строку в `human_touches`. Повторный запуск смерженной задачи сбрасывает эти
времена, чтобы её следующий pull request измерялся заново.

Собственные сообщения M-Factory публикует только control plane, по сохранённым строкам. Сбой между
публикацией и записью может привести к повторной публикации сообщения.

<a id="runners"></a>
## Раннеры

Раннер хранит токен раннера и опрашивает control plane, только когда у него есть свободный слот. Его связывают с
control plane четыре маршрута: poll, heartbeat, events и complete. Последние три проверяют, что прогон
принадлежит токену этого раннера. Прогоны не несут токена хостинга: каждый раннер использует собственный
`GITEA_TOKEN` или `GITHUB_TOKEN`. Токены операторов не могут вызывать маршруты раннеров. У каждого прогона есть
аренда на 10 минут, хранящаяся в базе данных и продлеваемая heartbeat, поэтому прогоны переживают перезапуски
control plane, а задача потерянного раннера переходит к другому раннеру, когда аренда истекает. Исключение — локальный раннер,
перезапущенный после принудительного завершения: перед опросом он восстанавливает каждый прогон, оставшийся в
его каталоге данных. Он останавливает процессы с записанными маркерами владельца во всех прогонах, прежде чем
сообщать об отменах, чтобы медленный отчёт не задерживал остановку другого прогона. Общая блокировка,
наследуемая каждым шагом, не даёт выполнить очистку, если маркер не виден, но блокировка всё ещё удерживается.
Если остановка, отчёт или очистка рабочей копии не удались, восстановление сохраняет запись о прогоне до следующего запуска.
Прогоны с событиями, но без записей о владельце, после обновлений остаются для проверки оператором.
Это очистка по принципу best-effort. Процесс, который избавился и от маркера, и от
унаследованного файлового дескриптора, определить нельзя. Обычный таймаут аренды по-прежнему действует.

Каждый опрос сообщает вид раннера (`local`, `docker`, `docker (runsc)` или `kubernetes`), число его
слотов и его harness. Прогоны ставятся в очередь для harness `steps`. Локальный раннер при запуске проверяет
`PATH` на наличие `agy`, `claude`, `codex` и `pi`. Docker-раннер опрашивает свой образ (или
использует `docker.harnesses`). Control plane назначает прогон только раннеру, у которого есть каждый
harness, нужный агентам пайплайна (`Factory.Needs`, `engine.HasAll`). Агенты с собственной
`command` и прогоны, пайплайн которых удалён, не сопоставляются. Kubernetes-раннер оставляет выбор harness
своему образу и берёт любой прогон. В настройках отмечаются пайплайны, которые не может выполнить ни один раннер в сети.

Вывод шагов передаётся в control plane примерно раз в секунду в локальных, Docker- и
Kubernetes-раннерах. Внутри шага `m-runner agent` превращает поток harness в читаемые
строки и записывает токены и стоимость в `usage.json`. Control plane отслеживает для каждого выполняющегося прогона
текущий шаг, время начала и последнюю строку действия, чтобы доска задач могла показывать ход выполнения в реальном времени.

| Раннер | Где выполняются шаги | Ограничения |
| --- | --- | --- |
| Local | Процессы с личным домашним каталогом и env из списка разрешённых | Пользователь ОС и аккаунт хостинга раннера |
| Docker | Временный защищённый контейнер (`--cap-drop=ALL`, `no-new-privileges`, ограничения CPU/памяти/PID, необязательный gVisor `runtime: runsc`) | Песочница контейнера, необязательные сеть/прокси и аккаунт хостинга раннера |
| Kubernetes | Один gVisor Job на прогон, через egress-прокси | Песочница Job, список разрешённых хостов прокси и аккаунт хостинга раннера |

<a id="credentials-and-gitea"></a>
## Учётные данные и хостинги

На каждом хостинге ([Gitea](docs/gitea.md), [GitHub](docs/github.md)) M-Factory использует два аккаунта. Шаги
выполняют `git` и `m-runner pr` с `GITEA_TOKEN` или `GITHUB_TOKEN` аккаунта раннера, через credential helper, ограниченный репозиторием задачи
на настроенном хосте (`shared/forgeauth`). Перед первым шагом каждый прогон спрашивает
хостинг, может ли этот токен выполнять push или merge в целевую ветку, и останавливается, если может
(`runner/runner/boundary.go`; с `single_account: true` проверки нет, см.
[один аккаунт](docs/github.md#single-account)). Control plane читает, комментирует и выполняет merge с токеном
аккаунта для merge, который никогда его не покидает. Прогоны делают коммиты от имени `handle` хостинга с его
no-reply адресом. Учётные данные моделей и трекеров остаются на раннерах и никогда не попадают в control plane.
Шаг ограничивают защита веток и права аккаунтов.

<a id="configuration"></a>
## Конфигурация

M-Factory работает из одного каталога, обычно git-репозитория. В нём закоммичены `config.yaml`, `runner.yaml` и
`factory/` (`factory.yaml`, агенты, промпты, скрипты, автоматизации; также поддерживаются каталоговые `factory/pipelines/` и устаревшие `factory/presets/`). `.m-factory/`
содержит базу данных SQLite, токены и рабочие копии, и git его игнорирует. Команды читают конфигурацию
в текущем каталоге, если `--config` не указывает другую, а относительные пути разрешаются от
каталога файла конфигурации. Секреты берутся из окружения или файлов секретов, никогда не из
`config.yaml`. Каждый прогон передаёт раннеру `agents/`, `prompts/` и `scripts/`. Шаг
с `agent: <name>` выполняет `m-runner agent <name>`, который собирает команду для `claude`,
`codex`, `pi` или `agy` и форматирует её поток.

<a id="layers"></a>
## Слои control plane

Запрос к задаче проходит три слоя, и зависимости идут только вниз:

```text
транспорт  controlplane/server: REST /api/v1/tickets, Run API /m-factory/jobs, MCP POST /mcp
    ↓      разбор запроса, аутентификация и RBAC, аудит, коды ошибок, DTO ответа
сервис     controlplane/internal/jobs: команды (создать, запустить, отменить, перезапустить, в том числе с шага,
    ↓      утвердить, отклонить, ответить на gate, вернуть на доработку, архивировать, удалить, теги)
    ↓      и запросы (задача, список, доска, шаги, дочерние задачи, расход токенов, вывод прогона)
хранилище  controlplane/tickets (SQLite или PostgreSQL) и controlplane/engine (очередь и закрепления конфигурации)
```

- Транспорт не меняет задачи в хранилище сам: каждая команда идёт через `jobs.Service`, поэтому REST,
  Run API и MCP ведут себя одинаково. Только сервис сбрасывает закрепление задачи за фабрикой
  до перезагрузки (`Engine.UnpinBefore`/`UnpinThrough`) после команды и проверяет gate по пайплайну,
  который управляет задачей.
- Решение по gate хранилище применяет, только если задача под блокировкой строки всё ещё ждёт у того
  gate, по которому решали (`tickets.ErrGateChanged`, HTTP 409).
- Шаги задачи для веба и MCP строит одна функция `jobs.BuildSteps`, расход токенов и стоимость
  складывает одна `jobs.SumUsage`.
- Ответы API — отдельные от `tickets.Ticket` типы транспорта (`ticketView`, `job`, `mcpJobDetail`).
  JSON задачи REST API закреплён тестом `ticket_view_test.go`; новое поле хранилища попадает в API,
  только если его добавить в DTO.
- Bearer-токен проверяет одна функция `authenticateToken` (API, раннеры, вход по токену и MCP); MCP
  кладёт в контекст запроса того же `Principal`, что и остальные маршруты.

<a id="modules"></a>
## Модули и бинарники

Репозиторий — рабочее пространство Go (`go.work`) из шести модулей:

| Модуль | Каталог | Что в нём |
| --- | --- | --- |
| `github.com/codedone-organization/m-factory/shared` | `shared/` | общий код control plane и раннера: протокол, хостинги, агенты, merge gate |
| `github.com/codedone-organization/m-factory/controlplane` | `controlplane/` | бинарник `m-factory`: сервер, хранилище, движок, фабрика, веб-интерфейс, примеры |
| `github.com/codedone-organization/m-factory/runner` | `runner/` | бинарник `m-runner`: демон раннера, исполнители, шаги и хелперы шагов |
| `github.com/codedone-organization/m-factory/e2e` | `e2e/` | сквозные тесты, которые запускают оба бинарника вместе |
| `github.com/codedone-organization/m-factory/testkit` | `testkit/` | общий тестовый код (поддельный хостинг кода); только для тестов, ни от чего в проекте не зависит |
| `github.com/codedone-organization/m-factory/bdd` | `bdd/` | BDD-сценарии из `bdd/features/` как «чёрный ящик»: запускает `m-factory` и `m-runner` процессами; из модулей проекта зависит только от `testkit` |

`controlplane` и `runner` зависят только от `shared` и не импортируют друг друга, в том числе в
тестах; `shared` не зависит ни от одного из них, и в нём нет пакетов `internal`. Это правило
проверяет `e2e/boundaries`. `testkit` используют только тесты: продуктовый код `shared`,
`controlplane` и `runner` от него не зависит, а сам `testkit` не зависит ни от одного модуля проекта
и тоже не содержит пакетов `internal`; это проверяет тот же `e2e/boundaries`. От `bdd` не зависит ни
один модуль, а `bdd` из модулей проекта зависит только от `testkit` (ни от других модулей, ни от их
пакетов `internal`); оба правила тоже проверяет `e2e/boundaries`. Модули не публикуются,
поэтому `shared`, `controlplane`, `runner`, `e2e` и `bdd` подключают соседей директивой `replace`:
каждый модуль собирается и с `GOWORK=off`.

`m-factory` (`controlplane/main.go`) — это control plane и его администрирование: `init`, `start`,
`reload`, `token`, `invite`, `user`, `factory`, `healthcheck`, `version`. `m-runner` (`runner/main.go`) —
раннер (`start`, `check`, `kubernetes install`) и хелперы шагов (`agent`, `agent-log`, `push`, `pr`,
`merge`, `verdict`, `gate`, скрытая `sandbox`). Раннер ставит каталог своего исполняемого файла в
`PATH` шага, поэтому шаги вызывают `m-runner`, даже если он не установлен в `PATH`. `just build`
собирает оба в `bin/` (версия — `M_FACTORY_VERSION`, по умолчанию `dev`); `just check` проходит все
модули по `go.work`. Тесты Go идут с детектором гонок везде, кроме `bdd`: он запускает продукт
отдельными процессами, собранными без `-race`, поэтому `just test` и CI запускают его без `-race` и с
`-count=1` (кэш `go test` не видит изменений продукта, который `bdd` собирает сам).

<a id="packages"></a>
## Пакеты

```text
shared/configfile                 how config.yaml and runner.yaml are found, decoded and checked
shared/program                    process setup, signals and exit codes shared by both binaries
shared/protocol                   wire types shared between control plane and runners
shared/forge                      the forge.Host interface to a code host, implemented for Gitea (gitea.go) and GitHub (github.go): pull requests, checks, merges, reviews, issues and branch protection
shared/forgeauth                  process-scoped code host credential environment for runners
shared/harness                    agent files and Claude Code, Codex, Pi and agy commands and stream formatters
shared/metrics                    in-memory counters and histograms written in the Prometheus text format
shared/ship                       merge-gate evaluation, check watcher, branch updates and merge handoff

testkit/fakeforge                 fake Gitea or GitHub server for tests, with Git over smart HTTP

controlplane/internal/cli         m-factory commands (init, start, reload, token, invite, user, factory, healthcheck, version)
controlplane/config               config.yaml loading and validation
controlplane/tickets              jobs (tickets), runs, automations, users, sessions, invites, tokens, leases, in SQLite or PostgreSQL
controlplane/engine               job state machine, run queue, leases, PR Steward, webhooks and posted messages
controlplane/sources              schedules, the Gitea issues poller, and the single intake path
controlplane/factory              loads pipelines (and legacy presets), agents, prompts, scripts, automations and manifests
controlplane/internal/jobs        job commands and queries shared by the REST API, the Run API and MCP; keeps engine reload pins coherent and checks gates
controlplane/internal/aichat      the AI page's chat with an agent harness
controlplane/internal/triggers    cron schedule parsing
controlplane/server               HTTP routes, Gitea OAuth, 3-role RBAC, leader leases, MCP endpoint, /metrics and live reload
controlplane/web                  the React UI, built into dist/ and embedded by the server
controlplane/templates            config.yaml, runner.yaml and the starter factory that m-factory init installs, and recipes

runner/internal/cli               m-runner commands (start, check, kubernetes, sandbox, agent, agent-log, push, pr, merge, verdict, gate, version)
runner/config                     runner.yaml loading and validation
runner/agentrunner                runner daemon and local, Docker and Kubernetes executors
runner/internal/dockerrunner      hardened Docker / gVisor container execution and live event streaming
runner/internal/kuberunner        gVisor Jobs, egress proxy, live event streaming and in-Job sandbox
runner/runner                     workspaces, steps, process supervision and the event log

e2e                               both binaries and a fake code host, end to end
e2e/boundaries                    the dependency rules between the modules
e2e/enginerun                     the engine driving real runner steps
e2e/examples                      the shipped examples load, and every documentation link resolves

features                          the BDD scenarios in Gherkin, one file per area
bdd                                godog steps that run the scenarios against m-factory and m-runner processes, as a black box
```
