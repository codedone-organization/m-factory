# Egress-прокси на стороне хоста с подстановкой учётных данных для Docker-раннеров

*   **Автор:** M-Factory
*   **Статус:** Proposed
*   **Дата:** 2026-12-02
*   **Связанные документы:** [Раннеры](../runners.md), [Учётные данные](../credentials.md), [Безопасность](../../SECURITY.md), [Архитектура](../../ARCHITECTURE.md)

--------------------------------------------------------------------------------

<a id="overview"></a>
## Обзор

Docker-раннер M-Factory (`runner/internal/dockerrunner`) изолирует каждую задачу в эфемерном
усиленном контейнере с необязательной изоляцией системных вызовов через gVisor
(`runtime: runsc`). Сегодня на Linux VM остаются две бреши в безопасности:

1. **Секреты находятся внутри песочницы.** `dockerrunner.Connector.BuildRunArgs` передаёт в
   окружение контейнера сырые `GH_TOKEN`, `ANTHROPIC_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN`,
   `OPENAI_API_KEY` и любые настроенные значения `env`. Как отмечено в
   [SECURITY.md](../../SECURITY.md), prompt injection или отравленная зависимость может
   прочитать эти значения прямо из `os.Environ()` или `/proc/self/environ`.
2. **Egress из Docker по умолчанию открыт.** В отличие от `kuberunner` (который применяет
   `NetworkPolicy` и HTTP-прокси `CONNECT` со списком разрешённых хостов), `dockerrunner`
   оставляет `network:` и `proxy_url:` пустыми, если оператор вручную не подключит
   внутренний Docker bridge и не запустит отдельный прокси.

Этот дизайн добавляет встроенный **egress-прокси с подстановкой учётных данных** на стороне
хоста (`runner/internal/egressproxy`), которым управляет `m-runner start` на Linux
Docker-раннерах. Когда он включён, контейнеры подключаются к управляемому M-Factory Docker
bridge с `--internal` без прямого маршрута в интернет, аутентифицируются на прокси хоста
отдельно для каждого прогона, получают в окружении только токены-заглушки этого прогона и
никогда не держат у себя сырые API-ключи моделей или токены GitHub.

--------------------------------------------------------------------------------

<a id="goals-and-non-goals"></a>
## Цели и не-цели

<a id="goals"></a>
### Цели

- **Ни одного сырого секрета в песочнице:** `GH_TOKEN`, `ANTHROPIC_API_KEY`,
  `CLAUDE_CODE_OAUTH_TOKEN`, `OPENAI_API_KEY`, `GEMINI_API_KEY` и `GOOGLE_API_KEY` хранятся
  исключительно в памяти процесса раннера на хосте.
- **Egress с запретом по умолчанию без дополнительных контейнеров:** автоматически управлять
  одним Docker bridge с `--internal` (`m-factory-egress`, `enable_icc=false`, IPv6 отключён)
  и встроенным прокси хоста внутри `m-runner start`.
- **Изоляция прогонов в параллельных слотах:** требовать `Proxy-Authorization` для каждого
  прогона, чтобы прогон A не мог использовать токен GitHub App или секреты прогона B при
  `slots > 1`.
- **Никаких изменений в CLI агентов:** поддерживать `claude`, `codex`, `git`, `gh` и
  `m-runner merge`, не ломая `GH_HOST=github.com` и пользовательские обёртки агентов.
- **Выборочное завершение TLS только там, где нужно:** реестры пакетов и хосты без
  аутентификации остаются непрозрачными TCP-туннелями `CONNECT`; TLS завершается только для
  хостов, у которых в этом прогоне есть активные правила подстановки учётных данных.
- **Отказ по умолчанию (fail closed):** отклонять неклассифицированные переменные `env`,
  некорректное состояние bridge или отсутствующие монтирования CA, а не молча пропускать
  сырые секреты или открытую сеть.

<a id="non-goals"></a>
### Не-цели

- **Интерактивные входы по подписке (`login: true`):** Docker-раннеры уже запрещают
  `login: true` (`runner/config/runner.go`). Проксирование интерактивных входов через
  браузер не входит в рамки. Headless `CLAUDE_CODE_OAUTH_TOKEN` (`docs/credentials.md`)
  *поддерживается*, потому что аутентифицируется через стандартный заголовок
  `Authorization: Bearer` на `api.anthropic.com`.
- **Предотвращение утечки через разрешённые API:** агент, которому разрешено пушить в
  назначенный ему репозиторий или вызывать `api.anthropic.com`, по-прежнему может передать
  содержимое рабочей копии по этим легитимным каналам. Этот прокси останавливает *кражу
  учётных данных* и *произвольную исходящую утечку данных*.
- **Ограничение широких PAT по репозиториям:** `api.github.com` (используется `gh` и
  `m-runner merge`) нельзя безопасно ограничить по произвольным эндпоинтам REST/GraphQL, не
  сломав процессы CLI, поэтому изоляция репозиториев по-прежнему опирается на
  короткоживущие токены **GitHub App** M-Factory для одного репозитория
  ([SECURITY.md](../../SECURITY.md)).
- **Сетевые ограничения на macOS:** Docker Desktop на macOS работает внутри Linux VM, где
  процесс хоста macOS не может привязаться к шлюзу Docker bridge с `--internal`. Управляемый
  egress требует Linux; раннеры на macOS по-прежнему используют `egress.enabled: false` (с
  необязательным внешним `docker.proxy_url`) или локальные microVM.
- **Собственный DSL для секретов в Фазе 1:** операторы пока не настраивают в YAML
  произвольные правила подстановки заголовков (токены Linear остаются на control plane
  (управляющем сервере) согласно `SECURITY.md`). Схему пользовательских секретов стоит
  добавлять, только когда появится реальный секрет на стороне раннера помимо встроенных
  провайдеров.
- **Сближение с Kubernetes в Фазе 1:** `runner/internal/kuberunner/proxy.go` (106 строк) в Фазе 1
  остаётся без изменений, чтобы политика egress в Kubernetes и `defaultAllowedHosts` не
  менялись незаметно. Перевести `kuberunner` на `runner/internal/egressproxy` стоит в отдельной
  последующей спецификации, когда Kubernetes Jobs начнут использовать подстановку учётных
  данных.
- **Протоколы, отличные от HTTP(S) (SSH, сырой TCP, UDP):** `internal/githubauth` уже
  переписывает `git@github.com:` и `ssh://git@github.com/` на HTTPS.

--------------------------------------------------------------------------------

<a id="design-alternatives-considered"></a>
## Рассмотренные альтернативы дизайна

<a id="selective-tls-mitm-vs-_base_url-plain-http-reverse-proxy"></a>
### Выборочный TLS MITM против обратного прокси по обычному HTTP через `*_BASE_URL`

Обратный прокси по обычному HTTP (`ANTHROPIC_BASE_URL`, `OPENAI_BASE_URL` и git `insteadOf`)
обходится без эфемерного CA и завершения TLS, но оставляет две бреши:
1. CLI `gh` (`gh pr create`, `gh pr view`, `gh pr comment`, `gh pr checks`, которые вызывают
   пресеты и `m-runner merge`) требует HTTPS для `github.com` / `api.github.com`, и его
   нельзя перенаправить на обратный прокси по обычному HTTP, не сломав
   `GH_HOST=github.com`. Из-за этого `GH_TOKEN` остаётся внутри контейнера.
2. У любого harness (среды запуска агента) или SDK без переопределения base URL (или
   вызывающего `api.github.com` напрямую) учётные данные скрыть нельзя.

**Решение:** использовать **выборочный TLS MITM** для хостов с активными правилами подстановки
(от 2 до 5 хостов на прогон) и непрозрачный сквозной `CONNECT` для всех остальных
разрешённых хостов.

**Эмпирическая проверка совместимости (Срез 1):** прежде чем подключать Срез 3, проверить
внутри поставляемого образа `deploy/kubernetes/runner.Dockerfile`
(`node:22.22.2-bookworm-slim`), что `claude`, `codex` (`@openai/codex`), `gh` и `git`
доверяют смонтированному эфемерному CA через стандартные переменные окружения. В частности,
если Rust-бинарник `codex` собран с жёстко заданными `webpki-roots` и игнорирует
`SSL_CERT_FILE`, для одного `codex` откатиться на маршрут `OPENAI_BASE_URL` по обычному HTTP
на том же слушателе прокси хоста, сохранив выборочный TLS MITM для `claude`, `git` и `gh`.

<a id="--internal-bridge-vs---networknone--unix-socket"></a>
### Bridge с `--internal` против `--network=none` + Unix-сокет

При `--network=none` контейнер мог бы обращаться к прокси хоста через примонтированный Unix
domain socket. Однако gVisor (`runsc`) по умолчанию запрещает подключения к Unix domain
socket хоста, если в `/etc/docker/daemon.json` не добавлен `--host-uds=open`. Это ломает
однострочную настройку `runtime: runsc` в M-Factory и требует дополнительного моста
TCP-to-UDS внутри контейнера.

**Решение:** на Linux использовать управляемый M-Factory Docker bridge с `--internal`
(`enable_icc=false`, IPv6 отключён). Он сразу работает и с `runc`, и с `runsc`, убирает у
контейнера маршрут по умолчанию в интернет и к облачным метаданным и позволяет
`m-runner start` привязать свой HTTP-прокси на Go прямо к IP шлюза bridge.

--------------------------------------------------------------------------------

<a id="threat-model--security-invariants"></a>
## Модель угроз и инварианты безопасности

| Угроза | Защита |
| --- | --- |
| Prompt injection / отравленная зависимость читает `os.Environ()` или `/proc/self/environ` | Контейнер получает только токены-заглушки этого прогона; настоящие ключи остаются в RAM хоста. |
| Неклассифицированная секретная переменная окружения утекает в сыром виде через `docker.env` / `env` | При `egress.enabled: true` запуск завершается с отказом на любой переменной окружения, которая не соответствует встроенному профилю секрета, если она явно не указана в `passthrough_env`. |
| Агент отправляет запросы на произвольные хосты в интернете | У Docker bridge с `--internal` нет маршрута по умолчанию; прокси применяет список разрешённых хостов с точным совпадением и запретом по умолчанию (`403`). |
| Cross-origin redirect раскрывает подставленные учётные данные | `httputil.ReverseProxy` вызывает `http.Transport.RoundTrip` напрямую и никогда не следует redirect `3xx`; ответы с redirect возвращаются контейнеру как есть. |
| `CONNECT api.anthropic.com:443` с внутренним `Host: attacker.com` или URI в абсолютной форме | Прокси проверяет, что внутренний `Host` (с нормализованным портом) совпадает с хостом `CONNECT` (`400` при несовпадении), и безусловно переписывает `out.URL.Scheme`, `out.URL.Host` и `out.Host` на проверенный целевой хост. |
| Контрабанда hop-by-hop заголовков или дублирующиеся заголовки аутентификации | Использует `ReverseProxy.Rewrite` (удаляет hop-by-hop заголовки, не пересылает `X-Forwarded-*`), проверяет все значения через `req.Header.Values` и отклоняет дублирующиеся заголовки аутентификации (`400`). |
| Прогон A выдаёт себя за прогон B на раннере с несколькими слотами (`slots > 1`) | Каждый прогон регистрирует уникальный 256-битный секрет `Proxy-Authorization`, привязанный к его `RunID` и конкретным учётным данным. |
| Отменённый контейнер продолжает использовать учётные данные через открытый keep-alive туннель | `Session` владеет отменяемым контекстом и набором активных соединений; `Unregister(runID)` отменяет контекст, принудительно закрывает все туннели этого прогона, а внутренние MITM-запросы заново проверяют, что сессия жива. |
| Враждебный контейнер исчерпывает файловые дескрипторы хоста флудом `CONNECT` | Ограничение числа одновременных туннелей на сессию (по умолчанию `64`) плюс строгие `ReadHeaderTimeout`, `IdleTimeout` и `MaxHeaderBytes` у внутреннего MITM `http.Server`. |
| Контейнер достигает облачных метаданных (`169.254.169.254`), loopback, NAT64 или LAN/VPC | Bridge с `--internal` блокирует прямую маршрутизацию; прокси проверяет каждый полученный IP усиленной функцией `PublicAddress()` (включая NAT64 `64:ff9b::/96`, `64:ff9b:1::/48`, Teredo, 6to4, discard) и в `DialContext` подключается напрямую к проверенным IP. |
| Горизонтальное перемещение между контейнерами в общем bridge | Bridge создаётся с `com.docker.network.bridge.enable_icc=false`. |
| Контейнер достигает сервисов хоста, привязанных к `0.0.0.0`, через шлюз bridge | Прокси привязывается строго к проверенному IPv4-адресу шлюза bridge на фиксированном порту по умолчанию (`3128`), IPv6 на bridge отключён, а в `docs/runners.md` описано детерминированное правило `nftables` `input` для интерфейса `m-factory-egress`. |
| Секрет утекает в журналы прокси или тела ошибок | Настоящие секреты и query string никогда не пишутся в журнал; собственный `ReverseProxy.ErrorHandler` возвращает общий `502 Bad Gateway` без строк ошибок и IP вышестоящего сервера. |

--------------------------------------------------------------------------------

<a id="architecture"></a>
## Архитектура

```mermaid
flowchart LR
    subgraph Host["Linux Host (m-runner start)"]
        Daemon["Runner Daemon\n(holds real GH_TOKEN + API keys in RAM)"]
        Proxy["runner/internal/egressproxy\n(bound to m-factory-egress gateway IP:3128)"]
        CA["Ephemeral Root CA\n(key in RAM only)"]
        Daemon -->|Register / Unregister session| Proxy
        CA --> Proxy
    end

    subgraph Net["Docker --internal bridge: m-factory-egress (enable_icc=false, IPv6 off)"]
        C1["Run A Container (runsc)\nGH_TOKEN=<placeholder A>\nANTHROPIC_API_KEY=<placeholder A>"]
        C2["Run B Container (runsc)\nGH_TOKEN=<placeholder B>\nANTHROPIC_API_KEY=<placeholder B>"]
    end

    C1 -->|"HTTPS_PROXY (run A auth) + /run/m-factory/proxy-ca.crt:ro"| Proxy
    C2 -->|"HTTPS_PROXY (run B auth) + /run/m-factory/proxy-ca.crt:ro"| Proxy

    Proxy -->|"Opaque CONNECT (no MITM)"| Reg["npm / PyPI / Go proxy / codeload"]
    Proxy -->|"Selective TLS MITM + header swap"| APIs["api.anthropic.com / api.openai.com\ngithub.com / api.github.com"]
```

--------------------------------------------------------------------------------

<a id="detailed-design"></a>
## Подробный дизайн

<a id="1-package-layout-internalegressproxy"></a>
### 1. Структура пакета: `runner/internal/egressproxy`

Пакет остаётся компактным (3 файла, в соответствии с гранулярностью пакетов в M-Factory):

```text
runner/internal/egressproxy/
  ca.go      // Ephemeral ECDSA P-256 root CA + mutex-guarded leaf cert map
  rules.go   // Built-in secret profiles, placeholder generation, header/query rewriters
  proxy.go   // Session registry, PublicAddress + multi-IP dialer, CONNECT + selective MITM handler
```

#### Эфемерный CA (`ca.go`)

- Генерируется в памяти при старте прокси: ECDSA P-256, срок действия 1 год (ключ хранится
  только в RAM и выбрасывается при перезапуске; длинный срок действия не даёт ему незаметно
  истечь в долгоживущих демонах systemd), `NotBefore` сдвинут на 5 минут назад с учётом
  расхождения часов, уникальный 128-битный случайный серийный номер,
  `BasicConstraintsValid: true`, `IsCA: true`, `KeyUsageCertSign` и `SubjectKeyId`.
- Листовые сертификаты для хостов с учётными данными генерируются по требованию и кешируются
  в простой `map[string]*tls.Certificate` под защитой `sync.RWMutex` на время жизни CA (всего
  может быть выпущено не более ~6 разных хостов). Каждый листовой сертификат задаёт
  `DNSNames: []string{host}`, `KeyUsageDigitalSignature`, `ExtKeyUsageServerAuth`,
  `AuthorityKeyId`, `NotBefore`, сдвинутый на 5 минут назад, и уникальный 128-битный
  серийный номер.
- **Отдельный файл сертификата CA на каждый прогон (без общего перезаписывания):** прокси
  предоставляет `CACertPEM() []byte`. `dockerrunner.Connector.Execute` записывает
  `proxy-ca.crt` (`0444`, с chown на UID/GID контейнера при запуске от root) в изолированный
  каталог прогона `work/<runID>/` и монтирует его в контейнер только для чтения как
  `/run/m-factory/proxy-ca.crt:ro`. Это гарантирует, что `m-runner check` никогда не
  перезапишет сертификат CA работающего демона.

#### Сборка бандла CA внутри контейнера (`runner/internal/dockerrunner/sandbox.go`)

Когда задан `M_FACTORY_PROXY_CA_FILE` (его выставляет `BuildRunArgs` всякий раз, когда
`egress.enabled` равен true), `dockerrunner.Sandbox` выполняет настройку CA **до**
`PrepareWorkspace` и любого вызова TLS в Go (чтобы загрузчик корневых сертификатов
`crypto/x509` на `sync.Once` в Go подхватил `SSL_CERT_FILE`):

1. Прочитать `M_FACTORY_PROXY_CA_FILE` (`/run/m-factory/proxy-ca.crt`); если файл нечитаем
   или пуст, сразу завершиться с отказом.
2. Проверить стандартные пути системного бандла CA в Linux
   (`/etc/ssl/certs/ca-certificates.crt`, `/etc/pki/tls/certs/ca-bundle.crt`,
   `/etc/ssl/cert.pem`). Если ни одного нет, завершиться с отказом, чтобы хосты со сквозным
   TLS не могли незаметно сломаться.
3. Записать объединённый системный бандл + сертификат эфемерного CA в
   `/tmp/m-factory-ca-bundle.crt` (`0444`).
4. Выполнить `os.Setenv("SSL_CERT_FILE", "/tmp/m-factory-ca-bundle.crt")` и экспортировать в
   окружение каждого шага:
   - `NODE_EXTRA_CA_CERTS=/run/m-factory/proxy-ca.crt` (Node.js, `claude`, `npm`)
   - `SSL_CERT_FILE=/tmp/m-factory-ca-bundle.crt` (Go, `gh`, `m-factory`, OpenSSL, `rustls`)
   - `GIT_SSL_CAINFO=/tmp/m-factory-ca-bundle.crt` (`git`)
   - `CURL_CA_BUNDLE=/tmp/m-factory-ca-bundle.crt` (`curl`)
   - `REQUESTS_CA_BUNDLE=/tmp/m-factory-ca-bundle.crt` (Python `requests`)
   - `PIP_CERT=/tmp/m-factory-ca-bundle.crt` (`pip`)

#### Встроенные профили секретов (`rules.go`)

Профиль секрета включается для прогона, **только** если у этого прогона есть непустое
настоящее значение этого секрета. Неактивные хосты остаются непрозрачными сквозными
туннелями `CONNECT`.

| Переменная окружения | Целевой хост(ы) | Точка подстановки | Поведение аутентификации |
| --- | --- | --- | --- |
| `GH_TOKEN` / `GITHUB_TOKEN` | `github.com` | `Authorization: Basic` | Запросы без аутентификации (например, начальный Git Smart HTTP `GET /info/refs`, публичные fetch) проходят без изменений. Когда пароль Basic auth равен заглушке прогона, пароль заменяется настоящим `GH_TOKEN`, а имя пользователя (`x-access-token`) сохраняется. |
| `GH_TOKEN` / `GITHUB_TOKEN` | `api.github.com`, `uploads.github.com` | `Authorization` | Когда заголовок равен `Bearer <placeholder>` или `token <placeholder>`, схема сохраняется, а значение заменяется настоящим `GH_TOKEN`. |
| `ANTHROPIC_API_KEY` | `api.anthropic.com` | `x-api-key` | Точное совпадение с заглушкой заменяется настоящим ключом. |
| `CLAUDE_CODE_OAUTH_TOKEN` | `api.anthropic.com` | `Authorization` | `Bearer <placeholder>` заменяется на `Bearer <real token>`. |
| `OPENAI_API_KEY` | `api.openai.com` | `Authorization` | `Bearer <placeholder>` заменяется на `Bearer <real key>`. |
| `GEMINI_API_KEY`, `GOOGLE_API_KEY` | `generativelanguage.googleapis.com` | заголовок `x-goog-api-key` или query-параметр `?key=` | Точное совпадение с заглушкой в заголовке или query-параметре `key` заменяется настоящим ключом. |

Значения-заглушки — это случайные токены с префиксом, которые проходят проверку на стороне
клиента, но не срабатывают на регулярные выражения сканирования секретов GitHub Push
Protection (например, `m-factory-proxy-gh-<rand>`, проверено на `internal/githubauth` и CLI
`gh`; формат префикса провайдера используется только там, где CLI явно его проверяет).

#### Сессии прогонов и их завершение (`proxy.go`)

Каждый активный контейнер регистрирует `Session` до `docker run`:

- Хранит `RunID`, 256-битный случайный `ProxySecret`, `AllowedHosts`, активные `Rules`,
  отменяемый `context.Context`, счётчик активных туннелей (с ограничением `64`) и защищённый
  мьютексом набор открытых дескрипторов `net.Conn`.
- `defer proxy.Unregister(request.RunID)` удаляет сессию, отменяет её контекст и сразу
  закрывает все отслеживаемые клиентские и вышестоящие соединения, чтобы медленный или
  зависший `docker rm -f` не мог продолжать подставлять учётные данные через keep-alive
  туннель.

#### Обработка `CONNECT` и выборочных MITM-запросов (`proxy.go`)

Каждый входящий запрос к слушателю прокси проходит ровно такой конвейер:

1. **Проверка метода и аутентификации:** всегда требовать
   `Proxy-Authorization: Basic <base64(runID:secret)>` и сверять его с активными сессиями за
   постоянное время; при отсутствии или недействительности учётных данных отклонять с
   `407 Proxy Authentication Required` и `Proxy-Authenticate: Basic realm="m-factory"`.
   Запросы, отличные от `CONNECT`, отклонять с `403 Forbidden`.
2. **Проверка списка разрешённых хостов и порта:** требовать `port == "443"`. Нормализовать
   `host = strings.ToLower(host)` и проверить точное вхождение в `session.AllowedHosts`
   (иначе `403`). Применять ограничение числа одновременных туннелей на сессию
   (`429 Too Many Requests` при превышении).
3. **Разрешение DNS и проверка на SSRF:** разрешить `host` с таймаутом 10 с. Проверить, что
   **каждый** полученный IP удовлетворяет усиленной `PublicAddress(ip)` (блокируются RFC1918,
   loopback, link-local, CGNAT `100.64.0.0/10`, облачные метаданные `169.254.169.254`, IPv6
   ULA/link-local, NAT64 `64:ff9b::/96` и `64:ff9b:1::/48`, Teredo `2001::/32`, 6to4
   `2002::/16`, discard `100::/64`, multicast и unspecified). Вернуть `403`, если хотя бы
   один IP не публичный, и `502` при ошибке DNS.
4. **Ветвление в зависимости от того, есть ли у `session` активные правила подстановки для
   `host`:**
   - **Сквозной режим (нет активного правила для `host`):** подключаться к проверенным IP по
     очереди, пока одно подключение не удастся (чтобы VM только с IPv4 переживали ответы DNS,
     где AAAA идёт первым), вернуть `HTTP/1.1 200 Connection Established`, отслеживать оба
     соединения в сессии и передавать байты между ними с дедлайном 40 минут.
   - **Выборочный MITM (есть активные правила для `host`):**
     1. Перехватить (hijack) клиентское соединение и отправить
        `HTTP/1.1 200 Connection Established`.
     2. Обернуть перехваченное соединение в `bufferedConn`, который сначала вычитывает
        буферизованные байты из `bufio.Reader`, а потом читает из `net.Conn`, затем обернуть в
        `tls.Server` с кешированным листовым сертификатом для `host` и
        `NextProtos: []string{"http/1.1"}`.
     3. Обслуживать `tls.Conn` через `net.Listener` на одно соединение, переданный в
        `http.Server` (`ReadHeaderTimeout: 30s`, `IdleTimeout: 5m`,
        `MaxHeaderBytes: 64<<10`).
     4. На каждом внутреннем HTTP-запросе:
        - Повторно проверять, что `session.ctx.Err() == nil` (сразу отклоняет запросы в
          keep-alive туннелях после `Unregister`).
        - Проверять, что `req.Host` с нормализованным портом совпадает с `host` без учёта
          регистра (`400` при несовпадении).
        - Отклонять дублирующиеся заголовки аутентификации через `req.Header.Values` (`400`,
          если у `Authorization`, `x-api-key` или `x-goog-api-key` больше одного значения).
        - Пересылать через `httputil.ReverseProxy` с `Rewrite` (никогда не через устаревший
          `Director`): принудительно ставить `out.URL.Scheme = "https"`,
          `out.URL.Host = host`, `out.Host = host`, удалять `Proxy-Authorization` и
          `Proxy-Connection`, применять подходящее правило замены секрета и сразу передавать
          поток (`FlushInterval: -1` для SSE).
        - Направлять запросы вверх через общий для всего прокси `http.Transport`
          (`ResponseHeaderTimeout: 10m`), чей `DialContext` разрешает имя, проверяет каждый IP
          через `PublicAddress()` и подключается к проверенным IP по очереди с
          `TLSClientConfig.ServerName = host`. Если запрос содержит `Upgrade: websocket`,
          направлять его через парный транспорт только для HTTP/1.1
          (`TLSNextProto: map[string]func(...){}`), чтобы согласование HTTP/2 с вышестоящим
          сервером не ломало WebSocket upgrade.
        - Собственный `ErrorHandler` пишет в журнал только `runID`, `host` и очищенный класс
          ошибки и возвращает общее тело `502 Bad Gateway`.

#### Хосты, разрешённые по умолчанию для egress из Docker

Определены как `egressproxy.DefaultAllowedHosts`:
- API моделей: `api.anthropic.com`, `api.openai.com`, `generativelanguage.googleapis.com`
- GitHub: `github.com`, `api.github.com`, `codeload.github.com`, `uploads.github.com`
- Реестры пакетов: `registry.npmjs.org`, `proxy.golang.org`, `sum.golang.org`,
  `storage.googleapis.com`, `pypi.org`, `files.pythonhosted.org`

(Домены только для OAuth — `chatgpt.com` и `auth.openai.com` — исключены, потому что
Docker-раннеры запрещают `login: true`.)

---

<a id="2-configuration-runneryaml"></a>
### 2. Конфигурация (`runner.yaml`)

Расширить `config.Docker` в `runner/config/docker.go`:

```yaml
docker:
  image: ghcr.io/codedone-organization/m-factory-runner:latest
  runtime: runsc
  memory: "4g"
  cpus: 2
  pids_limit: 512
  env: [ANTHROPIC_API_KEY, OPENAI_API_KEY]
  egress:
    enabled: true
    listen_port: 3128          # по умолчанию 3128 для статических правил firewall хоста; 0 — эфемерный порт
    allowed_hosts:             # точные имена хостов, добавляемые к DefaultAllowedHosts
      - registry.internal.example
    passthrough_env:           # несекретные переменные окружения, передаваемые в контейнеры как есть (например, GOFLAGS)
      - NODE_OPTIONS
```

#### Правила проверки (`runner/config/docker.go` и `runner/config/runner.go`)

- Когда `egress.enabled` равен `false` (по умолчанию): существующее поведение
  `docker.network` / `docker.proxy_url` не меняется. Непустые `egress.allowed_hosts` или
  `egress.passthrough_env` при `egress.enabled`, равном `false`, отклоняются.
- Когда `egress.enabled` равен `true`:
  - Несовместим с `docker.network` и `docker.proxy_url`.
  - Требует Linux (`runtime.GOOS == "linux"`); на других ОС — отказ с понятным сообщением.
  - `listen_port`: `0` (эфемерный) или `1..65535`; если не указан, по умолчанию `3128`
    (`*int` или значение-маркер по умолчанию, чтобы `0` всё ещё можно было выбрать явно).
  - `allowed_hosts`: нормализуются (обрезка пробелов, нижний регистр, удаление дубликатов) и
    строго проверяются как DNS-имена хостов — отклоняются шаблоны, сырые литералы IPv4/IPv6
    (`netip.ParseAddr` должен завершиться ошибкой), пустые метки (`..`) и недопустимые
    символы.
  - `passthrough_env`: проверяется через `environmentName`; не должен пересекаться с
    `GH_TOKEN`, `GITHUB_TOKEN` или переменной окружения любого встроенного профиля секрета.
  - Каждая переменная в `config.Runner.EffectiveEnv()` (`runner/config`) (объединяющем верхнеуровневый `env` и
    `docker.env`) ОБЯЗАНА соответствовать либо встроенному профилю секрета, ЛИБО
    `egress.passthrough_env`. Запуск завершается с ошибкой на любой неклассифицированной
    переменной, чтобы сырые секреты не могли незаметно проскочить.
- При старте `m-runner start` пишет в журнал одну сводную строку: адрес привязки,
  число разрешённых хостов, имена переменных окружения `proxy-injected` и `passthrough`
  (никогда не значения).

---

<a id="3-docker-bridge-proxy-lifecycle--buildrunargs"></a>
### 3. Docker bridge, жизненный цикл прокси и `BuildRunArgs`

#### Управляемый внутренний bridge (`dockerrunner.EnsureEgressNetwork`)

1. Выполнить `docker network inspect m-factory-egress`.
2. Если сети нет, создать её с детерминированным именем интерфейса Linux bridge и
   отключённым IPv6:
   ```sh
   docker network create \
     --driver bridge \
     --internal \
     --ipv6=false \
     --opt com.docker.network.bridge.name=m-factory-egress \
     --opt com.docker.network.bridge.enable_icc=false \
     --label m-factory.managed-by=m-factory \
     m-factory-egress
   ```
3. Если сеть есть, проверить `Internal == true`, `EnableIPv6 == false`,
   `Options["com.docker.network.bridge.enable_icc"] == "false"` и
   `Options["com.docker.network.bridge.name"] == "m-factory-egress"`. Если существующая сеть
   не соответствует, запуск завершается с ошибкой.
4. Определить IPv4-адрес шлюза bridge:
   - Найти в `IPAM.Config` непустой IPv4 `Gateway`.
   - Некоторые версии Docker Engine не заполняют `IPAM.Config[].Gateway` для сетей с
     `--internal`, хотя у интерфейса bridge в ядре есть IPv4-адрес, поэтому запасной вариант —
     проверить интерфейс Linux `m-factory-egress` через
     `net.InterfaceByName("m-factory-egress")` и выбрать его IPv4 unicast-адрес.
   - Разобрать адрес через `netip.ParseAddr` и проверить
     `addr.Is4() && !addr.IsUnspecified() && !addr.IsLoopback()` перед вызовом
     `net.Listen("tcp4", net.JoinHostPort(addr.String(), port))`. Никогда не привязываться к
     `0.0.0.0`.

#### Явный жизненный цикл и изоляция `runner start` от `runner check`

- Добавить `Close() error` в `agentrunner.Docker` (останавливает слушатель встроенного прокси
  и закрывает активные сессии).
- В `runner/internal/cli/start.go`, если `executor` реализует `io.Closer`, вызывать
  `defer closer.Close()` сразу после успешного `loadRunner`, чтобы и `runner start` (включая
  раннюю ошибку `NewDaemon`), и `runner check` всегда корректно освобождали сокет прокси.
- `runner check` передаёт опцию, принудительно задающую `listen_port: 0` (эфемерный порт на
  IP шлюза bridge `m-factory-egress`), поэтому запуск `m-runner check` на хосте, где
  работает демон `m-runner start`, привязанный к `3128`, никогда не падает с
  `EADDRINUSE` и никогда не трогает сертификат CA демона (каждый прогон пишет свой
  `work/<runID>/proxy-ca.crt`).

#### `BuildRunArgs` и окружение контейнера (`runner/internal/dockerrunner/connector.go`)

Переработать `BuildRunArgs`, чтобы он принимал структуру `RunNetwork` для каждого прогона
(`Network`, `ProxyURL`, `CACertHostPath`, `PlaceholderEnv`, `SkipRawEnv`):

- Всегда добавлять `NO_PROXY=localhost,127.0.0.1,::1` и `no_proxy=localhost,127.0.0.1,::1`,
  когда `ProxyURL != ""` (и для управляемого egress, и для устаревшего `docker.proxy_url`),
  чтобы наборы тестов внутри контейнера, обращающиеся к серверам на localhost, никогда не
  уходили в прокси.
- Выставлять `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` и `DISABLE_AUTOUPDATER=1`, когда
  `ProxyURL != ""`.
- Монтировать `<work>/<runID>/proxy-ca.crt:/run/m-factory/proxy-ca.crt:ro` и задавать
  `M_FACTORY_PROXY_CA_FILE=/run/m-factory/proxy-ca.crt`.
- Передавать аутентифицированные `HTTP_PROXY` / `HTTPS_PROXY` (и варианты в нижнем регистре)
  и токены-заглушки через окружение процесса голым `-e KEY` (никогда через argv).
- `ProbeHarnesses` по-прежнему запускается с `--network=none` и без учётных данных.

#### Сквозная проверка в `m-runner check`

Когда `egress.enabled: true`, `agentrunner.Check` выполняет две фазы:

1. **Проверка сетевой изоляции (`Docker.CheckEgress`):** запускает контейнер без учётных
   данных в `m-factory-egress`, выполняющий `m-runner sandbox egress-check` с эфемерной
   сессией прокси без секретов. Она доказывает:
   - Прямое TCP-подключение к `1.1.1.1:443` и `169.254.169.254:80` не проходит
     (параллельно, таймаут подключения 2 с).
   - Аутентифицированный `CONNECT example.com:443` через прокси возвращает `403`.
2. **Существующая проверка `git ls-remote`:** выполняется с заглушкой `GH_TOKEN` и
   смонтированным сертификатом CA против `https://github.com/<repo>.git` и доказывает сквозную
   проверку MITM CA, сквозную передачу неаутентифицированного `GET /info/refs`, обработку
   challenge `401` и подстановку настоящего `GH_TOKEN`.

#### Рекомендации по firewall `INPUT` хоста (`docs/runners.md`)

Docker `--internal` отбрасывает `FORWARD` (нет маршрутизации в интернет/LAN), но не `INPUT`
хоста. В `docs/runners.md` нужно описать точное статическое правило `nftables` с
детерминированным именем интерфейса и портом по умолчанию:

```nft
nft add rule inet filter input iifname "m-factory-egress" ct state established,related accept
nft add rule inet filter input iifname "m-factory-egress" tcp dport 3128 accept
nft add rule inet filter input iifname "m-factory-egress" drop
```

--------------------------------------------------------------------------------

<a id="rollout-plan--implementation-slices"></a>
## План выкатки и срезы реализации

1. **Срез 1 — ядро `runner/internal/egressproxy` + эмпирическая проверка CA в harness:**
   Реализовать `ca.go`, `rules.go` и `proxy.go` с полным покрытием модульными тестами и
   `httptest` (аутентификация сессии за постоянное время, закрытие активных соединений при
   `Unregister`, ограничение туннелей на сессию, усиленный `PublicAddress` + перебор
   нескольких IP, MITM через `bufferedConn`, потоковая передача SSE, транспорт для WebSocket
   upgrade, тест на то, что cross-origin `3xx` не выполняется как redirect, отклонение при
   несовпадении `Host`, отклонение дублирующихся заголовков аутентификации и процесс Git
   «сначала без аутентификации, затем Basic»). Эмпирически проверить, что `claude`, `codex`,
   `gh` и `git` доверяют эфемерному CA внутри `runner.Dockerfile`.
2. **Срез 2 — `config.Docker.Egress`, управляемый bridge и жизненный цикл:**
   Добавить конфигурацию `egress:` + проверку с отказом по умолчанию в
   `runner/config/docker.go`, `EnsureEgressNetwork` (с запасным получением IPv4 из
   интерфейса и строгой проверкой `netip.ParseAddr`), запуск прокси в
   `agentrunner.NewDocker` и завершение через `io.Closer` в `runner/internal/cli/start.go` (с
   переопределением на эфемерный порт для `runner check`).
3. **Срез 3 — интеграция с `dockerrunner`, сборка CA, `runner check` и документация:**
   Подключить регистрацию сессии для каждого прогона, монтирование `proxy-ca.crt` для каждого
   прогона, `NO_PROXY`, подстановку заглушек, сборку бандла CA внутри контейнера в
   `dockerrunner.Sandbox`, проверку `egress-check` в `m-runner check` и обновить
   `docs/runners.md`, `docs/credentials.md` и `SECURITY.md`.
