# GitHub

M-Factory работает с репозиториями на [GitHub](https://github.com): на github.com и на GitHub
Enterprise Server (GHES). Один control plane (управляющий сервер) и одни раннеры ведут задачи
в репозиториях GitHub и [Gitea](gitea.md) одновременно: хостинг выбирается для каждого
репозитория. На этой странице описано, как настроить GitHub для M-Factory.

## Что работает

Полный цикл задачи такой же, как на Gitea:

- клон репозитория и ветка задачи `m-factory/<job-id>`;
- push ветки и pull request от имени аккаунта раннера;
- ожидание проверок CI: check runs (GitHub Actions) и commit statuses;
- merge gate, комментарий с вердиктом и лейбл `merge-gate:*` на pull request;
- merge от имени аккаунта merger, только при включённом `auto_merge`, риске `low` и зелёном CI;
- PR Steward при упавшем CI или конфликте;
- проверка границы доступа перед каждым прогоном.

Не поддерживаются:

- **Запуск задач из GitHub issues.** Секции `github_issues:` нет, и такой ключ в `config.yaml`
  останавливает запуск как неизвестный. Задачи для репозиториев GitHub запускаются из
  веб-приложения, [run API](run-api.md), [MCP](mcp.md), и расписания.
  [Gitea issues](gitea-issues.md) работают как раньше.
- **Вход через GitHub.** Люди входят по токену или [через Gitea](gitea.md#sign-in-with-gitea).
- **GitHub App.** Только токены двух аккаунтов.

M-Factory обращается к GitHub через REST API (`https://api.github.com`, для GHES
`<github.url>/api/v3`), GraphQL (`https://api.github.com/graphql`, для GHES
`<github.url>/api/graphql`) и Git по HTTPS. SSH и `gh` CLI не используются.

<a id="two-accounts"></a>
## Два аккаунта

M-Factory использует два аккаунта GitHub, а защита ветки разделяет их права.

| Аккаунт | Где хранится токен | Права в репозитории | Что делает |
| --- | --- | --- | --- |
| Аккаунт раннера, бот (`github.handle`) | На каждом раннере, как `GITHUB_TOKEN` | Write, не Admin. Не может обновлять защищённую ветку | Клонирует, пушит ветки `m-factory/*`, открывает pull request, комментирует их и ставит лейблы |
| Аккаунт merger | Только на control plane, как `GITHUB_TOKEN` | Write. Единственный, кто может обойти ограничение обновлений ветки | Мержит pull request, обновляет ветки, читает проверки и ревью, публикует комментарии |

Зачем два: агент работает с токеном раннера и может делать с ним всё, что разрешает токен.
Если бот может обновить ветку по умолчанию, агент может смержить свой pull request через API в
обход merge gate и CI. Поэтому боту запрещено обновлять защищённую ветку, а мержит только
control plane с токеном merger, и только когда правило merge это разрешает.

Токен control plane никогда не попадает на раннер, а токен раннера никогда не попадает на
control plane. Задайте токенам срок действия и используйте аккаунты без других доступов.

<a id="single-account"></a>
### Один аккаунт (`single_account`)

Для песочницы можно обойтись одним аккаунтом: он и открывает, и мержит pull request.

```yaml
github:
  handle: codedone-bot
  repositories: [acme/sandbox]
  single_account: true
```

Один и тот же токен задаётся как `GITHUB_TOKEN` и на раннере, и на control plane. Защита ветки
тогда не нужна, а прогоны не проверяют границу перед первым шагом. Цена: агент технически может
пушить в `main` и мержить сам, в обход merge gate, проверок CI и утверждений на gate — они
становятся договорённостью, а не защитой. «Настройки → Хостинги» показывают это предупреждением.
Не включайте `single_account` для репозиториев, которым нужна защита. Настройка есть и у
`gitea:` и применяется через `m-factory reload`.

<a id="set-it-up"></a>
## Настройка

### 1. Организация

Держите репозитории в организации. Так проще и надёжнее:

- Классическая защита ветки с **Restrict who can push to matching branches** есть только у
  репозиториев организаций.
- Список обхода ruleset (bypass list) принимает роли, команды и приложения, а не отдельных
  пользователей. В организации можно завести команду, в которой только merger, и разрешить
  обход ей одной. В личном репозитории команд нет, и обход можно разрешить только по роли
  **Repository admin**, а её имеет лишь владелец. Тогда merger — это сам владелец, и
  **Настройки → Хостинги** предупредят, что он админ.
- Rulesets для приватного личного репозитория доступны только с GitHub Pro.

Для личного репозитория единственный вариант — ruleset **Restrict updates**.

### 2. Аккаунты

Создайте два машинных аккаунта, например `acme-m-factory-bot` и `acme-m-factory-merger`.
Сделайте их членами организации: внешний соавтор (outside collaborator) может использовать
fine-grained token только для публичных репозиториев организации.

### 3. Доступ к репозиториям

Дайте обоим аккаунтам роль **Write** в каждом подключённом репозитории (**Settings →
Collaborators and teams**). Не давайте боту **Maintain** или **Admin**: админ может сам
изменить защиту ветки, и прогон с таким токеном не запустится.

В организации создайте команду, например `m-factory-mergers`, только с аккаунтом merger. Она
понадобится в списке обхода ruleset.

<a id="protect-the-branches"></a>
### 4. Защита ветки

Защитите ветку по умолчанию и каждую ветку, в которую задачи нацелены через `base_branch`.
Подходит любой из двух способов.

У **приватного** репозитория организации на бесплатном плане GitHub нет ни rulesets, ни
классической защиты веток: API отвечает 403 «Upgrade to GitHub Pro or make this repository
public to enable this feature». M-Factory читает это как «правил нет», то есть ветка не
защищена. Для двух аккаунтов нужен платный план (Team) или публичный репозиторий; на
бесплатном плане с приватным репозиторием работает только [один аккаунт](#single-account).

**Ruleset (рекомендуется).** **Settings → Rules → Rulesets → New branch ruleset**:

- **Enforcement status:** `Active`. Ruleset в режиме `Evaluate` ничего не блокирует, и M-Factory
  его не учитывает.
- **Target branches:** ветка по умолчанию (`Include default branch`) и ваши `base_branch`.
- **Restrict updates:** включите. Это правило запрещает обновлять ветку всем, кроме списка
  обхода, в том числе merge pull request.
- **Bypass list:** только команда merger (в личном репозитории — роль `Repository admin`), режим
  `Always allow` или `For pull requests only`. Не добавляйте роли `Write` или `Maintain`: в них
  входит бот.
- **Require status checks to pass:** по желанию, перечислите проверки CI.

**Классическая защита (только организации).** **Settings → Branches → Add branch protection
rule**:

- **Branch name pattern:** ветка по умолчанию.
- **Restrict who can push to matching branches:** включите и оставьте в списке только merger
  (и людей, которые мержат вручную). Бота в списке быть не должно.
- **Require status checks to pass before merging:** по желанию.

**Одного «Require a pull request before merging» мало.** Это правило запрещает только прямой
push. Бот с ролью Write всё равно может смержить собственный pull request через API, поэтому
M-Factory такую защиту отклоняет: «branch main lets acme-m-factory-bot merge pull requests into
it». Нужен запрет обновлений: **Restrict updates** или **Restrict who can push**.

Если включить обязательные одобрения ревью (**Require approvals**), GitHub не даст merger
смержить pull request без одобрения человека, если merger не может обойти это правило. Вердикт
ревью M-Factory одобрением GitHub не считается.

M-Factory это проверяет:

- В каждом прогоне, перед первым шагом, раннер спрашивает у GitHub от имени своего токена:
  не админ ли бот, защищена ли ветка, на которую нацелена задача, и может ли бот пушить в неё
  или мержить в неё. Прогон останавливается, если бот может, если ветка не защищена или не
  существует, а также если токен не может прочитать настройки защиты.
- Control plane проверяет, что каждая ветка по умолчанию защищена и что merger может в неё
  мержить. **Настройки → Обзор** и **Настройки → Хостинги** показывают, чего не хватает каждому
  репозиторию.

Как это читается: rulesets — через REST (`GET /repos/{owner}/{repo}/rules/branches/{branch}`
и `GET /repos/{owner}/{repo}/rulesets/{id}`, поле `current_user_can_bypass`), классическая
защита — через GraphQL (`refUpdateRule { viewerCanPush }`). Детали классической защиты требуют
прав админа, а этот вопрос GitHub отвечает любому, кто может читать репозиторий. Бот считается
запертым, если `current_user_can_bypass` равно `never` у активного ruleset с **Restrict
updates**, или если `viewerCanPush` ложно. Если GitHub не сообщает о праве обхода, M-Factory
считает, что бот может обойти ruleset.

<a id="tokens"></a>
### 5. Токены

Создайте для каждого аккаунта fine-grained personal access token (**Settings → Developer
settings → Personal access tokens → Fine-grained tokens**):

- **Resource owner:** организация, а не личный аккаунт бота. Токен с владельцем-аккаунтом
  только читает публичные репозитории организации, и push отклоняется с 403.
- **Repository access:** **Only select repositories** — подключённые репозитории. Вариант
  «Public repositories (read-only)» не подходит: он не даёт записи, а приватных репозиториев
  не видит вовсе. «All repositories» работает, но открывает агенту все репозитории организации,
  куда бот может писать.
- **Expiration:** задайте срок. Организации часто запрещают токены со сроком больше 366 дней,
  и тогда GitHub отвечает 403 «forbids access via a fine-grained personal access tokens if the
  token's lifetime is greater than 366 days».
- Если организация требует одобрения токенов, токен работает только после одобрения владельцем
  (**Organization → Settings → Personal access tokens → Pending requests**). До одобрения он
  может только читать публичные репозитории.

Права (Repository permissions):

| Право | Бот (раннер) | Merger (control plane) | Зачем |
| --- | --- | --- | --- |
| Metadata | Read | Read | Репозиторий, ветки, rulesets и правила ветки для проверки границы. GitHub включает его всегда |
| Contents | Read and write | Read and write | Бот: клон и push ветки задачи. Merger: merge и удаление ветки после merge |
| Pull requests | Read and write | Read and write | Бот: найти и открыть pull request. Merger: прочитать pull request и ревью, смержить, обновить ветку (`update-branch`) |
| Issues | Read and write | Read and write | Комментарии и лейблы pull request идут через Issues API: вердикт merge gate и лейбл `merge-gate:*` от бота, комментарии control plane от merger |
| Commit statuses | — | Read | Статусы коммитов на head pull request |
| Actions | — | Read | Результаты GitHub Actions на head pull request. Права «Checks» у fine-grained токенов нет: check runs читаются и без него |
| Workflows | — | — | Нужно обоим, только если задачи меняют `.github/workflows/`: без него GitHub отклоняет push и merge таких изменений |

Administration не нужно: ни одному аккаунту не нужен доступ к настройкам репозитория. Если
проверка границы всё же пишет «the token needs read access to the repository's metadata and
administration settings», сначала проверьте, что токен выдан на этот репозиторий. Право
Administration: Read-only не делает аккаунт админом репозитория и границу не нарушает.

Проверить, что токен может писать, не меняя репозиторий:

```sh
curl -s -o /dev/null -w '%{http_code}\n' -u "x-access-token:$GITHUB_TOKEN" \
  'https://github.com/acme/app.git/info/refs?service=git-receive-pack'
```

`200` — push разрешён, `403` — токен только читает (см. пункты выше).

Можно использовать и classic token со scope `repo` (и `workflow`, если задачи меняют workflow),
но он даёт доступ ко всем репозиториям аккаунта.

<a id="configure-m-factory"></a>
### 6. config.yaml

Секция `github:` устроена так же, как `gitea:`. Обе можно задать одновременно:

```yaml
gitea:
  url: https://gitea.example.com
  handle: m-factory-bot
  repositories: [team/service]

github:
  # url: https://ghe.example.com     # только для GHES; по умолчанию https://github.com
  handle: acme-m-factory-bot         # аккаунт раннера на GitHub
  repositories: [acme/app]
  auto_merge: true
  steward_retries: 2
  # ca_file: /etc/m-factory/ghe-ca.pem   # GHES за частным CA
```

- `github.url` по умолчанию `https://github.com`, как только в секции задано что-то ещё.
- `github.handle` обязателен, когда секция задана.
- Каждый репозиторий принадлежит одному хостингу. Имя `owner/name` должно быть уникальным среди
  всех хостингов: одно и то же имя в `gitea.repositories` и `github.repositories` останавливает
  запуск, а **Настройки → Проекты** не дают подключить имя, которое уже есть на другом хостинге.
- `m-factory init` пока записывает только секцию `gitea:`; секцию `github:` добавьте вручную.

Все ключи описаны в [Конфигурации](configuration.md#control-plane-configyaml).

### 7. Токены в окружении

Control plane читает токен merger из `GITHUB_TOKEN`, раннер — токен бота из своего
`GITHUB_TOKEN`. Если используется и Gitea, рядом остаётся `GITEA_TOKEN`:

```sh
GITHUB_TOKEN=<merger token> GITEA_TOKEN=<gitea merger token> m-factory start
GITHUB_TOKEN=<bot token> GITEA_TOKEN=<gitea bot token> m-runner start
```

Control plane без `GITHUB_TOKEN` запускается с предупреждением: задачи на GitHub не
мержатся, а **Настройки** объясняют почему. Gitea при этом работает. Раннер без `GITHUB_TOKEN`
останавливает прогон на репозитории GitHub с сообщением, какой токен задать.

Раннер берёт токен по хостингу прогона. Шаги получают:

| Переменная | Значение |
| --- | --- |
| `M_FACTORY_FORGE` | `github` или `gitea` |
| `M_FACTORY_FORGE_URL` | Адрес хостинга, например `https://github.com` |
| `M_FACTORY_REPOSITORY` | Репозиторий задачи, `owner/name` |
| `GITHUB_TOKEN` | Токен бота. Для задач на Gitea вместо него `GITEA_TOKEN` и `M_FACTORY_GITEA_*` |

Git получает токен через credential helper с пользователем `x-access-token`. Helper отвечает
только для хоста и пути репозитория задачи; токен не попадает в конфигурацию Git, аргументы и
URL удалённых репозиториев.

<a id="runners-in-containers"></a>
### 8. Раннеры в контейнерах

- **Локальный раннер** читает `GITHUB_TOKEN` из своего окружения в каждом прогоне на GitHub.
- **Docker** передаёт в контейнер только токен хостинга прогона: `GITHUB_TOKEN` для GitHub,
  `GITEA_TOKEN` для Gitea.
- **Kubernetes** берёт токены из Secret агента. Положите туда `GITHUB_TOKEN` (и `GITEA_TOKEN`,
  если используете Gitea); шаг получает только токен своего хостинга. Egress-прокси должен
  пропускать `github.com` и `api.github.com` (для GHES — хост `github.url`): добавьте их в
  `allowed_hosts`. Песочница перед стартом проверяет оба хоста и останавливает прогон, если
  какой-то из них закрыт.

См. [Раннеры](runners.md).

<a id="verify"></a>
### 9. Проверка

```sh
GITHUB_TOKEN=<bot token> m-runner check --forge github --repo acme/app
GITHUB_TOKEN=<bot token> m-runner check --forge github --url https://ghe.example.com --repo acme/app
```

Команда делает ту же проверку границы, что и каждый прогон, и выполняет один шаг, который
обращается к репозиторию. Затем откройте **Настройки → Хостинги**: у GitHub должен быть виден
аккаунт merger, а у каждого репозитория — защищённая ветка, право merge и ни одного
предупреждения.

<a id="ci"></a>
## CI

M-Factory ждёт проверки на head-коммите pull request и объединяет в один список check runs
(GitHub Actions и другие приложения) и commit statuses. Для каждого имени берётся последний
результат.

Fine-grained токен не может читать check runs в приватном репозитории: у таких токенов нет
права «Checks», и GitHub отвечает 403 «Resource not accessible by personal access token». Тогда
M-Factory читает запуски GitHub Actions по коммиту (`/actions/runs?head_sha=…`, нужно право
Actions: Read) и считает их так же, как check runs. Проверки других приложений, которые пишут
только check runs, при этом не видны. Если не читаются и запуски Actions, M-Factory не мержит и
повторяет проверку.

| Источник | Пройдено | Провалено | Ожидание |
| --- | --- | --- | --- |
| Check run | `completed` с `success`, `neutral` или `skipped` | `completed` с любым другим итогом: `failure`, `cancelled`, `timed_out`, `action_required`, `startup_failure`, `stale` и неизвестные | Не `completed` |
| Commit status | `success` | `failure`, `error` | `pending` |

Если за 150 секунд на pull request не появилось ни одной проверки, репозиторий считается
репозиторием без проверок. Когда защита ветки требует актуальную ветку, control plane
обновляет ветку pull request (`update-branch`), и проверки должны пройти заново. Конфликт
передаётся PR Steward.

Merge выполняется на том head-коммите, который видел gate (`sha` в запросе merge): если ветка
изменилась, GitHub откажет. Способ merge — первый разрешённый в репозитории из merge-коммита,
squash и rebase. После merge control plane удаляет ветку задачи.

Tripwire считает изменения в `.github/workflows/` высоким риском и передаёт их человеку.

GitHub ограничивает число запросов на токен. При исчерпании лимита M-Factory ждёт по
заголовкам `Retry-After` и `X-RateLimit-*`; лимит одного хостинга не останавливает работу с
другим.

<a id="troubleshooting"></a>
## Если что-то не работает

Сообщения ниже — как их пишет M-Factory; `<branch>`, `<bot>` и `<merger>` — ваши значения.

**Прогон останавливается перед первым шагом** с текстом «`<repo>`: … The run stops here, because
an agent with this runner's GITHUB_TOKEN could change `<branch>` without the merge gate»:

| Причина в сообщении | Что сделать |
| --- | --- |
| `<bot> is an admin of the repository, so it could change or get around the protection of <branch>; give it write access only` | Понизьте бота до Write |
| `branch <branch> is not protected, so an agent could push to it` | Защитите ветку: [Защита ветки](#protect-the-branches) |
| `branch <branch> lets <bot> push to it; add a ruleset that restricts updates …` | Включите **Restrict updates** без обхода для бота или **Restrict who can push** без бота в списке |
| `branch <branch> lets <bot> merge pull requests into it; restrict updates …` | Защита есть, но только «Require a pull request». Добавьте **Restrict updates** или **Restrict who can push** |

**Прогон не может прочитать защиту:** «check branch protection on `<repo>`: GitHub read branch
rules failed (…): cannot read the rules for branch `<branch>` (…); the token needs read access
to the repository's metadata and administration settings». То же для `ruleset <id>` и `branch
protection of <branch>`. Токен не видит репозиторий или его настройки: проверьте, что токен
выдан на этот репозиторий, не истёк и одобрен организацией. На GHES без API rulesets эта
проверка не пройдёт.

**Ветка задачи не существует:** «target base branch "`<branch>`" does not exist on `<repo>`;
create and protect it in GitHub, or start the job on an existing branch».

**У раннера нет токена:** «no code host token: set GITHUB_TOKEN on the runner to a token for the
runner account (github.handle) to work on `<repo>`».

**Настройки → Хостинги показывают проблему у репозитория:**

| Сообщение | Что сделать |
| --- | --- |
| `branch <branch> is not protected, so an agent could push to it` | Защитите ветку |
| `branch <branch> does not let <merger> merge; let it bypass the ruleset that restricts updates, or add it to the branch's push restrictions` | Добавьте команду merger в список обхода ruleset или merger в **Restrict who can push** |
| `<merger> is an admin of this repository, so it can get around branch protection. …` (предупреждение) | Дайте merger роль Write и право обхода ruleset |
| `github: set GITHUB_TOKEN to a token for the account that merges into protected branches` | Задайте `GITHUB_TOKEN` на control plane и перезапустите его |
| `… cannot sign in to GitHub: …` | Проверьте `github.url` и токен merger |
| `… could not read this repository from GitHub: …` | Выдайте токену merger доступ к репозиторию. Пустой репозиторий без ветки по умолчанию тоже не читается: сделайте первый коммит |

**Merge или push отклонён:** «GitHub refused the merge: …» или «GitHub rejected the push: …».
Дальше идёт ответ GitHub. Частые причины: обязательные одобрения ревью, обязательные проверки,
которые не прошли, изменения в `.github/workflows/` без права Workflows.

**config.yaml не загружается:**

- «repository `<name>` is listed in both gitea.repositories and github.repositories …» — оставьте
  репозиторий в одной секции.
- «github.handle is required: the login of the account runners use» — задайте `github.handle`.
- «unknown key github_issues on line …» — запуск задач из GitHub issues не поддерживается;
  уберите секцию.

**Kubernetes:** «the sandbox proxy does not let the run reach the code host at
api.github.com:443; add api.github.com to allowed_hosts» — добавьте названный хост в
`allowed_hosts`. Для github.com нужны оба: `github.com` и `api.github.com`.
