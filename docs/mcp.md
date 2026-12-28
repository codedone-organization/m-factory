# MCP

Бот или ассистент может подключиться к M-Factory по [Model Context Protocol](https://modelcontextprotocol.io) (Streamable HTTP, JSON-RPC 2.0) через `POST /mcp` на control plane (управляющем сервере), используя те же bearer-токены, что и run API.

<a id="create-a-scoped-token"></a>
## Создание токена с ограниченными правами

Выдайте каждому боту отдельный токен, чтобы его можно было отозвать независимо от других. Создайте его в веб-приложении в разделе **Настройки → Токены** (`Bot — run & inspect (MCP / API)` или `Bot — read-only (MCP / API)`) или через CLI:

```sh
# Может просматривать список задач и автоматизаций, читать статистику, смотреть задачи и их вывод, а также запускать, утверждать, отклонять, перезапускать и отменять задачи.
m-factory token create grokbot --scope run

# Только чтение: список задач и автоматизаций, статистика, просмотр задач и их вывода.
m-factory token create watcher --scope read
```

Существующие операторские токены без scope сохраняют полный доступ, включая MCP. Токены раннеров не могут использовать MCP. Токены со scope не могут входить в веб-приложение и управлять токенами и проектами.

Отозвать один токен, не затрагивая остальные:

```sh
m-factory token revoke grokbot
```

<a id="connect"></a>
## Подключение

Отправляйте запросы JSON-RPC 2.0 на `POST $M_FACTORY_URL/mcp` с заголовком `Authorization: Bearer $TOKEN`:

```sh
curl -sS -X POST "$M_FACTORY_URL/mcp" \
  -H "Authorization: Bearer $TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

<a id="tools"></a>
## Инструменты

| Инструмент | Scope | Назначение |
| --- | --- | --- |
| `list_jobs` | `read` | Список задач, новые первыми, с необязательными фильтрами `repo`, `state` (`queued`, `running`, `waiting`, `waiting_for_ci`, `needs_review`, `done`, `failed`, `cancelled`), `source` (включая `trigger`) и `limit`; включает необязательные `base_branch`, `gate`, `parent_id` и `merge_gate` |
| `list_automations` | `read` | Список автоматизаций с необязательным `base_branch`, расписанием, `next_due` и `last_job` |
| `run_job` | `run` | Запустить задачу по имени автоматизации (`automation`) или произвольную задачу с `repo` и `prompt` (необязательные параметры: `base_branch`, чтобы ответвиться от ветки не по умолчанию и нацелиться на неё; `pipeline` — устаревший псевдоним `preset`; `vars` — строковый словарь входных параметров пайплайна; `harness`, `model`, `key`; `repo` остаётся аргументом верхнего уровня и не передаётся внутри `vars`) |
| `get_job` | `read` | Получить `state` задачи (включая `waiting`, `waiting_for_ci` и `needs_review`), необязательный `base_branch`, `vars`, `steps`, `current_step`, `latest_action`, `gate` (`step`, `message`, `details`, `waiting_since`, `timeout_at`, а после решения — поля решения), `parent_id`, `children`, `pr_url`, необязательный `merge_gate` (`decision`, `risk`, `reason`) и сводку |
| `get_job_output` | `read` | Прочитать декодированный вывод прогона, с необязательным фильтром по `step` или постепенно с `after` |
| `approve_job` | `run` | Утвердить задачу, остановленную на gate утверждения (`id`, необязательный `reason`), чтобы она продолжилась со следующего шага |
| `deny_job` | `run` | Отклонить задачу, остановленную на gate утверждения (`id`, необязательный `reason`); задача отменяется |
| `cancel_job` | `run` | Отменить активную задачу (`queued`, `running` или `waiting`); её pull request остаётся открытым |
| `rerun_job` | `run` | Запустить новую попытку завершённой задачи (`job_id`), с начала или, с необязательным `from_step`, с этого шага по контрольной точке последнего прогона — как `POST /api/v1/tickets/{id}/rerun` |
| `get_stats` | `read` | Получить метрики Обзора: пропускную способность, долю смерженных PR, время цикла и расходы (необязательные `days`, `repo`) |

Задачу с открытым pull request (`pr_ready`) MCP показывает одним из двух производных состояний:
`waiting_for_ci` — control plane ждёт проверок, чтобы смержить pull request сам; `needs_review` —
pull request ждёт человека (merge gate удержал его или автоматический merge не настроен). Раньше
`needs_review` называлось `needs_you`; прежнее имя больше не принимается.
