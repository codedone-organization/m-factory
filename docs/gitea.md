# Gitea

M-Factory работает с репозиториями, размещёнными в [Gitea](https://about.gitea.com/). Задачи
клонируют репозиторий из Gitea, пушат ветку и открывают pull request, а control plane
(управляющий сервер) мержит его, как только правила это позволяют. На этой странице описано,
как настроить Gitea для M-Factory. Тот же экземпляр M-Factory может одновременно работать с
репозиториями на GitHub: см. [GitHub](github.md).

<a id="two-accounts"></a>
## Два аккаунта

M-Factory использует два аккаунта Gitea, а защита веток разделяет их права.

| Аккаунт | Где хранится токен | Права в Gitea | Что делает |
| --- | --- | --- | --- |
| Аккаунт раннера (`gitea.handle`) | На каждом раннере, как `GITEA_TOKEN` | Соавтор с правом записи в репозиториях | Клонирует, пушит ветки `m-factory/*`, открывает pull request и комментирует их |
| Аккаунт для merge | Только на control plane, как `GITEA_TOKEN` | Соавтор с правом записи, внесён в список разрешённых для merge каждой защищённой ветки | Мержит pull request, обновляет ветки, читает проверки, ревью и issue |

Агент работает с токеном раннера. Он может открыть pull request, но не может пушить в
ветку по умолчанию или смержить собственный pull request: Gitea отклоняет и то, и другое.
Мержить может только control plane, и только после того, как его правило merge (auto-merge
включён, merge gate оценил риск как низкий, проверки прошли) это разрешит.

Токен control plane никогда не попадает на раннер, а токен раннера никогда не попадает на
control plane. Задайте обоим токенам срок действия и используйте аккаунты, у которых нет
других доступов.

<a id="run-gitea"></a>
## Запуск Gitea

Подойдёт любая Gitea версии 1.22 или новее. Чтобы попробовать на одной машине с Podman (или Docker):

```sh
podman volume create gitea-data
podman run -d --name gitea --restart=always -p 3000:3000 -p 2222:2222 -v gitea-data:/data \
  -e GITEA__database__DB_TYPE=sqlite3 \
  -e GITEA__security__INSTALL_LOCK=true \
  -e GITEA__server__ROOT_URL=http://localhost:3000/ \
  -e GITEA__service__DISABLE_REGISTRATION=true \
  -e GITEA__actions__ENABLED=true \
  docker.io/gitea/gitea:1.24
```

Создайте администратора и два аккаунта:

```sh
podman exec -u git gitea gitea admin user create --admin --username gitea-admin --email admin@localhost --random-password
podman exec -u git gitea gitea admin user create --username m-factory-bot --email bot@localhost --random-password
podman exec -u git gitea gitea admin user create --username m-factory-merger --email merger@localhost --random-password
```

Создайте токен для каждого из двух аккаунтов:

```sh
podman exec -u git gitea gitea admin user generate-access-token --username m-factory-bot \
  --token-name m-factory --scopes write:repository,write:issue,read:user --raw
podman exec -u git gitea gitea admin user generate-access-token --username m-factory-merger \
  --token-name m-factory --scopes write:repository,write:issue,read:user --raw
```

Добавьте оба аккаунта в каждый репозиторий как соавторов с доступом **Write** (в репозитории
**Settings → Collaborators**).

<a id="protect-the-branches"></a>
## Защита веток

Для каждого репозитория откройте **Settings → Branches** и добавьте правило для ветки по
умолчанию (и для любой ветки, в которую задачи нацелены через `base_branch`):

- **Push:** отключите push или разрешите его только людям. Аккаунт раннера не добавляйте.
- **Merge allowlist:** включите и добавьте только аккаунт для merge (и людей или команды,
  которые мержат вручную).
- **Status checks:** включите и перечислите свои контексты CI, чтобы Gitea отклоняла merge,
  пока CI падает.

M-Factory это проверяет:

- В каждом прогоне, перед первым шагом, раннер спрашивает у Gitea, может ли его собственный
  токен пушить в ветку, на которую нацелена задача, или мержить в неё, и останавливает прогон,
  если может, а также если ветка не защищена или не существует.
- Control plane проверяет, что каждая ветка защищена и что его собственный токен может
  мержить. **Настройки → Обзор** и **Настройки → Хостинги** в веб-приложении показывают, чего не
  хватает каждому репозиторию.

<a id="configure-m-factory"></a>
## Настройка M-Factory

В `config.yaml` указываются инстанс, аккаунт раннера и репозитории:

```yaml
gitea:
  url: https://gitea.example.com
  handle: m-factory-bot
  repositories: [acme/app]
  auto_merge: true
  steward_retries: 2
  # ca_file: /etc/m-factory/gitea-ca.pem   # инстанс за частным CA
```

`m-factory init --gitea-url https://gitea.example.com --handle m-factory-bot --repo acme/app`
записывает то же самое.

Запустите control plane с токеном аккаунта для merge, а каждый раннер — с токеном аккаунта
раннера:

```sh
GITEA_TOKEN=<merging account token> m-factory start
GITEA_TOKEN=<runner account token> m-runner start
```

Перед первой задачей проверьте раннер на репозитории:

```sh
GITEA_TOKEN=<runner account token> m-runner check --repo acme/app --gitea-url https://gitea.example.com
```

Команда выполняет один шаг, который обращается к репозиторию, после той же проверки веток,
что делается в каждом прогоне.

Для изменения `gitea.url` и `gitea.ca_file` нужен перезапуск. Остальное перезагружается
командой `m-factory reload`.

<a id="ci"></a>
## CI

Gitea Actions (или любая CI, которая публикует статусы коммитов) сообщает о проверках в pull
request. Наблюдение за merge читает последний статус каждого контекста на head-коммите pull
request: `success` и `warning` считаются пройденными, `failure` и `error` — проваленными, а при
`pending` M-Factory ждёт. Репозиторий без статусов считается репозиторием без проверок, если
за 150 секунд не появилось ни одного статуса.

Tripwire (защитная проверка) считает изменения в `.gitea/workflows/` и `.github/workflows/`
(которые Gitea Actions тоже запускает) высоким риском.

<a id="runners-in-containers"></a>
## Раннеры в контейнерах

Docker-раннеры передают `GITEA_TOKEN` в каждый контейнер. Kubernetes-раннеры читают его из
Secret агента, а egress-прокси должен пропускать хост Gitea: добавьте его в `allowed_hosts`.
Песочница проверяет, что может достучаться до Gitea через прокси, и, если не может, завершается
с ошибкой и подсказкой, как это исправить. Раннер доверяет системному хранилищу сертификатов;
частный CA устанавливайте туда.

<a id="sign-in-with-gitea"></a>
## Вход через Gitea

Gitea — провайдер OAuth2. Чтобы люди могли входить в веб-приложение со своими аккаунтами
Gitea, создайте в Gitea приложение OAuth2 (**Settings → Applications**) с redirect URI
`<server.public_url>/auth/gitea/callback`, затем:

```yaml
server:
  public_url: https://m-factory.example.com
auth:
  gitea:
    enabled: true
  bootstrap_admin: gitea:<your login>
```

и задайте `GITEA_OAUTH_CLIENT_ID` и `GITEA_OAUTH_CLIENT_SECRET` там, где работает control plane.
Браузеры пользователей должны иметь доступ к `gitea.url`.
