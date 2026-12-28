# Спецификация 2: хранилище на PostgreSQL и конкурентная работа нескольких ревизий

*   **Автор:** M-Factory
*   **Статус:** Implemented
*   **Дата:** 2026-11-26
*   **Issue:** ENG-214
*   **Родительская архитектура:** [Production на Cloud Run и PostgreSQL](production-cloud-run.md)
*   **Предварительные условия:** [Спецификация 1: идентификация и управление доступом](identity-and-access.md) *(выполнено)*

--------------------------------------------------------------------------------

<a id="overview"></a>
## Обзор

Хранилище SQLite в единственном бинарном файле M-Factory (`.m-factory/tickets.db`) остаётся вариантом по умолчанию без настройки для ноутбуков и дешёвых развёртываний на одной VM. Для production-развёртываний команды на Google Cloud Run (спецификация 3) — где файловые системы контейнеров эфемерны, а при плавающем развёртывании ревизии `N-1` и `N` ненадолго работают одновременно — M-Factory нужен **PostgreSQL как полноценное хранилище** за существующим API `controlplane/tickets.Store`.

Эта спецификация определяет:
1. **Драйвер и маршрутизацию подключения (`pgx/v5/stdlib`):** поддержку и путей к файлу SQLite, и URL PostgreSQL (`postgres://` / `postgresql://`, TCP/TLS и Unix-сокеты Cloud SQL) через переопределение переменной окружения `DATABASE_URL` или `server.database`, безопасное для пулеров выполнение запросов (`QueryExecModeExec`), защиту Cloud Run, которая при ошибке отказывает в запуске, и полное отсутствие утечки секретов в `control-plane.json` или логи.
2. **SQL, не зависящий от диалекта, во всех 19 существующих таблицах (+ 2 новых):** устранение каждой конструкции только для SQLite, найденной при аудите `controlplane/tickets/` (`rowid`, `SUM(boolean)`, `group_concat`, `COLLATE NOCASE`, `AUTOINCREMENT`, `INSERT OR IGNORE`, `BLOB`, ловушки 32-битных `REAL`/`INTEGER` в Postgres, `SUM(bigint) -> NUMERIC` и чтение integer вместо bool в `probed` / `cost_unknown`).
3. **Полную безопасность конкурентного доступа при `READ COMMITTED` в PostgreSQL:** глобальный порядок блокировок (`tickets FOR UPDATE` → `runs FOR UPDATE`), `ClaimRun` на основе compare-and-swap без блокировок, атомарный `DELETE ... RETURNING` в `ConsumeOAuthTransaction`, защищённый `CompleteRun`, приглашения, сериализованные через `auth_state`, и восстановление после `23505` с откатом в `CreateTicket` / `AddInput` / `CreateScopedToken`.
4. **Версионированные миграции по схеме expand-and-contract:** монотонная таблица `schema_migrations`, защищённая одной блокировкой `pg_advisory_xact_lock` в рамках транзакции с `SET LOCAL lock_timeout = '5s'`.
5. **`leader_leases` в базе данных:** координацию шести периодических фоновых циклов M-Factory в четырёх группах воркеров (`engine.Run` — включает `Tick`, `runDeliveries` и `runPRChecks` — плюс `schedule.Run`, `runLinear` и `runAuthPrune`) между пересекающимися ревизиями Cloud Run без сессионных advisory-блокировок.
6. **Равноценную проверку в CI на SQLite и PostgreSQL:** полные наборы тестов `controlplane/tickets` и `controlplane/server` с `-race` запускаются и на SQLite, и на PostgreSQL 16 в `.github/workflows/ci.yml`.

--------------------------------------------------------------------------------

<a id="1-configuration-database_url-and-driver-choice"></a>
## 1. Конфигурация, `DATABASE_URL` и выбор драйвера

<a id="driver-githubcomjackcpgxv5stdlib"></a>
### Драйвер: `github.com/jackc/pgx/v5/stdlib`
*(Выбран вместо `pgxpool` из исходного родительского документа, чтобы `tickets.Store` сохранял единый код на `*sql.DB` для SQLite и PostgreSQL с одной зависимостью на чистом Go с `CGO_ENABLED=0`.)*

*   Разбирать DSN через `pgx.ParseConfig(dsn)` и явно задавать:
    *   **`cfg.DefaultQueryExecMode = pgx.QueryExecModeExec`** — использует безымянные операторы расширенного протокола вместо `QueryExecModeCacheStatement`. Это безопасно за **PgBouncer / пулингом транзакций Neon** (ни одной ошибки `prepared statement already exists/does not exist`) и сохраняет типизированную/двоичную привязку `BYTEA`.
    *   Открывать через `stdlib.OpenDB(*cfg)`.
*   **Размер пула (безопасно при пересечении ревизий в Cloud Run):**
    *   `--max-instances=1` в Cloud Run действует **на ревизию**, поэтому при плавающем развёртывании ненадолго работают **2 экземпляра** (`N-1` + `N`).
    *   Пул PostgreSQL по умолчанию: **`MaxOpenConns = 8`**, `MaxIdleConns = 2`, `ConnMaxIdleTime = 5m`, `ConnMaxLifetime = 30m`. Две пересекающиеся ревизии в пике дают `16` подключений — с запасом меньше значения по умолчанию `max_connections = 25` у Cloud SQL `db-f1-micro` (около 20 доступно).
    *   Необязательное переопределение через переменную окружения `DATABASE_MAX_OPEN_CONNS` (проверяется диапазон `1..100`; при неверном значении запуск корректно завершается ошибкой).
    *   Проверка доступности при запуске (`db.PingContext`) с тайм-аутом 10 секунд завершается **до** выполнения миграций и **до** того, как `net.Listen` займёт `$PORT`.
*   Настройка пула SQLite не меняется (`SetMaxOpenConns(1)`, `SetMaxIdleConns(1)`, `SetConnMaxIdleTime(0)`, `SetConnMaxLifetime(0)`).

<a id="database_url-precedence-connection-formats--cloud-run-fail-closed-guard"></a>
### Приоритет `DATABASE_URL`, форматы подключения и защита Cloud Run с отказом при ошибке

| Приоритет | Источник | Пример |
| --- | --- | --- |
| 1 (высший) | Переменная окружения `DATABASE_URL` | `postgresql://user:pass@host/db?sslmode=require` |
| 2 | `server.database` в `config.yaml` | `.m-factory/tickets.db` |
| 3 (по умолчанию) | Встроенный путь для быстрого старта | `.m-factory/tickets.db` |

**Поддерживаемые форматы DSN PostgreSQL:**
*   **TCP + TLS (Neon / RDS / Cloud SQL Private IP / собственный сервер):** `postgresql://user:pass@db.example.com:5432/m-factory?sslmode=require`
*   **Unix-сокет Cloud SQL (Cloud Run `--add-cloudsql-instances`):** `postgres://user:pass@/m-factory?host=/cloudsql/PROJECT:REGION:INSTANCE` *(обратите внимание: хост в URL пуст, а используется параметр запроса `host=`)*
*   **PgBouncer / пулер транзакций Neon:** обычный URL `postgresql://...` — работает автоматически, потому что `DefaultQueryExecMode = pgx.QueryExecModeExec`.

**Правила безопасности:**
1. **`config.IsPostgresURL(dsn string) bool`:** возвращает `true`, если `dsn` после обрезки пробелов начинается с `postgres://` или `postgresql://` (без учёта регистра). Поддерживает URL Unix-сокета Cloud SQL с пустым хостом.
2. **Обход разрешения путей файловой системы:**
   *   В `config.applyServerDefaults` (`controlplane/config/config.go:330-379`): применять переопределение `DATABASE_URL` до разрешения путей; если `IsPostgresURL(server.Database)` истинно, пропускать `resolveConfigPath`.
   *   В `tickets.Open(dsn)` (`controlplane/tickets/store.go`): если `IsPostgresURL(dsn)` истинно, пропускать `os.MkdirAll` и `os.Chmod` и переходить к `openPostgres(dsn)`.
3. **Не допускать незаметного отката на эфемерный SQLite в Cloud Run:**
   *   В `server.New` (`controlplane/server/server.go`): если `os.Getenv("K_SERVICE") != ""` (Cloud Run всегда её задаёт) и `!config.IsPostgresURL(cfg.Server.Database)`, **отказываться запускаться** с понятной ошибкой, которая говорит оператору задать `DATABASE_URL` (это предотвращает незаметную потерю данных при неверно настроенном секрете).
   *   Записывать в лог активное хранилище при запуске (`sqlite: <path>` или `postgres: <redacted>`).
4. **Никакой утечки учётных данных:**
   *   `config.RedactDatabaseURL(dsn string) string` удаляет учётные данные через `url.Parse` И, если `url.Parse` не справился (например, неэкранированные спецсимволы в паролях), откатывается на скрытие `://...@` на уровне строки. `tickets.Open` очищает все ошибки разбора/подключения/проверки доступности через `RedactDatabaseURL`.
   *   В `controlplane/internal/cli/reload.go`: защитить **и** `writeControlPlaneState` (`reload.go:62-83`), **и** `findControlPlaneState` (`reload.go:125-129`) проверкой `!config.IsPostgresURL(...)`, чтобы DSN PostgreSQL никогда не записывались в `.m-factory/control-plane.json`, а `filepath.Dir(dsn)` никогда не вызывался для URL.
5. **Примечание о CLI:** `m-factory token`, `m-factory invite` и `m-factory user` открывают хранилище напрямую через `config.LoadConfig` (`DATABASE_URL` для них работает так же); `m-factory reload` работает только на VM (конфигурация Cloud Run неизменяема).

--------------------------------------------------------------------------------

<a id="2-timestamp-precision--dialect-abstraction"></a>
## 2. Точность временных меток и абстракция диалекта

<a id="canonical-utc-text-timestamps"></a>
### Канонические временные метки UTC в `TEXT`
`stamp(t time.Time)` в M-Factory форматирует каждую временную метку как UTC RFC3339Nano фиксированной ширины с 9 цифрами (`2006-01-02T15:04:05.000000000Z`).
*   PostgreSQL `TIMESTAMPTZ` хранит только **6 цифр — точность до микросекунд** и молча отбрасывает наносекунды. Это сломало бы точные сравнения до наносекунды в `configForTicket` / `PinnedFactory` (`controlplane/engine/engine.go:150, 181`) и `sameTime` (`controlplane/tickets/pulls.go:275`).
*   **Решение:** хранить столбцы с временными метками как канонический UTC RFC3339Nano фиксированной ширины в `TEXT` **и** в SQLite, **и** в PostgreSQL. Это сохраняет точность до наносекунд, делает `<`, `>=`, `ORDER BY` и `substr(ts, 1, 10)` побайтово одинаковыми и устраняет расхождения драйверов в часовых поясах и чтении значений.

<a id="compile-time-safe-dialect-wrapper-internalticketsdialectgo"></a>
### Обёртка диалекта с проверкой при компиляции (`controlplane/tickets/dialect.go`)
Добавить `dialect` (`dialectSQLite`, `dialectPostgres`) в `Store`:
*   **`rebind(query string) string`:** в SQLite ничего не делает; в PostgreSQL превращает плейсхолдеры `?` **вне** SQL-литералов в одинарных кавычках (с учётом экранированных `''`) и комментариев `--` / `/* */` в `$1, $2, ...`.
*   **`dbQuerier` и `txQuerier`:** оборачивают `*sql.DB` и `*sql.Tx`, чтобы `QueryContext`, `QueryRowContext` и `ExecContext` всегда вызывали `rebind`.
*   Изменить сигнатуру `inTx` на `inTx(ctx context.Context, work func(querier) error) error` (плюс `inTxReadOnly(ctx, work)` с `sql.LevelRepeatableRead` + `ReadOnly: true` в Postgres для согласованных снимков в `ListTicketsPage` и `ListBoardTickets`). Передача `querier` вместо сырого `*sql.Tx` превращает обход `rebind` в **ошибку компиляции**.
*   **`s.forUpdate() string`:** возвращает `""` в SQLite и `" FOR UPDATE"` в PostgreSQL.
*   **`boolToInt(b bool) int`:** возвращает `1` или `0` (явно используется при записи `runners.probed` и `run_stages.cost_unknown`; при чтении значение считывается в `int` и преобразуется как `v != 0`).
*   **`isUniqueViolation(err error) bool`:** распознаёт `UNIQUE constraint failed` в SQLite (срез 2.1) и `*pgconn.PgError` с SQLSTATE `23505` в PostgreSQL (срез 2.2).

--------------------------------------------------------------------------------

<a id="3-exhaustive-sqlite--postgresql-portability-fixes"></a>
## 3. Полный список исправлений переносимости SQLite → PostgreSQL

Каждая действующая конструкция только для SQLite в `controlplane/tickets/` заменяется переносимым SQL:

| Место | Конструкция только для SQLite | Переносимая замена (SQLite + PostgreSQL) |
| --- | --- | --- |
| `store.go:575, 1344, 1447`, `progress.go:114` (`CurrentStep`) | `runs.rowid` (4 запроса) | Добавить монотонный `runs.seq` (`BIGSERIAL` в Postgres; `INTEGER NOT NULL DEFAULT 0`, заполняемый из `rowid`, в SQLite). **`INSERT`, разный для диалектов:** в Postgres `seq` не указывается (используется `BIGSERIAL` без блокировок); в SQLite вычисляется `(SELECT COALESCE(MAX(seq),0)+1 FROM runs)` внутри `inTx` с единственным писателем. Запросы `ORDER BY seq` / `seq >= (SELECT seq FROM runs WHERE id=?)`. |
| `store.go:1080, 1305` | `tickets.rowid` (2 запроса) | Добавить монотонный `tickets.seq` (`BIGSERIAL` в Postgres; `INTEGER NOT NULL DEFAULT 0`, заполняемый из `rowid`, в SQLite; тот же разный для диалектов `INSERT`). Запросы `ORDER BY seq DESC` / `ORDER BY seq ASC`. |
| `store.go:77` | `ticket_entries.id INTEGER PRIMARY KEY AUTOINCREMENT` | SQLite сохраняет `INTEGER PRIMARY KEY AUTOINCREMENT`; Postgres использует `BIGSERIAL PRIMARY KEY`. (Вызовов `LastInsertId()` нет.) |
| `store.go:82, 100` | `REAL` (в Postgres это 32-битный `float4`!) и `INTEGER` (32 бита) для столбцов `int64` | DDL v1 для Postgres объявляет `cost DOUBLE PRECISION`, а `tokens`, `duration_millis`, `sequence`, `seq` — как `BIGINT`. Все запросы `SUM(tokens)` (`stats.go:282, 409`, `usage.go:32`, `ledger.go:34`) используют `CAST(COALESCE(SUM(tokens),0) AS BIGINT)`, потому что `SUM(bigint)` в Postgres возвращает `NUMERIC`. |
| `store.go:397-405` | 5 столбцов, добавляемых только через `addColumns` (`pr_opened_at`, `first_review_at`, `human_reviews`, `cost_unknown`, `probed`) | Явно включены в канонический DDL v1 для Postgres. |
| `usage.go:29–31` | `SUM(status='succeeded')`, `SUM(status IN (...))` | `SUM(CASE WHEN status='succeeded' THEN 1 ELSE 0 END)`. |
| `runners.go:67, 186`, `store.go:604, 1577`, `stats.go:685` | Передача Go `bool` в столбец `INTEGER` / чтение `INTEGER` в `bool` | Явно записывать `boolToInt(b)` (`0`/`1`) и читать в `int` (`!= 0`). |
| `reports.go:39` | `group_concat(r.kind)` | Запрашивать `tracker_reports` для найденных ID тикетов вторым переносимым запросом (с защитой `if len(jobs) == 0 { return jobs, nil }`) и собирать `job.Reported` в Go. |
| `store.go:102`, `projects.go:18, 40, 47` | `COLLATE NOCASE` + `ON CONFLICT(repo)` + `ORDER BY repo` | Схема Postgres использует `projects(repo TEXT PRIMARY KEY, ...)` + `CREATE UNIQUE INDEX idx_projects_repo_lower ON projects(LOWER(repo))`. `AddProject` использует `ON CONFLICT DO NOTHING` без цели (ловит конфликты и по PK, и по индексу с lower); `RemoveProject` использует `WHERE LOWER(repo) = LOWER(?)`; `Projects()` использует `ORDER BY LOWER(repo), repo`. |
| `store.go:103` | `run_patches.body BLOB` | `BLOB` в SQLite, `BYTEA` в Postgres. |
| `store.go:109` | `INSERT OR IGNORE INTO auth_state ...` | `INSERT INTO auth_state (id, bootstrapped_at) VALUES (1, NULL) ON CONFLICT (id) DO NOTHING`. |
| `store.go:2009, 2018` | `coalesce(last_used_at,'') < ?` | `(last_used_at IS NULL OR last_used_at < ?)`. |
| `auth_store.go:991` | `ORDER BY (u.disabled_at IS NOT NULL) ASC` | `ORDER BY CASE WHEN u.disabled_at IS NULL THEN 0 ELSE 1 END ASC, u.created_at ASC, u.id ASC`. |

--------------------------------------------------------------------------------

<a id="4-concurrency-design-for-postgresql-read-committed"></a>
## 4. Конкурентный доступ при `READ COMMITTED` в PostgreSQL

`SetMaxOpenConns(1)` в SQLite скрывает гонки при записи, которые сразу проявляются при `READ COMMITTED` в PostgreSQL. Каждая пишущая транзакция соблюдает строгие инварианты конкурентного доступа с **единым глобальным порядком блокировок**, чтобы не допустить взаимных блокировок AB-BA (`SQLSTATE 40P01`):

> **Глобальный порядок блокировок:** `auth_state` (для операций с аутентификацией/командой) | `tickets` (`FOR UPDATE`) → `runs` (`FOR UPDATE`)

1. **Атомарное использование OAuth-транзакции (`auth_store.go:534`):**
   *   Заменить `SELECT` + непроверяемый `DELETE` атомарным использованием в одном операторе:
       ```sql
       DELETE FROM oauth_transactions WHERE id_hash = ? AND expires_at > ?
       RETURNING provider, state, pkce_verifier, return_to, invite_id, expires_at, created_at
       ```
       (Поддерживается и в SQLite ≥3.35, и в PostgreSQL; полностью устраняет гонки при повторе callback.)
2. **`ClaimRun` на основе compare-and-swap без блокировок (`store.go:1436`):**
   *   Цикл до `maxClaimRetries = 32` раз:
     1. Постранично перебрать прогоны в очереди (`WHERE status=? AND kind='agent' AND harness IN (...) ORDER BY seq ASC, id ASC`) и выбрать первый прогон, для которого `accept == nil || accept(ticket)`. Если такого нет, вернуть `(nil, nil)`.
     2. В пишущей транзакции заблокировать тикет (`SELECT ... FROM tickets WHERE id=?` + `s.forUpdate()`), чтобы безопасно зафиксировать `before.UpdatedAt`, затем выполнить атомарное условное обновление:
        ```sql
        UPDATE runs SET status=?, runner=?, lease_expires_at=?, started_at=?
        WHERE id=? AND status=?
        ```
        *   Если `RowsAffected() == 0`: этот прогон забрал или отменил другой раннер — откатить и повторить!
        *   Если `RowsAffected() == 1`: обновить `tickets.updated_at`, отметить `ticket_entries.consumed_by_run`, закоммитить и вернуть `Claim`.
   *   Если все 32 попытки упираются в конкуренцию, вернуть `(nil, nil)` (без HTTP 500; раннер повторит при следующем опросе).
3. **Защищённый `CompleteRun` (`store.go:1524`) и изменения тикетов/прогонов:**
   *   Блокировать `tickets` (`FOR UPDATE`), затем `runs` (`FOR UPDATE`) через `s.forUpdate()` в `CompleteRun`, `Cancel`, `reply`/`Rerun`, `AddInput`, `QueueRun`, `Apply`, `SetPRState`, `SetShipping`, `StewardRequeue` и `RenewLease`.
   *   В `CompleteRun` защитить `UPDATE runs SET ... WHERE id=? AND status=?` и проверять `RowsAffected() == 0` → `ErrRunNotActive` (предотвращает гонки с `ExpireLeases`, `Cancel` или дубликаты при повторе раннером).
   *   В `IngestRunEvents` (`store.go:1613`) блокировать строку `runs` (`FOR UPDATE`) перед чтением курсора последовательности и обновлением `run_progress`.
4. **Восстановление после нарушения уникальности с откатом (`CreateTicket`, `AddInput`, `CreateScopedToken`):**
   *   Добавить частичный уникальный индекс `one_active_ticket_per_schedule ON tickets(source) WHERE source LIKE 'schedule:%' AND state='working'`.
   *   Поскольку PostgreSQL прерывает транзакцию после `23505`, проверять `isUniqueViolation(err)` **вне** `inTx` (после отката):
       *   `CreateTicket`: заново прочитать победивший тикет по `SourceKey`, активной паре `(repo, issue_number)` или активному `schedule:*` и вернуть `(existing, false, nil)`.
       *   `AddInput`: заново прочитать тикет и вернуть `(ticket, false, nil)`.
       *   `CreateScopedToken`: отображать `isUniqueViolation(err)` в `ErrTokenExists` (`409 Conflict`).
5. **Сериализация аутентификации и приглашений (`auth_store.go`):**
   *   `CreateInvite`, `RegenerateInvite` и `RevokeInvite` сначала выполняют `UPDATE auth_state SET id = id WHERE id = 1` внутри `inTx` (как `ResolveGitHubLogin` и `UpdateUser`). Это не даёт одновременно создать дубли ожидающих приглашений или оживить приглашения отключённых пользователей.
6. **Согласованные снимки при чтении (`ListTicketsPage`, `ListBoardTickets`):**
   *   Использовать `inTxReadOnly` (`sql.LevelRepeatableRead`, `ReadOnly: true` в Postgres), чтобы `COUNT(*)`, строки страницы и `ticketSummary` видели один согласованный снимок.

--------------------------------------------------------------------------------

<a id="5-versioned-expand-and-contract-migrations"></a>
## 5. Версионированные миграции по схеме expand-and-contract

```sql
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    INTEGER PRIMARY KEY,
    applied_at TEXT NOT NULL
);
```

*   **Протокол миграций PostgreSQL (`openPostgres`):**
    1. Получить закреплённое подключение (`conn, err := db.Conn(ctx)`; `defer conn.Close()`) с тайм-аутом контекста запуска 30 секунд.
    2. Начать **одну** транзакцию `tx` и выполнить:
       *   `SELECT pg_advisory_xact_lock(73310202601)` (в рамках транзакции — автоматически снимается при commit/rollback, безопасно за пулерами транзакций PgBouncer/Neon).
       *   `SET LOCAL lock_timeout = '5s'` (чтобы зависший `ALTER TABLE` быстро завершался ошибкой, а не вставал в очередь за ревизией `N-1`, блокируя весь трафик `N-1`).
    3. Убедиться, что `schema_migrations` существует, прочитать `COALESCE(MAX(version), 0)` и последовательно применить каждую ожидающую миграцию `v > current` внутри этой единственной транзакции с advisory-блокировкой (DDL в PostgreSQL транзакционный; нетранзакционный DDL вроде `CREATE INDEX CONCURRENTLY` в миграциях при запуске запрещён).
    4. Записать `(version, stamp(now))` в `schema_migrations` и закоммитить.
    *   Миграция v1 создаёт все 21 таблицу (включая все 5 столбцов, добавлявшихся только через `addColumns`, `tickets.seq BIGSERIAL`, `runs.seq BIGSERIAL`, `leader_leases`, `idx_projects_repo_lower`, `one_active_ticket_per_schedule`, `idx_runs_queued_seq` и `idx_tickets_source_seq`) и заполняет `auth_state(id=1)`.
*   **Протокол миграций SQLite (`openSQLite`):**
    *   Выполняет идемпотентные `CREATE TABLE IF NOT EXISTS` + существующий `addColumns` (добавляя `tickets.seq` и `runs.seq` и заполняя их через `UPDATE tickets SET seq = rowid WHERE seq = 0`, `UPDATE runs SET seq = rowid WHERE seq = 0`), создаёт `leader_leases`, `schema_migrations`, `idx_projects_repo_lower` и `one_active_ticket_per_schedule` и выполняет устаревшие, только для SQLite, `backfillOrigins` + очистку `needs_you`.
*   **Правило expand-and-contract:** будущие миграции должны оставаться аддитивными/совместимыми с ревизией `N-1` во время плавающих развёртываний Cloud Run.

--------------------------------------------------------------------------------

<a id="6-database-backed-leader-leases-leader_leases"></a>
## 6. Аренда лидерства в базе данных (`leader_leases`)

M-Factory выполняет **шесть периодических фоновых циклов в четырёх группах воркеров** (`engine.Run` — включает `Tick`, `runDeliveries` и `runPRChecks` — плюс `schedule.Run`, `runLinear` и `runAuthPrune`). Во время плавающего развёртывания Cloud Run ревизии `N-1` и `N` ненадолго работают одновременно.

<a id="schema--store-api-internalticketslease_storego"></a>
### Схема и API хранилища (`controlplane/tickets/lease_store.go`)
```sql
CREATE TABLE IF NOT EXISTS leader_leases (
    name             TEXT PRIMARY KEY,
    holder_id        TEXT NOT NULL,
    lease_expires_at TEXT NOT NULL
);
```
*   `AcquireOrRenewLease(ctx, name, holderID string, ttl time.Duration) (bool, error)`:
    ```sql
    INSERT INTO leader_leases(name, holder_id, lease_expires_at) VALUES(?, ?, ?)
    ON CONFLICT(name) DO UPDATE
      SET holder_id = excluded.holder_id, lease_expires_at = excluded.lease_expires_at
      WHERE leader_leases.holder_id = excluded.holder_id
         OR leader_leases.lease_expires_at <= ?
    ```
    Возвращает `RowsAffected() > 0` (`false, nil`, если неистёкшую аренду держит другой владелец).
*   `ReleaseLease(ctx, name, holderID string) error`: `DELETE FROM leader_leases WHERE name = ? AND holder_id = ?`.

<a id="leader-coordinator-in-controlplaneserverserve"></a>
### Координатор лидерства в `server.Server.Serve`
*   Генерирует уникальный ID процесса `cp_<16 random hex>`. (Если в модульных тестах `s.store == nil`, запускает фоновые циклы напрямую, без аренды в БД.)
*   Константы (настраиваются в `Server` для быстрых модульных тестов):
    *   `leaseName = "control-plane"`
    *   `leaseTTL = 45 * time.Second`
    *   `leaseRenewInterval = 15 * time.Second` (пока процесс лидер)
    *   `leaseAcquireInterval = 2 * time.Second` (в режиме ожидания → перехват `<2s` при чистой передаче!)
    *   `leaseRPCTimeout = 5 * time.Second` (на каждый вызов получения/продления)
*   **Устойчивость к временным ошибкам и расхождению часов:**
    *   Записывать `attemptStart := now()` *перед* каждым RPC `AcquireOrRenewLease`; при `(true, nil)` устанавливать `leaseValidUntil = attemptStart.Add(leaseTTL)`.
    *   При `(false, nil)` (аренду перехватили/держит другой): **сразу** отменить `leaderCtx` и дождаться завершения горутин воркеров.
    *   При временной ошибке БД в роли лидера: повторять каждые `2s`, а не метаться из-за одного сбоя, и заранее отменять `leaderCtx`, если `now()` достигает `leaseValidUntil - 5s` (запас в 5 с поглощает расхождение часов NTP в Cloud Run и предотвращает split-brain!).
*   **Корректная передача при `SIGTERM`:**
    *   `leaderCtx` отменяется сразу, параллельно с `httpServer.Shutdown` (см. спецификацию 3, §1.3).
    *   Вызывать `ReleaseLease` (с тайм-аутом `1.5s`) **только после** того, как все четыре группы воркеров корректно завершились; если к сроку завершения какой-то воркер всё ещё завис, записать ошибку в лог и пропустить `ReleaseLease`, чтобы TTL в 45 с защитил от split-brain.
*   Обслуживание HTTP (API, UI, опрос/heartbeat/события/завершение для раннеров, MCP, OAuth) остаётся активным на **каждой** ревизии независимо от лидерства.

--------------------------------------------------------------------------------

<a id="7-dual-sqlite--postgresql-testing--ci"></a>
## 7. Тестирование и CI на SQLite и PostgreSQL

1. **Тестовая обвязка PostgreSQL с изоляцией по схемам:**
   *   Если задан `TEST_POSTGRES_URL`, `openStore(t)` (общий для фикстур `controlplane/tickets` и `controlplane/server`) создаёт новую схему `CREATE SCHEMA test_<16 hex>` через административное подключение, добавляет `search_path=test_<16 hex>` как параметр запроса URL к DSN, передаваемому в `tickets.Open(testDSN)` (чтобы `pgx/v5/stdlib` отправлял `search_path` на **каждом** подключении из пула), и выполняет `DROP SCHEMA IF EXISTS test_<16 hex> CASCADE` в `t.Cleanup` после `store.Close()`.
   *   Тесты только для SQLite — обновление старых файлов и триггеров (`pulls_test.go`, `origin_test.go`, тест триггера в `store_test.go`) — корректно пропускаются, если задан `TEST_POSTGRES_URL`; любые вспомогательные вызовы сырого `store.db.Exec("...?...")` в `controlplane/tickets/*_test.go` идут через `store.exec`, чтобы работать на обоих хранилищах.
2. **Набор тестов конкурентного доступа для PostgreSQL:**
   *   8 горутин одновременно вызывают `ClaimRun` для 20 прогонов в очереди → каждый прогон забран ровно один раз, ни одного дубликата, ни одной ошибки.
   *   Одновременные `CreateTicket` с одинаковым `SourceKey` и одинаковым `schedule:*` → создан ровно 1 тикет.
   *   Одновременные `ConsumeOAuthTransaction` с одной и той же cookie `moauth_` → успешен ровно 1, остальные получают `ErrNotFound`.
   *   Одновременные `CompleteRun` и `Cancel` / повтор → чистый `ErrRunNotActive`, ни одной дублирующей записи.
   *   Одновременное понижение/отключение последнего администратора через `UpdateUser` → остаётся хотя бы 1 активный администратор.
   *   Конкуренция `AcquireOrRenewLease` / `ReleaseLease`, чистая передача `<2s` и переключение по TTL.
3. **Workflow CI (`.github/workflows/ci.yml`):**
   *   Добавить задание `postgres` (сервисный контейнер `postgres:16-alpine`, обязателен для `check`), которое запускает `TEST_POSTGRES_URL=postgres://m_factory:m_factory@127.0.0.1:5432/m_factory_test?sslmode=disable go test -race ./controlplane/tickets/... ./controlplane/server/...`.

--------------------------------------------------------------------------------

<a id="8-vertical-implementation-slices"></a>
## 8. Вертикальные срезы реализации

| Срез | Объём | Готово, когда |
| --- | --- | --- |
| **Срез 2.1: SQL без привязки к диалекту и исправления конкурентного доступа** | Добавить `dialect.go` (`rebind`, `dbQuerier`/`txQuerier`, `forUpdate`, `boolToInt`, `isUniqueViolation` для SQLite), перевести `inTx` на `func(querier) error` + `inTxReadOnly`, добавить `tickets.seq` и `runs.seq` (убрав все 6 запросов с `rowid`), переписать `SUM(CASE...)` в `usage.go`, `CAST(SUM(tokens) AS BIGINT)`, второй запрос в `reports.go`, `ON CONFLICT DO NOTHING` + индекс/сортировку по `LOWER(repo)` в `projects.go`, преобразования int для `probed`/`cost_unknown`, атомарный `DELETE ... RETURNING` в `ConsumeOAuthTransaction`, CAS в `ClaimRun`, защищённый `CompleteRun`, порядок блокировок `FOR UPDATE`, приглашения с блокировкой `auth_state` и восстановление после `23505`/нарушения уникальности в `CreateTicket`/`AddInput`/`CreateScopedToken`. | Весь существующий набор тестов с `-race` проходит на SQLite; в `controlplane/tickets/` не осталось ни `rowid`, ни `group_concat`, ни `SUM(boolean)`. |
| **Срез 2.2: драйвер `pgx/v5`, миграции и `DATABASE_URL`** | Добавить `github.com/jackc/pgx/v5`, реализовать `openPostgres` (`QueryExecModeExec`, `MaxOpenConns=8`, `DATABASE_MAX_OPEN_CONNS`) + `schema_migrations` + `pg_advisory_xact_lock` в одной транзакции + `lock_timeout='5s'`, подключить `DATABASE_URL` + `IsPostgresURL` + `RedactDatabaseURL` в `config.go`, защиту от SQLite в Cloud Run по `K_SERVICE` с отказом при ошибке, защитить `writeControlPlaneState` и `findControlPlaneState` в `reload.go`, добавить тестовую обвязку `TEST_POSTGRES_URL` с изоляцией по схемам + тесты конкурентного доступа и подключить задание `postgres` в `.github/workflows/ci.yml`. | Полные наборы тестов `controlplane/tickets` и `controlplane/server` с `-race` проходят в CI и на SQLite, и на PostgreSQL 16. |
| **Срез 2.3: фоновый координатор `leader_leases`** | Добавить таблицу `leader_leases`, `AcquireOrRenewLease` / `ReleaseLease`, встроить супервизор лидерства (`leaseTTL=45s`, `renewInterval=15s`, `acquireInterval=2s`, тайм-аут RPC `5s` + запас) в `server.Server.Serve`, защищая все 6 циклов в 4 группах воркеров, с тестами передачи/переключения. | Два control plane на одной БД никогда не запускают дублирующие фоновые циклы; чистое освобождение передаёт лидерство за `<2s`; при падении переключение происходит после TTL. |
