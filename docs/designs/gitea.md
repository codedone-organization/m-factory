# Gitea вместо GitHub

*   **Статус:** Implemented
*   **Дата:** 2026-12-14
*   **Базовая версия:** `main` at `ccf7f2c`

<a id="summary"></a>
## Кратко

M-Factory использует [Gitea](https://about.gitea.com/) как единственный хостинг кода. Задачи клонируют
репозиторий из Gitea, пушат `m-factory/<job-id>`, открывают pull request в Gitea, запускают merge gate
(оценку риска перед merge) и передают pull request в control plane (управляющий сервер). Тот ждёт
статусов коммита и мержит PR по тому же правилу, что и раньше. Люди входят через Gitea OAuth2, а
issue в Gitea с лейблом запускают задачи. Поддержка GitHub (CLI `gh`, GitHub App, GitHub OAuth, GitHub
Issues) удалена.

Это решение меняет VISION.md, principles.md и SECURITY.md; в них теперь описан Gitea.

Хостинг самого проекта в эту работу не входит. Путь Go-модуля и CI в `.github/` остаются
как есть: там собирается и проверяется сам M-Factory, это не хостинг кода для задач.

<a id="trust-two-identities-and-protected-branches"></a>
## Доверие: две учётные записи и защищённые ветки

В Gitea нет аналога installation-токена GitHub App, который живёт час и выдаётся на один
репозиторий. M-Factory сохраняет границу контроля с помощью двух пользователей Gitea и защиты
веток Gitea:

| Учётная запись | У кого токен | Права в Gitea | Что может |
| --- | --- | --- | --- |
| Бот раннера (`gitea.handle`) | У каждого раннера, как `GITEA_TOKEN` | Коллаборатор с правом записи в настроенных репозиториях; scopes токена `write:repository`, `write:issue`, `read:user` | Клонировать, пушить `m-factory/*`, открывать pull request и комментировать их |
| Мержер | Только у control plane, как `GITEA_TOKEN` | Коллаборатор из allowlist на merge каждой защищённой ветки | Мержить, обновлять ветки, читать статусы, ревью и issue, писать комментарии |

Каждая базовая ветка защищена: бота раннера нет ни в allowlist на push, ни в allowlist на merge,
а в обязательных проверках статуса перечислены контексты CI. Агент с токеном раннера не может
пушить в базовую ветку или смержить свой pull request. API веток Gitea возвращает
`user_can_push` и `user_can_merge` для учётной записи самого токена (чтение правил защиты
требует прав администратора репозитория, которых не должно быть ни у одной из учётных записей),
поэтому проверка разделена: каждый прогон перед первым шагом отказывается продолжать, если токен
раннера может пушить в базовую ветку или мержить в неё, либо ветка не защищена или отсутствует;
страницы настройки и настроек control plane помечают ветку, которая не защищена или в которую
его собственная учётная запись не может мержить.

Control plane никогда не передаёт свой токен раннеру. Токен раннера никогда не попадает в
control plane. Токены не выпускаются на каждый прогон: раннер использует свой `GITEA_TOKEN`
для всех прогонов.

<a id="what-changes"></a>
## Что меняется

| Область | Было | Стало |
| --- | --- | --- |
| Конфигурация | `github:` (`handle`, `repositories`, `auto_merge`, `steward_retries`, `app`) | `gitea:` (`url`, `handle`, `repositories`, `auto_merge`, `steward_retries`, `ca_file`) |
| Учётные данные | Токены GitHub App на каждый прогон или `GH_TOKEN` | `GITEA_TOKEN`: мержер в control plane, бот раннера на раннерах |
| Клиент control plane | `internal/ghclient` поверх CLI `gh` | `internal/gitea` поверх REST API Gitea (`/api/v1`) на `net/http` |
| Токены приложения | `internal/githubapp` | Удалено |
| Учётные данные шагов | `internal/githubauth`: Git credential helper для `github.com` | `internal/giteaauth`: helper только для настроенного хоста и пути репозитория |
| Шаги | `gh repo clone`, `gh pr create`, `gh pr view` | `git clone` по URL Gitea, `m-runner pr open`/`view`/`label`, `m-runner merge` через API Gitea |
| Источник задач | `github_issues:` (лейбл на issue в GitHub) | `gitea_issues:` (лейбл на issue в Gitea) |
| Вход | `auth.github` GitHub OAuth, `bootstrap_admin: github:<login>` | `auth.gitea` Gitea OAuth2, `bootstrap_admin: gitea:<login>` |
| Хранилище | `users.github_id`, `users.github_login`, `invites.github_login`, источник `github` | `gitea_id`, `gitea_login`, источник `gitea` (переименованы миграцией в SQLite и PostgreSQL) |
| Тестовые фейки | `internal/fakegh`, фейковый исполняемый файл `gh` | `internal/fakegitea`, фейковый HTTP-сервер Gitea |
| Веб-приложение | Настройки GitHub App и OAuth, ссылки и значки GitHub | Настройки Gitea, ссылки из `pr_url`, значок Gitea |
| Раннеры | `GH_TOKEN` в allowlist переменных окружения; `github.com` в allowlist egress | `GITEA_TOKEN`; хост Gitea |

Имена репозиториев остаются в виде `owner/name`, но теперь означают репозиторий в настроенном
экземпляре Gitea.

<a id="gitea-api-mapping"></a>
## Соответствие API Gitea

Клиент рассчитан на Gitea 1.22 или новее и при запуске проверяет `GET /api/v1/version`.

| Что нужно M-Factory | API Gitea |
| --- | --- |
| Найти pull request на ветке задачи | `GET /repos/{o}/{r}/pulls?state=all`, с фильтром по `head.ref` и head из того же репозитория |
| Состояние pull request и head | `GET /repos/{o}/{r}/pulls/{n}`: `state`, `merged`, `merge_commit_sha`, `head.sha`, `mergeable` |
| Проверки | `GET /repos/{o}/{r}/commits/{sha}/statuses`; последний по каждому `context`: `success` → пройдена, `failure`/`error` → не пройдена, `pending`/`warning` → ожидание |
| Merge на проверенном head | `POST /repos/{o}/{r}/pulls/{n}/merge` с `Do` (первый разрешённый из `merge`, `squash`, `rebase`), `head_commit_id`, `delete_branch_after_merge` |
| Обновить отставшую ветку | `POST /repos/{o}/{r}/pulls/{n}/update?style=merge` |
| Ревью людей | `GET /repos/{o}/{r}/pulls/{n}/reviews` |
| Открыть или обновить pull request | `POST /repos/{o}/{r}/pulls`, `PATCH /repos/{o}/{r}/pulls/{n}` |
| Комментарии и лейблы | `/repos/{o}/{r}/issues/{n}/comments`, `/repos/{o}/{r}/issues/{n}/labels`, `/repos/{o}/{r}/labels` |
| Источник issue | `GET /repos/{o}/{r}/issues?type=issues&labels=…`, `GET /repos/{o}/{r}/issues/{n}/timeline`, чтобы узнать, кто поставил лейбл |
| Доступ и защита | `GET /user`, `GET /repos/{o}/{r}`, `GET /repos/{o}/{r}/branch_protections` |
| Вход | `/login/oauth/authorize`, `/login/oauth/access_token`, `GET /api/v1/user`, `GET /api/v1/user/emails` |

`MergeStateStatus` сохраняет свои значения, поэтому `ship.LookOnce` и PR Steward не меняются:
`mergeable: false` (если значение остаётся false после нескольких повторных чтений, так как Gitea
отдаёт false, пока идёт проверка) → `DIRTY`; `merge_base` отличается от head базовой ветки, а
защита ветки запрещает устаревшие ветки → `BEHIND`; иначе `CLEAN`. `5xx`, тайм-ауты, `429` и `401`
считаются временными; `405`, `409` (head сдвинулся) и `422` при merge — это отказы, на которые
реагирует наблюдение за merge. Пагинация идёт по заголовку `Link` от Gitea, так как экземпляр
может ограничивать страницы размером меньше запрошенного.

<a id="phases"></a>
## Этапы

Всё сделано: клиент и фейковый сервер; конфигурация и credential helper; раннер, шаги и
проверка границы; control plane и движок; Gitea OAuth2 и сброс входов через GitHub в хранилище;
источник issue из Gitea; веб-приложение; документация и файлы для развёртывания. Клиент также
проверяется на настоящем Gitea через `internal/gitea/livecheck`, если задана `LIVE_GITEA_URL`.
