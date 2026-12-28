# Шаблоны

`m-factory init [directory]` копирует эти файлы в текущий каталог или в указанный:

- `config.yaml` настраивает control plane (управляющий сервер).
- `runner.yaml` настраивает локальный раннер.
- `factory/agents/` содержит агентов (`implement`, `review`, `revise`, `publish` и
  `merge-gate`). В каждом файле указаны его harness (среда запуска агента: `agy`, `claude`,
  `codex` или `pi`), необязательная модель и промпт агента. Промпты по умолчанию просят
  агентов писать текст для людей на языке фабрики (`language` в `factory.yaml`, по умолчанию
  русский).
- `factory/prompts/` содержит общие промпты (`rules.md` для всех агентов и `merge-policy.md`
  для `merge-gate`).
- `factory/scripts/` содержит shell-скрипты, доступные через `PATH`.
- `factory/factory.yaml` содержит все пайплайны в одном версионируемом файле, начиная с пайплайна
  `default`: `checkout`, `implement`, `publish`, `merge-gate` и `merge`. Если `auto_merge` хостинга
  (`gitea.auto_merge` или `github.auto_merge`) равен `true`, утверждённые pull request с низким риском мержатся, когда их проверки пройдут.
  (`review`, `revise` и их скрипты тоже входят в `factory/` для пайплайнов с ревью, которые
  включаются по желанию, например `pipelines/cross-model-review.yaml`.) Чтобы запустить те же
  шаги на другом harness или модели, не копируя агентов и скрипты, добавьте запись в `pipelines:`
  в `factory/factory.yaml` с `extends: default` и переопределениями `harness:` и `model:` на
  уровне пайплайна или отдельного шага:

  ```yaml
  pipelines:
    neon:
      description: Шаги default на Antigravity (Gemini 4 Neon).
      extends: default
      harness: agy
      model: gemini-4-neon-high
  ```

`merge-policies/` содержит стартовые шаблоны `.m-factory/merge-policy.md` (`conservative`,
`balanced`, `fast-startup` и `strict-fintech`). См. [Политики merge](../../docs/merge-policies.md).

`pipelines/` содержит готовые рецепты пайплайнов для копирования (ревью другой моделью,
спецификация с gate (шлюзом утверждения), поэтапное развёртывание через `on_merge`,
параметризованные `inputs` с `trigger`, режим наблюдения только с PR и `rsi-observe.yaml`
для прогонов RSI только с PR и ревью).
`m-factory init` их не устанавливает; добавьте нужные в `pipelines:` в `factory/factory.yaml`
(или скопируйте в `factory/pipelines/`, если используете раскладку по каталогам) и
выполните `m-factory reload`. См. [Рецепты пайплайнов](../../docs/pipelines.md).

`automations/` содержит готовые рецепты автоматизаций по расписанию (например, `rsi-nightly.md`,
который по будням запускает один ограниченный тик RSI через `rsi-observe.yaml` по `RSI.md`
и `principles.md`). Добавьте пайплайн в `pipelines:` в `factory/factory.yaml` (или скопируйте
его в `factory/pipelines/`) и скопируйте автоматизацию в `factory/automations/`, затем выполните
`m-factory reload`. См. [Автоматизации](../../docs/factory.md#automations).

Шаблон AI-фабрики для `scripts/setup-ai-factory.py` лежит в [ai-factory/](ai-factory/); в `m-factory init` и в бинарник он не входит.
