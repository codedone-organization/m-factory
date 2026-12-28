# Спецификация 3: упаковка для Cloud Run, усиление защиты среды выполнения и руководство по эксплуатации

*   **Автор:** M-Factory
*   **Статус:** Implemented
*   **Дата:** 2026-11-26
*   **Issue:** ENG-215
*   **Родительская архитектура:** [Production Cloud Run & PostgreSQL](production-cloud-run.md)
*   **Предварительные условия:** [Спецификация 1: идентификация и контроль доступа](identity-and-access.md) *(выполнена)*, [Спецификация 2: хранилище на PostgreSQL](postgresql-storage.md) *(выполнена)*

--------------------------------------------------------------------------------

<a id="overview"></a>
## Обзор

Когда готовы **Спецификация 1** (GitHub OAuth, приглашения в базе данных, RBAC с тремя ролями, усиление защиты публичного control plane) и **Спецификация 2** (хранилище PostgreSQL, миграции expand-and-contract, `leader_leases`), control plane (управляющий сервер) M-Factory может работать как контейнер без состояния в **Google Cloud Run** с автоматическим HTTPS, GCP Secret Manager и неизменяемыми образами конфигурации в стиле GitOps.

Эта спецификация делает упаковку минимальной, безопасной и строго обратно совместимой с существующими развёртываниями на VM и в Kubernetes:
1. **Соглашения среды выполнения Cloud Run в Go:**
   *   Учитывать `$PORT`, когда `server.listen` не задан **и** сервер работает в Cloud Run (`K_SERVICE != ""`) или задан `server.public_url` (это предотвращает случайное открытие `0.0.0.0:$PORT` на локальных ноутбуках, где оказалась задана `PORT`).
   *   Добавить переопределение `notify.webhook` через переменную окружения `NOTIFY_WEBHOOK_URL` (и пометить `notify.webhook` в `reload.go` как применяемый только после перезапуска, не записывая его URL в лог).
   *   Корректно укладываться в **10-секундное окно завершения по `SIGTERM`** в Cloud Run: **параллельно** выполнять `httpServer.Shutdown(6s)` и отмену `leaderCtx`, устанавливать `WaitDelay = 2s` для подпроцессов `gh` и освобождать `leader_leases` (тайм-аут 1.5s) **только** после того, как фоновые циклы корректно завершились.
   *   Задать согласованные тайм-ауты HTTP-сервера (`ReadHeaderTimeout: 5s`, `ReadTimeout: 30s`, `WriteTimeout: 120s`, `IdleTimeout: 60s`), соответствующие `--timeout=120` в Cloud Run.
   *   Ограничить число параллельных запросов к GitHub в `github_cache.go` **после** быстрого пути при попадании в 30-секундный кеш (`max 4` параллельных запроса) и ограничить число подпроцессов `gh` на весь процесс (`max 6`) в `internal/ghclient/client.go`, чтобы большие списки репозиториев не могли вызвать OOM в контейнере на 512MiB.
2. **Официальный компактный образ контейнера и `.dockerignore`:**
   *   Добавить корневой `.dockerignore`, чтобы локальные `.git`, `.env*`, `.m-factory/`, `bin/`, `*.db*` и `node_modules/` никогда не попадали в контекст сборки Docker.
   *   Добавить `deploy/cloudrun/Dockerfile` со стадией сборки, которая собирает `m-factory` И скачивает `gh` с проверкой SHA-256 (`set -o pipefail`), оставляя в итоговом образе только `ca-certificates`, `/usr/local/bin/gh` и `/usr/local/bin/m-factory` (ни `curl`, ни `kubectl`), где `/srv/m-factory` принадлежит `root:root` (`0755`, действительно только для чтения для `USER 1000:1000`), а также `HOME=/tmp/m-factory-home GH_CONFIG_DIR=/tmp/gh`.
   *   Публикация образов в реестр из CI не входит в проект: оператор собирает `deploy/cloudrun/Dockerfile` сам и пушит образ в свой реестр.
   *   Предоставить `deploy/cloudrun/Dockerfile.example`, `deploy/cloudrun/config.example.yaml`, `deploy/cloudrun/deploy.sh` и автоматические тесты безопасности упаковки (`deploy/cloudrun/test_cloudrun_packaging.py`) в CI.
3. **Руководство по эксплуатации в production (`docs/cloud-run.md`):**
   *   Полное руководство: Cloud SQL (Unix-сокет через `--add-cloudsql-instances`) или Neon/RDS (`sslmode=require`), монтирование секретов из Secret Manager (`/secrets/github-app.pem`), начальная настройка в первый день через веб-интерфейс или администрирование через CLI напрямую в базе данных, настройка GitHub OAuth App, собственные домены + `--no-default-uri` и подключение внешних раннеров, которые сами устанавливают исходящее соединение.

--------------------------------------------------------------------------------

<a id="1-runtime--config-changes"></a>
## 1. Изменения среды выполнения и конфигурации

<a id="1-safe-port-support-internalconfigconfiggo-internalcontrolplaneservergo"></a>
### 1. Безопасная поддержка `$PORT` (`controlplane/config/config.go`, `controlplane/server/server.go`)
Cloud Run передаёт `PORT` (по умолчанию `8080`) и требует слушать `:$PORT`.
*   В `applyServerDefaults(server Server, getenv func(string) string)`:
    *   Прочитать `port := strings.TrimSpace(getenv("PORT"))` и `cloudRun := strings.TrimSpace(getenv("K_SERVICE")) != ""`.
    *   Если `server.Listen == ""`, `port != ""` и `(cloudRun || server.PublicURL != "")`:
        *   Проверить, что `port` — десятичное целое в диапазоне `1..65535` (при неверном значении вернуть понятную ошибку запуска, никогда не откатываться молча к значению по умолчанию).
        *   Установить `server.Listen = ":" + port`.
    *   Иначе, если `server.Listen == ""`: оставить `server.Listen = defaultListen` (`127.0.0.1:7331`).
    *   Явно заданный `server.listen` в `config.yaml` всегда имеет приоритет.
*   **Проверка Cloud Run и не-loopback адреса с отказом по умолчанию (`validateAuthStartup` в `controlplane/server/server.go`):**
    *   Если `os.Getenv("K_SERVICE") != ""` и `!config.IsPostgresURL(cfg.Server.Database)` → отказать в запуске (предотвращает тихий откат на эфемерный SQLite).
    *   Если `os.Getenv("K_SERVICE") != ""`, `cfg.Server.PublicURL == ""` и `!cfg.Auth.AllowTokenOnlyPublic` → отказать в запуске (предотвращает случайное открытие в Cloud Run незащищённой аутентификации только по токену).

<a id="2-notify_webhook_url-env-override-internalconfigconfiggo-internalcontrolplanereloadgo"></a>
### 2. Переопределение через переменную окружения `NOTIFY_WEBHOOK_URL` (`controlplane/config/config.go`, `controlplane/server/reload.go`)
*   Добавить `const NotifyWebhookEnv = "NOTIFY_WEBHOOK_URL"`.
*   В `applyNotifyDefaults(notify Notify, getenv func(string) string)`: если `NOTIFY_WEBHOOK_URL` не пуста, она переопределяет `notify.Webhook` и проверяется как `http://` или `https://` с непустым хостом.
*   В `controlplane/server/reload.go`: добавить `notify.webhook` в `restartSettingsDiff` (сообщая только `"notify.webhook"` и никогда не печатая секретный URL) и сохранять `effectiveConfig.Notify = prev.config.Notify` при перезагрузке.

<a id="3-parallel-10-second-sigterm-shutdown--aligned-http-timeouts-internalcontrolplaneservergo-internalghclientclientgo"></a>
### 3. Параллельное завершение по `SIGTERM` за 10 секунд и согласованные HTTP-тайм-ауты (`controlplane/server/server.go`, `internal/ghclient/client.go`)
Cloud Run отправляет `SIGTERM` и принудительно завершает процесс (`SIGKILL`) через **10 секунд**.
*   **Параллельная последовательность завершения (в худшем случае `<= 9.5s < 10s`):**
    1. В момент `t = 0` (`ctx.Done()`): **одновременно** отменить `leaderCtx` (остановив фоновые циклы) **и** запустить `httpServer.Shutdown` (`httpShutdownTimeout = 6 * time.Second`).
    2. Установить `command.WaitDelay = 2 * time.Second` для подпроцессов `gh` в `internal/ghclient/client.go`, чтобы отменённые вызовы `gh` быстро завершались, а не зависали на открытых pipe.
    3. После завершения `httpServer.Shutdown` дать фоновым горутинам ещё до `backgroundShutdownTimeout = 2 * time.Second` на завершение.
    4. **Безопасное освобождение аренды:** если все фоновые горутины завершились корректно, вызвать `ReleaseLease` (с тайм-аутом `1.5s`), чтобы новая ревизия Cloud Run приняла работу в пределах `<2s`. Если к дедлайну какая-то фоновая горутина всё ещё висит, записать предупреждение в лог и **пропустить `ReleaseLease`** (пусть 45-секундный TTL защитит от split-brain).
*   **Согласованные HTTP-тайм-ауты:**
    *   `ReadHeaderTimeout: 5 * time.Second`
    *   `ReadTimeout: 30 * time.Second`
    *   `WriteTimeout: 120 * time.Second` *(согласован с `--timeout=120` в Cloud Run — даёт запас для проверок PR/ревью в `POST /api/v1/runs/{id}/complete` и для `GET /api/v1/settings/github?refresh=1` без преждевременного обрыва TCP; у M-Factory нет долгоживущих маршрутов SSE/WebSocket).*
    *   `IdleTimeout: 60 * time.Second`

<a id="4-bounded-github-lookup--gh-subprocess-concurrency"></a>
### 4. Ограничение параллельных запросов к GitHub и подпроцессов `gh`
*   В `controlplane/server/github_cache.go`: добавить `githubSem chan struct{}` (`cap = 4`, инициализируется в `server.New`, допускает nil в тестах), который захватывается **после** проверки попадания в 30-секундный `githubCache` и непосредственно перед живыми вызовами `app.Identity`, `app.Installed` или `s.client.RepositoryAccess` (с select на `ctx.Done()`, чтобы отменённые HTTP-запросы сразу выходили).
*   В `internal/ghclient/client.go`: добавить семафор подпроцессов на весь процесс (`cap = 6`) в `Client.run` (с учётом `ctx.Done()`), чтобы суммарная нагрузка от HTTP, движка и завершения прогонов никогда не могла вызвать OOM в контейнере на 512MiB.

<a id="5-boot-ordering--health-probe-contract"></a>
### 5. Порядок запуска и контракт проверки работоспособности
*   Последовательность запуска: `config.LoadConfig` → `factory.Load` → `tickets.Open` (ping 10s + миграции под advisory lock) → `server.New` (проверки аутентификации и БД с отказом по умолчанию) → `net.Listen` → обслуживание `/healthz`.
*   Так как миграции завершаются **до** того, как сервер начинает слушать `$PORT`, HTTP startup probe Cloud Run на `GET /healthz` никогда не направит трафик в ревизию без применённых миграций. `/healthz` намеренно не делает живой ping БД (чтобы избежать лавины перезапусков по liveness при кратковременном переключении БД) и возвращает `{"ok":true}`, когда `server.public_url` не является loopback-адресом.

--------------------------------------------------------------------------------

<a id="2-container-packaging-dockerignore--ghcr-publishing"></a>
## 2. Упаковка в контейнер и `.dockerignore`

<a id="root-dockerignore"></a>
### Корневой `.dockerignore`
Исключить `.git`, `.env*`, `.m-factory`, `bin`, `target`, `*.db*`, `error.log` и `controlplane/web/node_modules` (оставив отслеживаемый `controlplane/web/dist`), чтобы локальные секреты и базы данных никогда не попадали в контекст сборки Docker.

<a id="official-cloud-run-base-image-deploycloudrundockerfile"></a>
### Официальный базовый образ для Cloud Run (`deploy/cloudrun/Dockerfile`)
Отличается от `deploy/kubernetes/control-plane.Dockerfile` (который включает `kubectl` и `procps` для раннеров Kubernetes внутри кластера). `ghcr.io/codedone-organization/m-factory:<tag>` — это компактный образ control plane:
*   **Стадия сборки (`golang:1.26.6-bookworm`):** компилирует статический бинарник `m-factory` с `CGO_ENABLED=0` И скачивает `gh` с проверкой SHA-256 (`GH_VERSION=2.102.0`, `set -o pipefail`).
*   **Стадия выполнения (`debian:bookworm-slim`):** устанавливает **только** `ca-certificates` (без `curl`, `kubectl` и `git`), копирует `/usr/local/bin/m-factory` и `/usr/local/bin/gh`, создаёт непривилегированного пользователя `m-factory` (UID `1000`), оставляет `/srv/m-factory` во владении `root:root` (`0755` — **действительно только для чтения** для UID `1000`), задаёт `ENV HOME=/tmp/m-factory-home GH_CONFIG_DIR=/tmp/gh GIT_TERMINAL_PROMPT=0`, `USER 1000:1000`, `WORKDIR /srv/m-factory`, `EXPOSE 8080`, `ENTRYPOINT ["m-factory"]`, `CMD ["start", "--config=/srv/m-factory/config.yaml"]`.

<a id="team-baked-config-image-deploycloudrundockerfileexample--configexampleyaml"></a>
### Образ команды со встроенной конфигурацией (`deploy/cloudrun/Dockerfile.example` и `config.example.yaml`)
Cloud Run развёртывает образ из **GCP Artifact Registry** (а не напрямую из GHCR). Репозиторий конфигурации команды накладывает `config.yaml` и `factory/` поверх версионированного базового образа из GHCR (владелец `root:root`, только для чтения во время работы) и пушит результат в Artifact Registry:
```dockerfile
FROM ghcr.io/codedone-organization/m-factory:v0.6.0
COPY --chmod=0644 config.yaml /srv/m-factory/config.yaml
COPY --chmod=0755 factory/ /srv/m-factory/factory/
```

Минимальный корректный по схеме `deploy/cloudrun/config.example.yaml` (без встроенных секретов):
```yaml
server:
  # Не задавайте server.listen (автоматически используется $PORT из Cloud Run) и server.database (используется секрет DATABASE_URL).
  public_url: https://m-factory.example.com
  trusted_proxy_hops: 1  # 1 = Cloud Run GFE; 2 = Global HTTPS LB / Cloud Armor + Cloud Run

auth:
  # Первый администратор задаётся через переменную окружения M_FACTORY_BOOTSTRAP_ADMIN; после первого входа она больше ни на что не влияет.
  github:
    enabled: true  # Читает GITHUB_OAUTH_CLIENT_ID и GITHUB_OAUTH_CLIENT_SECRET из Secret Manager

github:
  handle: m-factory-bot
  app:
    id: 123456
    private_key_file: /secrets/github-app.pem  # Монтируется только для чтения из Secret Manager
```

<a id="image-publishing"></a>
### Публикация образа
Отдельного workflow публикации нет. Оператор собирает `deploy/cloudrun/Dockerfile` (при необходимости для `linux/amd64,linux/arm64` через `docker buildx`) с `--build-arg VERSION=<версия>` и пушит образ в свой реестр.

--------------------------------------------------------------------------------

<a id="3-secrets-matrix-cloud-run-deploy--day-1-bootstrap"></a>
## 3. Матрица секретов, развёртывание в Cloud Run и начальная настройка в первый день

Все секреты поступают через **GCP Secret Manager** (ведущий `/` в `--set-secrets` монтирует файл только для чтения вместо переменной окружения; закрепляйте версии секретов вместо `:latest`, чтобы откат был строго детерминированным):

| Секрет / переменная окружения | Флаг Cloud Run | Обязателен? |
| --- | --- | --- |
| `DATABASE_URL` | `--set-secrets=DATABASE_URL=m-factory-database-url:1` | Да (PostgreSQL) |
| `GITHUB_OAUTH_CLIENT_ID` | `--set-secrets=GITHUB_OAUTH_CLIENT_ID=m-factory-github-oauth-client-id:1` | Да (GitHub OAuth) |
| `GITHUB_OAUTH_CLIENT_SECRET` | `--set-secrets=GITHUB_OAUTH_CLIENT_SECRET=m-factory-github-oauth-client-secret:1` | Да (GitHub OAuth) |
| Приватный ключ GitHub App | `--set-secrets=/secrets/github-app.pem=m-factory-github-app-key:1` | Обязателен, если не передан секрет `GH_TOKEN` |
| `LINEAR_CLIENT_ID` / `LINEAR_CLIENT_SECRET` | `--set-secrets=...` | Необязателен (если включён `linear:`) |
| `NOTIFY_WEBHOOK_URL` | `--set-secrets=NOTIFY_WEBHOOK_URL=m-factory-notify-webhook:1` | Необязателен |
| `M_FACTORY_BOOTSTRAP_ADMIN` | `--set-env-vars=M_FACTORY_BOOTSTRAP_ADMIN=github:<your-github-login>` | Однократно, для первого администратора (после первого входа ни на что не влияет) |

<a id="reference-deploy-flow-deploycloudrundeploysh"></a>
### Эталонный процесс развёртывания (`deploy/cloudrun/deploy.sh`)
`deploy.sh` собирает `Dockerfile` команды (накладывая `config.yaml` + `factory/` поверх `ghcr.io/codedone-organization/m-factory:<version>`), пушит образ в GCP Artifact Registry и развёртывает его в Cloud Run:
```bash
gcloud run deploy m-factory \
  --image="${REGION}-docker.pkg.dev/${PROJECT_ID}/m-factory/control-plane:${TAG}" \
  --region="${REGION}" \
  --allow-unauthenticated \
  --min-instances=1 \
  --max-instances=1 \
  --no-cpu-throttling \
  --cpu=1 \
  --memory=512Mi \
  --timeout=120 \
  --ingress=all \
  --add-cloudsql-instances="${CLOUDSQL_INSTANCE}" \
  --set-env-vars="M_FACTORY_BOOTSTRAP_ADMIN=${BOOTSTRAP_ADMIN}" \
  --set-secrets="DATABASE_URL=m-factory-database-url:latest,GITHUB_OAUTH_CLIENT_ID=m-factory-github-oauth-client-id:latest,GITHUB_OAUTH_CLIENT_SECRET=m-factory-github-oauth-client-secret:latest,/secrets/github-app.pem=m-factory-github-app-key:latest"
```
*(Не указывайте `--add-cloudsql-instances` при подключении по TLS к Neon/RDS/Supabase. После привязки собственного домена добавьте `--no-default-uri`, чтобы трафик API с bearer-токеном не был доступен ещё и через псевдоним `*.run.app`. Учтите, что `--max-instances=1` действует на одну ревизию: во время поэтапного развёртывания Cloud Run ненадолго запускает 2 экземпляра, и `MaxOpenConns=8` и `leader_leases` из Спецификации 2 корректно с этим справляются.)*

<a id="day-1-bootstrap--cli-admin-model"></a>
### Начальная настройка в первый день и администрирование через CLI
1. Разверните сервис с заранее выбранным собственным доменом в `server.public_url` (или разверните один раз, чтобы узнать URL `.run.app`, обновите `public_url` и callback URL в GitHub OAuth и разверните снова).
2. Откройте `https://m-factory.example.com` и нажмите **Continue with GitHub** под учётной записью из `M_FACTORY_BOOTSTRAP_ADMIN` → она получает роль первого **Admin**.
3. Создайте токены раннеров в **Settings → Tokens** (скопируйте их на свой раннер в Hetzner/GCE/GKE) и пригласите коллег в **Settings → Team** — **никаких SSH-туннелей или туннелей к БД не нужно**.
4. Прямое администрирование через CLI (`m-factory user`, `m-factory invite`, `m-factory token`) подключается напрямую к PostgreSQL через `DATABASE_URL` (через Cloud SQL Auth Proxy или одноразовый Cloud Run Job, если БД приватная). `m-factory reload` работает только на VM; в Cloud Run закоммитьте изменения конфигурации или фабрики и разверните новую ревизию.

--------------------------------------------------------------------------------

<a id="4-vertical-implementation-slices"></a>
## 4. Вертикальные срезы реализации

| Срез | Объём | Готово, когда |
| --- | --- | --- |
| **Срез 3.1: усиление защиты среды выполнения Cloud Run** | Безопасный откат на `$PORT` в `config.go` (`K_SERVICE != "" || public_url != ""` + строгая проверка порта), защитные проверки `K_SERVICE` с отказом по умолчанию в `server.go`, переопределение через переменную окружения `NOTIFY_WEBHOOK_URL` + обработка только после перезапуска в `reload.go`, параллельное завершение по `SIGTERM` (`6s` HTTP + `2s` на завершение фоновых задач + условный `ReleaseLease` за `1.5s`) + `WriteTimeout=120s` + `WaitDelay=2s` для `gh`, `githubSem` (cap 4, после кеша) в `github_cache.go` и семафор `gh` на весь процесс (cap 6) в `ghclient.Client`. | `go test -race ./...` проходит с тестами, подтверждающими безопасность `$PORT`, защитные проверки `K_SERVICE` с отказом по умолчанию, переопределение и перезагрузку `NOTIFY_WEBHOOK_URL`, ограниченную параллельность `gh` и корректное параллельное завершение. |
| **Срез 3.2: упаковка в контейнер и `docs/cloud-run.md`** | Добавить корневой `.dockerignore`, `deploy/cloudrun/Dockerfile`, `Dockerfile.example`, `config.example.yaml`, `deploy.sh` и `test_cloudrun_packaging.py` (подключённый в `ci.yml`); Go-тест, проверяющий `config.example.yaml` через `config.LoadConfig`; написать `docs/cloud-run.md` и сослаться на него из `docs/README.md`. | CI проверяет `test_cloudrun_packaging.py`, `config.example.yaml` без ошибок разбирается через `LoadConfig`, а `docs/cloud-run.md` полон и точен. |
