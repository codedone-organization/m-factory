# Конфигурация

M-Factory настраивается в трёх местах: в [файлах фабрики](factory.md), в `config.yaml` control
plane (управляющего сервера) и в `runner.yaml` каждого раннера. Все они в формате YAML. Неизвестный
ключ останавливает запуск, и в сообщении указываются ключ и его строка. Оставшийся файл в формате
TOML тоже останавливает запуск, и в сообщении сказано переписать его в YAML.

M-Factory читает `config.yaml` или `runner.yaml` из текущего каталога или файл, указанный в
`--config`. Храните этот каталог в git вместе с фабрикой и запускайте M-Factory из него.
`m-factory init [directory]` создаёт там копии файлов с комментариями.

Относительные пути в обоих файлах отсчитываются от каталога самого файла. По умолчанию всё, что
записывает M-Factory, попадает в `.m-factory/` рядом с конфигурацией: база данных, токен раннера и
рабочие копии прогонов. `init` добавляет `.m-factory/` в `.gitignore`. Чтобы хранить состояние вне
рабочей копии репозитория, укажите в `database` или `data_directory` другое место, например
`/var/lib/m-factory`. Секреты в эти файлы никогда не записываются: токены берутся из окружения или
из файла токена.

```text
my-m-factory/          a git repository
  config.yaml          the control plane
  runner.yaml          a runner
  factory/factory.yaml pipelines (supports extends, inputs, gates, triggers, and harness/model overrides)
  factory/agents/      agents
  factory/prompts/     prompts
  factory/scripts/     scripts
  .m-factory/          state, ignored by git
```

Пайплайны в `factory/factory.yaml` (каталог `factory/pipelines/` и устаревший `factory/presets/`
тоже по-прежнему поддерживаются) могут наследоваться от другого пайплайна через
`extends: <pipeline>` и переопределять `harness` и `model` на уровне пайплайна или шага без
дублирования агентов или скриптов. См.
[Расширение пайплайнов и переопределение harness или модели](factory.md#extending-pipelines-and-overriding-harness-or-model).

## Control plane: config.yaml

M-Factory работает с двумя хостингами: Gitea (секция `gitea:`) и GitHub (секция `github:`).
Нужен хотя бы один, можно оба сразу. Каждый репозиторий принадлежит одному хостингу, а имя
`owner/name` должно быть уникальным среди всех хостингов.

Control plane читает токен каждого хостинга из своего окружения: `GITEA_TOKEN` и `GITHUB_TOKEN`.
Это аккаунт для merge, которому защита ветки разрешает merge. Раннеры читают собственные
`GITEA_TOKEN` и `GITHUB_TOKEN` — для аккаунта раннера (`gitea.handle`, `github.handle`). См.
[Gitea](gitea.md) и [GitHub](github.md).

Если хостинг отклоняет токен (HTTP 401: токен неверен, истёк или отозван), ошибка называет, какой
токен заменить: `GITEA_TOKEN` или `GITHUB_TOKEN` control plane (аккаунт для merge) или раннера, и
хост. Control plane не считает такую ошибку временной: проверки pull request, опрос issues и
публикация комментариев для этого хостинга сразу переходят на редкие попытки раз в 5 минут и не
теряют работу, пока токен не заменят и не перезапустят процесс. Остальные хостинги проверяются и
получают комментарии в обычном темпе. Токен раннера проверяет `m-runner check --repo
<owner/name>`. Счётчик `m_factory_forge_errors_total{kind="auth"}` показывает такие отказы; см.
[Наблюдаемость](observability.md).

```yaml
server:
  listen: 127.0.0.1:7331
  # public_url: https://m-factory.example.com
  database: .m-factory/tickets.db
  factory: factory
  default_pipeline: default
  run_timeout: 60m
  # retention_days: 30
  # checkpoint_retention_days: 7
  # archive_after_days: 7
  # tls_cert: /etc/m-factory/tls.crt
  # tls_key: /etc/m-factory/tls.key

# Страница AI: чат с агентом (подробности в docs/ai-chat.md).
# ai:
#   harness: ""         # codex, claude или pi; пусто — первый установленный из них, в этом порядке
#   model: ""           # пусто — модель harness по умолчанию
#   timeout: 15m        # предел одного ответа

gitea:
  url: https://gitea.example.com
  handle: m-factory-bot
  repositories: [owner/name]
  auto_merge: true
  steward_retries: 2
  # ca_file: /etc/m-factory/gitea-ca.pem

# github:
#   # url: https://ghe.example.com   # только для GitHub Enterprise Server
#   handle: m-factory-bot
#   repositories: [owner/other]
#   auto_merge: true
#   steward_retries: 2

# gitea_issues:
#   label: m-factory
#   allowed_users: [your-gitea-login]
#   # repositories: [owner/name]
#   # pipeline: default
#   # in_progress_label: in-progress
#   # poll_seconds: 60
#   # max_jobs_per_hour: 10

# notify:
#   webhook: https://hooks.slack.com/services/...
```

| Ключ | Значение |
| --- | --- |
| `listen` | Адрес для UI, API и раннеров. По умолчанию `127.0.0.1:7331` (или `:$PORT`, когда `PORT` задан в Cloud Run или вместе с `public_url`). На loopback-адресе запросы, у которых Host не `localhost`, `127.0.0.1` или `[::1]`, получают 421 — это защищает от DNS rebinding |
| `public_url` | Базовый URL веб-приложения, например `https://m-factory.example.com`. Используется для callback OAuth Gitea, ссылок-приглашений и ссылок на задачи в сообщениях webhook (`<public_url>/#/jobs/<id>`) |
| `trusted_proxy_hops` | Число обратных прокси перед control plane (от `0` до `10`, по умолчанию `0`). Задайте `1` в Cloud Run или `2` за HTTPS Load Balancer |
| `database` | Путь к файлу SQLite (по умолчанию `.m-factory/tickets.db`) или URL PostgreSQL (`postgres://` или `postgresql://`). Переопределяется переменной окружения `DATABASE_URL`. Делайте резервные копии, особенно перед обновлением: см. [Миграции и откат](vm-deployment.md#migrations) |
| `factory` | Каталог фабрики |
| `default_pipeline` | Пайплайн, который использует задача, если не указан другой (устаревший синоним: `default_preset`). Не может объявлять обязательные [входные параметры пайплайна](factory.md#pipeline-inputs) (входные параметры без `default:`) |
| `default_repository` | Репозиторий (`owner/name`), который **Новая задача** выбирает первым. Пусто — первый подключённый. Применяется через `m-factory reload` |
| `language` | Язык веб-интерфейса для всех, кто не выбрал свой в **Настройки → Интерфейс**: `ru` (по умолчанию) или `en`. Применяется через `m-factory reload`. Язык текстов агентов задаёт `language` в [`factory.yaml`](factory.md) |
| `run_timeout` | Предельное время одного прогона, если его пайплайн не задаёт своё |
| `retention_days` | Сколько дней хранить события активности завершённых прогонов, сохранённые патчи и строки прогресса неактивных тикетов (от `1` до `3650`, по умолчанию `30`). Очистка выполняется ежечасно на лидере control plane; тикеты, прогоны, этапы и активные задачи (`working`, `waiting`, `pr_ready`) сохраняются |
| `checkpoint_retention_days` | Сколько дней хранить checkpoint (снимки состояния) рабочих копий для завершённых или не ожидающих тикетов (от `1` до `3650`, по умолчанию `7`). Устаревшие checkpoint также удаляются сразу, когда тикет завершается, отменяется или успешно проходит более новый прогон; активные gate в состоянии `waiting` и активные задачи, которые можно возобновить, никогда не удаляются |
| `archive_after_days` | Через сколько дней после последнего изменения завершённая (`done`) или отменённая задача уходит из колонки **Готово** на доске в раздел **Архив** (от `1` до `3650`, по умолчанию `7`). Архив только прячет задачу с доски: она остаётся доступной по ссылке и в списке задач, ничего не удаляется. Не путать с `retention_days`, который стирает тяжёлые данные прогонов. Применяется через `m-factory reload` |
| `tls_cert`, `tls_key` | Обслуживать HTTPS и помечать cookie входа как Secure |
| `auth.gitea.enabled` | Включить вход пользователей через Gitea OAuth2. Требует `GITEA_OAUTH_CLIENT_ID` и `GITEA_OAUTH_CLIENT_SECRET` в окружении. См. [Gitea](gitea.md#sign-in-with-gitea) |
| `auth.disable_token_signin` | Отключить вход по токену через `POST /api/v1/session`. По умолчанию `true`, когда `auth.gitea.enabled` равен `true`, и `false` в остальных случаях |
| `auth.allow_token_only_public` | Разрешить вход только по токену, когда `public_url` не loopback-адрес. По умолчанию `false` |
| `auth.bootstrap_admin` | Первый аккаунт администратора в формате `gitea:<login>`. Переопределяется `M_FACTORY_BOOTSTRAP_ADMIN`. Перестаёт действовать после первого входа администратора |
| `gitea.url` | Экземпляр Gitea, например `https://gitea.example.com`. Обязателен, если задана секция `gitea:`. Изменение требует перезапуска |
| `gitea.handle` | Логин аккаунта раннера. Прогоны делают коммиты и push от его имени. Он не должен иметь возможности ни делать push, ни выполнять merge в защищённые ветки; каждый прогон проверяет это перед первым шагом |
| `gitea.repositories` | Репозитории, с которыми работает M-Factory. Их также можно добавить в Настройки → Проекты без перезапуска. Автоматизации из файлов ссылаются на репозитории из этого списка; автоматизации, созданные в UI, могут также использовать репозитории, добавленные в Настройки → Проекты |
| `gitea.auto_merge` | Управляет автоматическим merge pull request. По умолчанию включён (`true`): control plane мержит pull request с низким риском, когда проверки пройдены и `merge-gate` утвердил его с риском `low` (а в пайплайнах с шагом ревью ещё и `review` принял изменение). Pull request со средним и высоким риском остаются открытыми для человека. Задайте `false` для **режима наблюдения**: `merge-gate` комментирует свой вердикт, но не мержит. Шаги видят это значение как `M_FACTORY_AUTO_MERGE` |
| `gitea.steward_retries` | Максимальное число автоматических повторов **PR Steward** на задачу, когда открытый pull request не проходит CI или получает конфликт при merge (`DIRTY` или конфликтующее обновление ветки). По умолчанию `2`; `0` отключает; максимум `10`. Никогда не запускается, если после ревью человек сделал push коммитов |
| `gitea.ca_file` | Необязательный PEM-файл с центрами сертификации для экземпляра за частным CA. Изменение требует перезапуска |
| `github.url` | GitHub: `https://github.com` (по умолчанию, как только в секции задано что-то ещё) или адрес GitHub Enterprise Server. Изменение требует перезапуска. См. [GitHub](github.md) |
| `github.handle` | Логин аккаунта раннера на GitHub. Обязателен, если задана секция `github:`. Он не должен быть админом репозитория и не должен иметь возможности обновлять защищённые ветки; каждый прогон проверяет это перед первым шагом |
| `github.repositories` | Репозитории на GitHub, с которыми работает M-Factory. Имя не может повторять репозиторий из `gitea.repositories`. Их также можно добавить в Настройки → Проекты, выбрав хостинг |
| `github.auto_merge` | То же, что `gitea.auto_merge`, для задач на GitHub. По умолчанию `true` |
| `github.steward_retries` | То же, что `gitea.steward_retries`, для задач на GitHub. По умолчанию `2`; `0` отключает; максимум `10` |
| `gitea.single_account`, `github.single_account` | Один аккаунт и для раннеров, и для merge. По умолчанию `false`. Когда `true`, прогоны на этом хостинге не проверяют защиту веток, и агент может менять защищённые ветки сам. Только для песочниц, см. [Один аккаунт](github.md#single-account) |
| `github.ca_file` | Необязательный PEM-файл с центрами сертификации для GitHub Enterprise Server за частным CA. Изменение требует перезапуска |
| `gitea_issues.label` | Необязательный лейбл-триггер на открытых Gitea issues, который ставит задачу в очередь. По умолчанию `m-factory`. См. [Gitea issues](gitea-issues.md). Задачи из GitHub issues не запускаются: секции `github_issues` нет, и такой ключ останавливает запуск |
| `gitea_issues.allowed_users` | Обязательный непустой список логинов Gitea, если настроен `gitea_issues`. M-Factory просматривает хронологию каждого issue (события `label`) и запускает задачи только для issues, лейбл на которые поставил разрешённый пользователь (если автор неизвестен, задача не запускается). Комментарии разрешённых пользователей после запуска задачи вызывают дополнительные прогоны |
| `gitea_issues.repositories` | Необязательное подмножество `gitea.repositories`, в котором опрашиваются issues с лейблом. По умолчанию все репозитории из `gitea.repositories` |
| `gitea_issues.pipeline` | Необязательный пайплайн для задач из Gitea issues (устаревший синоним: `gitea_issues.preset`). По умолчанию `server.default_pipeline`. Не может объявлять обязательные [входные параметры пайплайна](factory.md#pipeline-inputs) (входные параметры без `default:`) |
| `gitea_issues.in_progress_label` | Необязательный лейбл, который ставится, пока M-Factory работает над issue, и снимается, когда задача возвращается, завершается ошибкой или заканчивается |
| `gitea_issues.poll_seconds` | Как часто M-Factory опрашивает Gitea issues, в секундах. Минимум `10`, по умолчанию `60` |
| `gitea_issues.max_jobs_per_hour` | Максимальное число задач, которые Gitea issues могут запустить за час. По умолчанию `10` |
| `notify.webhook` | Необязательный URL HTTP или HTTPS (переопределяется `NOTIFY_WEBHOOK_URL`), на который отправляется один JSON-запрос `POST`, когда задача останавливается на gate утверждения (`waiting`), когда в pull request нужен человек или когда задача завершается ошибкой. Отправляет совместимое со Slack поле `text`, а также `ticket_id`, `title`, `repo`, `state`, `created_by` и `url` (если задан `server.public_url`). Оповещения о gate содержат статический `gate.message` пайплайна и URL задачи; `gate.details`, промпты и вывод агентов никогда не отправляются |

<a id="reloading-without-a-restart"></a>

### Секция `ai`

Страница **AI** — чат с кодирующим агентом, который работает на машине control plane. Секция
необязательна: без неё отвечает Codex. Подробности и границы доступа — в [AI-чате](ai-chat.md).

| Ключ | Значение |
| --- | --- |
| `harness` | Агент, который отвечает: `codex` (по умолчанию) или `claude`. Pi и agy не подходят: у них нельзя ограничить запись одной папкой |
| `model` | Модель; пусто — модель harness по умолчанию |
| `timeout` | Предельное время одного ответа (от `1s` до `2h`, по умолчанию `15m`) |

Изменения секции применяются через `m-factory reload`.

### Перезагрузка без перезапуска

После изменения `config.yaml` или каталога фабрики перезапуск больше не нужен. Выполните
`m-factory reload` из каталога конфигурации (или передайте `--config`), чтобы работающий control
plane перечитал `config.yaml` и фабрику, не прерывая задачи в очереди или в работе:

```sh
m-factory reload
```

`m-factory reload` выводит, что изменилось. Если что-то в `config.yaml` или фабрике некорректно,
control plane отклоняет перезагрузку, сохраняет прежнее состояние и возвращает ошибку. Прогоны,
уже стоящие в очереди или выполняющиеся, сохраняют определение задачи, с которым они были
запущены; новые задачи используют перезагруженные конфигурацию и фабрику.

Чтобы перезагрузить удалённый control plane, передайте `--url` и `--token` (или задайте
`M_FACTORY_URL` и `M_FACTORY_TOKEN`) либо вызовите `POST /api/v1/reload` с полным токеном
оператора.

Следующие настройки по-прежнему вступают в силу только после перезапуска control plane (если при
перезагрузке они отличаются, `m-factory reload` называет их и не применяет):

- `server.listen`
- `server.public_url`
- `server.trusted_proxy_hops`
- `server.database`
- `server.tls_cert`
- `server.tls_key`
- `auth.*`
- `notify.webhook`
- `gitea.url`
- `gitea.ca_file`
- `github.url`
- `github.ca_file`
- появление или удаление секции `gitea:` или `github:` (новый хостинг подключается только после
  перезапуска)

Остальные ключи `gitea.*` и `github.*` (`handle`, `repositories`, `auto_merge`,
`steward_retries`) применяются перезагрузкой.

Переменные окружения, которые читает процесс control plane (`DATABASE_URL`, `GITEA_TOKEN`, `GITHUB_TOKEN`,
`GITEA_OAUTH_CLIENT_ID`, `GITEA_OAUTH_CLIENT_SECRET`, `M_FACTORY_BOOTSTRAP_ADMIN`,
`NOTIFY_WEBHOOK_URL`), после
изменения тоже требуют перезапуска.

<a id="merge-gate-observe-mode-and-per-repository-policy"></a>

### Merge gate, режим наблюдения и политика для отдельного репозитория

Пайплайн `default` запускает шаг `merge-gate` только для чтения после `publish` и перед `merge`,
чтобы оценить радиус возможного ущерба каждого pull request, прежде чем передать его control plane:

У каждого хостинга свой `auto_merge`: `gitea.auto_merge` для задач на Gitea и `github.auto_merge`
для задач на GitHub. Ниже `gitea.auto_merge` означает настройку хостинга задачи.

- **`gitea.auto_merge: true` (по умолчанию):** включает автоматический merge утверждённых pull
  request с низким риском. Control plane мержит pull request, только когда проверки CI пройдены и
  `merge-gate` утвердил его с риском `low` (а в пайплайнах, где шаг ревью запускается без
  `--without-review`, ещё и `review` принял изменение). Изменения со средним и высоким риском
  остаются открытыми для ревью человеком, а оценка gate публикуется комментарием в PR.
- **`gitea.auto_merge: false` (режим наблюдения):** запускает `merge-gate` в **режиме
  наблюдения**. Gate по-прежнему оценивает каждый pull request и публикует в Gitea комментарий с
  оценкой (`approve` или `human_review`, уровень риска и обоснование), но control plane никогда не
  мержит pull request. Используйте режим наблюдения, чтобы проверить и настроить политику merge
  перед включением автоматического merge.
- **Переопределение для отдельного репозитория:** по умолчанию `merge-gate` применяет
  `factory/prompts/merge-policy.md`. Закоммитьте `.m-factory/merge-policy.md` в ветку по умолчанию
  репозитория, чтобы переопределить политику для этого репозитория. Gate читает её из
  `origin/HEAD`, а не из ветки PR, поэтому pull request не может ослабить собственную политику.

Подробности о шаге см. в [Merge gate и политика](factory.md#merge-gate-and-policy), стартовые
шаблоны — в [Политики merge](merge-policies.md).

<a id="runner-runneryaml"></a>

## Раннер: runner.yaml

Описание каждого типа см. в [Раннеры](runners.md).

| Ключ | Значение |
| --- | --- |
| `control_plane` | Адрес control plane |
| `token_file` | Файл с токеном этого раннера |
| `data_directory` | Рабочие копии и активность; удаляются после каждого прогона |
| `slots` | Сколько прогонов одновременно |
| `labels` | Необязательные метки хоста, которые объявляет раннер (например, `[macos, arm64]`), для сопоставления с требованиями `runs_on` пайплайна или задачи. См. [Раннеры](runners.md#targeting-hosts-with-labels) |
| `env` | Переменные, передаваемые из окружения раннера в каждый шаг. См. [Раннеры](runners.md#what-steps-can-use) |
| `login` | Дать шагам домашний каталог пользователя ОС, чтобы инструмент мог использовать свой вход. Только для локальных раннеров |
| `docker.*` | Делает этот раннер защищённым раннером в контейнерах Docker (при желании с `runtime: runsc` для gVisor) |
| `kubernetes.*` | Делает этот раннер раннером Kubernetes |

<a id="tokens-invites-and-users"></a>

## Токены, приглашения и пользователи

```sh
m-factory token create <name>                # полный токен оператора: веб-приложение, API и MCP
m-factory token create <name> --scope run    # ограниченный токен бота: просмотр, запуск, утверждение, отклонение и отмена задач
m-factory token create <name> --scope read   # токен бота только для чтения: просмотр задач
m-factory token create <name> --runner       # токен раннера: брать прогоны и отчитываться о них
```

```sh
m-factory token list
m-factory token revoke <name>
```

При входе через Gitea OAuth приглашениями в команду и пользователями управляют так:

```sh
m-factory invite create --gitea <login> --role member   # admin, member или viewer
m-factory invite list
m-factory invite revoke <id>

m-factory user list
m-factory user set-role <id-or-login> <role>
m-factory user disable <id-or-login>
m-factory user enable <id-or-login>
```

Эти команды открывают базу данных напрямую (SQLite или `DATABASE_URL`), поэтому работают ещё до
запуска сервера. Отзыв токена или отключение пользователя завершает их активные сессии.

Полный токен оператора может всё, кроме получения прогонов. Ограниченный токен (`read` или `run`)
не может входить в веб-приложение и управлять токенами и проектами. Токен раннера может
запрашивать прогоны и отчитываться о своих прогонах, а на всё остальное получает 403. `init`
выдаёт раннеру `local` токен раннера. Токен, созданный до появления ролей у токенов, показывается
как `any` в `m-factory token list` и может делать и то и другое; замените его двумя токенами — по
одному каждого вида.

## API

Каждый маршрут требует `Authorization: Bearer <token>` или cookie входа, кроме `GET /healthz`,
`GET /readyz`, `GET /api/v1/auth/status`, `GET /auth/gitea/start`, `GET /auth/gitea/callback`,
`POST /api/v1/invites/prepare`, `POST /api/v1/session` и статических ресурсов. Маршруты описаны в
[дизайн-документе](designs/m-factory-redesign.md#access).
`GET /metrics` отдаёт метрики Prometheus любому токену с правом чтения, а `GET /healthz` (процесс
жив) и `GET /readyz` (база отвечает) служат пробами; см. [Наблюдаемость](observability.md).
