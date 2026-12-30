# Журнал изменений

Изменения M-Factory, сначала новые.

## Не выпущено

Первая самостоятельная версия M-Factory.

### Добавлено

- Интерфейс на английском. `server.language: en` в `config.yaml` переключает веб-интерфейс для
  всех, включая страницу входа; каждый человек может выбрать свой язык в **Настройки →
  Интерфейс** (выбор хранится в браузере). По умолчанию — русский, как раньше.
- Язык текстов фабрики. Поле `language: en` в `factory.yaml` просит агентов писать требования,
  планы, BDD-сценарии (английские ключевые слова Gherkin), отчёты, замечания ревью и описания
  pull request по-английски. Шаги видят язык как `M_FACTORY_LANGUAGE`, а `m-runner agent`
  добавляет его в системный промпт. Промпты встроенной фабрики и шаблона AI-фабрики больше не
  требуют русский язык: встроенную фабрику обновляет `m-factory factory upgrade`, а в уже
  установленную AI-фабрику перенесите изменённые `agents/*.md` и `prompts/rules.md` из
  `controlplane/templates/ai-factory/factory` вручную. Поле есть только в `factory.yaml`; фабрика
  с раскладкой по каталогам (`pipelines/`, `presets/`) пишет по-русски. См. [Язык интерфейса и
  текстов фабрики](docs/designs/languages.md).

### Изменено

- Поддельный хостинг кода для тестов (`fakeforge`) перенесён из `shared` в отдельный модуль
  `testkit`. Его используют только тесты: продуктовый код от него не зависит, а сам он не
  зависит ни от одного модуля проекта. Поддельный Gitea научился входу через OAuth.
- BDD-сценарии лежат в корневом `features/`. Их выполняет новый модуль `it`: он работает с
  M-Factory как «чёрный ящик» (процессы `m-factory` и `m-runner`, HTTP API, команды и файлы), из
  модулей проекта зависит только от `testkit` и запускается без детектора гонок.
- `gitea.steward_retries` и `github.steward_retries` принимают значения до `10` (раньше до `5`), так
  что PR Steward может дольше чинить CI и конфликты merge. По умолчанию по-прежнему `2`.
- Шаблон AI-фабрики: разработчик больше не может менять реализацию BDD-тестов. Архитектор
  записывает в `bdd-paths.json` каталоги определений шагов, и шаг `develop` возвращает правки
  разработчика в них и в любых файлах с определениями шагов (Cucumber, behave, pytest-bdd,
  godog, SpecFlow/Reqnroll), где бы они ни лежали. Проверка ослабления тестов (`guard`) теперь
  смотрит и на эти файлы, так что QA тоже не может убрать из шагов проверки. `guard` распознаёт
  перенос файлов: переименованный тест сравнивается со своей прежней версией, а переименование в
  имя, которое раннер не соберёт, считается удалением. Шаги BDD можно переносить и делить между
  файлами, если во всей изменённой реализации BDD не стало меньше ни проверок, ни тест-кейсов;
  проверки-заглушки (`assert True`), строки-комментарии и новые файлы без определений шагов в этот
  счёт не входят.

- Если pull request конфликтует с целевой веткой уже при создании (GitHub и Gitea), прогон
  заканчивается сразу после шага, который его открыл: `merge-gate` и `merge` не запускаются, а
  **PR Steward** тут же возвращает задачу агенту разрешить конфликт, после чего пайплайн идёт
  дальше как обычно. Попытка входит в лимит `steward_retries`. См.
  [PR Steward](docs/factory.md#pr-steward).

- Продукт называется M-Factory: исполняемые файлы — `m-factory` (control plane) и `m-runner`
  (раннер), Go-модули — `github.com/codedone-organization/m-factory/{shared,controlplane,runner,e2e}`
  (см. «Два исполняемых файла и модули Go» ниже).
- Каталог состояния — `.m-factory/`, переменные окружения — `M_FACTORY_*`, ветки задач —
  `m-factory/<job-id>`, сервисы systemd — `m-factory-control-plane` и `m-factory-runner`.
  Прежние имена не поддерживаются: см. «Обновление с предыдущего выпуска» ниже.
- `scripts/setup-vm.sh` собирает M-Factory из локального клона репозитория.
- SQLite и PostgreSQL ведут одну версионированную историю схемы (`schema_migrations`, версия 20 —
  исходная). База от прежних выпусков обновляется при первом запуске одной транзакцией; исправления
  старых строк, которые раньше делались только на SQLite, теперь выполняются и на PostgreSQL.
  Control plane не запускается на базе, схема которой новее, чем знает бинарный файл. Перед
  обновлением делайте резервную копию: см. [Миграции и откат](docs/vm-deployment.md#migrations).
- MCP: состояние задачи, чей pull request ждёт человека, называется `needs_review` (было
  `needs_you`) в `list_jobs`, `get_job` и фильтре `state`. Агентам, которые фильтруют по
  `needs_you`, нужно перейти на новое имя: старое возвращает ошибку «unknown state».
- MCP: `rerun_job` принимает необязательный `from_step`, как перезапуск с шага в веб-интерфейсе и
  Run API. `steps` в `get_job` строятся так же, как шаги дочерних задач в веб-интерфейсе: прогоны,
  продолженные после gate, склеиваются с прогоном до gate, у gate видно его решение, а шаги после
  gate, у которого задача ждёт, — `pending`, а не `skipped`.
- Решение по gate (утвердить, ответить, вернуть на доработку) применяется, только если задача всё ещё
  ждёт у того gate, по которому решали; иначе API отвечает 409 и просит обновить задачу.

### Два исполняемых файла и модули Go (ломающее изменение)

Раннер и команды шагов пайплайна вынесены из `m-factory` в отдельный исполняемый файл `m-runner`.
`m-factory` остаётся control plane и его администрированием: `init`, `start`, `reload`, `token`,
`invite`, `user`, `factory`, `healthcheck`, `version`. Прежние команды раннера в `m-factory` удалены
без псевдонимов: `m-factory runner …` завершается с кодом 2 и подсказывает `m-runner start` и
`m-runner check`, остальные отвечают `unknown command`. Флаги, коды выхода и вывод не изменились,
кроме имени программы в сообщениях (`m-runner: …`) и строки справки `--config` (у `m-runner` по
умолчанию `runner.yaml`).

| Было | Стало |
| --- | --- |
| `m-factory runner start` | `m-runner start` |
| `m-factory runner check` | `m-runner check` |
| `m-factory agent <name>` | `m-runner agent <name>` |
| `m-factory agent-log -- <command>` | `m-runner agent-log -- <command>` |
| `m-factory push` | `m-runner push` |
| `m-factory pr open`, `pr view`, `pr label` | `m-runner pr open`, `pr view`, `pr label` |
| `m-factory merge` | `m-runner merge` |
| `m-factory verdict` | `m-runner verdict` |
| `m-factory gate` | `m-runner gate` |
| `m-factory sandbox …` (скрытая) | `m-runner sandbox …` |
| `m-factory kubernetes install` | `m-runner kubernetes install` |

Как обновиться:

- Соберите и установите оба исполняемых файла: `just build` кладёт `bin/m-factory` и `bin/m-runner`;
  версию, которую печатает `version`, задаёт `M_FACTORY_VERSION` (по умолчанию `dev`). На VM
  установите `m-runner` рядом с `m-factory` (см. [обновление](docs/vm-deployment.md#upgrade)); сервис
  `m-factory-runner` теперь запускает `m-runner start`.
- В своих `factory/` и `factory.yaml` замените вызовы шагов `m-factory <шаг>` на `m-runner <шаг>` —
  в `run:` пайплайнов и в скриптах `factory/scripts/`. M-Factory распознаёт агентов шага только по
  `m-runner agent <name>`. Неизменённые стартовые файлы обновит `m-factory factory upgrade`; изменённые
  вами он покажет, и их нужно поправить вручную.
- Шаги находят `m-runner` в `PATH`: раннер добавляет туда каталог своего исполняемого файла. Образы
  Docker для docker-раннера (`docker.image` в `runner.yaml`) и образ песочницы Kubernetes должны
  содержать `m-runner`: раннер запускает в них `m-runner sandbox …`.
- Control plane и раннер собираются в разные образы и работают в разных контейнерах: корневой
  `Dockerfile` содержит только `m-factory` (с веб-интерфейсом), новый `runner.Dockerfile` — только
  `m-runner` (`docker build -f runner.Dockerfile -t m-factory-runner .`, запуск —
  `docker run … m-factory-runner`). Команда `docker run … m-factory m-runner start` больше не работает.
  Так же разделён `deploy/docker/Dockerfile`: вместо него `deploy/docker/control-plane.Dockerfile` и
  `deploy/docker/runner.Dockerfile`.
- Образ control plane для Kubernetes (`deploy/kubernetes/control-plane.Dockerfile`) теперь содержит и
  `m-runner`: на нём работает демон Kubernetes-раннера (`m-runner start`). Образ песочницы
  (`deploy/kubernetes/runner.Dockerfile`) содержит только `m-runner`.
- Примеры и стартовая фабрика переехали из `examples/` в `controlplane/templates/`.
- Шаблон AI-фабрики переехал из `templates/ai-factory/` в `controlplane/templates/ai-factory/` (в
  бинарник он не встраивается); `scripts/setup-ai-factory.py` берёт его оттуда.
- Исходный код разделён на модули Go в рабочем пространстве `go.work`: `shared` (общий код),
  `controlplane` (`m-factory`, `controlplane/main.go`), `runner` (`m-runner`, `runner/main.go`) и `e2e`
  (сквозные тесты). `controlplane` и `runner` зависят только от `shared`; это проверяет `e2e/boundaries`.
  Корневого `go.mod` и `cmd/m-factory` больше нет: собирайте `./controlplane` и `./runner`, а `just test`,
  `just vet` и `just check` проходят все модули.

### Обновление с предыдущего выпуска

Подробно по шагам — в [Обновление с предыдущего выпуска](docs/vm-deployment.md#upgrading-from-the-previous-release).

- Остановите все экземпляры предыдущего выпуска (control plane и раннеры) до первого запуска.
  Базовая миграция перестраивает уникальные индексы и на PostgreSQL ждёт блокировку не дольше 5 с
  (`lock_timeout`); если прежний экземпляр ещё работает, она откатывается, и control plane нужно
  перезапустить после его остановки.
- Переименуйте прежний каталог состояния в `.m-factory/` и переменные окружения: все они теперь
  начинаются с `M_FACTORY_` (каталог состояния — `M_FACTORY_DIR`). Затем выполните
  `m-factory factory upgrade`: шаги фабрики вызывают исполняемый файл `m-factory` и читают
  переменные `M_FACTORY_*`; в изменённых вами файлах замените их вручную или через `--force`.
- Лейбл Gitea Issues по умолчанию теперь `m-factory`. Если вы пользовались лейблом по умолчанию,
  до обновления явно задайте прежний лейбл в `gitea_issues.label`, иначе при первом опросе
  задачи из issue, на которых стоит только прежний лейбл, отменяются.
- Новые задачи работают в ветках `m-factory/<job-id>`. Уже открытые pull request отслеживаются по
  записанному номеру, а ответ или перезапуск задачи обновляет тот же pull request.
- Контейнеры Docker и Job Kubernetes, созданные прежним раннером, несут прежние метки, и новый
  раннер их не видит: удалите их вручную (`docker ps -a --filter "label=<прежняя-метка>"`,
  `kubectl get jobs -l "app.kubernetes.io/managed-by=<прежнее-значение>"`).
- Образы контейнеров не публикуются: соберите их сами из `deploy/` и запушьте в свой реестр.

### Исправлено

- Веб-интерфейс показывает дочернюю задачу, чей pull request ждёт ревью, как «Нужны вы», а не как
  ошибку: веб-интерфейс, REST и MCP называют это состояние одинаково — `needs_review`.
- Pull request задачи читается по записанному номеру, а по ветке ищется, только если номер не
  записан.
- Опрос Gitea Issues не считает ответами людей комментарии аккаунта, которому принадлежит
  `GITEA_TOKEN`, даже без текущего маркера.
- Отклонённый токен одного хостинга приостанавливает на 5 минут проверки pull request и
  публикацию комментариев только для этого хостинга; остальные работают в обычном темпе.

### Удалено

- Команда самообновления `update` (`upgrade`), `install.sh`, workflow релизов, ночных сборок,
  сайта и непрерывного развёртывания в GKE, а также связанные с ними скрипты.
