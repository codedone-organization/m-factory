# Наблюдаемость

Control plane (управляющий сервер) отдаёт метрики в формате Prometheus на `GET /metrics` и две пробы
для оркестратора: `GET /healthz` (процесс жив) и `GET /readyz` (готов обслуживать запросы). Метрики
собраны без сторонних библиотек (`shared/metrics`) и описывают только сам control plane:
раннеры метрик не отдают.

<a id="health"></a>
## Пробы: `/healthz` и `/readyz`

Обе пробы открыты без токена и не раскрывают ни адрес базы, ни текст ошибки драйвера (он есть в журнале
control plane).

| Маршрут | Что проверяет | Ответ | Для чего |
| --- | --- | --- | --- |
| `GET /healthz` | Что процесс отвечает на HTTP; базу не трогает | Всегда 200: `{"version":"…"}`, а если `server.public_url` не loopback — `{"ok":true}` без версии | liveness и startup: перезапускать только зависший процесс |
| `GET /readyz` | Что база данных отвечает на запрос (`SELECT 1` за 2 секунды), на SQLite и PostgreSQL | 200 `{"ready":true,"database":"ok","leader":…}` или 503 `{"ready":false,"database":"unreachable","error":"…","fix":"…"}` | readiness: убрать экземпляр из балансировки, пока база недоступна |

Экземпляр, который не держит аренду лидера, тоже готов: он обслуживает HTTP, а фоновые циклы ведёт
лидер. Не используйте `/readyz` как liveness: короткий сбой базы иначе перезапустит все экземпляры
разом.

- **Kubernetes:** `deploy/kubernetes/control-plane/resources.yaml` использует `/healthz` для
  `startupProbe` и `livenessProbe` и `/readyz` для `readinessProbe`.
- **Docker:** образы control plane (`Dockerfile`, `deploy/kubernetes/control-plane.Dockerfile`,
  `deploy/cloudrun/Dockerfile`) объявляют `HEALTHCHECK` через `m-factory healthcheck`. Команда
  находит control plane по `server.listen` в `config.yaml` (или `--config`, `--url`), спрашивает
  `/readyz` и завершается с кодом 0, если он готов, и 1 с причиной и исправлением, если нет. Образы
  раннера (`runner.Dockerfile`, `deploy/docker/runner.Dockerfile`) `HEALTHCHECK` не объявляют.
- **Cloud Run** не использует `HEALTHCHECK`: по умолчанию он проверяет, что порт принимает соединения.

Пока база недоступна, движок не ставит прогоны в очередь, не снимает истёкшие аренды и не завершает
gates по таймауту. Он повторяет попытки с экспоненциальной задержкой до 30 секунд и пишет в журнал
одну строку `the database is unreachable since <время>` при начале сбоя, повторяет её раз в 5 минут и
сообщает, когда база снова отвечает.

<a id="metrics"></a>
## Метрики: `GET /metrics`

`/metrics` закрыт так же, как остальной API: нужен токен M-Factory с правом чтения (подойдёт
любой токен оператора, удобнее всего отдельный токен только для чтения) или cookie входа. Токен
раннера получает 403, запрос без токена — 401. Анонимно метрики не отдаются: подписи маршрутов
и счётчики задач раскрывают, как используется развёртывание.

Создайте токен для сборщика и положите его туда, откуда его читает Prometheus:

```sh
m-factory token create prometheus --scope read
```

```yaml
# prometheus.yml
scrape_configs:
  - job_name: m-factory
    scheme: https            # http, если control plane слушает без TLS в частной сети
    metrics_path: /metrics
    authorization:
      type: Bearer
      credentials_file: /etc/prometheus/m-factory-token
    static_configs:
      - targets: ["m-factory.example.com"]
```

Проверить вручную:

```sh
curl -fsS -H "Authorization: Bearer $(cat /etc/prometheus/m-factory-token)" https://m-factory.example.com/metrics
```

На публичном развёртывании (`server.public_url` не loopback) запрос с bearer-токеном к `/metrics`
принимается на любом `Host`, поэтому сборщик может обращаться к поду или экземпляру напрямую.
Каждый экземпляр отвечает за себя: счётчики HTTP и хостинга у каждого свои, а `m_factory_leader`
показывает, какой экземпляр сейчас ведёт фоновые циклы. Счётчики задач и прогонов читаются из общей
базы и одинаковы на всех экземплярах.

| Метрика | Тип | Метки | Что показывает |
| --- | --- | --- | --- |
| `m_factory_build_info` | gauge | `version` | Версия запущенного бинарного файла; значение всегда 1 |
| `m_factory_leader` | gauge | — | 1, пока экземпляр держит аренду лидера (`leader_leases`) и выполняет движок, иначе 0 |
| `m_factory_database_up` | gauge | — | 1, если чтение счётчиков из базы при этом сборе удалось, иначе 0 |
| `m_factory_jobs` | gauge | `state` | Задачи по состоянию (`new`, `working`, `waiting`, `pr_ready`, `done`, `failed`, `cancelled`); при каждом сборе один сгруппированный `COUNT` |
| `m_factory_runs_queued` | gauge | — | Прогоны в очереди, ждущие раннера |
| `m_factory_runs_active` | gauge | — | Прогоны, которые выполняет раннер |
| `m_factory_run_leases_expired_total` | counter | — | Прогоны, прерванные из-за истёкшей аренды: раннер перестал присылать heartbeat |
| `m_factory_engine_tick_errors_total` | counter | — | Такты движка (аренды, gates, триггеры, постановка в очередь), завершившиеся ошибкой |
| `m_factory_forge_requests_total` | counter | `forge` | Запросы к API хостинга (`gitea`, `github`) |
| `m_factory_forge_errors_total` | counter | `forge`, `kind` | Неудачные запросы к хостингу: `rate_limit`, `auth` (токен отклонён: замените его, см. [Конфигурация](configuration.md#control-plane-configyaml)), `timeout`, `other` |
| `m_factory_http_requests_total` | counter | `route`, `code` | Ответы control plane по шаблону маршрута (`GET /api/v1/tickets/{id}`, а не сырой путь) и классу статуса (`2xx`…`5xx`); запрос, не совпавший ни с одним маршрутом, считается как `unmatched` |
| `m_factory_http_request_duration_seconds` | histogram | `route` | Время ответа по шаблону маршрута |

Если база недоступна, `/metrics` всё равно отвечает 200 с `m_factory_database_up 0` и без
`m_factory_jobs` и счётчиков прогонов. Но проверка токена тоже читает базу, поэтому при полной
недоступности базы сборщик чаще получит ошибку аутентификации и пометит цель как `up == 0`; что
именно не так, покажет [`/readyz`](#health).

Примеры правил оповещения:

```yaml
groups:
  - name: m-factory
    rules:
      - alert: MFactoryNoLeader
        expr: max(m_factory_leader) == 0
        for: 5m
      - alert: MFactoryForgeTokenRejected
        expr: increase(m_factory_forge_errors_total{kind="auth"}[15m]) > 0
      - alert: MFactoryRunsStuckInQueue
        expr: m_factory_runs_queued > 0 and m_factory_runs_active == 0
        for: 30m
      - alert: MFactoryLostLeases
        expr: increase(m_factory_run_leases_expired_total[1h]) > 3
```
