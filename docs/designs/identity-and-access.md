# Спецификация 1: идентификация и контроль доступа (сфокусированная v1)

*   **Автор:** M-Factory
*   **Статус:** Implemented
*   **Дата:** 2026-11-26
*   **Задачи:** ENG-216, ENG-178
*   **Родительская архитектура:** [Production Cloud Run & PostgreSQL](production-cloud-run.md)

--------------------------------------------------------------------------------

<a id="overview"></a>
## Обзор

M-Factory создаётся для инженерных команд, а не только для одиночных ноутбуков. Прежде чем
добавлять PostgreSQL (Спецификация 2) или публично разворачивать control plane (управляющий
сервер) в Google Cloud Run (Спецификация 3), M-Factory нужен надёжный слой **идентификации,
приглашений и ролевого контроля доступа (RBAC)**.

Чтобы v1 оставалась простой, проверяемой и быстрой в выпуске (и сохраняла минимальный набор
зависимостей M-Factory — сейчас в `controlplane/go.mod` 4 внешние прямые зависимости), эта спецификация
сосредоточена на следующем:

1. **Один тенант на развёртывание:** один экземпляр M-Factory обслуживает одну команду / один
   домен доверия (в соответствии с [SECURITY.md](../../SECURITY.md)). Никаких умозрительных
   колонок `workspaces` или `workspace_id` в v1.
2. **GitHub OAuth для входа людей (stdlib `net/http`):** каждая команда M-Factory уже
   использует GitHub для репозиториев и pull request (PR). Не нужно строить и защищать
   локальную базу паролей. Универсальный OIDC (Google Workspace / Okta / Entra ID) аккуратно
   отложен до **Спецификации 1b**.
3. **Приглашения в базе данных и Настройки → Команда:** через конфиг или CLI создаётся один
   начальный `admin`, затем коллег приглашают, меняют им роли и отключают прямо в
   **Настройки → Команда** — без пересборки контейнеров и без правок `config.yaml` в Cloud Run.
4. **RBAC с тремя ролями (`admin`, `member`, `viewer`):** роли один к одному отображаются на
   существующие в M-Factory проверки прав `AllowsScope` (`ScopeAll`, `ScopeRun`, `ScopeRead`).
5. **Три изолированных плоскости аутентификации:** браузерные сессии (люди), токены раннеров
   только через bearer (машины) и существующие bearer-токены операторов / сервисных аккаунтов с
   областью действия (MCP, CI, `curl`).
6. **Усиление безопасности для публичного экземпляра:** серверные `oauth_transactions`,
   непрозрачные хешированные `sessions`, cookie `__Host-` с учётом прокси, CSRF-проверки
   через Go stdlib `net/http.CrossOriginProtection`, расширенные `securityHeaders`,
   ограниченный rate limiting и структурированные JSON-журналы аудита через `log/slog` в stdout.

--------------------------------------------------------------------------------

<a id="design-goals--non-goals"></a>
## Цели и не-цели дизайна

<a id="goals"></a>
### Цели

*   **Сохраняется быстрый старт без трения.** Если `auth.github` не настроен, M-Factory
    работает так же, как сегодня (`m-factory init && m-factory start && m-factory token create`),
    на loopback- и приватных установках.
*   **Безопасность в публичном интернете.** Публичные развёртывания при старте закрываются с
    отказом (fail closed), если GitHub OAuth не настроен, отклоняют неприглашённые аккаунты
    GitHub, изолируют плоскости аутентификации раннеров / MCP / браузера и привязывают
    возвращающихся пользователей к неизменяемому числовому `github_id` (никогда к изменяемым
    именам пользователей).
*   **Управление командой без повторных развёртываний.** В Cloud Run с неизменяемыми,
    вшитыми в образ `config.yaml` и `factory/` приглашение и отключение коллег происходит сразу
    в БД.
*   **Три чистых вертикальных среза.** Каждый срез выпускается, тестируется и мержится
    независимо на SQLite уже сегодня и без проблем переносится на PostgreSQL (Спецификация 2).

<a id="non-goals-deferred"></a>
### Не-цели (отложено)

*   **Универсальный OIDC (Google Workspace / Okta / Entra ID) и связывание аккаунтов разных
    провайдеров:** отложено до **Спецификации 1b** (она без изменений переиспользует те же
    таблицы `users`, `invites`, `sessions` и `oauth_transactions`).
*   **Персональные API-токены пользователей:** существующие токены операторов / сервисных
    аккаунтов с областью действия (`read`, `run`, полный), которыми администраторы управляют в
    **Настройки → Токены**, покрывают ботов, MCP и CI в v1 без переписывания уникальности
    токенов и без второго интерфейса токенов.
*   **Таблица `audit_events` в базе и UI аудита:** структурированные JSON-журналы аудита,
    которые `log/slog` пишет в stdout, напрямую попадают в Cloud Logging и `journalctl` без
    раздувания БД.
*   **Мультитенантный SaaS (`workspaces` / `workspace_id`):** в v1 один тенант на
    развёртывание.
*   **Атрибуция по ID пользователя Linear на Обзоре (`linear_user_id`):** отложено до
    Спецификации 1b.
*   **Аутентификация по email/паролю и RBAC на уровне репозитория.**

--------------------------------------------------------------------------------

<a id="architecture-three-isolated-auth-planes"></a>
## Архитектура: три изолированных плоскости аутентификации

Браузерные сессии людей, демоны раннеров и автоматические клиенты API/MCP используют
отдельные пути аутентификации:

```mermaid
flowchart LR
    Human[Human in browser] -->|GitHub OAuth -> __Host- session cookie + CrossOriginProtection| UI["Web UI, /api/v1/*, /m-factory/*"]
    Bot[MCP / CI / curl] -->|Authorization: Bearer scoped operator token| API["/mcp, /m-factory/*, /api/v1/*"]
    Runner[Runner daemon] -->|Authorization: Bearer runner token ONLY| RunAPI["/api/v1/runners/poll & /api/v1/runs/{id}/*"]
    UI --> AuthZ["Identity + RBAC (admin / member / viewer)"]
    API --> AuthZ
    RunAPI --> RunnerAuth["Bearer-Only Runner Auth"]
```

| Плоскость | Учётные данные | Принимаются на | Отклоняются на |
| --- | --- | --- | --- |
| **1. UI для людей** | Непрозрачный случайный токен сессии в cookie `__Host-m_factory_session` (HTTPS) или `m_factory_session` (HTTP) | Браузерный UI, `/api/v1/*`, `/m-factory/*` | `/api/v1/runners/poll`, `/api/v1/runs/{id}/{heartbeat,events,complete,github-token}`, `/mcp` |
| **2. Раннеры** | `Authorization: Bearer <runner-token>` (`role = 'runner'`, **cookie игнорируются**) | `POST /api/v1/runners/poll`, `POST /api/v1/runs/{id}/{heartbeat,events,complete,github-token}` | Все маршруты UI, настроек, Run API и MCP |
| **3. Боты / CLI / MCP** | `Authorization: Bearer <operator-token>` (`role = 'operator'`, область `""` / `"run"` / `"read"`, **cookie игнорируются на `/mcp`**) | `/mcp`, `/m-factory/*`, `/api/v1/*` в пределах области токена | Маршруты протокола раннеров; вход в браузере (`POST /api/v1/session`), когда `disable_token_signin` равен true; маршруты `/api/v1/me/*`, доступные только сессиям людей |

**Устаревшие токены `RoleAll` (`role == ""`):** сейчас `controlplane/tickets/store.go:1706`
пропускает токены без роли (`role == ""`) и на маршруты операторов, и на маршруты раннеров.
В v1:
*   Когда включён `auth.github` (или `server.public_url` не loopback), токены `RoleAll`
    **отклоняются** на всех маршрутах (`403`), а при старте control plane пишет в журнал
    предупреждение, если есть хотя бы один активный токен `RoleAll`, и предлагает оператору
    заменить его типизированным токеном `--runner` или токеном оператора.

---

<a id="1-data-model-sqlite-now-postgresql-ready-for-spec-2"></a>
## 1. Модель данных (сейчас SQLite, готово к PostgreSQL для Спецификации 2)

Все временные метки — канонические строки UTC RFC3339Nano фиксированной ширины (`stamp()` в
`controlplane/tickets/store.go`) в SQLite (`TEXT`) и `TIMESTAMPTZ` (или канонический UTC `TEXT` —
единое решение принимается в Спецификации 2) в PostgreSQL. Каждый секрет (`token_hash`,
`id_hash`) хранится строго как hex SHA-256 от 32 случайных байт из `crypto/rand`.

Включите `PRAGMA foreign_keys = ON;` в `tickets.Open` (`controlplane/tickets/store.go:64`), чтобы
все ограничения `REFERENCES` соблюдались и в SQLite, и в PostgreSQL.

<a id="new-tables"></a>
### Новые таблицы

#### `auth_state` (singleton для конкурентного доступа и защита однократного bootstrap)
```sql
CREATE TABLE IF NOT EXISTS auth_state (
    id              INTEGER PRIMARY KEY CHECK (id = 1),
    bootstrapped_at TEXT
);
INSERT OR IGNORE INTO auth_state (id, bootstrapped_at) VALUES (1, NULL);
```
*   Даёт одну строку для блокировки (`SELECT id FROM auth_state WHERE id = 1 FOR UPDATE` в
    PostgreSQL; `BEGIN IMMEDIATE` в SQLite) вокруг каждой смены роли администратора,
    отключения пользователя и начального bootstrap. Это предотвращает гонки в PostgreSQL
    `READ COMMITTED`, когда два администратора одновременно понижают / отключают друг друга и
    администраторов не остаётся.
*   `bootstrapped_at` гарантирует, что `auth.bootstrap_admin` может сработать **не более
    одного раза за всё время** и больше никогда не активируется, даже если остаётся в
    `config.yaml`.

#### `users`
```sql
CREATE TABLE IF NOT EXISTS users (
    id            TEXT PRIMARY KEY,        -- 'usr_<16 random hex bytes>'
    role          TEXT NOT NULL CHECK (role IN ('admin', 'member', 'viewer')),
    github_id     TEXT UNIQUE CHECK (github_id IS NULL OR github_id != ''),
    github_login  TEXT NOT NULL DEFAULT '',
    email         TEXT NOT NULL DEFAULT '',
    name          TEXT NOT NULL DEFAULT '',
    avatar_url    TEXT NOT NULL DEFAULT '',
    invited_by    TEXT NOT NULL DEFAULT '', -- user_id, 'bootstrap', or 'cli'
    disabled_at   TEXT,                     -- non-null = offboarded, cannot sign in
    created_at    TEXT NOT NULL,
    updated_at    TEXT NOT NULL
);
```
*   **Инвариант неизменяемой идентичности:** возвращающиеся пользователи GitHub сопоставляются
    **строго** по числовому `github_id` (в виде строки), никогда по изменяемым `github_login`
    или `email`. При каждом входе обновляются `github_login`, `email`, `name` и `avatar_url`
    (проверяется, что это `https://` и не более 512 байт, иначе пусто).
*   **Инвариант последнего администратора:** любая операция, которая понижает
    (`admin` → `member`/`viewer`) или отключает **активного `admin`**, **обязана** заблокировать
    `auth_state` и завершиться с `409 Conflict`, если активных (`disabled_at IS NULL`)
    пользователей `admin` меньше 2 (отключать `member` или `viewer` можно всегда, даже если
    активный администратор только один).

#### `invites`
```sql
CREATE TABLE IF NOT EXISTS invites (
    id            TEXT PRIMARY KEY,         -- 'inv_<16 random hex bytes>'
    role          TEXT NOT NULL CHECK (role IN ('admin', 'member', 'viewer')),
    github_login  TEXT NOT NULL DEFAULT '', -- lowercase GitHub handle
    email         TEXT NOT NULL DEFAULT '', -- lowercase email address
    token_hash    TEXT NOT NULL UNIQUE,     -- SHA-256 of one-time invite secret
    created_by    TEXT NOT NULL,            -- admin user_id or 'cli'
    expires_at    TEXT NOT NULL,            -- created_at + 7 days
    accepted_by   TEXT REFERENCES users(id),
    accepted_at   TEXT,
    revoked_at    TEXT,
    created_at    TEXT NOT NULL,
    CHECK (github_login != '' OR email != '')
);
CREATE INDEX IF NOT EXISTS idx_invites_github_login ON invites(github_login) WHERE accepted_at IS NULL AND revoked_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_invites_email ON invites(email) WHERE accepted_at IS NULL AND revoked_at IS NULL;
```
*   **Всегда адресные (никаких открытых bearer-ссылок):** ограничение
    `CHECK (github_login != '' OR email != '')` запрещает неадресные приглашения. Приглашение
    адресовано **либо** `github_login`, **либо** `email` (это обеспечивает проверка в API:
    указывается ровно одно из двух, поэтому семантика сопоставления никогда не бывает
    неоднозначной).
*   **Одно активное приглашение на адресата:** при создании нового приглашения для адресата
    (`github_login` или `email`), у которого уже есть ожидающее приглашение, сначала атомарно
    отзывается старое ожидающее приглашение. Так сопоставление остаётся детерминированным,
    когда пользователь входит напрямую.
*   **Не нужен SMTP, и секреты не утекают в журналы:**
    1. Администратор вводит GitHub-логин или email коллеги и роль в **Настройки → Команда**
       (или через `m-factory invite create`).
    2. M-Factory возвращает одноразовую ссылку приглашения **один раз** при создании, используя
       **фрагмент URL**: `https://m-factory.example.com/#/invite#<secret>`. Браузеры никогда не
       передают фрагменты URL на сервер, поэтому секрет приглашения **никогда** не появляется
       в журналах доступа Cloud Run и журналах HTTP-прокси.
    3. Коллега может либо открыть эту ссылку (SPA читает `#<secret>`, отправляет его `POST`-ом
       на `POST /api/v1/invites/prepare` и запускает GitHub OAuth), **либо** просто зайти в
       M-Factory и нажать **Продолжить с GitHub** (его ожидающее адресное приглашение
       сопоставится автоматически).
    4. Поскольку хранится только `token_hash`, в таблице **Ожидающие приглашения** есть кнопки
       **Перевыпустить ссылку** (меняет `token_hash`, сбрасывает 7-дневный срок действия, один раз
       показывает новую ссылку) и **Отозвать** — и никогда нет кнопки «Копировать ссылку» для уже
       захешированного секрета.

#### `sessions`
```sql
CREATE TABLE IF NOT EXISTS sessions (
    id               TEXT PRIMARY KEY,      -- 'ses_<16 random hex bytes>'
    token_hash       TEXT NOT NULL UNIQUE,  -- SHA-256 of cookie secret ('mses_<64 hex>')
    auth_method      TEXT NOT NULL CHECK (auth_method IN ('github', 'token')),
    user_id          TEXT REFERENCES users(id),
    token_id         TEXT REFERENCES tokens(id),
    user_agent       TEXT NOT NULL DEFAULT '',
    ip_address       TEXT NOT NULL DEFAULT '',
    created_at       TEXT NOT NULL,
    last_seen_at     TEXT NOT NULL,
    idle_expires_at  TEXT NOT NULL,         -- sliding: now + 7 days
    expires_at       TEXT NOT NULL,         -- absolute cap: created_at + 30 days
    revoked_at       TEXT,
    CHECK (
        (auth_method = 'github' AND user_id IS NOT NULL AND token_id IS NULL) OR
        (auth_method = 'token'  AND token_id IS NOT NULL AND user_id IS NULL)
    )
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id, revoked_at);
CREATE INDEX IF NOT EXISTS idx_sessions_token ON sessions(token_id, revoked_at);
```
*   **Единая модель сессий (OAuth + быстрый старт):** каждый вход в браузере — через GitHub
    OAuth (`auth_method = 'github'`) или вставкой токена быстрого старта
    (`auth_method = 'token'`) — создаёт строку в `sessions` и кладёт в cookie только
    непрозрачный случайный секрет сессии (`mses_...`), никогда не сырой API bearer-токен.
*   **Мгновенный каскад отзыва:**
    *   `DELETE /api/v1/session` сразу отзывает строку текущей сессии.
    *   Отключение пользователя отзывает **все** его активные `sessions` И все ожидающие
        `invites`, совпадающие с его `github_login` или `email`, в той же транзакции.
    *   `RevokeToken` и `RegenerateToken` (`controlplane/tickets/store.go`) отзывают все
        `sessions` с `token_id = <revoked_token_id>` в той же транзакции.
    *   `controlplane/server/settings_http.go:307–311, 349–354` отвязывается от
        `sessionCookie` (кроме случая, когда активная cookie — это именно сессия быстрого
        старта на основе `token` для этого самого `token_id`; поэтому перевыпуск или отзыв
        токена рабочего пространства никогда не затирает GitHub OAuth cookie администратора!).
*   **Обновления активности с ограничением частоты:** `last_seen_at` и `idle_expires_at`
    обновляются не чаще раза в минуту (`tokenUseInterval` в `controlplane/tickets/store.go:1899`)
    с помощью безопасных для Postgres сравнений `(last_seen_at < ?)`. Истёкшие / отозванные
    строки старше 30 дней периодически удаляются.

#### `oauth_transactions`
```sql
CREATE TABLE IF NOT EXISTS oauth_transactions (
    id_hash        TEXT PRIMARY KEY,        -- SHA-256 of cookie secret ('moauth_<64 hex>')
    provider       TEXT NOT NULL CHECK (provider IN ('github')),
    state          TEXT NOT NULL,
    pkce_verifier  TEXT NOT NULL,
    return_to      TEXT NOT NULL DEFAULT '/',
    invite_id      TEXT REFERENCES invites(id),
    expires_at     TEXT NOT NULL,           -- created_at + 10 minutes
    created_at     TEXT NOT NULL
);
```
*   Заменяет любой ключ подписи cookie без состояния (`SESSION_SECRET` **не** нужен).
*   Корректно переживает поэтапные развёртывания Cloud Run при пересекающихся ревизиях.
*   Атомарно потребляется при callback через `DELETE FROM oauth_transactions WHERE id_hash = ?
    AND expires_at > ? RETURNING ...` (или через транзакционные `SELECT` + `DELETE` в SQLite),
    что предотвращает повторное воспроизведение callback.

---

<a id="2-role-based-access-control-rbac-matrix"></a>
## 2. Матрица ролевого контроля доступа (RBAC)

Роли напрямую отображаются на существующий в M-Factory `tickets.AllowsScope`:
*   `viewer` → `ScopeRead`
*   `member` → `ScopeRun` (включает `ScopeRead`)
*   `admin` → `ScopeAll` (`""`, включает `ScopeRun` и `ScopeRead`)

В `controlplane/server/auth.go` нужно переработать `authenticatedHandler`, чтобы он
передавал структуру `Principal` (`Kind: "user" | "token"`, `UserID`, `Name`,
`Role: "admin" | "member" | "viewer"`, `SessionID`, `ViaCookie bool`).

| Маршрут | Без аутентификации | `viewer` | `member` | `admin` | `runner` (только Bearer) |
| --- | --- | --- | --- | --- | --- |
| `GET /healthz`, `GET /api/v1/auth/status`, `GET /auth/github/{start,callback}`, `POST /api/v1/invites/prepare`, статическая оболочка `/` | `200`/`302` | `200`/`302` | `200`/`302` | `200`/`302` | `200`/`302` (публично) |
| `POST /api/v1/session` (вход по токену быстрого старта) | `200` (если включено) / `403` (если отключено) | То же | То же | То же | `403` |
| `GET /api/v1/me`, `DELETE /api/v1/session` | `401` | `200`/`204` | `200`/`204` | `200`/`204` | `403` |
| `GET /api/v1/me/sessions`, `DELETE /api/v1/me/sessions/{id}` *(только браузерная сессия)* | `401` | `200`/`204` | `200`/`204` | `200`/`204` | `401`/`403` |
| `GET /api/v1/tickets`, `GET /api/v1/tickets/{id}`, `GET /api/v1/runs/{id}/{events,patch}` | `401` | `200` | `200` | `200` | `403` |
| `GET /api/v1/{ledger,usage,stats,runners,repositories,presets,agents,automations}` | `401` | `200` | `200` | `200` | `403` |
| `GET /m-factory/jobs`, `GET /m-factory/jobs/{id}` | `401` | `200` | `200` | `200` | `403` |
| `POST /api/v1/tickets`, `POST /api/v1/tickets/{id}/{cancel,rerun}` | `401` | `403` | `200`/`201` | `200`/`201` | `403` |
| `POST /m-factory/run`, `POST /m-factory/jobs/{id}/{cancel,rerun}` | `401` | `403` | `200`/`201` | `200`/`201` | `403` |
| `POST /api/v1/automations/{name}/run` | `401` | `403` | `200`/`201` | `200`/`201` | `403` |
| `POST /mcp` *(только Bearer — cookie игнорируются → `401`)* | `401` | Инструменты чтения работают; инструменты записи возвращают HTTP `200` + JSON-RPC `isError: true` | Инструменты чтения и запуска работают | Инструменты чтения и запуска работают | `403` |
| `GET /api/v1/setup`, `GET /api/v1/settings/{github,linear}` | `401` | `403` | `403` | `200` | `403` |
| `POST /api/v1/projects`, `DELETE /api/v1/projects/{owner}/{name}` | `401` | `403` | `403` | `200`/`204` | `403` |
| `DELETE /api/v1/runners/{name}` | `401` | `403` | `403` | `204` | `403` |
| `GET/POST/DELETE /api/v1/tokens`, `POST /api/v1/tokens/{name}/regenerate` | `401` | `403` | `403` | `200`/`201`/`204` | `403` |
| `GET /api/v1/team/members`, `PATCH /api/v1/team/members/{id}` | `401` | `403` | `403` | `200` | `403` |
| `GET/POST /api/v1/team/invites`, `DELETE /api/v1/team/invites/{id}`, `POST /api/v1/team/invites/{id}/regenerate` | `401` | `403` | `403` | `200`/`201`/`204` | `403` |
| `POST /api/v1/reload` | `401` | `403` | `403` | `200` | `403` |
| `POST /api/v1/runners/poll`, `POST /api/v1/runs/{id}/{heartbeat,events,complete,github-token}` *(только Bearer)* | `401` | `401` (cookie) / `403` (bearer) | `401` (cookie) / `403` (bearer) | `401` (cookie) / `403` (bearer) | `200`/`204` |

Примечания:
*   Требование для `DELETE /api/v1/session` (`controlplane/server/server.go:402`)
    ослабляется с `requireToken` (`admin`) до любой аутентифицированной роли человека
    (`viewer` и выше).
*   Токены операторов рабочего пространства (`role = 'operator'`) по-прежнему отображаются
    напрямую: `ScopeRead` → `viewer`, `ScopeRun` → `member`, `ScopeAll` (`""`, отображается
    как `"full"`) → `admin` (поэтому `m-factory reload`, который выпускает временный токен
    оператора в `controlplane/internal/cli/reload.go:200`, продолжает работать без изменений).
*   Смена роли действует на активные браузерные сессии **сразу**, потому что поиск сессии на
    каждом запросе подтягивает `users.role` и `users.disabled_at` через join.

---

<a id="3-concrete-http-api-contracts"></a>
## 3. Конкретные контракты HTTP API

Все ответы об ошибках в JSON используют существующую в M-Factory обёртку `{"error": "..."}`.

<a id="get-apiv1authstatus-unauthenticated"></a>
### `GET /api/v1/auth/status` *(без аутентификации)*
```json
{
  "authenticated": false,
  "methods": ["github"],
  "token_signin_enabled": false
}
```
При `authenticated: false` не раскрывает имена пользователей, названия репозиториев и детали
настройки.

<a id="get-apiv1me-any-authenticated-caller"></a>
### `GET /api/v1/me` *(любой аутентифицированный вызывающий)*
*   Для сессии GitHub OAuth (`auth_method = "github"`):
```json
{
  "auth_method": "github",
  "role": "admin",
  "version": "v0.6.0",
  "user": {
    "id": "usr_...",
    "github_login": "adalovelace",
    "name": "Ada Lovelace",
    "email": "ada@example.com",
    "avatar_url": "https://avatars.githubusercontent.com/u/..."
  }
}
```
*   Для bearer-токена быстрого старта / рабочего пространства (строки в `users` нет):
```json
{
  "auth_method": "token",
  "role": "admin",
  "version": "v0.6.0",
  "token_name": "ada"
}
```

<a id="get-apiv1mesessions--delete-apiv1mesessionsid-browser-session-only"></a>
### `GET /api/v1/me/sessions` и `DELETE /api/v1/me/sessions/{id}` *(только браузерная сессия)*
*   `GET` возвращает `{"sessions": [{"id", "auth_method", "user_agent", "ip_address", "created_at", "last_seen_at", "current": true}]}` строго в пределах `user_id` вызывающего (или `token_id` в режиме быстрого старта).
*   `DELETE` отзывает указанную сессию, если она принадлежит вызывающему (`204`, иначе `404`).

<a id="post-apiv1invitesprepare-unauthenticated-rate-limited-same-origin"></a>
### `POST /api/v1/invites/prepare` *(без аутентификации, с rate limiting, same-origin)*
*   Запрос: `{"token": "<raw invite secret from URL fragment>"}`
*   Проверяет `SHA-256(token)` по `invites` (`accepted_at IS NULL AND revoked_at IS NULL AND expires_at > now`).
*   Возвращает `200`: `{"valid": true, "role": "member", "target_hint": "github:alice", "start_url": "/auth/github/start?invite_tx=..."}` (или сохраняет `invite_id` в новой строке `oauth_transactions`, ставит cookie `__Host-m_factory_oauth` и возвращает `{"valid": true, "role": "member", "start_url": "/auth/github/start"}`).
*   Для недействительного / истёкшего / отозванного приглашения возвращает `404 {"error": "This invite link is invalid or has expired."}` (никогда не различая неизвестное, отозванное и принятое).

<a id="get-apiv1teammembers--patch-apiv1teammembersid-admin"></a>
### `GET /api/v1/team/members` и `PATCH /api/v1/team/members/{id}` *(admin)*
*   `GET` возвращает `{"members": [{"id", "role", "github_login", "name", "email", "avatar_url", "disabled_at", "last_seen_at", "created_at"}]}` (сначала активные, затем по `created_at`).
*   Запрос `PATCH /api/v1/team/members/{id}` (обязательно хотя бы одно поле):
    ```json
    {"role": "member", "disabled": false}
    ```
    *   Смена `role` на `"admin" | "member" | "viewer"` или установка `disabled: true`
        выполняется внутри транзакции, блокирующей `auth_state`.
    *   Возвращает `409 Conflict`, если после изменения не останется ни одного активного
        администратора.
    *   Установка `disabled: true` отзывает все активные `sessions` для `{id}` и все ожидающие
        `invites`, совпадающие с его `github_login` или `email`. Установка `disabled: false`
        снова включает пользователя (ему нужно заново войти через GitHub OAuth).
    *   Возвращает `200` с обновлённым объектом участника.

<a id="getpost-apiv1teaminvites-delete-apiv1teaminvitesid-post-apiv1teaminvitesidregenerate-admin"></a>
### `GET/POST /api/v1/team/invites`, `DELETE /api/v1/team/invites/{id}`, `POST /api/v1/team/invites/{id}/regenerate` *(admin)*
*   `GET /api/v1/team/invites` возвращает `{"invites": [{"id", "role", "github_login", "email", "created_by", "expires_at", "created_at"}]}` (только ожидающие неистёкшие приглашения; никогда не возвращает токены или хеши).
*   Запрос `POST /api/v1/team/invites` (обязательно ровно одно из `github_login` или `email`):
    ```json
    {"role": "member", "github_login": "alice"}
    ```
    *   Если адресату уже соответствует активная или отключённая строка `users`, возвращает
        `409 Conflict` и направляет администратора обновить или снова включить этого
        пользователя через `PATCH /api/v1/team/members/{id}` вместо создания дубликата
        приглашения.
    *   Иначе отзывает существующее ожидающее приглашение для того же адресата, создаёт новое
        приглашение и возвращает `201`:
        ```json
        {"invite": {"id": "inv_...", "role": "member", "github_login": "alice", "expires_at": "..."}, "invite_url": "https://m-factory.example.com/#/invite#<secret>"}
        ```
        (`invite_url` показывается один раз; если `server.public_url` не задан, возвращается относительный путь `/#/invite#<secret>`.)
*   `POST /api/v1/team/invites/{id}/regenerate` меняет `token_hash` и продлевает `expires_at` на 7 дней, возвращая `200` с новой одноразовой `invite_url`.
*   `DELETE /api/v1/team/invites/{id}` устанавливает `revoked_at = now` и возвращает `204`.

---

<a id="4-configuration-bootstrap--github-oauth-flow"></a>
## 4. Конфигурация, bootstrap и процесс GitHub OAuth

<a id="configuration-configyaml"></a>
### Конфигурация (`config.yaml`)

По существующему в `controlplane/config/config.go` соглашению для `Linear` (`LINEAR_CLIENT_ID`,
`LINEAR_CLIENT_SECRET`) секреты OAuth используют фиксированные имена переменных окружения,
**без** ключей косвенной ссылки `*_env` в YAML:

```yaml
server:
  public_url: https://m-factory.example.com
  trusted_proxy_hops: 1              # 0 (по умолчанию) = r.RemoteAddr; 1 = Cloud Run; 2 = Cloud LB + Cloud Run

auth:
  # По умолчанию: true, когда auth.github.enabled равен true; false в режиме быстрого старта.
  disable_token_signin: true
  # Явное согласие требуется ТОЛЬКО при аутентификации только по токенам на не-loopback public_url.
  allow_token_only_public: false
  # Необязательный одноразовый начальный администратор (также M_FACTORY_BOOTSTRAP_ADMIN; env перекрывает YAML).
  # Формат: "github:<login>" (без учёта регистра). Навсегда неактивен после установки auth_state.bootstrapped_at.
  bootstrap_admin: github:adalovelace

  github:
    enabled: true                    # читает GITHUB_OAUTH_CLIENT_ID и GITHUB_OAUTH_CLIENT_SECRET из env
```

<a id="startup--reload-rules"></a>
### Правила запуска и перезагрузки

*   **Где проверяются переменные окружения:** как и `Linear.CheckCredentials()`
    (`controlplane/config/config.go:330`), проверка `GITHUB_OAUTH_CLIENT_ID` и
    `GITHUB_OAUTH_CLIENT_SECRET` выполняется в `server.New` — **никогда** в
    `config.LoadConfig`, — поэтому локальные команды CLI (`m-factory token create`,
    `m-factory invite create`) работают без экспортированных секретов OAuth.
*   **Публичная проверка с отказом по умолчанию (fail closed):** переиспользуйте
    `isLoopbackHost` из `controlplane/server/host.go`. Если у `server.public_url` хост не
    loopback, а `auth.github.enabled` равен false, `server.New` отказывается запускаться,
    если только не задано `auth.allow_token_only_public: true`.
*   **Требование к callback URL:** когда `auth.github.enabled` равен true, `server.public_url`
    обязателен, чтобы точный redirect URI `${public_url}/auth/github/callback` никогда не
    выводился из заголовка `Host`, который можно подделать.
*   **Только перезапуск в `reload.go`:** добавьте `server.public_url`,
    `server.trusted_proxy_hops` и `auth.*` в `restartSettingsDiff`
    (`controlplane/server/reload.go:82–88`), чтобы `m-factory reload` никогда не мог
    ослабить публичную аутентификацию или на ходу сменить имена cookie.

<a id="github-oauth-flow-stdlib-nethttp--pkce"></a>
### Процесс GitHub OAuth (stdlib `net/http` + PKCE)

1. Браузер переходит на `GET /auth/github/start?return_to=%2F%23%2Fjobs%2Ft_123` (по ссылке
   или через `window.location.assign`, никогда не через redirect после `POST` из `<form>`).
2. Сервер проверяет `return_to` (должен начинаться с `/`, но НЕ с `//`, и не содержать `\`),
   генерирует 32-байтный случайный `state`, PKCE `code_verifier` (`S256`) и непрозрачный
   токен cookie `moauth_<64 hex>`, вставляет строку `oauth_transactions` (сохраняя
   `invite_id` из `POST /api/v1/invites/prepare`, если он есть), ставит
   `__Host-m_factory_oauth` (HTTPS) или `m_factory_oauth` (HTTP)
   (`HttpOnly; SameSite=Lax; MaxAge=600`) и перенаправляет на
   `https://github.com/login/oauth/authorize` с минимальной областью `read:user user:email`
   (**никогда** не `repo`).
3. При `GET /auth/github/callback`:
   *   Атомарно потребить строку `oauth_transactions` по `SHA-256(cookie)`
       (`expires_at > now`) и очистить cookie транзакции. Проверить `state` за постоянное
       время (`subtle.ConstantTimeCompare`).
   *   Обменять `code` + PKCE `code_verifier` в `https://github.com/login/oauth/access_token`.
   *   Вызвать `GET https://api.github.com/user` (прочитать неизменяемый числовой `id`,
       `login`, `name`, `avatar_url`; **игнорировать** `.email`, потому что он может быть
       неподтверждённым) и `GET https://api.github.com/user/emails` (собрать email в нижнем
       регистре, где `verified == true`, предпочитая `primary && verified` как
       отображаемый email).
   *   **Сразу выбросить access token GitHub** — никогда не хранить его и не писать в журнал.
   *   В одной транзакции (с блокировкой `auth_state`, если идёт создание пользователя или
       bootstrap):
       1. Найти существующего пользователя в `users` по `github_id`:
          *   Если найден и `disabled_at IS NOT NULL`: записать JSON аудита
              `auth.login.denied` и перенаправить на `/#/sign-in?error=disabled`.
          *   Если найден и включён: обновить поля профиля (`github_login`, `email`, `name`,
              `avatar_url`), создать строку `sessions`, записать `auth.login.succeeded`,
              перенаправить на `return_to`. (Если пользователь открыл ссылку приглашения,
              уже будучи активным участником, не перезаписывать его роль и не потреблять
              приглашение — просто выполнить вход.)
       2. Иначе проверить одноразовый bootstrap: если `auth_state.bootstrapped_at IS NULL` и
          `bootstrap_admin` равен `"github:" + strings.ToLower(login)`: установить
          `auth_state.bootstrapped_at = now`, вставить `users` с `role = 'admin'`, записать
          `member.bootstrapped` + `auth.login.succeeded`, создать строку `sessions`.
       3. Иначе проверить ожидающие неистёкшие приглашения:
          *   Если задан `oauth_transactions.invite_id`: проверить, что именно это
              приглашение всё ещё ожидает и не истекло И совпадает с
              `strings.ToLower(login)` (если `github_login != ''`) ИЛИ с любым подтверждённым
              email из `/user/emails` (если `email != ''`).
          *   Иначе: найти ожидающее неистёкшее приглашение, где `github_login = lower(login)`
              или `email IN (verified_emails)` (если каким-то образом одному человеку
              соответствуют несколько адресатов, побеждает самое новое).
          *   Если совпадение найдено: вставить `users` с `invite.role`, отметить
              `invites.accepted_by` + `accepted_at`, записать `invite.accepted` +
              `auth.login.succeeded`, создать строку `sessions`.
       4. Иначе: записать `auth.login.denied` (с `github_login`, пользователь не создаётся) и
          перенаправить на `/#/sign-in?error=not_invited`.

---

<a id="5-public-instance-security-hardening"></a>
## 5. Усиление безопасности публичного экземпляра

1. **Cookie сессии `Secure` и `__Host-` с учётом прокси:**
   *   Вычислять `isHTTPS = strings.HasPrefix(cfg.Server.PublicURL, "https://") ||
       cfg.Server.TLSCert != "" || (r != nil && r.TLS != nil)`.
   *   При `isHTTPS`: имя cookie `__Host-m_factory_session`, `Secure: true`, `HttpOnly: true`,
       `Path: "/"`, `Domain: ""`, `SameSite: Lax`. Локальная разработка по обычному HTTP
       использует `m_factory_session`.
   *   Когда задан `server.public_url`, перенаправлять или отклонять запросы с несовпадающим
       заголовком `Host` на браузерных маршрутах (кроме `GET /healthz`), чтобы алиас Cloud Run
       `*.run.app` не ломал OAuth cookie `__Host-`. Также разрешить хост из
       `server.public_url` внутри `loopbackHostOnly` (`controlplane/server/server.go:443`),
       чтобы работали локальные обратные прокси Caddy/nginx.
2. **Защита от CSRF через Go stdlib `net/http.CrossOriginProtection`:**
   *   M-Factory нацелен на Go 1.26.6 (`go.work`), где есть
       `net/http.NewCrossOriginProtection()`.
   *   Применять её ко всем небезопасным запросам с аутентификацией по cookie
       (`POST`/`PUT`/`PATCH`/`DELETE`), к `POST /api/v1/session` (предотвращает Login CSRF) и к
       `POST /api/v1/invites/prepare`.
   *   Пропускать без проверки только запросы, аутентифицированные строго через
       `Authorization: Bearer` (без запасного варианта через cookie), требовать
       `Content-Type: application/json` в JSON-обработчиках изменений и отклонять
       `Origin: null`.
3. **Строго bearer-only эндпоинты для машин:**
   *   Изменить `requireRunner` (`controlplane/server/auth.go:79`) с `requestToken(r)` на
       `bearerToken(r)` (как в `handleMCP`).
4. **Расширить существующие `securityHeaders` (`controlplane/server/server.go:457–464`):**
   *   Оставить существующие `base-uri 'none'`, `font-src 'self'`, `img-src 'self' blob:`,
       `Referrer-Policy: no-referrer` и `X-Content-Type-Options: nosniff`.
   *   Добавить `https://avatars.githubusercontent.com` в `img-src` (без шаблона `https:`),
       добавить `X-Frame-Options: DENY` и добавить `Strict-Transport-Security: max-age=31536000;
       includeSubDomains` при `isHTTPS`. **Не** добавлять `form-action 'self'` (это ломает
       OAuth-перенаправления в Chrome/Safari, если они когда-либо запускаются через форму).
5. **Ограниченный rate limiting по IP:**
   *   Определять IP клиента с помощью `server.trusted_proxy_hops` (по умолчанию `0` →
       `r.RemoteAddr`, что предотвращает подделку `X-Forwarded-For` на VM без прокси).
   *   Ограниченный LRU/TTL token bucket в памяти (например, не более 10 000 отслеживаемых IP)
       на `/auth/*`, `/api/v1/invites/prepare` и `POST /api/v1/session` (20 запросов в минуту
       на IP, burst 10).
   *   **Не** блокировать корректный аутентифицированный bearer-трафик с общего NAT IP, когда
       недействительный токен получает `401`; всплески `401` только писать в журнал в stdout.
6. **Структурированные JSON-журналы аудита (`log/slog`):**
   *   Писать однострочные JSON-записи аудита (`{"audit":true,"action":"...","actor_id":"...","actor_name":"...","target":"...","outcome":"...","ip":"..."}`)
       для успешного / отклонённого входа, bootstrap, создания / перевыпуска / отзыва /
       принятия приглашения, смены роли / отключения / повторного включения участника,
       создания / перевыпуска / отзыва токена и запуска / отмены / перезапуска задачи.
7. **Совместимость `GET /healthz`:**
   *   Когда `server.public_url` не loopback, возвращать `{"ok":true}` (без версии); на
       loopback- и приватных установках оставить `{"version": s.version}` (или явно обновить
       `TestHealthzIsOpenAndReturnsVersion` в `server_test.go:111–117`).

---

<a id="6-web-ui--cli-experience"></a>
## 6. Работа с веб-интерфейсом и CLI

<a id="frontend-boot--role-aware-routing"></a>
### Загрузка фронтенда и маршрутизация с учётом роли
*   Заменить проверку `GET /api/v1/repositories` в
    `controlplane/web/src/main.jsx:67` на `GET /api/v1/auth/status`, а после
    аутентификации — `GET /api/v1/me`.
*   Показывать `GET /api/v1/setup` (`main.jsx:101`) и точку-индикатор у пункта навигации
    «Настройки» только при `me.role === "admin"`.
*   Обновить `routes.js:20`, чтобы `#/settings` по умолчанию открывал `overview` для `admin`
    и `account` для `member`/`viewer`; перенаправлять `viewer` с `#/new`
    (`jobs-page.jsx:286`).
*   Скрывать элементы записи и администрирования в зависимости от роли:
    *   `viewer`: скрыть **Новая задача**, **Start one**, **Запустить**, **Запустить снова**,
        **Отменить** и **Удалить** раннер (`runners.jsx:141`).
    *   `member`: скрыть **Удалить** раннер (`runners.jsx:141`) и вкладки настроек
        администратора (`Overview`, `Projects`, `GitHub`, `Linear`, `Tokens`, `Team`).
    *   `admin`: полный UI, включая **Настройки → Команда** (`#/settings/team`) и
        **Настройки → Мой аккаунт** (`#/settings/account`).

<a id="settings--team-admin--settings--my-account-all-signed-in-users"></a>
### Настройки → Команда (`admin`) и Настройки → Мой аккаунт (все вошедшие пользователи)
*   **Мой аккаунт (`#/settings/account`):** сводка профиля (аватар, GitHub-логин, значок
    роли) и список активных браузерных сессий с кнопкой **Отозвать** для каждой сессии.
*   **Команда (`#/settings/team`):**
    *   **Таблица участников:** аватар, имя, GitHub-логин, выпадающий список роли
        (`admin`/`member`/`viewer`, недоступен для единственного активного администратора),
        статус (`Active`/`Disabled`), время последней активности и кнопка **Отключить** /
        **Включить снова**.
    *   **Пригласить участника:** тип адресата (`GitHub username` или `Email`) + значение +
        роль → один раз показывает одноразовую ссылку приглашения с фрагментом
        (`/#/invite#<secret>`) в баннере, откуда её можно скопировать.
    *   **Таблица ожидающих приглашений:** адресат, роль, срок действия, **Перевыпустить
        ссылку** и **Отозвать**.

<a id="cli-additions"></a>
### Дополнения CLI
*   `m-factory invite create --role <admin|member|viewer> (--github <login> | --email <addr>)`
    (печатает одноразовую ссылку `/#/invite#<secret>` на основе `server.public_url`, если он
    задан, иначе относительный путь)
*   `m-factory invite list` / `m-factory invite revoke <id>`
*   `m-factory user list` / `m-factory user set-role <id-or-github-login> <role>` / `m-factory user disable <id-or-github-login>` / `m-factory user enable <id-or-github-login>`

---

<a id="7-vertical-implementation-slices-ready-for-linear"></a>
## 7. Вертикальные срезы реализации (готовы для Linear)

| Срез | Объём | Готово, когда |
| --- | --- | --- |
| **Срез 1: схема и усиление публичной безопасности** | Добавить таблицы `auth_state`, `users`, `invites`, `sessions`, `oauth_transactions`; включить в SQLite `PRAGMA foreign_keys = ON`; перевести `POST /api/v1/session` быстрого старта на `sessions` (`auth_method='token'`) с каскадом отзыва токенов и отвязанным `settings_http.go`; исправить cookie `__Host-` с учётом прокси; добавить `net/http.CrossOriginProtection`, bearer-only `requireRunner`, отклонение `RoleAll` в публичном режиме, расширенные `securityHeaders`, `server.trusted_proxy_hops` + ограниченный rate limiter и правила «только перезапуск» в `reload.go`. | Существующий процесс быстрого старта и тесты проходят; новые тесты доказывают работу cookie `__Host-` за прокси, CSRF `403`, bearer-only раннеры (`401` на cookie), отклонение `RoleAll`, каскадный отзыв браузерных сессий при отзыве токена и rate limits. |
| **Срез 2: GitHub OAuth, bootstrap и приглашения** | Реализовать `auth.github`, `auth.bootstrap_admin`, проверку при старте с отказом для не-loopback, `/auth/github/{start,callback}` (stdlib `net/http` + PKCE + `oauth_transactions`), `POST /api/v1/invites/prepare`, `GET /api/v1/auth/status`, `GET /api/v1/me`, `GET/DELETE /api/v1/me/sessions`, CLI `m-factory invite`, а также UI входа и `/#/invite#<secret>`. | Первый администратор создаётся один раз (`auth_state.bootstrapped_at`); приглашённый пользователь использует адресное приглашение или приглашение с фрагментом; отключённый пользователь блокируется; неприглашённый получает `not_invited` + JSON аудита через `slog`; переименование логина не позволяет перехватить `github_id`. |
| **Срез 3: RBAC с 3 ролями и Настройки → Команда** | Применить `admin`/`member`/`viewer` ко всем маршрутам в `server.go` (через `Principal` + `AllowsScope`), сделать эндпоинты `/api/v1/team/{members,invites}` с защитой последнего администратора через блокировку `auth_state` и каскадом при отключении, сделать UI **Настройки → Команда** и **Настройки → Мой аккаунт**, ограничить действия фронтенда по ролям (`main.jsx`, `routes.js`, `runners.jsx`, `jobs-page.jsx`), добавить CLI `m-factory user` и подключить события аудита в JSON через `log/slog`. | Полный набор тестов матрицы RBAC проходит для `viewer`, `member`, `admin`, `runner` и токенов рабочего пространства с областью действия (включая JSON-RPC `isError: true` на `/mcp`); отключение пользователя завершает все активные сессии и ожидающие приглашения; последнего администратора нельзя понизить или отключить. |

---

<a id="security-verification-checklist"></a>
## Чек-лист проверки безопасности

- [ ] Каждый маршрут `/api/v1/*`, `/m-factory/*` и `/mcp` без аутентификации возвращает `401` (кроме `GET /api/v1/auth/status`, `POST /api/v1/invites/prepare` и `POST /api/v1/session`, когда он включён).
- [ ] Каждый маршрут матрицы RBAC протестирован с `viewer`, `member`, `admin`, `runner` и токенами операторов с областью действия (включая JSON-RPC `isError: true` на `/mcp` при недостаточной области).
- [ ] Изменения с аутентификацией по cookie, `POST /api/v1/session` и `POST /api/v1/invites/prepare` отклоняют cross-origin запросы и запросы с `Origin: null` (`403`).
- [ ] Маршруты раннеров игнорируют cookie браузерных сессий (`401`) и отклоняют bearer-токены, не принадлежащие раннерам (`403`); токены `RoleAll` отклоняются, когда включена публичная аутентификация.
- [ ] Отключение пользователя в одной транзакции отзывает все активные браузерные сессии и ожидающие приглашения, совпадающие с его логином / email; `RevokeToken`/`RegenerateToken` отзывает сессии быстрого старта типа `token`, не затрагивая OAuth cookie.
- [ ] Конкурентные транзакции понижения / отключения администраторов не могут сократить число активных администраторов ниже 1 (`409`); `bootstrap_admin` срабатывает не более одного раза (`auth_state.bootstrapped_at`).
- [ ] Повторное приглашение ранее отключённого / снова включённого или не зарегистрированного пользователя работает корректно; несовпадение OAuth `state`, сбой PKCE, повторное воспроизведение callback, истёкшее / отозванное приглашение, не тот пользователь по ссылке приглашения и open redirect через `return_to` (`//evil.com`) — всё это отклоняется.
- [ ] Запуск отклоняется при не-loopback `server.public_url` без `auth.github.enabled: true`, если только не задано `auth.allow_token_only_public: true`.
- [ ] Access token GitHub, сырые секреты сессий, сырые секреты приглашений и сырые bearer-токены никогда не хранятся в базе данных и не пишутся в журналы.
