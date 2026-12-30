# Разработка

<a id="requirements"></a>
## Требования

- Go 1.26.6 или новее
- Node.js 22.22.2 и npm для фронтенда control plane
- `just` для команд-сокращений репозитория

<a id="build"></a>
## Сборка

Соберите React-приложение, встройте его и скомпилируйте M-Factory:

```sh
just build
```

Бинарные файлы записываются в `bin/m-factory` (control plane) и `bin/m-runner` (раннер). Версию,
которую печатают `version`, задаёт `M_FACTORY_VERSION` (по умолчанию `dev`):

```sh
M_FACTORY_VERSION=v1.2.3 just build
```

Для изменений только в бэкенде, которые не затрагивают фронтенд, отслеживаемые в git
продакшен-ассеты позволяют собирать напрямую через Go. Корень репозитория — рабочее пространство
`go.work` без собственного `go.mod`, поэтому собирайте каждый модуль (`shared`, `controlplane`, `runner`,
`e2e`, `bdd`, `testkit`) или сами бинарники:

```sh
just build-all
go build -o bin/m-factory ./controlplane
go build -o bin/m-runner ./runner
```

<a id="run-locally"></a>
## Локальный запуск

```sh
mkdir -p ../m-factory-dev && ./bin/m-factory init --login ../m-factory-dev
```

Задайте `gitea.url`, `gitea.handle` и `gitea.repositories` в `../m-factory-dev/config.yaml` (или передайте `--handle`
и `--repo` в `m-factory init`). Не указывайте `--login` и экспортируйте `ANTHROPIC_API_KEY`, если хотите, чтобы
раннер использовал API-ключ вместо вашего локального входа в CLI. Используйте репозиторий, который вы контролируете, и токен
бот-аккаунта. Никогда не направляйте эксперименты на рабочее состояние. `just local` запускает control plane и
раннер из этого каталога:

```sh
just local
```

<a id="verify"></a>
## Проверка

Перед открытием pull request запустите полную проверку проекта:

```sh
just check
```

Команда устанавливает зафиксированные зависимости фронтенда, запускает тесты фронтенда, пересобирает встроенные
ассеты, проверяет `go mod tidy`, выполняет vet и staticcheck, запускает тесты Go с детектором гонок и собирает все
пакеты Go — в каждом модуле из `go.work`. Исключение — BDD-сценарии модуля `bdd`: он запускает продукт
отдельными процессами, поэтому они идут без `-race` и с `-count=1`.

Есть и узконаправленные команды:

```sh
just test
python3 -m unittest discover -s deploy/kubernetes -p 'test_*.py'
python3 -m unittest discover -s deploy/cloudrun -p 'test_*.py'
(cd controlplane/web && npm test)
(cd runner && go test ./runner)
(cd e2e && go test ./boundaries)
(cd bdd && go test -count=1 ./...)
```

CI требует успешных `check`, `Linux checks`, `macOS checks` и `PostgreSQL 16 tests` на текущей ревизии PR.
Собирайте фронтенд до проверок Go, а не параллельно: Go встраивает
`web/dist`, поэтому замена этого каталога во время сборки может конфликтовать с поиском файлов.
При изменениях инфраструктуры отличайте тесты с фиктивным клиентом от проверки на реальном кластере.
Никогда не кладите архивы среды выполнения или файлы аутентификации в контексты сборки.

<a id="tests"></a>
## Тесты

Новые тесты используют фиктивную команду `claude` и фиктивный сервер Gitea или GitHub в `testkit/fakeforge`, который также отдаёт Git по HTTP. `shared/forge/livecheck` запускает клиент против настоящего Gitea, если задан `LIVE_GITEA_URL`.
`e2e` запускает настоящий control plane и настоящий локальный раннер с поставляемыми
пайплайнами. `bdd` выполняет BDD-сценарии из [`bdd/features/`](../bdd/README.md): собирает `m-factory` и
`m-runner` (или берёт готовые из каталога в `M_FACTORY_IT_BIN`) и работает с ними только через
HTTP API, команды и файлы. `runner/agentrunner/conformance_test.go` запускает один
набор тестов на локальных раннерах, раннерах Docker и Kubernetes. В Kubernetes фиктивен только `kubectl`. Он читает настоящий манифест Job
и запускает настоящий код песочницы.

<a id="project-layout"></a>
## Структура проекта

См. [Архитектура](../ARCHITECTURE.md#packages).

Исходный код фронтенда находится в `controlplane/web/src`. Его продакшен-бандл
лежит в `controlplane/web/dist`, потому что Go встраивает эти файлы при
компиляции.
