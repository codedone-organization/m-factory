# Руководство по развёртыванию в Cloud Run

В этом руководстве control plane (управляющий сервер) M-Factory развёртывается как контейнер без состояния в **Google Cloud Run** с хранилищем **PostgreSQL** (Cloud SQL, Neon, RDS или собственный сервер), автоматическим HTTPS, GCP Secret Manager, Gitea OAuth и внешними раннерами, которые сами подключаются к серверу. Задачи работают с инстансом Gitea, доступным для control plane и для браузеров пользователей.

<a id="architecture-overview"></a>
## Обзор архитектуры

*   **Control plane в Cloud Run (`--min-instances=1 --max-instances=1 --no-cpu-throttling`):** обслуживает веб-интерфейс, API, MCP-эндпоинт, эндпоинты опроса/heartbeat/событий раннеров и фоновые циклы движка.
*   **PostgreSQL (`DATABASE_URL`):** постоянное хранилище задач, прогонов, токенов, пользователей, приглашений, сессий и `leader_leases`. SQLite в Cloud Run (когда задан `K_SERVICE`) запрещён, чтобы неверно настроенный секрет никогда не приводил к незаметному переходу на временную локальную базу данных.
*   **Безопасность поэтапного развёртывания:** в Cloud Run `--max-instances=1` действует для каждой ревизии отдельно, поэтому при поэтапном развёртывании ревизии `N-1` и `N` ненадолго работают одновременно. M-Factory согласует их автоматически:
    *   Пул PostgreSQL по умолчанию — `MaxOpenConns=8` (`2 × 8 = 16` соединений во время перекрытия, что с запасом укладывается в Cloud SQL `db-f1-micro`; переопределяется через `DATABASE_MAX_OPEN_CONNS` в диапазоне `1..100`).
    *   `leader_leases` гарантирует, что периодические фоновые циклы (`engine.Run`, `schedule.Run`, `runGiteaIssues`, `runAuthPrune`) в каждый момент выполняет только одна ревизия; при штатной остановке по `SIGTERM` передача занимает `<2s`.
    *   Миграции при запуске выполняются до привязки к `$PORT`, каждая в своей транзакции под `pg_advisory_xact_lock` с `lock_timeout = 5s`, поэтому две ревизии не применяют одну миграцию дважды. Ревизия `N-1` не запустится на схеме, которую уже обновила ревизия `N` (см. [Миграции и откат](vm-deployment.md#migrations)).
*   **Внешние раннеры, которые сами подключаются к серверу:** раннеры агентов остаются на выделенных вычислительных ресурсах (VM в Hetzner/GCE, Docker + gVisor или Kubernetes) и опрашивают Cloud Run по HTTPS, используя типизированный bearer-токен `--runner`.

---

<a id="1-provision-postgresql"></a>
## 1. Подготовка PostgreSQL

Выберите **Cloud SQL for PostgreSQL** или внешний управляемый PostgreSQL (Neon, RDS, Supabase):

<a id="option-a-cloud-sql-unix-socket-via---add-cloudsql-instances"></a>
### Вариант A: Cloud SQL (Unix-сокет через `--add-cloudsql-instances`)

```bash
gcloud sql instances create m-factory-pg \
  --database-version=POSTGRES_16 \
  --tier=db-f1-micro \
  --region="${REGION}"

gcloud sql databases create m-factory --instance=m-factory-pg
gcloud sql users create m-factory --instance=m-factory-pg --password="REPLACE_WITH_STRONG_PASSWORD"
```

Секрет `DATABASE_URL` использует формат Unix-сокета Cloud SQL (обратите внимание на пустой хост перед `/m-factory`):

```text
postgres://m-factory:REPLACE_WITH_STRONG_PASSWORD@/m-factory?host=/cloudsql/PROJECT_ID:REGION:m-factory-pg
```

<a id="option-b-external-managed-postgresql-neon--rds--supabase"></a>
### Вариант B: внешний управляемый PostgreSQL (Neon / RDS / Supabase)

M-Factory настраивает `pgx/v5` с `QueryExecModeExec`, поэтому сразу работает за **PgBouncer / пулерами транзакций Neon** без конфликтов prepared statements:

```text
postgresql://m-factory:REPLACE_WITH_STRONG_PASSWORD@db.example.com:5432/m-factory?sslmode=require
```

---

<a id="2-set-up-gitea"></a>
## 2. Настройка Gitea

1.  **Аккаунты и защита веток:** создайте аккаунт раннера и аккаунт для merge, их токены
    и правила защиты веток, как описано в разделе [Gitea](gitea.md). Control plane получает
    токен аккаунта для merge, раннеры — токен аккаунта раннера.
2.  **Приложение OAuth2 (вход для людей):** в Gitea откройте **Settings → Applications → Create a new
    OAuth2 application** и укажите redirect URI `https://m-factory.example.com/auth/gitea/callback`.
    Сохраните **Client ID** и **Client Secret**.

---

<a id="3-store-secrets-in-gcp-secret-manager"></a>
## 3. Хранение секретов в GCP Secret Manager

Никогда не встраивайте учётные данные в `config.yaml` или образы контейнеров. Храните каждый секрет в GCP Secret Manager и выдайте сервисному аккаунту Cloud Run роль `roles/secretmanager.secretAccessor`:

```bash
printf '%s' "${DATABASE_URL}" | gcloud secrets create m-factory-database-url --data-file=-
printf '%s' "${GITEA_OAUTH_CLIENT_ID}" | gcloud secrets create m-factory-gitea-oauth-client-id --data-file=-
printf '%s' "${GITEA_OAUTH_CLIENT_SECRET}" | gcloud secrets create m-factory-gitea-oauth-client-secret --data-file=-
printf '%s' "${GITEA_MERGER_TOKEN}" | gcloud secrets create m-factory-gitea-token --data-file=-
```

Необязательные секреты:
*   **Уведомления через вебхук:** `NOTIFY_WEBHOOK_URL` (например, URL входящего вебхука Slack/Discord).

| Секрет / переменная | Флаг Cloud Run | Обязателен? |
| --- | --- | --- |
| `DATABASE_URL` | `--set-secrets=DATABASE_URL=m-factory-database-url:1` | Да |
| `GITEA_TOKEN` | `--set-secrets=GITEA_TOKEN=m-factory-gitea-token:1` | Да, если задана секция `gitea:` (аккаунт для merge) |
| `GITHUB_TOKEN` | `--set-secrets=GITHUB_TOKEN=m-factory-github-token:1` | Да, если задана секция `github:` (аккаунт merger, см. [GitHub](github.md)). `deploy.sh` передаёт его, если задать переменную `GITHUB_TOKEN_SECRET=m-factory-github-token` |
| `GITEA_OAUTH_CLIENT_ID` | `--set-secrets=GITEA_OAUTH_CLIENT_ID=m-factory-gitea-oauth-client-id:1` | Да (Gitea OAuth) |
| `GITEA_OAUTH_CLIENT_SECRET` | `--set-secrets=GITEA_OAUTH_CLIENT_SECRET=m-factory-gitea-oauth-client-secret:1` | Да (Gitea OAuth) |
| `NOTIFY_WEBHOOK_URL` | `--set-secrets=NOTIFY_WEBHOOK_URL=m-factory-notify-webhook:1` | Необязателен |
| `M_FACTORY_BOOTSTRAP_ADMIN` | `--set-env-vars=M_FACTORY_BOOTSTRAP_ADMIN=gitea:<login>` | Только при первом развёртывании (после первого входа ни на что не влияет) |

> В production фиксируйте целочисленные версии секретов (например, `:1`), чтобы откаты были предсказуемыми.

---

<a id="4-build-your-baked-config-image--deploy"></a>
## 4. Сборка образа со встроенной конфигурацией и развёртывание

Cloud Run развёртывает образы из **GCP Artifact Registry**. Создайте небольшой репозиторий конфигурации команды, содержащий `config.yaml`, `factory/` и `Dockerfile` на основе [`deploy/cloudrun/Dockerfile.example`](../deploy/cloudrun/Dockerfile.example) и [`deploy/cloudrun/config.example.yaml`](../deploy/cloudrun/config.example.yaml) (базовый образ соберите сами из [`deploy/cloudrun/Dockerfile`](../deploy/cloudrun/Dockerfile), запушьте в свой реестр и укажите его адрес и тег вместо `ghcr.io/codedone-organization/m-factory:v0.5.0`):

```dockerfile
FROM ghcr.io/codedone-organization/m-factory:v0.5.0
COPY --chmod=0644 config.yaml /srv/m-factory/config.yaml
COPY --chmod=0755 factory/ /srv/m-factory/factory/
```

Один раз создайте репозиторий Artifact Registry:

```bash
gcloud artifacts repositories create m-factory \
  --repository-format=docker \
  --location="${REGION}"
gcloud auth configure-docker "${REGION}-docker.pkg.dev"
```

Затем разверните с помощью [`deploy/cloudrun/deploy.sh`](../deploy/cloudrun/deploy.sh):

```bash
export PROJECT_ID="my-gcp-project"
export REGION="us-central1"
export TAG="$(git rev-parse --short HEAD)"
export CLOUDSQL_INSTANCE="${PROJECT_ID}:${REGION}:m-factory-pg"   # не задавайте для Neon/RDS
export BOOTSTRAP_ADMIN="gitea:your-gitea-login"

./deploy/cloudrun/deploy.sh
```

<a id="custom-domains----no-default-uri"></a>
### Собственные домены и `--no-default-uri`

1.  Привяжите свой домен (`m-factory.example.com`) через сопоставление доменов Cloud Run или внешний HTTPS-балансировщик нагрузки (задайте `server.trusted_proxy_hops: 2`, если перед Cloud Run стоит глобальный HTTPS LB / Cloud Armor; оставьте `1`, если трафик идёт напрямую через Cloud Run GFE).
2.  Когда собственный домен заработает, разверните заново с `NO_DEFAULT_URI=1` (`--no-default-uri`), чтобы API-трафик с bearer-токенами не был доступен ещё и на имени хоста `*.run.app` по умолчанию.

---

<a id="5-day-1-bootstrap--connecting-runners"></a>
## 5. Первоначальная настройка и подключение раннеров

1.  Откройте `https://m-factory.example.com` и нажмите **Продолжить через Gitea**, используя аккаунт Gitea из `M_FACTORY_BOOTSTRAP_ADMIN`. M-Factory атомарно назначает вас первым администратором (роль **Админ**) и навсегда отмечает первоначальную настройку как завершённую.
2.  **Пригласите коллег:** откройте **Настройки → Команда** и создайте адресные приглашения по логину Gitea или email (`admin`, `member` или `viewer`).
3.  **Подключите раннеры:** откройте **Настройки → Токены**, создайте токен с ролью **Раннер** и настройте свой внешний раннер (VM, Docker или Kubernetes):
    ```yaml
    control_plane: https://m-factory.example.com
    ```
    Раннеры сами подключаются к Cloud Run по HTTPS — на хостах раннеров не нужны ни входящие порты, ни SSH-туннели.

<a id="direct-cli-administration"></a>
### Администрирование напрямую из CLI

`m-factory user`, `m-factory invite` и `m-factory token` подключаются напрямую к PostgreSQL, когда в вашем окружении задан `DATABASE_URL` (например, через Cloud SQL Auth Proxy или разовое задание Cloud Run Job):

```bash
DATABASE_URL="postgres://..." m-factory user list
DATABASE_URL="postgres://..." m-factory invite create --gitea alice --role member
```

`m-factory reload` работает только на VM. В Cloud Run закоммитьте изменения в `config.yaml` или `factory/`, соберите образ с новым тегом и разверните новую ревизию.
