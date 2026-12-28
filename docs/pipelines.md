# Рецепты пайплайнов

`m-factory init` поставляет один стартовый пайплайн (`default`) в [`factory.yaml`](../controlplane/templates/factory/factory.yaml),
поэтому каждая новая установка начинается с простого. Когда процессу нужны другие модели, gate
утверждения человеком, параметризованные входные параметры, связанные деплои или pull request,
которые мержат только люди, добавьте рецепт в `pipelines:` в `factory/factory.yaml` (каталог
`factory/pipelines/` и устаревший `factory/presets/` тоже по-прежнему поддерживаются) и выполните
`m-factory reload`.

Каждый рецепт в [`controlplane/templates/pipelines/`](../controlplane/templates/pipelines/) автоматически проверяется через
`factory.Load` в `e2e/examples` (`cd e2e && go test ./examples`).

<a id="recipe-gallery"></a>

## Галерея рецептов

Выберите наиболее подходящий рецепт и добавьте его в `pipelines:` в `factory/factory.yaml` (или скопируйте в `factory/pipelines/`, если используете раскладку по каталогам):

| Рецепт | Для чего лучше всего | Используемые возможности | Нужные дополнительные файлы |
| --- | --- | --- | --- |
| [`verify-before-publish.yaml`](../controlplane/templates/pipelines/verify-before-publish.yaml) | Обязательный прогон Go-тестов перед публикацией | `extends: default`, `before:`, `run:` | Инструменты Go на раннере |
| [`cross-model-review.yaml`](../controlplane/templates/pipelines/cross-model-review.yaml) | Поиск слепых зон с помощью модели другого семейства | `extends: default`, `after:`, переопределение `harness` / `model` и `run:` у шага | Нет (нужен `codex` или `agy` на раннерах) |
| [`spec-and-build.yaml`](../controlplane/templates/pipelines/spec-and-build.yaml) | Крупные функции, где человек сначала утверждает план | `extends: default`, `before:`, `gate:` с `details` и `timeout` | Скопируйте [`agents/spec.md`](../controlplane/templates/pipelines/agents/spec.md) в `factory/agents/spec.md` |
| [`ship-and-deploy.yaml`](../controlplane/templates/pipelines/ship-and-deploy.yaml) | Автоматический деплой после merge PR | `extends: default`, `on_merge:` с `vars` | Добавьте также [`staged-deploy.yaml`](../controlplane/templates/pipelines/staged-deploy.yaml) |
| [`staged-deploy.yaml`](../controlplane/templates/pipelines/staged-deploy.yaml) | Поэтапные выкатки с изолированными учётными данными для деплоя | `runs_on: [deploy]`, `inputs:`, `M_FACTORY_MERGE_SHA`, `gate:` | Ваши `deploy.sh` и `smoke-test.sh` в `factory/scripts/` |
| [`release-cut.yaml`](../controlplane/templates/pipelines/release-cut.yaml) | Параметризованная подготовка релиза с передачей дальше по цепочке | Обязательные и необязательные `inputs:`, `gate:`, шаг `trigger:` | Добавьте также [`staged-deploy.yaml`](../controlplane/templates/pipelines/staged-deploy.yaml) |
| [`pr-only-observe.yaml`](../controlplane/templates/pipelines/pr-only-observe.yaml) | Особо чувствительные репозитории или пробные прогоны, которые никогда не мержатся автоматически | `extends: default`, переопределение `run:` у шага (`M_FACTORY_AUTO_MERGE=false`) | Нет |
| [`rsi-observe.yaml`](../controlplane/templates/pipelines/rsi-observe.yaml) | Запланированные такты рекурсивного самоулучшения по одному PR, которые никогда не мержатся автоматически | `extends: default`, условные `review` / `revise`, `label-rsi`, `M_FACTORY_AUTO_MERGE=false` | Скопируйте [`automations/rsi-nightly.md`](../controlplane/templates/automations/rsi-nightly.md) в `factory/automations/` |

Полный синтаксис и правила пайплайнов см. в [Файлы фабрики](factory.md), а настройку
`.m-factory/merge-policy.md` — в [Политики merge](merge-policies.md).

<a id="skills-subagents-and-required-checks"></a>

## Навыки, субагенты и обязательные проверки

Храните переиспользуемые инструкции вместе с изменяемым репозиторием. Например, закоммитьте
чек-лист ревью как `.claude/skills/review/SKILL.md` для [Claude Code](https://code.claude.com/docs/en/skills)
или `.agents/skills/review/SKILL.md` для [Codex](https://developers.openai.com/codex/skills/).
Оформляйте front matter по соглашениям harness (среды запуска агента). Harness находит навыки
после checkout. M-Factory их не устанавливает.

Личные навыки в `~/.claude/skills/` или `~/.agents/skills/` зависят от домашнего каталога,
который видит harness. [Локальные раннеры](runners.md#local-runner) используют отдельный
домашний каталог, если только `login: true` не открывает доступ к домашнему каталогу аккаунта
раннера, включая его учётные данные. Предпочитайте навыки в репозитории расширению доступа. У задач
в Docker и Kubernetes свои окружения.

Чтобы получать необязательную обратную связь, добавьте в `agents/implement.md` подобные инструкции,
если ваш harness поддерживает делегирование в headless-режиме:

> Попроси субагента проверить diff на пропущенные требования. Дождись его замечаний,
> прежде чем заканчивать. Исправь подтверждённые проблемы и перезапусти затронутые тесты. Если
> ревью недоступно, запиши это в assumptions.md.

Субагент выполняется внутри шага и расходует его бюджет времени. Проверьте, как harness ведёт
себя в headless-режиме, и [тайм-аут простоя](factory.md#pipelines). Если нужен отдельный вердикт
ревью, который проверяет шаг merge, используйте [кросс-модельное ревью](#cross-model-review).

Для обязательной команды добавьте [verify-before-publish.yaml](../controlplane/templates/pipelines/verify-before-publish.yaml)
в `pipelines:` в `factory/factory.yaml` (или скопируйте в `factory/pipelines/`). При необходимости замените `go test ./...` на проверку вашего репозитория.
Выполните `m-factory factory validate`, затем `m-factory reload` и выберите новый пайплайн.
Если команда завершается ошибкой, прогон останавливается до шага публикации. Рецепт наследует
политику merge по умолчанию. Обязательные проверки CI оставляйте в защите веток.

<a id="cross-model-review"></a>

## Кросс-модельное ревью

**Файл:** [`controlplane/templates/pipelines/cross-model-review.yaml`](../controlplane/templates/pipelines/cross-model-review.yaml)

Расширяет одноагентный пайплайн `default` через `extends: default`, вставляет после `implement`
шаги `review` (запускает поставляемый `review.sh` на модели другого семейства: `harness: codex`,
`model: gpt-5-codex`) и `revise` (`revise.sh`) и переопределяет `merge` на
`m-runner merge --require-gate`, чтобы `review.json` стал обязательным, — без дублирования
скриптов или промптов агентов.

Чтобы проводить ревью в Google Antigravity вместо Codex, измените шаг `review` на
`harness: agy` и `model: gemini-4-neon-high`. См.
[Расширение пайплайнов и переопределение harness или модели](factory.md#extending-pipelines-and-overriding-harness-or-model).

<a id="spec-with-approval-gate"></a>

## Спецификация с gate утверждения

**Файлы:** [`controlplane/templates/pipelines/spec-and-build.yaml`](../controlplane/templates/pipelines/spec-and-build.yaml) и
[`controlplane/templates/pipelines/agents/spec.md`](../controlplane/templates/pipelines/agents/spec.md)

Использует `extends: default` и `before: implement`, чтобы до написания кода вставить по порядку
два шага:

1. `spec` запускает `factory/agents/spec.md`, который пишет `$M_FACTORY_DIR/spec.md`.
2. `approve-spec` сохраняет checkpoint (снимок состояния) рабочей копии, освобождает слот раннера и
   переводит задачу в `Waiting` (в колонке **Ревью** на доске со значком `Gate`).

Ревьюер читает `spec.md` в панели **Gate** задачи и нажимает **Утвердить** (или вызывает
`POST /m-factory/jobs/{id}/approve`), чтобы продолжить с `implement`, или **Отклонить**, чтобы
отменить. Время ожидания никогда не расходует `timeout` пайплайна, а `timeout: 72h` на gate также
делает пайплайн безопасным для запланированных автоматизаций. См.
[Gate утверждения](factory.md#approval-gates).

<a id="on_merge-staged-deploy-with-runs_on"></a>

## Поэтапный деплой через `on_merge` с `runs_on`

**Файлы:** [`controlplane/templates/pipelines/ship-and-deploy.yaml`](../controlplane/templates/pipelines/ship-and-deploy.yaml)
и [`controlplane/templates/pipelines/staged-deploy.yaml`](../controlplane/templates/pipelines/staged-deploy.yaml)

Разделяет написание кода и деплой на два пайплайна, чтобы изолировать учётные данные:

- `ship-and-deploy` расширяет `default` и объявляет `on_merge: { pipeline: staged-deploy, vars: { environment: staging } }`. Как только pull request смержен (автоматически или человеком), M-Factory идемпотентно запускает связанную дочернюю задачу `staged-deploy` с заданными `M_FACTORY_PARENT_JOB_ID` и `M_FACTORY_MERGE_SHA`.
- `staged-deploy` закрепляет `runs_on: [deploy]`, чтобы её могли взять только выделенные раннеры для деплоя, у которых есть учётные данные для развёртывания. Она делает checkout `${M_FACTORY_MERGE_SHA:-origin/HEAD}`, выполняет деплой и smoke-тесты в `$M_FACTORY_INPUT_ENVIRONMENT`, останавливается на `approve-production`, показывая `smoke.md`, и после утверждения продвигает в production именно этот закреплённый коммит.

Поскольку `staged-deploy` объявляет только необязательный входной параметр `environment`
(`default: staging`), его можно запускать и отдельно — из **Новая задача**, [run API](run-api.md) или
автоматизации. См. [Триггеры и `on_merge`](factory.md#triggers-and-on_merge).

<a id="parameterized-inputs-workflow-with-trigger"></a>

## Параметризованный процесс с `inputs` и `trigger`

**Файлы:** [`controlplane/templates/pipelines/release-cut.yaml`](../controlplane/templates/pipelines/release-cut.yaml) и
[`controlplane/templates/pipelines/staged-deploy.yaml`](../controlplane/templates/pipelines/staged-deploy.yaml)

Показывает, как параметризовать пайплайн обязательными и необязательными `inputs:` и добавить шаг
`trigger:` в середине пайплайна:

- У `release_tag` нет `default:`, поэтому он **обязателен** (вызывающая сторона должна передать его в **Новая задача**, в `vars` в `POST /m-factory/run`, в MCP `run_job` или в `vars:` автоматизации; если его не передать, возвращается `400`).
- `environment` по умолчанию равен `staging`.
- Шаги читают входные параметры как `$M_FACTORY_INPUT_RELEASE_TAG` и `$M_FACTORY_INPUT_ENVIRONMENT`.
- После прохождения `approve-release` шаг `start-deploy` выполняет `trigger: staged-deploy` и передаёт совпадающие входные параметры родителя (`environment`), не требуя сетевого доступа из песочницы раннера.

> [!NOTE]
> Пайплайны, объявляющие обязательные входные параметры (входные параметры без `default:`), нельзя
> назначить в `server.default_pipeline` или `gitea_issues.pipeline` (или в их
> устаревшие синонимы `preset`), потому что трекеры задач не могут запросить пользовательские
> входные параметры.

См. [Входные параметры пайплайна](factory.md#pipeline-inputs).

<a id="pr-only--observe-workflow"></a>

## Процесс «только PR» / режим наблюдения

**Файл:** [`controlplane/templates/pipelines/pr-only-observe.yaml`](../controlplane/templates/pipelines/pr-only-observe.yaml)

Расширяет `default` и переопределяет шаг `merge` на
`M_FACTORY_AUTO_MERGE=false m-runner merge --without-review --require-gate`. Даже когда в
`config.yaml` глобально включён `gitea.auto_merge: true`, задачи с этим пайплайном:

1. Как обычно, выполняют `implement`, `publish` и `merge-gate`.
2. Публикуют в pull request комментарий с оценкой merge gate и лейбл с итогом (`merge-gate:observe`,
   `merge-gate:human-review` или `merge-gate:tripwire`).
3. Всегда оставляют pull request открытым в **Ревью** (`Needs you`), чтобы его смержил человек.

Используйте этот рецепт для чувствительных репозиториев, при подключении новых команд или когда
нужен режим наблюдения для отдельных задач, а не глобальное отключение `gitea.auto_merge`. Если
оценка и комментарии merge gate вообще не нужны, определите пайплайн, шаги которого заканчиваются
на `publish`.

<a id="recursive-self-improvement-rsi-observe-workflow"></a>

## Процесс рекурсивного самоулучшения (RSI) в режиме наблюдения

**Файл:** [`controlplane/templates/pipelines/rsi-observe.yaml`](../controlplane/templates/pipelines/rsi-observe.yaml) (в паре с [`controlplane/templates/automations/rsi-nightly.md`](../controlplane/templates/automations/rsi-nightly.md))

Расширяет `default` для ограниченных запланированных тактов рекурсивного самоулучшения (Recursive Self-Improvement, см. [RSI.md](../RSI.md)):

1. Запускает новый проход `review` + `revise` только для чтения, когда `implement` создаёт коммиты (и корректно пропускает ревью, публикацию, установку лейбла и merge gate, когда правило остановки не оставляет ни одного коммита, записывая итоговую сводку аудита в `$M_FACTORY_DIR/result.md`).
2. Ставит лейбл `RSI` через `label-rsi` после того, как `publish` откроет pull request.
3. Переопределяет `merge` на `M_FACTORY_AUTO_MERGE=false m-runner merge --require-gate`, чтобы запланированные RSI pull request всегда ждали ревью человеком, даже когда `gitea.auto_merge: true`.

<a id="installing-and-reloading-recipes"></a>

## Установка и перезагрузка рецептов

Добавьте рецепт как именованную запись в `pipelines:` в `factory/factory.yaml` (или, если фабрика разложена по каталогам, скопируйте файл в `factory/pipelines/`), затем проверьте и перезагрузите:

```sh
m-factory factory validate
m-factory reload
```

`m-factory reload` проверяет обновлённую фабрику и сразу активирует новый пайплайн без перезапуска
control plane и без прерывания выполняющихся задач.
