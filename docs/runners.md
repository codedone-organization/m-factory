# Раннеры

Раннер берёт задачи у control plane (управляющего сервера) и выполняет их шаги. Раннеров можно
добавить сколько угодно. Control plane не принимает никаких решений в зависимости от того, где
выполняется прогон. Каждому раннеру нужен собственный токен и сетевой доступ к control plane.
Входящий маршрут к нему не нужен.

```sh
m-factory token create mac-mini --runner
```

Токен раннера позволяет брать прогоны и отчитываться о своих прогонах, и больше ничего. С ним
нельзя войти в веб-приложение или пользоваться API. Сохраните выведенный токен в файл, указанный в
`token_file`, доступный для чтения только пользователю раннера.

Обновляйте control plane и раннеры одновременно.

<a id="local-runner"></a>

## Локальный раннер

Каждый шаг — это процесс на этой машине в отдельной рабочей копии, с отдельным домашним каталогом
для каждого прогона и окружением, собранным по списку разрешённых переменных. Используйте
выделенный аккаунт ОС.

```yaml
control_plane: http://10.0.0.5:7331
token_file: .m-factory/runner.token
data_directory: .m-factory/runner
slots: 2
labels: [macos, arm64]   # необязательно; нацеливайте задачи на этот хост через runs_on
env: [ANTHROPIC_API_KEY]
```

`slots` — сколько задач раннер выполняет одновременно. Задайте токен аккаунта раннера для
каждого хостинга, с которым работаете: `GITEA_TOKEN` для Gitea (см. [Gitea](gitea.md#two-accounts))
и `GITHUB_TOKEN` для GitHub (см. [GitHub](github.md#two-accounts)). Раннер берёт токен по хостингу
прогона. Затем:

```sh
m-runner check --repo owner/name                    # Gitea
m-runner check --repo owner/name --forge github     # GitHub; для GHES добавьте --url
```

```sh
m-runner start
```

`runner check` выполняет один шаг, который обращается к репозиторию с токеном раннера. В Linux
используйте `deploy/systemd/m-factory-runner.service`, чтобы при падении раннера его шаги
останавливались вместе с ним.

<a id="what-steps-can-use"></a>

### Что доступно шагам

Шаг получает `PATH`, `LANG`, `TMPDIR`, переменные прокси и CA, токен хостинга задачи (`GITEA_TOKEN`
или `GITHUB_TOKEN`) с помощником учётных данных (credential helper) для репозитория задачи,
`M_FACTORY_FORGE`, `M_FACTORY_FORGE_URL` и `M_FACTORY_REPOSITORY`, переменные,
которые задаёт M-Factory (см. [Файлы фабрики](factory.md#what-a-step-gets)), и переменные,
перечисленные в `env`. Больше ничего из окружения раннера в шаг не попадает. Раннер отказывается
запускаться, если переменная из `env` не задана.

`HOME` — отдельный каталог, который удаляется после задачи. С `login: true` шаги вместо этого
получают собственные `HOME`, `USER` и `LOGNAME` пользователя ОС, чтобы инструмент вроде Claude Code
мог использовать вход, выполненный на этой машине. См. [Учётные данные](credentials.md).

<a id="which-jobs-a-runner-takes"></a>

### Какие задачи берёт раннер

При запуске локальный раннер ищет в своём `PATH` `agy`, `claude`, `codex` и `pi`. Он берёт только
те задачи, у которых все агенты пайплайна используют найденные им harness (среды запуска агента),
поэтому задача, которой нужен Antigravity, ждёт раннер, где он есть, а не завершается ошибкой на
раннере без него. Агент с собственной `command` не проверяется. Чтобы harness учитывался, установите
его и перезапустите раннер.

Раннер Docker при запуске проверяет свой образ на наличие `agy`, `claude`, `codex` и `pi` (если
только `docker.harnesses` не перечисляет их явно), поэтому показывает harness образа на странице
Раннеры и берёт только те задачи, которые может выполнить его образ.

Раннер Kubernetes берёт любую задачу, метки `runs_on` которой он объявляет, потому что набор harness определяет его образ.

<a id="targeting-hosts-with-labels"></a>

### Выбор хостов по меткам

Задайте `labels:` в `runner.yaml`, чтобы объявить возможности хоста, например `macos`, `gpu`, `vpc` или `k8s`. У меток обрезаются пробелы по краям, они приводятся к нижнему регистру, дубликаты удаляются, а значения проверяются на соответствие `[a-z0-9][a-z0-9._-]*`.

```yaml
control_plane: http://10.0.0.5:7331
labels: [macos, arm64, xcode-16]
```

Пайплайн (через `runs_on:` в `factory/factory.yaml` или в `factory/pipelines/*.yaml` при раскладке по каталогам / в устаревшем `factory/presets/*.yaml`) или запрос задачи/автоматизации (через `runs_on` в API или во front matter автоматизации) может требовать одну или несколько меток. Раннер берёт задачу, только если объявляет **все** метки из списка `runs_on` задачи. Задачи без `runs_on` подходят любому раннеру.

Страница Раннеры показывает harness и метки каждого раннера. Когда ни один раннер в сети не может
выполнить пайплайн, обзор в Настройках сообщает, какого harness или метки не хватает. Задачи в
очереди, которые ждут такой раннер, перечислены на странице Раннеры и на странице задачи вместе с
harness или метками, которых они ждут. Вызов `m-runner agent <name>` в комментарии shell не
учитывается.

<a id="docker-runner"></a>

## Раннер Docker

Выполняет каждую задачу во временном защищённом контейнере на одном хосте Linux или macOS, без
Kubernetes. Добавьте блок `docker:` в `runner.yaml` (если не указывать ни `docker:`, ни
`kubernetes:`, локальный раннер на «голом железе» работает как прежде).

Образы контейнеров M-Factory не публикуются: `ghcr.io/codedone-organization/m-factory-runner` в
примерах ниже — только образец имени. Соберите образ раннера сами из
[`deploy/kubernetes/runner.Dockerfile`](../deploy/kubernetes/runner.Dockerfile), запушьте его в
свой реестр и укажите его в `image:`:

```sh
docker build -f deploy/kubernetes/runner.Dockerfile -t registry.example/m-factory-runner:local .
docker push registry.example/m-factory-runner:local
```

```yaml
control_plane: http://10.0.0.5:7331
token_file: .m-factory/runner.token
data_directory: .m-factory/runner
slots: 2

docker:
  image: ghcr.io/codedone-organization/m-factory-runner:latest
  runtime: ""            # по умолчанию обычный Docker (runc); задайте "runsc" для gVisor
  network: ""            # необязательная сеть Docker (например, внутренний bridge с egress-прокси)
  proxy_url: ""          # необязательный URL HTTP egress-прокси
  memory: "4g"           # лимит памяти контейнера по умолчанию
  cpus: 2                # лимит CPU по умолчанию
  pids_limit: 512        # защита от fork-бомб
  env: [ANTHROPIC_API_KEY]
  # harnesses: [claude, codex]  # необязательно; если не задано, определяется по образу
```

<a id="hardened-defaults"></a>

### Защищённые настройки по умолчанию

Каждый прогон в Docker запускает новый контейнер со следующими параметрами:

- `--rm`, чтобы контейнер удалялся сразу после завершения прогона
- `--user` не root, совпадающий с пользователем раннера (или `1000:1000`, если раннер запущен от root)
- корневая файловая система `--read-only`
- `--cap-drop=ALL` и `--security-opt=no-new-privileges`
- `--pids-limit` (по умолчанию `512`), `--memory` (по умолчанию `4g`) и `--cpus` (по умолчанию `2`)
- изолированные для каждого прогона монтирования для рабочей копии, control-каталога, домашнего
  каталога, `/tmp` и каталога обмена (домашний каталог пользователя хоста никогда не монтируется)
- секретные значения (токен хостинга прогона — `GITEA_TOKEN` или `GITHUB_TOKEN`, но не оба — и
  переменные из `env`) передаются через окружение процесса
  (`-e NAME`), никогда не в командной строке и не в `request.json`

Вывод и прогресс шагов транслируются в control plane в реальном времени по мере записи
`events.jsonl` в смонтированный каталог обмена прогона — так же, как у локального раннера. При
отмене задачи или истечении тайм-аута прогона выполняется `docker rm -f`, поэтому осиротевших
контейнеров не остаётся.

Раннеры Docker не поддерживают `login: true`.

<a id="1-line-gvisor-upgrade-runtime-runsc"></a>

### Переход на gVisor одной строкой (`runtime: runsc`)

По умолчанию Docker использует стандартную среду выполнения OCI (`runc`). В Linux, если `runtime`
не задан, M-Factory при запуске пишет в лог заметку, напоминающую операторам, что используется
`runc` и что для недоверенных репозиториев доступен `runtime: runsc`.

Чтобы запускать контейнеры под gVisor:

1. Установите `runsc` и зарегистрируйте его в `/etc/docker/daemon.json` (`runsc install && systemctl reload docker`).
2. Задайте одну строку в `runner.yaml`:

   ```yaml
   docker:
     image: ghcr.io/codedone-organization/m-factory-runner:latest
     runtime: runsc
   ```

`m-runner check` и `m-runner start` перед тем, как брать работу, проверяют через
`docker info`, что Docker сообщает об установленной настроенной среде выполнения, и показывают
`Docker (runsc)` на странице Раннеры (или `Docker` со средой выполнения по умолчанию).

<a id="checking-and-starting"></a>

### Проверка и запуск

Задайте `GITEA_TOKEN` и/или `GITHUB_TOKEN` (токены аккаунта раннера) и все переменные, перечисленные в `env`, затем
выполните:

```sh
m-runner check --repo owner/name --config runner.yaml
```

```sh
m-runner start --config runner.yaml
```

Чтобы ограничить исходящий трафик, подключите контейнер к внутреннему bridge Docker через
`network:` и укажите в `proxy_url:` egress-прокси HTTP CONNECT.

<a id="kubernetes-runner"></a>

## Раннер Kubernetes

Раннер — это процесс в кластере, который для каждого прогона запускает один Job под gVisor и
транслирует активность во время его работы.

```yaml
control_plane: http://m-factory-control-plane.m-factory-system.svc:7341
token_file: /etc/m-factory/token/token
data_directory: /var/lib/m-factory-runner
slots: 4

kubernetes:
  context: my-cluster
  namespace: m-factory-runners
  image: "registry.example/runner@sha256:..."
  secret: m-factory-agent
  proxy_url: http://m-factory-egress:3128
  allowed_hosts: [gitea.example.com]   # ваши хостинги и всё остальное, к чему обращаются шаги
  # для github.com: [github.com, api.github.com]
```

Кластеру нужны RuntimeClass `gvisor` и CNI, который применяет NetworkPolicy.

1.  Установите namespace, сетевые политики и egress-прокси:

    ```sh
    m-runner kubernetes install --config runner.yaml
    ```

2.  Создайте единственный Secret, который читает каждый Job. В нём должны быть `GITEA_TOKEN`,
    `GITHUB_TOKEN` или оба (токены аккаунта раннера); шаг получает только токен хостинга своей
    задачи. Каждая другая переменная в Secret попадает в шаги. `env` не используется. Процесс
    раннера никогда не читает значения Secret.

    ```sh
    kubectl -n m-factory-runners create secret generic m-factory-agent \
      --from-literal=GITEA_TOKEN=... --from-literal=GITHUB_TOKEN=... --from-literal=ANTHROPIC_API_KEY=...
    ```

    Для GitHub добавьте в `allowed_hosts` и `github.com`, и `api.github.com` (для GHES — хост
    `github.url`): Git ходит на первый, API — на второй. Проверка песочницы перед стартом
    проверяет только хост из `github.url`.

3.  Выполните ту же проверку, затем запустите раннер:

    ```sh
    m-runner check --repo owner/name --config runner.yaml
    ```

У раннеров Kubernetes нет параметра `login`. Чтобы разрешить другие хосты, например частный реестр
пакетов, добавьте их в `allowed_hosts` и снова выполните `kubernetes install`.

<a id="running-the-runner-in-the-cluster"></a>

### Запуск раннера в кластере

`deploy/kubernetes/runner-daemon` содержит Deployment, его RBAC и его `runner.yaml`. Deployment запускает `m-runner start` на
образе control plane (`deploy/kubernetes/control-plane.Dockerfile`): он содержит `m-factory`, `m-runner`
и `kubectl`. Перед первым использованием примените overlay и создайте следующие Secret:

| Secret | Namespace | Что содержит |
| --- | --- | --- |
| `m-factory-gitea` | `m-factory-system` | `GITEA_TOKEN` (аккаунта для merge) для control plane. Манифест control plane передаёт только этот ключ; для GitHub добавьте в Secret `GITHUB_TOKEN` аккаунта merger и такую же запись `env` в Deployment |
| `m-factory-runner-token` | `m-factory-system` | `token`, полученный из `m-factory token create <name> --runner` |
| `m-factory-agent` | `m-factory-runners` | `GITEA_TOKEN` и/или `GITHUB_TOKEN` (аккаунта раннера) и переменные, нужные шагам |

<a id="watching-the-fleet"></a>

## Наблюдение за парком раннеров

Страница Раннеры перечисляет все раннеры, которые запрашивали работу: где каждый работает, какие
harness агентов у него есть, сколько его слотов занято и какие прогоны он держит. Там же показано,
сколько прогонов ждут свободного слота и как долго ждёт самый старый из них. Control plane
записывает неизменившиеся отчёты опроса не чаще одного раза в 10 секунд. Изменения возможностей
раннера и heartbeat активных прогонов обновляют время контакта сразу. Раннер показывается как не
отвечающий через 90 секунд после последнего записанного контакта. Отзыв токена раннера удаляет его
из списка.

Раннер, выведенный из эксплуатации (например, старый ноутбук), остаётся в списке как не
отвечающий. Удалите его на странице Раннеры или через `DELETE /api/v1/runners/{name}`, когда у
него не останется выполняющихся задач. Попытка удалить раннер, который в сети или ещё держит
прогон, возвращает `409 Conflict`. Удалённый раннер, который снова запросит работу, вернётся в
список.

<a id="when-a-runner-is-lost"></a>

## Если раннер потерян

У прогона есть аренда (lease) на 10 минут, которая продлевается каждые 30 секунд. Если раннер
умирает, аренда истекает, прогон помечается как прерванный, и задача начинается заново с первого
шага на любом раннере. До этого момента старые шаги могут выполняться одновременно с новым
прогоном. Тогда Git отклонит push того из них, кто отстал. Работа, для которой не был сделан push,
теряется.
